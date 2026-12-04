#!/bin/sh
# Shared plumbing for the boot tiers (l2/l3). NOT a tier itself.
#
# Why -M virt + OVMF + GRUB, and not the Pi machine models: Alpine
# aarch64 kernels ship ONLY as PE/COFF EFI binaries — there is no raw
# ARM64 Image inside them (verified byte-search for the ARMd magic:
# absent). qemu's raspi3b/raspi4b machines load -kernel the way the
# Broadcom firmware does: jump to the file start expecting a raw
# Image. A PE binary fed to them executes "MZ" as an instruction —
# a silent, serial-less dead boot on every DTB variant we tried.
# The chain that DOES boot an Alpine kernel under qemu is exactly
# what Alpine's own aarch64 cloud images use: qemu virt + edk2 (OVMF
# pflash) + GRUB EFI + virtio-blk. Same proof load: OUR rootfs from
# OUR image, a real kernel boot, OpenRC, the service chain, panel
# honesty. Out of scope for QEMU entirely (bench item #49): Pi
# silicon, GPU pixels, real scanner hardware.
#
# Traps paid for in discovery (do not re-pay):
#  - Boot assets must come from an ARM64 apk root. An amd64 scratch
#    root happily produces an amd64 vmlinuz; the first real boot says
#    "Image type X64 can't be loaded on AARCH64 UEFI system". Hence
#    the arm64 binfmt helper in qemu-test.sh.
#  - grub-mkstandalone's embed mounts itself as (memdisk): with the
#    classic boot/grub/grub.cfg embed path, prefix silently resolves
#    to (memdisk)/boot/grub and $root is hijacked. Plain grub-mkimage
#    + /EFI/grub/grub.cfg on the real FAT (mkimage -p /EFI/grub).
#  - ${prefix#*(} is NOT grub grammar (grub-script-check catches cfg
#    errors offline; everything here passes through it). The ESP is
#    (hd0,msdos1) by image-layout contract, so the cfg says that.
#  - Alpine names kernel files by FLAVOR (vmlinuz-virt), not by kver.
#  - The report is read back through a READ-ONLY LOOP MOUNT so the
#    kernel replays the ext4 journal a forced poweroff left dirty;
#    debugfs alone would read stale files.

ok()  { echo "  ok: $*"; }
bad() { echo "  FAIL: $*"; L_FAIL=1; }
say() { echo "qemu-tier: $*"; }

KV=""   # set by install_on_fs from /work/tiers/modules.kver

# p2_geometry IMG -> sets P2_START P2_SECT (512-byte sectors)
p2_geometry() {
	line=$(sfdisk -d "$1" | grep type=83)
	P2_START=$(printf '%s' "$line" | sed 's/.*start= *\([0-9]*\).*/\1/')
	P2_SECT=$(printf '%s' "$line" | sed 's/.*size= *\([0-9]*\).*/\1/')
}

# find_free_loop ATTACH_CMD... -> runs ATTACH_CMD against successive
# /dev/loopN minors until one succeeds, setting LOOP. Minors cannot be
# judged by existence: the container's /dev is a snapshot, and host
# loop state (e.g. stale attachments from killed containers) occupies
# minors invisibly — only the attach attempt tells the truth.
find_free_loop() {
	for i in 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
		[ -b "/dev/loop$i" ] || mknod "/dev/loop$i" b 7 "$i" 2>/dev/null || true
		[ -b "/dev/loop$i" ] || continue
		if "$@" "/dev/loop$i" 2>/dev/null; then
			LOOP=$i
			return 0
		fi
	done
	echo "qemu-tier: no free loop minor (host loop leak?)" >&2
	return 1
}

# attach_p2 IMG [ro] -> loop-mount the ext4 root partition at
# /mnt/rootfs. Offset+sizelimit in ONE losetup call (a second call on
# an attached loop is invalid).
attach_p2() {
	img=$1
	mode=${2:-rw}
	p2_geometry "$img"
	loff=$((P2_START * 512))
	lim=$((P2_SECT * 512))
	if [ "$mode" = ro ]; then
		find_free_loop sh -c \
			'losetup -r -o "$1" --sizelimit "$2" "$4" "$3"' \
			sh "$loff" "$lim" "$img" || {
			echo "qemu-tier: losetup p2 (ro) failed" >&2; return 1; }
	else
		find_free_loop sh -c \
			'losetup -o "$1" --sizelimit "$2" "$4" "$3"' \
			sh "$loff" "$lim" "$img" || {
			echo "qemu-tier: losetup p2 failed" >&2; return 1; }
	fi
	mkdir -p /mnt/rootfs
	mount "/dev/loop$LOOP" /mnt/rootfs
}

detach_p2() {
	umount /mnt/rootfs 2>/dev/null || true
	[ -n "${LOOP:-}" ] && losetup -d "/dev/loop$LOOP" 2>/dev/null || true
}

