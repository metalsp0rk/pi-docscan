#!/bin/sh
# mkimage.sh — assemble the appliance rootfs, boot FAT, and SD image.
# Runs INSIDE an aarch64 Alpine container (image/build.sh sets it up):
# package scriptlets execute natively under emulation, so the rootfs
# gets the full fidelity of a real install (kernel hooks, initramfs,
# seatd groups) — no --no-scripts shortcuts.
#
# Inputs (bind-mounted):
#   /work   repo checkout, read-only (image/ pins, keys, scripts)
#   /out    writable output dir (host dist/image)
#   /out/stage  app stage: bin/docscan, init/, share/ (build.sh)
#
# Environment:
#   VERSION            app version string
#   PROFILE            release (default) | dev
#   WITH_SHARES        1 = add cifs/nfs mount helpers
#   ALPINE_V           Alpine series to install (default 3.22)
#   DOCSCAN_DEV_PASSWORD  dev profile only; never written to any file
set -eu

ALPINE_V=${ALPINE_V:-3.22}
PROFILE=${PROFILE:-release}
VERSION=${VERSION:-dev}
REPO=/work
ROOT=/root
STAGE=/root/opt/docscan-stage
OUT=/out
IMG="docscan-${VERSION}-alpine-aarch64-pi${PROFILE}"
BOOT_MIB=256

say() { echo "mkimage $(date -u +%H:%M:%S): $*"; }

# grep under qemu-user emulation is SLOW: scan small trees inside the
# container; the whole-image byte scan runs natively on the host
# (build.sh) against the assembled .img.
secret_shape_scan_etc() {
	# Names are fine, VALUES are not (spec § Security). environment is
	# empty by construction; everything else must not assign secrets.
	if grep -RIlnE '^(PAPERLESS_TOKEN|DOCSCAN_[A-Z_]*TOKEN|SFTP_PASSWORD)=[^[:space:]]' "$ROOT/etc" 2>/dev/null |
		grep -qv 'environment$'; then
		die "a config file carries a secret VALUE — names only (spec § Security)"
	fi
}
die() { echo "mkimage: $*" >&2; exit 1; }

# --- apk bootstrap into a clean root ----------------------------------------
[ -d /out/stage/bin ] || die "/out/stage/bin missing (build.sh stages the release tarball)"
# PRESERVE_ROOT=1 (dev-only, with a named volume for /root): skip the
# package install when a previous run left a database. Release builds
# never set it; every deliverable image builds from a clean root.
SKIP_APK=0
if [ "${PRESERVE_ROOT:-0}" = 1 ] && [ -f "$ROOT/etc/apk/database" ]; then
	SKIP_APK=1
	say "PRESERVE_ROOT: reusing the existing rootfs (dev knob)"
