#!/bin/sh
# L3 — the full ladder top: L2's real boot PLUS the fixture pipeline
# inside the VM: SANE enumeration (plustest backend) and the --once
# headless run (#19 hook) to a path destination, executed AS THE
# PANEL USER. The harness rewrites the Share destination to
# /tmp/dest with the mount guard off (install_on_fs); the in-guest
# report carries the assertions.
set -eu
. /work/tiers/boot-lib.sh
L_FAIL=0

say "preparing throwaway disk"
VM=/root/vm.img
cp "$IMG" "$VM"

install_on_fs "$VM"
install_on_fat "$VM"

say "booting (virt/OVMF, 2 CPU, 2G, TCG; budget ${QEMU_L3_TIMEOUT:-3900}s)"
boot_virt "$VM" "${QEMU_L3_TIMEOUT:-1800}"
say "VM exited; serial tail:"
tail -8 /work/serial.log | sed 's/^/    /'

echo "== L3 assertions"
if read_report "$VM"; then
	assert_report
	r=/work/report.txt
	grep -qE '^[0-9:]+ sane-enum rc=0' "$r" \
		&& ok "scanimage -L ran clean (device presence itself = hardware proof #78)" \
		|| bad "SANE enumeration failed: $(grep -E '^[0-9:]+ scanimage' "$r" || echo missing)"
	grep -qE '^[0-9:]+ once rc=0' "$r" \
		&& ok "--once headless run exited clean" \
		|| bad "--once: $(grep -E '^[0-9:]+ once' "$r" | tr '\n' ' ')"
	grep -qE '^[0-9:]+ pdfs=[1-9]' "$r" \
		&& ok "--once produced $(grep -E '^[0-9:]+ pdfs=' "$r" | cut -d= -f2) PDF(s) to the path destination" \
		|| bad "--once wrote no PDF: $(grep -E '^[0-9:]+ pdfs=' "$r" || echo missing)"
	if grep -qE '^[0-9:]+ pdf-mode: 6' "$r"; then
		ok "PDF modes sane: $(grep -E '^[0-9:]+ pdf-mode' "$r")"
	else
		say "pdf-mode: $(grep -E '^[0-9:]+ pdf-mode' "$r" || echo none) (informational)"
	fi
else
	bad "no in-guest report (boot never reached the report service)"
	sed -n '1,25p' /work/serial.log | sed 's/^/    /'
fi

echo
[ "$L_FAIL" = 0 ] && echo "L3: PASS" || echo "L3: FAIL"
exit "$L_FAIL"