# install_on_fs VM -> into the mounted rootfs: the in-VM report
# service, the tier marker, the VIRT kernel's modules (the booted
# kernel is the generic one; the rootfs ships only rpi modules), and
# for L3 the pipeline config rewrite. GNU sed lives HERE, not in the
# VM: the image ships busybox sed, which cannot do address ranges.
# Boot assets (vmlinuz/initramfs/modules.tar) come from the arm64
# helper container — arch-correct by construction.
install_on_fs() {
	vm=$1
	KV=$(cat /work/tiers/modules.kver)
	printf '%s\n' "$TIER" > /work/tiers/tier-marker
	attach_p2 "$vm" || { bad "rootfs attach"; return 1; }
	cp /work/tiers/report-service /mnt/rootfs/etc/init.d/docscan-qemu-report
	chmod 0755 /mnt/rootfs/etc/init.d/docscan-qemu-report
	ln -sf /etc/init.d/docscan-qemu-report \
		/mnt/rootfs/etc/runlevels/default/docscan-qemu-report
	cp /work/tiers/tier-marker /mnt/rootfs/etc/docscan/qemu-tier
	if ! tar xf /work/tiers/modules.tar -C "/mnt/rootfs/lib/modules"; then
		say "full module extract failed (space?): pruning to the boot chain"
		rm -rf "/mnt/rootfs/lib/modules/$KV"
		tar xf /work/tiers/modules.tar -C /mnt/rootfs/lib/modules \
			--exclude="$KV/kernel/sound" --exclude="$KV/kernel/gpu" \
			--exclude="$KV/kernel/drivers/gpu" \
			--exclude="$KV/kernel/drivers/net" \
			--exclude="$KV/kernel/drivers/staging" \
			--exclude="$KV/kernel/net/wireless" \
			|| bad "cannot extract virt modules into the rootfs"
	fi
	chroot /mnt/rootfs /sbin/depmod -a "$KV" 2>/dev/null || true
	if [ "$TIER" = L3 ]; then
		cfg=/mnt/rootfs/etc/docscan/config.yaml
		sed -e '\|^  - name: Share$|,/^\(  - name\|spool:\)/{
				s|^\( *\)path: .*|\1path: /tmp/dest/{date}/{name}|
				s|^\( *\)#[ ]*require_mount: false|\1require_mount: false|
			}' "$cfg" > /tmp/qemu-cfg.$$ || bad "L3 config rewrite failed"
		# sed exits 0 even when NOTHING matched — verify the intent,
		# not the exit code
		grep -q 'path: /tmp/dest/{date}/{name}' /tmp/qemu-cfg.$$ \
			|| bad "Share path not rewritten"
		grep -q '^ *require_mount: false' /tmp/qemu-cfg.$$ \
			|| bad "require_mount guard not disabled"
		cat /tmp/qemu-cfg.$$ > "$cfg"
		rm -f /tmp/qemu-cfg.$$
		# raster capture simulation (see report-service): a real test
		# page as scanimage would deliver it
		if [ -d /work/tiers/l3images ]; then
			mkdir -p /mnt/rootfs/tmp/l3images
			cp /work/tiers/l3images/*.png /mnt/rootfs/tmp/l3images/ \
				|| bad "cannot place L3 test page"
			chown -R 1001:1001 /mnt/rootfs/tmp/l3images
		fi
		say "config: Share dest -> /tmp/dest (guard off)"
	fi
	detach_p2
	say "rootfs prepared ($TIER, modules $KV)"
}

# install_on_fat VM -> GRUB (EFI/BOOT/BOOTAA64.EFI, built once by
# qemu-test.sh via an arm64 helper container) plus the generic kernel
# + initramfs under /l2, onto the boot FAT. mtools over an extracted
# region: no loop, no vfat mount on the host kernel.
install_on_fat() {
	vm=$1
	P1=$(sfdisk -d "$vm" | grep type=c | sed 's/.*start= *\([0-9]*\).*/\1/')
	S1=$(sfdisk -d "$vm" | grep type=c | sed 's/.*size= *\([0-9]*\).*/\1/')
	dd if="$vm" of=/work/p1w.fat bs=512 skip="$P1" count="$S1" status=none
	mmd -i /work/p1w.fat ::/l2 2>/dev/null || true
	mmd -i /work/p1w.fat ::/EFI 2>/dev/null || true
	mmd -i /work/p1w.fat ::/EFI/BOOT 2>/dev/null || true
	mmd -i /work/p1w.fat ::/EFI/grub 2>/dev/null || true
	mcopy -D o -i /work/p1w.fat /work/tiers/vmlinuz   ::/l2/vmlinuz
	mcopy -D o -i /work/p1w.fat /work/tiers/initramfs ::/l2/initramfs
	# OVMF's removable-media fallback path loads EFI/BOOT/BOOTAA64.EFI;
	# grub-mkimage was told its prefix is /EFI/grub (grub.cfg there).
	mcopy -D o -i /work/p1w.fat /work/tiers/GRUBAA64.EFI "::/EFI/BOOT/BOOTAA64.EFI" \
		|| { bad "cannot place GRUBAA64.EFI on the boot FAT"; return 1; }
	mcopy -D o -i /work/p1w.fat /work/tiers/grub.cfg "::/EFI/grub/grub.cfg" \
		|| { bad "cannot place grub.cfg on the boot FAT"; return 1; }
	dd if=/work/p1w.fat of="$vm" bs=512 seek="$P1" conv=notrunc status=none
	say "boot FAT: grub + generic kernel installed"
}

