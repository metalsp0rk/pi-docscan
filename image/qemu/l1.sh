#!/bin/sh
# L1 — rootfs smoke, no boot (issue #80). Static layer (verify.sh
# against a working copy) + LIVE layer: the rootfs is loop-mounted in
# this emulated arm64 container and actually EXECUTED: the shipped
# binary runs, apk world equals the pins, services/runlevels/modes are
# checked through a real filesystem (not debugfs guesses).
set -eu
fail=0
ok()  { echo "  ok: $*"; }
bad() { echo "  FAIL: $*"; fail=1; }

# $IMG arrives staged in /work under its real name, with SHA256SUMS
# beside it (qemu-test.sh). The static layer reads it; the live layer
# works on an extracted partition file.
[ -f "$IMG" ] || { echo "L1: image $IMG not staged" >&2; exit 1; }
echo "== L1 static layer (verify.sh)"
if sh /work/verify.sh "$IMG" > /work/verify.out 2>&1; then
	sed 's/^/  /' /work/verify.out | grep -E 'ok:|FAIL' || true
	grep -c 'ok:' /work/verify.out | xargs echo "  (static ok-count:)"
else
	bad "verify.sh reported failures:"
	sed 's/^/  /' /work/verify.out | grep 'FAIL' || cat /work/verify.out | tail -20 | sed 's/^/  /'
fi

echo "== L1 live layer (loop-mount + chroot)"
line=$(sfdisk -d "$IMG" | grep type=83)
st=$(printf '%s' "$line" | sed 's/.*start= *\([0-9]*\).*/\1/')
sz=$(printf '%s' "$line" | sed 's/.*size= *\([0-9]*\).*/\1/')
dd if="$IMG" of=/work/p2.ext4 bs=512 skip="$st" count="$sz" status=none

lo=""
for i in 0 1 2 3 4 5 6 7; do
	[ -e "/dev/loop$i" ] || mknod "/dev/loop$i" b 7 "$i" 2>/dev/null || true
	[ -b "/dev/loop$i" ] || continue
	if ! losetup "/dev/loop$i" /work/p2.ext4 2>/dev/null; then continue; fi
	lo=/dev/loop$i
	break
done
[ -n "$lo" ] || { echo "  FAIL: no loop device available"; exit 1; }
cleanup() { umount /mnt/rootfs 2>/dev/null || true; losetup -d "$lo" 2>/dev/null || true; }
trap cleanup EXIT
mkdir -p /mnt/rootfs
mount "$lo" /mnt/rootfs
R=/mnt/rootfs

# 1. The shipped binary RUNS (this caught the missing wayland/EGL
#    runtime deps — a pinned rootfs that cannot launch its own app).
v=$(chroot "$R" /usr/bin/docscan --version 2>&1) && \
	ok "docscan --version runs in the rootfs: $v" || bad "docscan --version: $v"

# 2. apk world == the pins (plus profile add-ons the builder adds).
# (no `apk fix --dry-run`: it re-REACHES the network. The world-vs-
# pins comparison below is the real check; the pins installed by
# definition satisfy world.)
want=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' /work/tiers/packages.txt | grep -v '^$' | sed 's/=.*//' | sort)
got=$(sed 's/=.*//' "$R/etc/apk/world" | sort)
extra=""
[ "$PROFILE" = dev ] && extra="openssh
shadow"
[ "${WITH_SHARES:-0}" = 1 ] && extra="$extra
cifs-utils
nfs-utils"
[ -n "$extra" ] && got=$(printf '%s\n%s' "$got" "$extra" | sort)
d=$(printf '%s\n%s\n' "$want" "$got" | sort | uniq -u)
[ -z "$d" ] && ok "apk world matches the pins ($(printf '%s\n' "$want" | wc -l) pkgs)" \
	|| { echo "$d" | sed 's/^/    /' | head -12; bad "world != pins (diff above)"; }

