#!/usr/bin/env bash
# verify.sh — static proof of a built image WITHOUT booting it (the
# boot proof is #80's QEMU ladder and #81's runbook; this is not a
# substitute for either). Needs on the host: sfdisk, mtools, e2fsprogs
# (debugfs). No root, no loop devices: partitions are extracted and
# read with tools that understand image files.
#
#   image/verify.sh dist/image/docscan-<v>-alpine-aarch64-pirelease.img
set -euo pipefail

IMG=${1:-}
[ -f "$IMG" ] || { echo "usage: image/verify.sh <image.img>" >&2; exit 1; }
# Absolute script dir BEFORE the cd below: the font check resolves the
# repo copy (or the harness's panel-font.sha256) next to this script.
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
cd "$(dirname "$IMG")"; IMG=$(basename "$IMG")
TMP=$(mktemp -d)  # the image dir may be a read-only mount; go local
trap 'rm -rf "$TMP"' EXIT

fail=0
ok()  { echo "  ok: $*"; }
bad() { echo "  FAIL: $*"; fail=1; }

echo "== partition table"
sfdisk -d "$IMG" >"$TMP/pt"
grep -q 'type=c'    "$TMP/pt" || bad "no FAT (c) partition"
grep -q 'type=83'   "$TMP/pt" || bad "no Linux (83) partition"
# sfdisk pads with spaces; sed on the keys is robust (awk field-split
# on the "start=|, *" alternation ate the wrong separators).
num(){ awk -v pat="$2" -v key="$3" '
	$0 ~ pat {
		if (match($0, key "= *[0-9]+")) {
			v = substr($0, RSTART, RLENGTH); gsub(/[^0-9]/, "", v); print v; exit
		}
	}' "$TMP/pt"; }
P1=$(num . type=c  start); S1=$(num . type=c  size)
P2=$(num . type=83 start); S2=$(num . type=83 size)
[ -n "$P1" ] && [ -n "$S1" ] && [ -n "$P2" ] && [ -n "$S2" ] || bad "partition table parse"
[ $((P1 % 2048)) -eq 0 ] && [ $((P2 % 2048)) -eq 0 ] \
	&& ok "partitions MiB-aligned (p1@$P1 p2@$P2)" || bad "unaligned partitions"
dd if="$IMG" of="$TMP/p1" bs=512 skip="$P1" count="$S1" status=none
dd if="$IMG" of="$TMP/p2" bs=512 skip="$P2" count="$S2" status=none

echo "== boot FAT (p1)"
# `mdir -b` prints one name per line but prefixes "::/" (and suffixes
# "/" on dirs); strip so exact-name greps below work.
fatls() { mdir -b -i "$TMP/p1" "::/$1" 2>/dev/null | sed 's|^::/||; s|/$||' || true; }
[ -n "$(fatls '')" ] || bad "FAT unreadable or empty"
for f in start.elf config.txt cmdline.txt vmlinuz-rpi initramfs-rpi bootcode.bin; do
	fatls '' | grep -qix "${f//./\\.}" && ok "$f present" || bad "$f missing from boot FAT"
done
fatls '' | grep -qi '^overlays' && ok "overlays dir" || bad "overlays dir missing"
[ "$(fatls '' | grep -c '^bcm.*\.dtb$')" -ge 8 ] && ok "board dtbs (3/4/5 families)" \
	|| bad "dtb count too low for a universal image"
mcopy -n -i "$TMP/p1" ::/cmdline.txt "$TMP/cmdline.txt" 2>/dev/null
grep -q 'mmc_root=/dev/mmcblk0p2' "$TMP/cmdline.txt" && ok "cmdline targets p2 root" \
	|| bad "cmdline missing mmc_root=/dev/mmcblk0p2"

echo "== rootfs (p2, via debugfs)"
r(){ debugfs -R "ls -p $1" "$TMP/p2" 2>/dev/null || true; }
# debugfs -R ALWAYS exits 0 (bit us); judge on its output text instead:
# stat prints an "Inode:" header iff the path exists.
exists(){ debugfs -R "stat $1" "$TMP/p2" 2>/dev/null | grep -q "Inode:"; }
for d in usr/bin etc/docscan var/lib/docscan var/spool/docscan usr/share/docscan/fonts etc/init.d etc/conf.d; do
	exists "/$d" && ok "/$d" || bad "/$d missing"
done
exists /usr/bin/docscan && ok "binary at the spec path" || bad "/usr/bin/docscan missing"
exists /etc/init.d/docscan-firstboot && ok "firstboot service installed" || bad "firstboot missing"
debugfs -R "stat /etc/docscan/environment" "$TMP/p2" 2>/dev/null | grep -q 'Mode.*0600' \
	&& ok "/etc/docscan/environment is 0600" || bad "environment mode wrong"
debugfs -R "stat /etc/docscan/config.yaml" "$TMP/p2" 2>/dev/null | grep -q 'Mode.*0640' \
	&& ok "config.yaml is 0640" || bad "config.yaml mode wrong"
debugfs -R "stat /usr/bin/docscan" "$TMP/p2" 2>/dev/null | grep -q 'Mode.*0755' \
	&& ok "binary 0755" || bad "binary mode wrong"
# Network control (#69): the packages NM needs in order to manage a wlan,
# and the sudo rule the panel's nmcli runs under. nmcli missing was the
# whole bug — the `networkmanager` package alone does not install it.
exists /usr/bin/nmcli && ok "nmcli present (networkmanager-cli)" || bad "/usr/bin/nmcli missing"
exists /usr/sbin/wpa_supplicant && ok "wpa_supplicant present (NM's wifi backend)" \
	|| bad "/usr/sbin/wpa_supplicant missing"
# This path is NM-versioned BY DESIGN: it bumps together with the
# networkmanager pins, so a miss here is a BUILD-TIME SIGNAL that the pins
# moved and this check must move with them — not an accident to paper over
# with a glob.
exists /usr/lib/NetworkManager/1.52.1/libnm-device-plugin-wifi.so \
	&& ok "NM wifi device plugin present" || bad "NM wifi plugin missing (path tracks the NM pin)"
exists /etc/sudoers.d/docscan && ok "sudoers rule installed" || bad "/etc/sudoers.d/docscan missing"
debugfs -R "stat /etc/sudoers.d/docscan" "$TMP/p2" 2>/dev/null | grep -q 'Mode.*0440' \
	&& ok "sudoers rule is 0440" || bad "sudoers rule mode wrong"

echo "== ownership (numeric: uid names come from the image's own passwd)"
DS_UID=$(debugfs -R "cat /etc/passwd" "$TMP/p2" 2>/dev/null | awk -F: '$1=="docscan"{print $3; exit}')
DS_GID=$(debugfs -R "cat /etc/group" "$TMP/p2" 2>/dev/null | awk -F: '$1=="docscan"{print $3; exit}')
[ -n "$DS_UID" ] && ok "docscan uid=$DS_UID gid=$DS_GID exists" || { bad "no docscan user"; DS_UID=1000; DS_GID=1000; }
# debugfs prints "User: UID Group: GID ..." on ONE line: $2 is always
# the uid, so Group must be found BY FIELD, not by a second pattern
# (that exact bug read 0:0 for a 0:1001 file once).
ownn(){ debugfs -R "stat $1" "$TMP/p2" 2>/dev/null | awk '
	/User: /{ for (i = 1; i < NF; i++) { if ($i == "User:") u = $(i+1); if ($i == "Group:") g = $(i+1) } }
	END{ print u":"g }'; }
for pair in "/var/spool/docscan $DS_UID:$DS_GID" "/var/lib/docscan $DS_UID:$DS_GID" "/etc/docscan/environment $DS_UID:$DS_GID" "/etc/docscan/config.yaml 0:$DS_GID" "/usr/bin/docscan 0:0" "/etc/sudoers.d/docscan 0:0"; do
	set -- $pair
	got=$(ownn "$1")
	[ "$got" = "$2" ] && ok "$1 owned $2" || bad "$1 owned $got (want $2)"
done
r /etc/init.d | grep -q docscan.mount || true
debugfs -R "rm /nonexistent" "$TMP/p2" >/dev/null 2>&1 || true # keep debugfs honest, never write

echo "== profile discipline and service wiring"
PROFILE_V=$(debugfs -R "cat /etc/docscan/image-info" "$TMP/p2" 2>/dev/null | awk -F= '/^profile=/{print $2}')
[ -n "$PROFILE_V" ] && ok "image-info: profile=$PROFILE_V" || bad "no /etc/docscan/image-info"
if [ "$PROFILE_V" = release ]; then
	if exists /usr/sbin/sshd; then bad "sshd binary in a RELEASE image"; else ok "no sshd binary (release)"; fi
	if debugfs -R "cat /etc/apk/world" "$TMP/p2" 2>/dev/null | grep -q '^openssh'; then
		bad "openssh in apk world (release)"
	else
		ok "openssh not installed (release)"
	fi
	shadow=$(debugfs -R "cat /etc/shadow" "$TMP/p2" 2>/dev/null | head -1)
	printf '%s\n' "$shadow" | grep -q '^root:!' && ok "root password locked" \
		|| bad "root not locked (shadow starts: ${shadow%%:*})"
fi
# Runlevels are directories of symlinks; rdump copies symlinks, and a
# plain ls of the copy gives exact names (debugfs ls -p decorates them).
rl="$TMP/rl"; mkdir -p "$rl"
debugfs -R "rdump /etc/runlevels $rl" "$TMP/p2" >/dev/null 2>&1
rlo(){ ls "$rl/runlevels/$1" 2>/dev/null || true; }
for svc in seatd dbus networkmanager docscan-firstboot; do
	rlo boot | grep -qx "$svc" && ok "boot runlevel: $svc" || bad "boot runlevel missing $svc"
done
rlo default | grep -qx docscan && ok "default runlevel: docscan" || bad "default runlevel missing docscan"

echo "== secrets discipline (text files, extracted; binaries legitimately carry PEM vocabulary)"
x="$TMP/scan"; mkdir -p "$x/etc"
debugfs -R "rdump /etc \"$x/etc\"" "$TMP/p2" >/dev/null 2>&1
if grep -rInE 'ghp_[A-Za-z0-9_]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY|AKIA[0-9A-Z]{16}' "$x" >/dev/null 2>&1; then
	bad "secret-shaped string in image text files"
else
	ok "text-file scan clean"
fi

echo "== manifest consistency"
if [ -f SHA256SUMS ]; then
	sha256sum -c --ignore-missing SHA256SUMS >/dev/null 2>&1 && ok "SHA256SUMS verify" || bad "checksum mismatch"
else
	bad "SHA256SUMS not next to the image"
fi

echo "== panel font bytes (issue #88: an image can never carry a stale face)"
# FontFileName in internal/ui/font.go is the source of this name; move them
# together. The expected digest resolves from (1) PANEL_FONT_SHA256,
# (2) a panel-font.sha256 file next to this script (what qemu-test.sh
# drops into the harness work dir), (3) the repository copy when run from
# a checkout (image/verify.sh -> ../fonts). No source = FAIL, not a skip:
# an unverifiable font is an unverified image.
FONT_REL=usr/share/docscan/fonts/DejaVuSans.ttf
exists "/$FONT_REL" && ok "/$FONT_REL present" || bad "/$FONT_REL missing"
want=${PANEL_FONT_SHA256:-}
[ -z "$want" ] && [ -f "$SCRIPT_DIR/panel-font.sha256" ] \
	&& want=$(tr -d ' \t\n\r' < "$SCRIPT_DIR/panel-font.sha256")
[ -z "$want" ] && [ -f "$SCRIPT_DIR/../fonts/DejaVuSans.ttf" ] \
	&& want=$(sha256sum "$SCRIPT_DIR/../fonts/DejaVuSans.ttf" | awk '{print $1}')
if [ -n "$want" ]; then
	got=$(debugfs -R "cat /$FONT_REL" "$TMP/p2" 2>/dev/null | sha256sum | awk '{print $1}')
	[ "$got" = "$want" ] && ok "installed font matches the repo bytes" \
		|| bad "font digest mismatch: image ${got:-unreadable} != expected $want"
else
	bad "no panel-font reference to compare against"
fi

echo
[ $fail -eq 0 ] && echo "verify: PASS (static checks only — boot proof is #80/#81)" || echo "verify: FAIL"
exit $fail
