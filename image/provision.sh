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

say "done."