# 3. Runlevels through a REAL fs (not debugfs).
# -L, not -e: these are symlinks whose ABSOLUTE targets resolve inside
# the image, not inside this container.
for svc in seatd dbus networkmanager docscan-firstboot; do
	[ -L "$R/etc/runlevels/boot/$svc" ] && ok "boot runlevel: $svc" || bad "boot runlevel missing $svc"
done
[ -L "$R/etc/runlevels/default/docscan" ] && ok "default runlevel: docscan" || bad "default missing docscan"

# 4. Modes and ownership, real stat. OWNERSHIP IS NUMERIC: this
#    container has no docscan user; the ids come from the IMAGE's own
#    passwd/group files (exactly what verify.sh asserts host-side).
mode() { stat -c '%a' "$R$1" 2>/dev/null || echo none; }
own()  { stat -c '%u:%g' "$R$1" 2>/dev/null || echo none; }
DS_UID=$(awk -F: '$1=="docscan"{print $3; exit}' "$R/etc/passwd")
DS_GID=$(awk -F: '$1=="docscan"{print $3; exit}' "$R/etc/group")
[ "$(mode /etc/docscan/environment)" = 600 ] && ok "environment 0600" || bad "environment mode $(mode /etc/docscan/environment)"
[ "$(mode /etc/docscan/config.yaml)" = 640 ] && ok "config.yaml 0640" || bad "config.yaml mode $(mode /etc/docscan/config.yaml)"
[ "$(mode /usr/bin/docscan)" = 755 ] && ok "binary 0755" || bad "binary mode $(mode /usr/bin/docscan)"
[ "$(own /var/spool/docscan)" = "$DS_UID:$DS_GID" ] && ok "spool owned by docscan ($DS_UID:$DS_GID)" || bad "spool owned by $(own /var/spool/docscan) (want $DS_UID:$DS_GID)"
[ "$(own /var/lib/docscan)" = "$DS_UID:$DS_GID" ] && ok "state owned by docscan" || bad "state owned by $(own /var/lib/docscan) (want $DS_UID:$DS_GID)"

# 5. The docscan user exists with the seat-family groups.
u=$(chroot "$R" id -nG docscan 2>/dev/null || echo "")
for g in video input render scanner seat; do
	printf '%s' "$u" | tr ' ' '\n' | grep -qx "$g" && ok "docscan in group $g" || bad "docscan missing group $g"
done

# 6. Network control (#69): nmcli, the wifi plugin, wpa_supplicant and the
#    sudoers rule, read through a real filesystem. `networkmanager` alone
#    does NOT install nmcli, and it never pulled the wifi plugin because the
#    install-if trigger needs wireless-regdb — both silent before this tier
#    looked.
[ -x "$R/usr/bin/nmcli" ] && ok "nmcli present (networkmanager-cli)" || bad "/usr/bin/nmcli missing or not executable"
[ -x "$R/usr/sbin/wpa_supplicant" ] && ok "wpa_supplicant present (NM's wifi backend)" \
	|| bad "/usr/sbin/wpa_supplicant missing or not executable"
# The plugin's directory carries the NM VERSION by design: the path moves
# together with the networkmanager pins, so this check failing on a pin bump
# is the intended build-time signal (update it with the pin, deliberately).
[ -e "$R/usr/lib/NetworkManager/1.52.1/libnm-device-plugin-wifi.so" ] \
	&& ok "NM wifi device plugin present" || bad "NM wifi plugin missing (path tracks the NM pin)"
[ -e "$R/etc/sudoers.d/docscan" ] && ok "sudoers rule installed" || bad "/etc/sudoers.d/docscan missing"
[ "$(mode /etc/sudoers.d/docscan)" = 440 ] && ok "sudoers rule 0440" || bad "sudoers rule mode $(mode /etc/sudoers.d/docscan)"
# Content, not just existence: the rule that ships must be the nmcli
# contract, not whatever an earlier provisioning run left behind.
grep -q nmcli "$R/etc/sudoers.d/docscan" 2>/dev/null \
	&& ok "sudoers rule names nmcli" || bad "sudoers rule does not mention nmcli"

