#!/usr/bin/env bash
# probe.sh — capture a device and draft its driver profile (issue #98).
#
#   image/driver-profiles/probe.sh <slug> [--device NAME] [--host HOST]
#   image/driver-profiles/probe.sh --self-test
#
# Runs where `scanimage` runs: the dev host, or the appliance over SSH
# (--host wraps the same calls in `ssh HOST -- scanimage`). Writes
# <slug>/ beside this script: real captures + a DRAFT profile.yaml
# whose route starts at `unsupported` — the draft is data for a human
# to classify (driverless first, always), never a decision.
#
# Exit codes: 0 ok, 1 capture failed, 2 usage.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
# DOCSCAN_PROFILE_ROOT redirects where drafts land (the self-test uses
# a temp tree; the default is this directory).
root=${DOCSCAN_PROFILE_ROOT:-$here}

# --- self-test: the whole capture+draft path against a fake scanimage ---------
# The gate this replaces (a real device) is exactly what #78 cannot
# provide headlessly; the self-test proves the plumbing, nothing more.
self_test() {
	tmp=$(mktemp -d)
	# shellcheck disable=SC2064
	trap "rm -rf '$tmp'" EXIT
	mkdir -p "$tmp/bin"
	cat >"$tmp/bin/scanimage" <<'FAKE'
#!/bin/sh
case " $* " in
*" -L "*) echo "device \`fake:libusb:001:002' is a FAKE Probe Scanner" ;;
*" -A "*) printf "  Device: 'fake' is an ADF scanner\n  Source: 'ADF' 'Flatbed' 'Default'\n  Resolution: '300'\n  Mode: 'Color'\n  Page Size: 'A4' 'Letter'\n" ;;
*) exit 2 ;;
esac
FAKE
	chmod +x "$tmp/bin/scanimage"
	mkdir -p "$tmp/profiles"

	# Re-enter this exact script: same capture code, fake on PATH,
	# drafts redirected to the temp tree, validation off (no net).
	DOCSCAN_PROFILE_ROOT="$tmp/profiles" PATH="$tmp/bin:$PATH" \
		bash "$0" selfprobe --skip-validate >"$tmp/run.log" 2>&1 || {
		echo "self-test: probe run failed:" >&2
		cat "$tmp/run.log" >&2
		return 1
	}
	d="$tmp/profiles/selfprobe"
	for f in profile.yaml testdata/scanimage-L.txt testdata/scanimage-A.txt; do
		[ -s "$d/$f" ] || { echo "self-test: missing $f" >&2; return 1; }
	done
	grep -q "route: unsupported" "$d/profile.yaml" || { echo "self-test: draft must start unsupported" >&2; return 1; }
	grep -q "selfprobe" "$d/profile.yaml" || { echo "self-test: draft must carry the slug" >&2; return 1; }
	echo "probe.sh self-test: ok (capture, device pick, draft)"
}

if [ "${1:-}" = "--self-test" ]; then
	self_test
	exit $?
fi

SLUG=""
DEVICE=""
HOSTOPT=""
while [ $# -gt 0 ]; do
	case "$1" in
	--device) DEVICE=${2:?"--device needs a name"}; shift 2 ;;
	--host) HOSTOPT=${2:?"--host needs an ssh target"}; shift 2 ;;
	--skip-validate) DOCSCAN_PROBE_SKIP_VALIDATE=1; shift ;;
	-*) echo "unknown flag $1" >&2; exit 2 ;;
	*) [ -z "$SLUG" ] && SLUG=$1 || { echo "one slug only" >&2; exit 2; }; shift ;;
	esac
done
[ -n "$SLUG" ] || { echo "usage: probe.sh <slug> [--device NAME] [--host ssh-target] | --self-test" >&2; exit 2; }
case "$SLUG" in
[a-z][a-z0-9-]*) ;;
*) echo "slug $SLUG must match ^[a-z0-9][a-z0-9-]{0,40}$" >&2; exit 2 ;;
esac

run_scanimage() { # the probe point: local, or over ssh with --host
	if [ -n "$HOSTOPT" ]; then
		ssh "$HOSTOPT" scanimage "$@"
	else
		scanimage "$@"
	fi
}

out="$root/$SLUG"
[ -e "$out" ] && { echo "$out exists — probe writes fresh profiles only" >&2; exit 1; }
mkdir -p "$out/testdata"

echo "== capturing scanimage -L"
if ! run_scanimage -L >"$out/testdata/scanimage-L.txt"; then
	echo "scanimage -L failed: is a sane backend installed and the device attached?" >&2
	exit 1
fi

# Pick the device: --device wins; otherwise a lone discovered device.
# scanimage -L quotes names with backtick, single or double quote
# (internal/scan/parse.go knows all three); grep -E in single-quoted
# fragments keeps all of them literal.
extract_devs() {
	grep -Eo '^device [`"'"'"'"][^`"'"'"'"]+[`"'"'"'"] is' "$1" |
		sed -e 's/^device //' -e 's/ is$//' -e "s/[\"\']//g" -e 's/`//g'
}
if [ -z "$DEVICE" ]; then
	DEVICE=$(extract_devs "$out/testdata/scanimage-L.txt" | head -n1)
	n=$(extract_devs "$out/testdata/scanimage-L.txt" | sort -u | wc -l)
	[ "$n" = 1 ] || { echo "$n devices discovered — name one with --device" >&2; exit 1; }
fi

echo "== capturing scanimage -A -d $DEVICE"
run_scanimage -d "$DEVICE" -A >"$out/testdata/scanimage-A.txt"
[ -s "$out/testdata/scanimage-A.txt" ] || { echo "empty -A capture" >&2; exit 1; }

uri=${DEVICE%%:*} # the backend token of the URI, for the draft's hint
cat >"$out/profile.yaml" <<EOF
# DRAFT from probe.sh on $(date -u +%Y-%m-%dT%H:%M:%SZ) (device: $DEVICE).
# route starts unsupported: classification is the human's call — try
# driverless first (schema.md § Adding a scanner). The validator
# enforces the rest of the schema; edit, do not delete blindly.
slug: $SLUG
route: unsupported
match:
  uri_pattern: "$DEVICE"
  # usb: ["vvvv:pppp"]        # from lsusb, when known
  # backend: $uri             # candidate backend token
capability_floor:
  feeder: false
  duplex: none
  sizes: [A4]                 # trim/extend to what testdata/scanimage-A.txt really shows
fixtures:
  list: testdata/scanimage-L.txt
  caps: testdata/scanimage-A.txt
EOF

if [ -z "${DOCSCAN_PROBE_SKIP_VALIDATE:-}" ] && command -v go >/dev/null 2>&1; then
	echo "== validating the draft"
	if (cd "$here/../.." && go run ./cmd/driverprofiles validate -dir "$root" -profiles "$SLUG" >/dev/null 2>&1); then
		echo "draft validates; next: classify route + pins (schema.md)"
	else
		echo "draft written; classify it and validate with: go run ./cmd/driverprofiles validate -profiles $SLUG"
	fi
fi
echo "probe: $out"