fi
# Delete CONTENTS (never $ROOT itself: it may be a mount point).
[ "$SKIP_APK" = 1 ] || find "$ROOT" -mindepth 1 -delete
mkdir -p "$ROOT/etc/apk/keys"
cp /etc/apk/keys/*.pub "$ROOT/etc/apk/keys/" 2>/dev/null || true
cp "$REPO"/image/keys/*.pub "$ROOT/etc/apk/keys/"
printf 'https://dl-cdn.alpinelinux.org/alpine/v%s/main\nhttps://dl-cdn.alpinelinux.org/alpine/v%s/community\n' \
	"$ALPINE_V" "$ALPINE_V" >"$ROOT/etc/apk/repositories"

# Pins: base list + conditional add-ons. A file with no pins is skipped.
PINS=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' "$REPO/image/packages.txt" | grep -v '^$' || true)
[ -n "$PINS" ] || die "image/packages.txt has no pins"
for extra in packages-driver.txt $( [ "$PROFILE" = dev ] && echo packages-dev.txt ) \
	$( [ "${WITH_SHARES:-0}" = 1 ] && echo packages-shares.txt ); do
	f="$REPO/image/$extra"
	[ -f "$f" ] || continue
	more=$(sed -e 's/#.*//' -e 's/[[:space:]]//g' "$f" | grep -v '^$' || true)
	[ -n "$more" ] && { say "pins: + $extra"; PINS="$PINS
$more"; }
done
# add is RECONCILING: an existing (PRESERVE_ROOT) root only installs
# the diff against the pins; a fresh one installs everything. Only
# --initdb is conditional (it would discard a reused database).
say "installing $(echo "$PINS" | wc -l) pinned packages into the rootfs"
INITDB=""
[ "$SKIP_APK" = 1 ] || INITDB="--initdb"

# --- driver profiles (issue #98): consume the RENDERED stage, never a profile.
# build.sh rendered the enabled set (internal/driverprofiles) into
# /out/stage/driver: pins to add, host config files, sidecar parts, and
# the per-profile .info oracles the L1 harness asserts against this
# image. Absent or empty staging = no device support in this build,
# which is the honest default. NO device-specific conditional lives
# here, ever: this block is the whole pipeline.
DRIVER=/out/stage/driver
DRIVER_SIDECARS=0
if [ -d "$DRIVER" ]; then
	if [ -s "$DRIVER/pins.txt" ]; then
		say "driver pins: +$(wc -l <"$DRIVER/pins.txt") from enabled profiles"
		PINS="$PINS
$(cat "$DRIVER/pins.txt")"
	fi
	if [ -d "$DRIVER/files" ]; then
		say "driver config: installing rendered host files"
		# cp -r, NOT cp -a: the stage carries the build user's uid;
		# image files belong to root.
		cp -r "$DRIVER/files/." "$ROOT/"
	fi
	mkdir -p "$ROOT/etc/docscan/driver-profiles"
	# FLAT: the .info files sit directly in driver-profiles/ (the L1
	# oracle contract; the service reads sidecar-slugs.txt beside them).
	for info in "$DRIVER"/profiles/*.info; do
		[ -e "$info" ] || continue
		cp "$info" "$ROOT/etc/docscan/driver-profiles/"
	done
	[ -f "$DRIVER/sidecar-slugs.txt" ] && cp "$DRIVER/sidecar-slugs.txt" "$ROOT/etc/docscan/driver-profiles/"
	if [ -s "$DRIVER/sidecar-slugs.txt" ]; then
		DRIVER_SIDECARS=$(wc -l <"$DRIVER/sidecar-slugs.txt")
		say "driver sidecars: $DRIVER_SIDECARS profile(s) staged"
		# Rootfs bytes ride the SYSTEM partition (/opt/docscan); the
		# service assembles chroots on the data partition at boot.
		mkdir -p "$ROOT/opt/docscan/sidecar/overlays" "$ROOT/var/lib/docscan/sidecar"
		chmod 0750 "$ROOT/var/lib/docscan/sidecar"
		cp "$DRIVER/sidecar"/sidecar-rootfs-*.tar.gz "$ROOT/opt/docscan/sidecar/" 2>/dev/null \
			|| die "sidecar profile enabled but no template rootfs staged (run image/driver-profiles/_sidecar/build.sh)"
		cp "$DRIVER/sidecar/overlays/." "$ROOT/opt/docscan/sidecar/overlays/"
	fi
fi
# shellcheck disable=SC2086
apk --root "$ROOT" $INITDB add $PINS
say "apk complete"

# --- stage the app + image scripts, then run THE provisioning script ---------
mkdir -p "$STAGE"
cp -a /out/stage/. "$STAGE/"
printf '%s\n' "$VERSION" >"$STAGE/share/docscan/VERSION"
cp "$REPO/image/provision.sh" "$REPO/image/firstboot" "$STAGE/"
cp "$REPO/image/cmdline.txt" "$STAGE/cmdline.txt"

# chroot needs a bare /dev/console for a few scripts; the real /dev is a
# devtmpfs at boot, and must be EMPTY inside the image.
mkdir -p "$ROOT/dev" "$ROOT/proc" "$ROOT/sys" "$ROOT/tmp" "$ROOT/run"
: "${ROOT:?}" # never let a blank expand these globs to /dev/* etc.
rm -rf "$ROOT"/dev/* "$ROOT"/proc/* "$ROOT"/sys/* 2>/dev/null || true
[ -e "$ROOT/dev/console" ] || { mknod -m 600 "$ROOT/dev/console" c 5 1 || true; }

say "provisioning (profile: $PROFILE)"
# The sidecar service ships with the SHARED TEMPLATE, staged only when
# the render enabled a sidecar profile (issue #98). The template parts
# are generic plumbing; profiles contribute overlays, never services.
if [ "$DRIVER_SIDECARS" -gt 0 ]; then
	cp "$REPO"/image/driver-profiles/_sidecar/service/docscan-sidecar \
		"$REPO"/image/driver-profiles/_sidecar/service/docscan-sidecar.confd "$STAGE/init/openrc/"
fi
# DOCSCAN_DEV_PASSWORD rides the environment only (spec: build log,
# never a file). `env -i` would strip PATH; pass what we need.
chroot "$ROOT" /usr/bin/env \
	PROFILE="$PROFILE" DOCSCAN_PROFILE="$PROFILE" \
	${DOCSCAN_DEV_PASSWORD:+DOCSCAN_DEV_PASSWORD=$DOCSCAN_DEV_PASSWORD} \
	/bin/sh /opt/docscan-stage/provision.sh

# --- image-info: honest metadata, nothing secret ----------------------------
KERNEL_V=$(ls "$ROOT"/boot/config-*-rpi 2>/dev/null | head -n1 | sed 's/.*config-//; s/-rpi//')
cat >"$ROOT/etc/docscan/image-info" <<EOF
docscan_version=$VERSION
profile=$PROFILE
alpine=$ALPINE_V
kernel=${KERNEL_V:-unknown}
built_utc=$(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF
chmod 0644 "$ROOT/etc/docscan/image-info"

say "provisioning complete"

# --- boot FAT ----------------------------------------------------------------
# kernel + initramfs + dtbs + overlays + vendor boot files already live
# in $ROOT/boot (installed by linux-rpi / raspberrypi-bootloader hooks).
# cmdline.txt is ours; dev adds a serial console line.
if [ "$PROFILE" = dev ]; then
	printf '%s console=ttyAMA0,115200\n' "$(tr -d '\n' <"$STAGE/cmdline.txt")" >"$STAGE/cmdline.txt"
fi
cp "$STAGE/cmdline.txt" "$ROOT/boot/cmdline.txt"
chmod 0644 "$ROOT/boot/initramfs-rpi" "$ROOT/boot/vmlinuz-rpi" 2>/dev/null || true

BOOT_DIR=$OUT/boot-tree
rm -rf "$BOOT_DIR"; mkdir -p "$BOOT_DIR"
# Exclude the package staging dir $BOOT/boot (duplicate, ~90 MB).
( cd "$ROOT/boot" && tar cf - --exclude=./boot . ) | ( cd "$BOOT_DIR" && tar xf - )
FAT=$OUT/boot.fat
dd if=/dev/zero of="$FAT" bs=1M count=$BOOT_MIB status=none
# No geometry overrides: let mkfs.fat pick a spec-legal cluster count
# for this size (hand-tuned -s values produced illegal FAT32 below the
# 65525-cluster minimum).
mkfs.fat -n DOCSCANBOOT -F 32 "$FAT" >/dev/null
# mtools with a fake geometry: the FAT partition starts at sector 0 of
# this file, so plain -i works without loops or offsets.
# (no NUL delimiter: busybox ash has no POSIX `read -d`; boot-file
# names are alphanumeric by construction, a plain line loop is safe)
find "$BOOT_DIR" -type f | while IFS= read -r f; do
	rel=${f#"$BOOT_DIR"/}
	sub=$(dirname "$rel")
	dest="::/"
	if [ "$sub" != . ]; then
		mmd -i "$FAT" "::/$sub" 2>/dev/null || true
		dest="::/$sub/"
	fi
	mcopy -D o -i "$FAT" "$f" "$dest" >/dev/null 2>&1 || die "mcopy failed: $rel"
done
say "boot FAT populated ($(mdir -b -i "$FAT" :: | wc -l) top-level entries)"

# --- rootfs ext4 --------------------------------------------------------------
# Empty the pseudo-dirs and drop the stage (it was for provisioning only)
# before freezing the filesystem. Root must own everything it stamps.
rm -rf "$ROOT/opt/docscan-stage"
: "${ROOT:?}" # never let a blank wipe the wrong path
rm -rf "$ROOT"/dev/* "$ROOT"/tmp/* "$ROOT"/run/* 2>/dev/null || true
# NO blanket chown here: mke2fs -d preserves the tree's ownership, and
# provisioning legitimately hands /var/{lib,spool}/docscan and
# /etc/docscan/{config.yaml,environment} to the docscan uid (spec
# § Accounts and paths, § Security). The L1 live tier asserts this.
ROOTFS=$OUT/root.ext4
rm -f "$ROOTFS"
# -d into a FILE needs an explicit size: content + 15% + 64 MiB of
# headroom (logs, spool, state grow into it on the device anyway).
KB=$(du -sxk "$ROOT" | awk '{print $1}')
KB=$((KB * 115 / 100 + 65536))
mke2fs -q -F -t ext4 -d "$ROOT" -L docscan-root -m 0 "$ROOTFS" "${KB}K"
say "rootfs ext4 written (${KB} KiB blocks)"
ROOT_BYTES=$(stat -c %s "$ROOTFS")
ROOT_MIB=$(( (ROOT_BYTES + 1048575) / 1048576 ))

# --- assemble the SD image (MBR: p1 FAT, p2 root) -----------------------------
P1_START=2048                    # 1 MiB
P1_SECT=$((BOOT_MIB * 2048))
P2_START=$(( (1 + BOOT_MIB) * 2048 ))  # MiB-aligned
P2_SECT=$((ROOT_MIB * 2048))
TOTAL_MIB=$((P2_START / 2048 + ROOT_MIB))
IMG_PATH=$OUT/$IMG.img
truncate -s "${TOTAL_MIB}M" "$IMG_PATH"
printf 'label: dos\nunit: sectors\n\n%s : start=%s, size=%s, type=c\n%s : start=%s, size=%s, type=83\n' \
	"${IMG_PATH##*/}p1" "$P1_START" "$P1_SECT" "${IMG_PATH##*/}p2" "$P2_START" "$P2_SECT" |
	sfdisk --no-reread --quiet "$IMG_PATH"
dd if="$FAT" of="$IMG_PATH" bs=1M seek=1 conv=notrunc status=none
dd if="$ROOTFS" of="$IMG_PATH" bs=1M seek="$((P2_START / 2048))" conv=notrunc status=none

# --- secrets discipline (spec § Appliance image: grep-the-image) --------------
# Empty values and variable NAMES are fine; VALUES are not. config.yaml is
# the untouched sample, environment is empty BY CONSTRUCTION; anything
# matching a value pattern fails the build.
say "scanning /etc and the boot tree for secret values"
secret_shape_scan_etc
if grep -rInE 'ghp_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY|xox[bap]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}' "$BOOT_DIR" >/dev/null 2>&1; then
	die "secret-shaped strings in the boot tree — refusing to emit"
fi
say "small-tree scan clean (whole-image scan happens natively on the host)"

# --- outputs --------------------------------------------------------------------
# Compression and digests are the HOST's job (build.sh): zstd under
# qemu-user emulation is an order of magnitude slower for no gain.
cat >"$OUT/MANIFEST.txt" <<EOF
image:        ${IMG##*/}.img (zstd: ${IMG##*/}.img.zst)
profile:      $PROFILE
app:          $VERSION
alpine:       $ALPINE_V
kernel:       ${KERNEL_V:-unknown}
packages:     $(sed -e 's/#.*//' "$REPO/image/packages.txt" | grep -c .) pins (+add-ons: $( [ "$PROFILE" = dev ] && printf dev )$( [ "${WITH_SHARES:-0}" = 1 ] && printf shares ))
partitions:   p1 FAT32 ${BOOT_MIB} MiB @1MiB (DOCSCANBOOT) | p2 ext4 ${ROOT_MIB} MiB @${P2_START} sectors
img size:     $(du -h "$IMG_PATH" | cut -f1)   budget: <= 1.5 GB expanded
built_utc:    $(date -u +%Y-%m-%dT%H:%M:%SZ)
EOF
# Driver profiles (issue #98): the rendered manifest block joins the
# build manifest verbatim — the profiles shipped are DATA the render
# declared, provable against the image by L1.
if [ -f "$DRIVER/manifest.txt" ]; then
	sed 's/^/              /' "$DRIVER/manifest.txt" >>"$OUT/MANIFEST.txt"
fi
# Hand the outputs back to the invoking user (the container is root).
if [ -n "${OUT_UID:-}" ]; then
	chown -R "$OUT_UID:${OUT_GID:-$OUT_UID}" "$OUT"
fi

cat "$OUT/MANIFEST.txt"
say "done: $IMG_PATH (host adds .zst, SHA256SUMS, digest)"
