#!/usr/bin/env bash
# qemu-test.sh — the QEMU proof ladder for appliance images (#80,
# spec § Tests): every image gets validated before it touches an SD
# card. Tiers (heavier ones depend on the lighter passing):
#
#   --tier L1  rootfs smoke, no boot: verify.sh static layer, then a
#              LIVE chroot in an emulated arm64 container: the shipped
#              binary executes, apk world == the pins, services wired.
#   --tier L2  REAL kernel boot of OUR rootfs: qemu -M virt + OVMF +
#              GRUB + virtio (Alpine's own aarch64-VM chain; the Pi
#              machine models cannot boot Alpine kernels — they are
#              EFI-stub-only PEs; see image/qemu/boot-lib.sh). Reaches
#              multi-user, services start, the panel child fails ONLY
#              on the (nonexistent) display.
#   --tier L3  L2's boot plus the fixture pipeline in-guest: SANE
#              enumeration (plustest) and --once to a path destination
#              as the panel user.
#
# Usage:  image/qemu-test.sh --tier L1|L2|L3 [image.img]
# Env:    QEMU_L2_TIMEOUT / QEMU_L3_TIMEOUT (seconds), GRUB_DIAG=1
#         (GRUB enumerates devices on serial instead of booting).
# Exit:   0 all assertions pass; non-zero on any failure (CI-ready).
# Host:   docker; L2/L3 additionally need arm64 binfmt (docker runs
#         one alpine/arm64 helper to build the GRUB EFI binary).
#         Images never written: L2/L3 boot throwaway copies.
set -euo pipefail
cd "$(dirname "$0")/.."

TIER=""
IMG="${DOCSCAN_IMAGE:-}"
case "${1:-}" in
	--tier) TIER=${2:-}; shift 2 ;;
	-h|--help) sed -n '2,24p' "$0"; exit 0 ;;
esac
IMG=${1:-$IMG}
[ -n "$TIER" ] || { echo "need --tier L1|L2|L3" >&2; exit 2; }
case "$TIER" in L1|L2|L3) ;; *) echo "tier must be L1, L2 or L3" >&2; exit 2 ;; esac
[ -n "$IMG" ] || IMG=$(ls -t dist/image/docscan-*-alpine-aarch64-pi*.img 2>/dev/null | grep -v '\.zst$' | head -1 || true)
[ -n "$IMG" ] && [ -f "$IMG" ] || { echo "no image found; pass it explicitly" >&2; exit 2; }
IMG=$(cd "$(dirname "$IMG")" && pwd)/$(basename "$IMG")

TAG=docscan-qemu-test
if ! docker image inspect "$TAG" >/dev/null 2>&1; then
	echo "==> building harness container ($TAG)"
	docker build -q -t "$TAG" image/qemu >/dev/null
fi

WORK=$(mktemp -d /tmp/opencode/qemu-test.XXXX)
# the container writes as root; hand the workdir back before deletion
cleanup() {
	docker run --rm -v "$WORK:/work" "$TAG" \
		chown -R "$(id -u):$(id -g)" /work 2>/dev/null || true
	# keep the boot artifacts for the human: the serial never lies twice
	if [ -f "$WORK/serial.log" ]; then
		mkdir -p dist/image/qemu-artifacts
		cp "$WORK/serial.log" "dist/image/qemu-artifacts/${TIER}-serial.log" 2>/dev/null || true
		[ -f "$WORK/report.txt" ] &&
			cp "$WORK/report.txt" "dist/image/qemu-artifacts/${TIER}-report.txt" || true
	fi
	rm -rf "$WORK"
}
trap cleanup EXIT
mkdir -p "$WORK/tiers"
cp -a "$(dirname "$0")/qemu/." "$WORK/tiers/"
cp -a "$(dirname "$0")/verify.sh" "$WORK/verify.sh"
# verify.sh must prove the installed panel font is byte-identical to the
# repository copy; the container has no checkout, so pin the digest in.
sha256sum "$(dirname "$0")/../fonts/DejaVuSans.ttf" | awk '{print $1}' \
	> "$WORK/panel-font.sha256"
cp "$(dirname "$0")/packages.txt" "$WORK/tiers/packages.txt"

# Driver-profile oracle (issue #98): L1 proves the image against the
# EXACT rendered staging the builder consumed — build.sh renders the
# enabled set (or DOCSCAN_DRIVER_PROFILES override) into the build
# stage, and that stage is the single truth of what THIS image should
# carry. Absent staging (image built before profiles, or stage
# pruned) = the honest empty build; L1 asserts that too.
if [ -d dist/image/driver-oracle ]; then
	cp -a dist/image/driver-oracle "$WORK/driver"
	echo "==> driver-profile oracle staged ($(find "$WORK/driver/profiles" -name '*.info' 2>/dev/null | wc -l) profile(s))"
fi

# Boot tiers need aa64 boot assets: a GRUB EFI image and the GENERIC
# Alpine kernel (linux-virt) + initramfs + modules. Both the amd64
# harness container (native qemu speed) and any amd64 apk root would
# produce X86_64 binaries (a real footgun: the first real boot cycle
# said "Image type X64 can't be loaded on AARCH64 UEFI"), so ONE
# arm64 alpine helper via binfmt produces everything for the aarch64
# target. The cfg is not embedded anywhere near grub-mkstandalone's
# (memdisk) prefix trap: plain mkimage + /EFI/grub/grub.cfg on FAT.
if [ "$TIER" != L1 ]; then
	if [ "${GRUB_DIAG:-0}" = 1 ]; then
		# enumerate what GRUB actually sees instead of booting
		cat > "$WORK/tiers/grub.cfg" <<'GCFG'