# boot_virt VM TIMEOUT -> the real boot: OVMF pflash pair (copied so
# the vars half is writable), the .img as virtio disk, PL011 serial.
boot_virt() {
	vm=$1; tmo=$2
	cp /usr/share/qemu/edk2-aarch64-code.fd /work/efi-code.fd
	cp /usr/share/qemu/edk2-aarch64-code.fd /work/efi-vars.fd
	timeout "$tmo" qemu-system-aarch64 \
		-machine virt -cpu max -smp 2 -m 2048 \
		-nographic -no-reboot \
		-drive if=pflash,format=raw,readonly=on,file=/work/efi-code.fd \
		-drive if=pflash,format=raw,file=/work/efi-vars.fd \
		-drive file="$vm",if=none,id=d0,format=raw \
		-device virtio-blk-pci,drive=d0 \
		-net none > /work/serial.log 2>&1 || true
}

# read_report VM -> /work/report.txt. Primary source: the ext4 root
# (the report service always writes /QEMU-REPORT.txt there). A forced
# poweroff leaves the journal dirty, so read through a READ-ONLY LOOP
# MOUNT (kernel replays the journal); debugfs alone would read stale
# data. Fallback: the boot FAT copy via mtools.
read_report() {
	vm=$1
	rm -f /work/report.txt
	if attach_p2 "$vm" ro 2>/dev/null; then
		[ -f /mnt/rootfs/QEMU-REPORT.txt ] &&
			cp /mnt/rootfs/QEMU-REPORT.txt /work/report.txt
		detach_p2
	fi
	if [ ! -s /work/report.txt ]; then
		P1=$(sfdisk -d "$vm" | grep type=c | sed 's/.*start= *\([0-9]*\).*/\1/')
		S1=$(sfdisk -d "$vm" | grep type=c | sed 's/.*size= *\([0-9]*\).*/\1/')
		dd if="$vm" of=/work/p1-after.fat bs=512 skip="$P1" count="$S1" status=none
		mcopy -D o -i /work/p1-after.fat ::QEMU-REPORT.txt /work/report.txt 2>/dev/null || true
	fi
	[ -s /work/report.txt ]
}

# assert_report: tier-independent assertions on the in-VM report.
assert_report() {
	r=/work/report.txt
	if grep -qE '^[0-9:]+ QEMU-REPORT-BEGIN' "$r" && grep -qE '^[0-9:]+ QEMU-REPORT-END' "$r"; then
		ok "in-guest report present and complete"
	else
		bad "no complete in-guest report"
	fi
	if grep -qE "^[0-9:]+ tier=$TIER" "$r"; then
		ok "tier marker visible in-guest ($TIER)"
	else
		bad "tier marker mismatch: $(grep -E '^[0-9:]+ tier=' "$r" || echo absent)"
	fi
	for s in seatd dbus networkmanager; do
		if grep -qE "^[0-9:]+ svc-started $s" "$r"; then
			ok "$s started (real boot)"
		else
			bad "$s not started: $(grep -E "^[0-9:]+ svc.* $s" "$r" || echo absent)"
		fi
	done
	# The panel's privilege path is part of the boot contract (#69): NM being
	# up means nothing if the panel user cannot drive it. Absent line = the
	# smoke test never ran (old report-service); failed line = the sudoers
	# contract does not hold on a real boot.
	if grep -qE '^[0-9:]+ priv-smoke ok' "$r"; then
		ok "priv-smoke: docscan sudo nmcli answered (real boot)"
	else
		bad "priv-smoke (docscan sudo nmcli) did not pass: $(grep -E '^[0-9:]+ priv-smoke' "$r" || echo absent)"
	fi
	if grep -qE '^[0-9:]+ panel-fail display-related OK' "$r"; then
		ok "panel child fails ONLY on display/seat (expected headless)"
	else
		bad "panel failure not display-shaped: $(grep -E '^[0-9:]+ probe:' "$r" || grep -E '^[0-9:]+ panel-fail' "$r" || echo probe-missing)"
	fi
	if grep -qE '^[0-9:]+ kernel-unstable no' "$r"; then
		ok "kernel clean (no panic/oops)"
	else
		bad "kernel instability reported"
	fi
	if grep -qE '^[0-9:]+ version docscan [0-9a-f]' "$r"; then
		ok "docscan runs in-VM: $(grep -E '^[0-9:]+ version' "$r")"
	else
		bad "docscan --version in-VM: $(grep -E '^[0-9:]+ version' "$r" || echo missing)"
	fi
}
