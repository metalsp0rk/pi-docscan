#!/bin/sh
# provision.sh — the ONE provisioning script of the appliance (spec
# § Appliance image): runs identically inside the image build (chroot,
# emulated container) and on a device ("rc-service docscan-firstboot
# restart" re-runs it). Idempotent: every step checks before acting,
# and operator-owned files (/etc/docscan/config.yaml, environment) are
# created if absent and NEVER overwritten.
#
# Runs INSIDE the rootfs (chroot). Inputs come from the stage
# directory (default /opt/docscan-stage), which mirrors the release
# tarball's layout plus the image scripts:
#
#   bin/docscan               the musl-arm64 binary
#   init/openrc/*             service files (#16)
#   share/docscan/fonts/*     panel font
#   share/docscan/config.example.yaml
#   provision.sh firstboot cmdline.txt   (image/ scripts)
#
# Environment:
#   DOCSCAN_STAGE       stage directory (default /opt/docscan-stage)
#   DOCSCAN_PROFILE     release (default) | dev
set -eu

STAGE=${DOCSCAN_STAGE:-/opt/docscan-stage}
PROFILE=${DOCSCAN_PROFILE:-release}

say() { echo "provision[$PROFILE]: $*"; }
die() { echo "provision: $*" >&2; exit 1; }

[ -d "$STAGE" ] || die "stage directory $STAGE not found"
[ -x "$STAGE/bin/docscan" ] || die "stage has no bin/docscan"

# --- user and groups (spec § Seat: the seat group name comes from the
# distro package — probe it, never hardcode) --------------------------------
for g in video input render scanner; do
	getent group "$g" >/dev/null || addgroup "$g"
done
SEAT_GROUP=seat
getent group seat >/dev/null || SEAT_GROUP=seatd
getent group "$SEAT_GROUP" >/dev/null || addgroup "$SEAT_GROUP"

if ! getent passwd docscan >/dev/null; then
	adduser -D -h /var/lib/docscan -s /sbin/nologin docscan
	say "created user docscan (seat group: $SEAT_GROUP)"
fi
for g in video input render scanner "$SEAT_GROUP"; do
	if ! id -nG docscan | tr ' ' '\n' | grep -qx "$g"; then
		addgroup docscan "$g"
	fi
done

# --- accounts and paths (spec § Accounts and paths) -------------------------
# mkdir then CHOWN explicitly: `install -d -o x` on an EXISTING directory
# does not re-own it, and an idempotent re-run must repair ownership,
# not merely tolerate it.
install -d -m 0700 /var/spool/docscan /var/lib/docscan
chown docscan:docscan /var/spool/docscan /var/lib/docscan
install -d -m 0755 /etc/docscan
install -d -m 0755 /usr/share/docscan/fonts

# Config: create once from the sample; the operator's file survives.
if [ ! -f /etc/docscan/config.yaml ]; then
	install -m 0640 -g docscan "$STAGE/share/docscan/config.example.yaml" \
		/etc/docscan/config.yaml
	say "installed /etc/docscan/config.yaml (0640 root:docscan) — EDITS NEEDED: scanner, destination, token"
fi

# Secrets file: an empty 0600 file. NEVER written with values (spec
# § Security); the operator injects it after boot.
if [ ! -f /etc/docscan/environment ]; then
	install -m 0600 -o docscan -g docscan /dev/null /etc/docscan/environment
	say "created empty /etc/docscan/environment (0600 docscan)"
fi
# Metadata self-heal (contents are NEVER touched here): the spec fixes
# these modes/owners, so every provisioning run re-asserts them.
chown docscan:docscan /etc/docscan/environment; chmod 0600 /etc/docscan/environment
[ -f /etc/docscan/config.yaml ] && { chown root:docscan /etc/docscan/config.yaml; chmod 0640 /etc/docscan/config.yaml; }

# SFTP host keys file: exists empty so first use is a write, not a create.
[ -f /etc/ssh/ssh_known_hosts ] || true
if [ ! -f /etc/docscan/known_hosts ]; then
	install -m 0644 /dev/null /etc/docscan/known_hosts
fi

# --- application ------------------------------------------------------------
# The stage's VERSION file carries the stamp: the cross-built binary
# cannot EXECUTE during the build (the host's qemu lands outside the
# chroot), so `--version` is not a build-time source of truth.
VFILE="$STAGE/share/docscan/VERSION"
app_version=$( [ -f "$VFILE" ] && cat "$VFILE" || echo unknown )
if ! cmp -s "$STAGE/bin/docscan" /usr/bin/docscan 2>/dev/null; then
	install -m 0755 "$STAGE/bin/docscan" /usr/bin/docscan
	say "installed /usr/bin/docscan ($app_version)"
