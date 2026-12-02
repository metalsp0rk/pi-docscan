#!/bin/sh
# L2 — REAL kernel boot of the shipped image's rootfs: qemu virt +
# OVMF + GRUB (Alpine's own aarch64-VM chain; the raspi machine
# models are incompatible with Alpine's EFI-stub-only kernels — see
# boot-lib.sh header), the .img as virtio disk. Proves OpenRC reaches
# multi-user on the real rootfs and the service chain survives a
# genuine boot; the panel's failure without a GPU must be
# display-shaped. Assertions run IN-GUEST (report-service) and are
# checked from its report after poweroff.
set -eu
. /work/tiers/boot-lib.sh
L_FAIL=0

say "preparing throwaway disk"
VM=/root/vm.img   # container-local disk: the copy runs at disk speed
cp "$IMG" "$VM"

install_on_fs "$VM"
install_on_fat "$VM"

say "booting (virt/OVMF, 2 CPU, 2G, TCG; budget ${QEMU_L2_TIMEOUT:-1200}s)"
boot_virt "$VM" "${QEMU_L2_TIMEOUT:-1200}"
say "VM exited; serial tail:"
tail -8 /work/serial.log | sed 's/^/    /'

echo "== L2 assertions"
if read_report "$VM"; then
	assert_report
else
	bad "no in-guest report (boot never reached the report service)"
	sed -n '1,25p' /work/serial.log | sed 's/^/    /'
fi

echo
[ "$L_FAIL" = 0 ] && echo "L2: PASS" || echo "L2: FAIL"
exit "$L_FAIL"