set timeout=0
menuentry diag {
	echo "PREFIX=${prefix}"
	echo "ROOT=${root}"
	ls
	ls (hd0)
	sleep 5
}
GCFG
	else
		# The spec pins the partition layout (MBR: p1 = FAT32 ESP,
		# p2 = ext4 root) and verify.sh enforces it, so the ESP is
		# (hd0,msdos1) by contract.
		cat > "$WORK/tiers/grub.cfg" <<'GCFG'
set timeout=1
set default=0
menuentry 'docscan-qemu' {
	echo "prefix=${prefix}"
	set root=(hd0,msdos1)
	# rootfstype= is NOT cosmetic: alpine's initramfs pre-modprobes
	# the root fs driver from it (modprobe -a ... $rootfstype), and
	# without it mount autoprobes against a driver that may not be
	# loaded yet ("No such file or directory" on a perfectly good
	# ext4 partition).
	linux ($root)/l2/vmlinuz root=/dev/vda2 rootfstype=ext4 rw rootwait console=ttyAMA0
	initrd ($root)/l2/initramfs
}
GCFG
	fi
	echo "==> building arm64 boot assets (grub + linux-virt + modules)"
	cat > "$WORK/tiers/arm64-assets.sh" <<'A64'
#!/bin/sh
# runs INSIDE alpine:3.22 arm64 (binfmt); /t is the shared workdir
set -eu
apk add --no-cache grub-efi >/dev/null 2>&1
grub-script-check /t/grub.cfg
grub-mkimage -O arm64-efi -p /EFI/grub -o /t/GRUBAA64.EFI \
	linux part_msdos fat part_gpt ext2 normal configfile \
	test sleep echo ls cat
# generic kernel for the VM boot: apk into a throwaway root — ARCH IS
# ARM64 HERE, which is the whole point of this helper
mkdir -p /scratch/etc/apk/keys
cp /etc/apk/keys/*.pub /scratch/etc/apk/keys/
printf '%s\n' \
	https://dl-cdn.alpinelinux.org/alpine/v3.22/main \
	https://dl-cdn.alpinelinux.org/alpine/v3.22/community \
	> /scratch/etc/apk/repositories
apk --root /scratch --initdb add linux-virt mkinitfs 2>&1 | tail -1
KV=$(ls /scratch/lib/modules)
FLAVOR=${KV##*-}   # Alpine names boot assets by FLAVOR: vmlinuz-virt
# the initramfs needs the virtio block chain + FAT drivers (report
# partition); the mkinitfs trigger builds it in-transaction
mkdir -p /scratch/etc/mkinitfs/features.d /scratch/dev /scratch/proc
printf '%s\n' 'modules="virtio virtio_blk virtio_pci ext4 fat vfat msdos"' \
	> /scratch/etc/mkinitfs/features.d/docscan.features
[ -f "/scratch/boot/initramfs-${FLAVOR}" ] || {
	mount -t proc proc /scratch/proc 2>/dev/null || true
	chroot /scratch /sbin/mkinitfs "$KV" >/dev/null
	umount /scratch/proc 2>/dev/null || true
}
cp "/scratch/boot/vmlinuz-${FLAVOR}" /t/vmlinuz
cp "/scratch/boot/initramfs-${FLAVOR}" /t/initramfs
tar cf /t/modules.tar -C /scratch/lib/modules "$KV"
printf '%s\n' "$KV" > /t/modules.kver
echo "arm64 assets ready: $KV"
A64
	docker run --rm --platform linux/arm64 -v "$WORK/tiers:/t" alpine:3.22 \
		/bin/sh /t/arm64-assets.sh || {
		echo "arm64 asset build failed (docker arm64 binfmt required)" >&2
		exit 1
	}
	[ -s "$WORK/tiers/GRUBAA64.EFI" ] && [ -s "$WORK/tiers/modules.tar" ] || {
		echo "missing boot assets" >&2
		exit 1
	}
	chown -R "$(id -u):$(id -g)" "$WORK/tiers" 2>/dev/null || true
fi

IMG_BASE=$(basename "$IMG")
run() { # ZERO-COPY: mount the real image READ-ONLY at a path whose
	# basename it needs (verify's SHA256SUMS locality), keep $WORK for
	# small files, and let boot tiers make THEIR throwaway copy on the
	# container's fast local disk (/root) — never across the bind.
	mkdir -p "$WORK/img"
	sums=()
	[ -f "$(dirname "$IMG")/SHA256SUMS" ] &&
		sums=(-v "$(dirname "$IMG")/SHA256SUMS:/work/img/SHA256SUMS:ro")
	docker run --rm --privileged \
		-v "$WORK:/work" \
		-v "$IMG:/work/img/$IMG_BASE:ro" \
		${sums[@]+"${sums[@]}"} \
		-e TIER="$TIER" -e PROFILE="${PROFILE:-release}" \
		-e WITH_SHARES="${WITH_SHARES:-0}" -e IMG="/work/img/$IMG_BASE" \
		-e QEMU_L2_TIMEOUT="${QEMU_L2_TIMEOUT:-1200}" \
		-e QEMU_L3_TIMEOUT="${QEMU_L3_TIMEOUT:-4500}" \
		"$TAG" /bin/sh "/work/tiers/$1"
}

echo "==> image: $IMG"
echo "==> tier:  $TIER (profile: ${PROFILE:-release})"
case "$TIER" in
	L1) run l1.sh ;;
	L2) run l2.sh ;;
	L3) run l3.sh ;;
esac