fi
for f in "$STAGE"/share/docscan/fonts/*; do
	install -m 0644 "$f" /usr/share/docscan/fonts/
done
install -m 0644 "$STAGE/share/docscan/config.example.yaml" \
	/usr/share/docscan/config.example.yaml

# --- services (init/openrc units, #16) --------------------------------------
install -m 0755 "$STAGE/init/openrc/docscan" /etc/init.d/docscan
[ -f "$STAGE/init/openrc/docscan-mount" ] &&
	install -m 0755 "$STAGE/init/openrc/docscan-mount" /etc/init.d/docscan-mount
install -m 0644 "$STAGE/init/openrc/docscan.confd" /etc/conf.d/docscan

if [ -f "$STAGE/firstboot" ]; then
	install -m 0755 "$STAGE/firstboot" /etc/init.d/docscan-firstboot
	rc-update add docscan-firstboot boot
fi
# Keep a copy so the script and its inputs can be re-run on-device.
install -d -m 0755 /usr/share/docscan/image
for f in provision.sh firstboot cmdline.txt; do
	[ -f "$STAGE/$f" ] && install -m 0755 "$STAGE/$f" "/usr/share/docscan/image/$f"
done

rc-update add seatd boot 2>/dev/null || true
rc-update add dbus boot 2>/dev/null || true
rc-update add networkmanager boot 2>/dev/null || true
rc-update add docscan default 2>/dev/null || true
# docscan-mount stays installed and ENABLED-BY-CHOICE (optional oneshot,
# spec § Mounts): enabling it is an operator decision, not a default.

# --- the panel's narrow network contract (#69, spec § Security) -------------
# The panel controls the network by shelling out to nmcli under `sudo -n`,
# the same stance the app already takes toward scanimage and tesseract.
# Two facts make this a provisioning step rather than a package step:
# Alpine's stock /etc/sudoers may carry NO includedir directive at all (a
# file dropped into /etc/sudoers.d is then simply never read), and a syntax
# error in ANY sudoers file locks out every sudo user on the machine — so
# the rule is written to a temp, validated, and only then installed.
install -d -m 0755 /etc/sudoers.d
if ! grep -qsE '^[#@]includedir[[:space:]]+/etc/sudoers\.d' /etc/sudoers; then
	# Both spellings count: `@includedir` is current sudo, `#includedir`
	# is the legacy directive (a real directive, not a comment).
	[ -f /etc/sudoers ] || die "/etc/sudoers missing — sudo is pinned in packages.txt, so this rootfs is wrong"
	printf '%s\n' '@includedir /etc/sudoers.d' >>/etc/sudoers
	say "appended @includedir /etc/sudoers.d to /etc/sudoers (that one line; the file is the operator's)"
fi
# The rule file is PROVISION-OWNED, not operator-owned (unlike config.yaml
# and environment): the canonical argv contract is re-written from this
# heredoc on every run, so a hand-edit can be restored but never widened.
# The uuid wildcard class is hex+dash only — it cannot grow into a path, a
# flag or a separator; the app validates the uuid shape before exec too.
SUDOERS_TMP=/tmp/docscan-sudoers.tmp
cat >"$SUDOERS_TMP" <<'SUDOERSEG'
# docscan panel -> NetworkManager, narrow contract (issue #69, spec § Security).
# The panel service runs ONLY these argv shapes, via sudo -n. The uuid
# arguments are constrained to the hex+dash class; the app validates them too.
# The -f field lists carry ESCAPED commas (\,): sudoers splits command
# entries on every UNESCAPED comma, so an unescaped `RUNNING,STATE` parses
# as two commands (quotes around args are NOT sudoers syntax — visudo says
# so). Escaping is parse-time only: at match time the pattern is one word,
# so the runtime argv keeps the field list as ONE argument, exactly as the
# app sends it (proved by a real-sudo loop in this PR's verification).
docscan ALL=(root) NOPASSWD: \
	/usr/bin/nmcli -t -f RUNNING\,STATE\,CONNECTIVITY general status, \
	/usr/bin/nmcli -t radio wifi, \
	/usr/bin/nmcli radio wifi on, \
	/usr/bin/nmcli radio wifi off, \
	/usr/bin/nmcli -t -f DEVICE\,TYPE\,STATE\,CONNECTION device status, \
	/usr/bin/nmcli -t -f NAME\,UUID\,TYPE\,DEVICE connection show, \
	/usr/bin/nmcli -t -f SSID\,BSSID\,SIGNAL\,SECURITY\,ACTIVE\,IN-USE device wifi list --rescan yes, \
	/usr/bin/nmcli -t -f SSID\,BSSID\,SIGNAL\,SECURITY\,ACTIVE\,IN-USE device wifi list --rescan no, \
	/usr/bin/nmcli connection up uuid [0-9a-f-]*, \
	/usr/bin/nmcli connection down uuid [0-9a-f-]*
SUDOERSEG
# visudo judges the file it validates by OWNER AND MODE as well as syntax,
# so the temp already carries the final identity; otherwise the check would
# report a false failure on a perfectly good rule.
chown root:root "$SUDOERS_TMP"
chmod 0440 "$SUDOERS_TMP"
# Absolute path: provisioning runs in a build chroot whose PATH may not
# carry /usr/sbin, and a silently missing validator must not become an
# unvalidated sudoers on the appliance.
[ -x /usr/sbin/visudo ] || die "visudo not found — refusing to install an unvalidated sudoers rule"
if ! /usr/sbin/visudo -cf "$SUDOERS_TMP" >/dev/null 2>&1; then
	rm -f "$SUDOERS_TMP"
	die "sudoers rule failed visudo -cf — NOT installed (a broken sudoers locks out all sudo use)"
fi
install -m 0440 -o root -g root "$SUDOERS_TMP" /etc/sudoers.d/docscan
rm -f "$SUDOERS_TMP"
say "installed /etc/sudoers.d/docscan (0440 root:root, visudo-validated)"
# NM's own credential store, created before its first write. PSKs land here
# as NM-managed 0600 keyfiles and live nowhere else (spec § Security): the
# app never reads, writes or passes one. Metadata re-asserted every run —
# the same self-heal reasoning as /etc/docscan/environment above.
install -d -m 0700 /etc/NetworkManager/system-connections
chown root:root /etc/NetworkManager/system-connections; chmod 0700 /etc/NetworkManager/system-connections

# --- profile: SSH and root account ------------------------------------------
# Release: no sshd installed (package list), root stays password-locked.
# Dev: sshd enabled with the build-time random password passed through the
# environment ONLY (printed to the build log by mkimage; never a file).
if [ "$PROFILE" = dev ]; then
	if [ -f /etc/init.d/sshd ]; then
		rc-update add sshd
		if [ -n "${DOCSCAN_DEV_PASSWORD:-}" ]; then
			echo "root:${DOCSCAN_DEV_PASSWORD}" | chpasswd
			say "dev profile: sshd enabled; root password set (build log only)"
		fi
	fi
else
	if [ -f /etc/init.d/sshd ]; then
		rc-update del sshd 2>/dev/null || true
	fi
	passwd -l root >/dev/null 2>&1 || true
fi

# --- host identity and the boot FAT ------------------------------------------
echo docscan >/etc/hostname
if ! grep -q 'DOCSCANBOOT' /etc/fstab 2>/dev/null; then
	printf '%s\n' \
		'# The appliance boot FAT (partition 1; spec § Appliance image).' \
		'LABEL=DOCSCANBOOT  /boot  vfat  noauto,nofail  0  0' >>/etc/fstab
fi

# --- driver sidecar service (issue #98) ---------------------------------------
# Installed and enabled ONLY when the RENDERED driver staging carries
# sidecar profiles — provision.sh never reads a profile and never names
# a device; the render is the whole decision. The service assembles
# chroots from /opt/docscan/sidecar at boot (see _sidecar/README.md).
if [ -s "$STAGE/driver/sidecar-slugs.txt" ]; then
	[ -f "$STAGE/init/openrc/docscan-sidecar" ] ||
		die "sidecar profiles enabled but the template service is not staged"
	install -m 0755 "$STAGE/init/openrc/docscan-sidecar" /etc/init.d/docscan-sidecar
	[ -f "$STAGE/init/openrc/docscan-sidecar.confd" ] &&
		install -m 0644 "$STAGE/init/openrc/docscan-sidecar.confd" /etc/conf.d/docscan-sidecar
	rc-update add docscan-sidecar default 2>/dev/null || true
	# The sidecar executes amd64 bytes through binfmt user-mode
	# emulation; qemu-binfmt (qemu-openrc on Alpine 3.22) registers
	# the handler, procfs publishes binfmt_misc. Enabled here, with
	# the service — and only when a sidecar profile is enabled.
	rc-update add procfs boot 2>/dev/null || true
	rc-update add qemu-binfmt boot 2>/dev/null || true
	say "driver sidecar service enabled for: $(tr '\n' ' ' <"$STAGE/driver/sidecar-slugs.txt")"
fi

say "done."