# 7. Driver profiles (issue #98): the image must carry EXACTLY what
#    the render staged — /work/driver is the copy the builder consumed
#    (qemu-test.sh stages it; absent = the honest empty build). The
#    .info files are the oracle: identical bytes in the image, every
#    contributed pin in world, every contributed file on disk, every
#    sidecar overlay present and its pinned rootfs byte-true by name.
echo
echo "== L1 driver-profile layer (render <-> image)"
DRV_O=/work/driver
DRV_I="$R/etc/docscan/driver-profiles"
slugs_o=""
slugs_i=""
# if/fi, not `[ -d ] &&`: under set -eu a false test inside a command
# substitution ABORTS the whole tier.
if [ -d "$DRV_O/profiles" ]; then
	slugs_o=$(find "$DRV_O/profiles" -maxdepth 1 -name '*.info' | sed 's|.*/||; s/\.info$//' | sort)
fi
if [ -d "$DRV_I" ]; then
	slugs_i=$(find "$DRV_I" -maxdepth 1 -name '*.info' | sed 's|.*/||; s/\.info$//' | sort)
fi
if [ "$slugs_o" = "$slugs_i" ]; then
	ok "profile roster matches the render (${slugs_o:-none})"
else
	bad "roster: render=[$slugs_o] image=[$slugs_i]"
fi
world_pkgs=$(sed 's/=.*//' "$R/etc/apk/world" | sort)
for s in $slugs_o; do
	cmp -s "$DRV_O/profiles/$s.info" "$DRV_I/$s.info" &&
		ok "profile $s: .info bytes identical in the image" ||
		bad "profile $s: image .info differs from the render"
	while IFS= read -r kv; do
		case "$kv" in
		pin=*)
			pkg=${kv#pin=}; pkg=${pkg%%=*}
			printf '%s\n' "$world_pkgs" | grep -qx "$pkg" &&
				ok "profile $s: pin $pkg in apk world" ||
				bad "profile $s: pin $pkg NOT in apk world"
			;;
		file=*)
			f=${kv#file=}
			[ -e "$R$f" ] && ok "profile $s: $f installed" ||
				bad "profile $s: $f missing from the image"
			;;
		esac
	done <"$DRV_O/profiles/$s.info"
	if grep -q '^sidecar=' "$DRV_O/profiles/$s.info"; then
		[ -f "$R/opt/docscan/sidecar/overlays/$s.tar" ] &&
			ok "profile $s: sidecar overlay staged" ||
			bad "profile $s: sidecar overlay missing"
		sha=$(sed -n 's/^sidecar=//p' "$DRV_O/profiles/$s.info")
		rf="$R/opt/docscan/sidecar/sidecar-rootfs-$sha.tar.gz"
		if [ -f "$rf" ]; then
			have=$(sha256sum "$rf" | cut -d' ' -f1)
			[ "$have" = "$sha" ] &&
				ok "profile $s: pinned rootfs present and byte-true" ||
				bad "profile $s: rootfs named $sha hashes to $have"
		else
			bad "profile $s: pinned rootfs sidecar-rootfs-$sha.tar.gz not staged"
		fi
		grep -qx "$s" "$DRV_I/sidecar-slugs.txt" 2>/dev/null &&
			ok "profile $s: listed in sidecar-slugs.txt" ||
			bad "profile $s: absent from sidecar-slugs.txt"
	fi
done
if [ -z "$slugs_o" ]; then
	# Empty render must mean empty image: no profiles, no sidecar plumbing.
	n=$( [ -d "$DRV_I" ] && find "$DRV_I" -maxdepth 1 -name '*.info' | wc -l || echo 0 )
	[ "$n" = 0 ] && ok "empty render: image carries no driver profiles" ||
		bad "empty render but image carries $n profile(s)"
	[ -e "$R/etc/init.d/docscan-sidecar" ] &&
		bad "sidecar service present although no sidecar was rendered" ||
		ok "empty render: no sidecar service in the image"
fi

echo
[ "$fail" = 0 ] && echo "L1: PASS (static + live; boot proof is L2/L3)" || echo "L1: FAIL"
exit "$fail"
