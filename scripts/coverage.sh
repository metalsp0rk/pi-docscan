#!/usr/bin/env bash
# Coverage gate (issue #18, spec § Code shape → Tests). Runs the cgo-free
# core with coverage and enforces the floor table below — one number per
# package, ratcheted up as tests land, never down without a spec argument
# in the PR. ui (cgo) is deliberately out: the spec puts Gio widgets
# outside the bars ("test behavior, not Gio's drawing"); its tests still
# run in CI, unmeasured.
#
# The spec's per-area bars are mapped here (see the table's comments):
# decision tables on the controller/config/template live in the packages
# named, and a package floor only ever encodes the spec's demand locally.
set -euo pipefail
cd "$(dirname "$0")/.."

# floor per package: name=<percent>
floors=(
	app=88
	config=90
	dest=85
	jobs=85
	network=90
	ocr=80
	process=88
	scan=85
	spool=85
	driverprofiles=80
)

coverdir=$(mktemp -d)
trap 'rm -rf "$coverdir"' EXIT

fail=0
printf 'package\tcoverage\tfloor\n'
for entry in "${floors[@]}"; do
	pkg="internal/${entry%%=*}"
	floor=${entry##*=}
	out=$(CGO_ENABLED=0 go test -count=1 -coverprofile="$coverdir/${entry%%=*}.out" "./$pkg" 2>&1 | tail -1)
	pct=$(printf '%s' "$out" | sed -n 's/.*coverage: \([0-9.]*\)%.*/\1/p')
	if [ -z "$pct" ]; then
		echo "$pkg: no coverage reported (tests failed?)" >&2
		echo "$out" >&2
		fail=1
		continue
	fi
	if awk -v p="$pct" -v f="$floor" 'BEGIN { exit !(p < f) }'; then
		printf '%s\t%s%%\t%s%%  FAIL\n' "$pkg" "$pct" "$floor"
		fail=1
	else
		printf '%s\t%s%%\t%s%%\n' "$pkg" "$pct" "$floor"
	fi
done

exit "$fail"
