#!/usr/bin/env bash
# build.sh — ONE command to a bootable appliance SD image (spec
# § Appliance image): Alpine aarch64 rootfs with pinned packages, the
# release tarball's files, and an MBR image with a FAT boot partition
# and ext4 root. Host prerequisites: docker only (the work happens in
# an aarch64 Alpine container; package scriptlets run under qemu
# emulation, so the rootfs is a real install — see image/README.md).
#
#   image/build.sh                       # release image, app built locally
#   DOCSCAN_TARBALL=dist/docscan-...-linux-arm64-musl.tar.gz image/build.sh
#   PROFILE=dev image/build.sh           # + sshd (build-log root password)
#   WITH_SHARES=1 image/build.sh         # + cifs/nfs mount helpers
#
# Inputs:
#   DOCSCAN_TARBALL  a #17 release tarball (preferred, spec: the image
#                    consumes the tarball). Absent: build it locally —
#                    scripts/build-matrix.sh TARGET=arm64-musl plus
#                    scripts/package.sh TARGET=arm64-musl.
#   VERSION          app version (default: git describe)
#   PROFILE          release (default) | dev
#   WITH_SHARES      1 adds the optional mount helpers
#   OUT              output directory (default: dist/image)
#   ALPINE_V         Alpine series (default: 3.22)
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
PROFILE=${PROFILE:-release}
OUT=${OUT:-dist/image}
ALPINE_V=${ALPINE_V:-3.22}
[ "$PROFILE" = release ] || [ "$PROFILE" = dev ] || { echo "PROFILE must be release or dev" >&2; exit 1; }
mkdir -p "$OUT"
OUT=$(cd "$OUT" && pwd)
STAGE="$OUT/stage"

# --- acquire the app: tarball in, staged tree out ----------------------------
tarball=${DOCSCAN_TARBALL:-}
if [ -z "$tarball" ]; then
	tarball=$(ls dist/docscan-"$VERSION"-linux-arm64-musl.tar.gz 2>/dev/null | head -1 || true)
fi
if [ -z "$tarball" ] || [ ! -f "$tarball" ]; then
	echo "==> building and packaging TARGET=arm64-musl (arm64 binfmt once per host:"
	echo "    docker run --privileged --rm tonistiigi/binfmt --install arm64 )"
	TARGET=arm64-musl scripts/build-matrix.sh
	VERSION="$VERSION" TARGET=arm64-musl scripts/package.sh
	tarball=$(ls -t dist/docscan-*-linux-arm64-musl.tar.gz | head -1)
fi
echo "==> app input: $tarball"

rm -rf "$STAGE"; mkdir -p "$STAGE"
tmp=$(mktemp -d "$OUT/stage-x.XXXX")
tar xf "$tarball" -C "$tmp"
inner=$(find "$tmp" -mindepth 1 -maxdepth 1 -type d | head -1)
cp -a "$inner/." "$STAGE/"
rm -rf "$tmp"

# --- driver profiles (issue #98): render the enabled set into the stage -------
# The image consumes ONLY the rendered tree (internal/driverprofiles
# documents the shape); the builder carries no device logic. The
# enabled set is image/driver-profiles/enabled.txt;
# DOCSCAN_DRIVER_PROFILES=slug,slug overrides it (dev builds, harness
# probes). An empty set is the honest default: no driver support ships.
if [ -f image/driver-profiles/enabled.txt ] || [ -n "${DOCSCAN_DRIVER_PROFILES:-}" ]; then
	echo "==> rendering driver profiles"
	go run ./cmd/driverprofiles render -dir image/driver-profiles -out "$STAGE/driver" \
		${DOCSCAN_DRIVER_PROFILES:+-profiles "$DOCSCAN_DRIVER_PROFILES"}
	if [ -s "$STAGE/driver/sidecar-slugs.txt" ]; then
		# Sidecar profiles pin the shared template rootfs by digest
		# (spec § Appliance image). Resolve dist/sidecar/, building the
		# template once if absent, and stage exactly the pinned bytes.
		mkdir -p "$STAGE/driver/sidecar"
		for slug in $(cat "$STAGE/driver/sidecar-slugs.txt"); do
			sha=$(sed -n 's/^sidecar=//p' "$STAGE/driver/profiles/$slug.info")
			rootfs="dist/sidecar/sidecar-rootfs-$sha.tar.gz"
			if [ ! -f "$rootfs" ]; then
				echo "==> sidecar rootfs absent; building the shared template"
				image/driver-profiles/_sidecar/build.sh
			fi
			[ -f "$rootfs" ] || {
				echo "sidecar rootfs $rootfs still absent — see image/driver-profiles/_sidecar/README.md" >&2
				exit 1
			}
			have=$(sha256sum "$rootfs" | cut -d' ' -f1)
			[ "$have" = "$sha" ] || { echo "sidecar rootfs digest mismatch: $rootfs is $have, profile pins $sha" >&2; exit 1; }
			cp "$rootfs" "$STAGE/driver/sidecar/"
		done
	fi
fi

# --- dev profile: the build-log password (spec: printed, never a file) -------
dev_env=()
if [ "$PROFILE" = dev ]; then
	DOCSCAN_DEV_PASSWORD=$(tr -dc 'A-Za-z0-9' </dev/urandom | head -c 20)
	dev_env=(-e DOCSCAN_DEV_PASSWORD="$DOCSCAN_DEV_PASSWORD")
	echo "=================================================================="
	echo "DEV BUILD — root password (this log ONLY, never in the image):"
	echo "    root / $DOCSCAN_DEV_PASSWORD"
	echo "=================================================================="
fi

echo "==> building the image ($PROFILE, alpine $ALPINE_V, docker/aarch64)"
root_vol=()
[ "${PRESERVE_ROOT:-0}" = 1 ] && root_vol=(-v docscan-mkimage-root:/root)
docker run --rm --platform linux/arm64 \
	-v "$(pwd):/work:ro" -v "$OUT:/out" \
	${root_vol[@]+"${root_vol[@]}"} \
	-e VERSION="$VERSION" -e PROFILE="$PROFILE" -e ALPINE_V="$ALPINE_V" \
	-e OUT_UID="$(id -u)" -e OUT_GID="$(id -g)" \
	-e WITH_SHARES="${WITH_SHARES:-0}" \
	-e PRESERVE_ROOT="${PRESERVE_ROOT:-0}" \
	${dev_env[@]+"${dev_env[@]}"} \
	alpine:$ALPINE_V sh -c '
		apk add --no-cache dosfstools mtools e2fsprogs util-linux tar >/dev/null
		exec sh /work/image/mkimage.sh
	'

# Compress and checksum natively on the host (zstd under qemu-user
# emulation is glacial for zero benefit).
img=$(ls -t "$OUT"/docscan-*-alpine-aarch64-pi*.img 2>/dev/null | grep -v '\.zst$' | head -1 || true)
if [ -n "$img" ]; then
	echo "==> compressing natively"
	zstd -q -f -15 "$img" -o "$img.zst"
	( cd "$OUT" && sha256sum "$(basename "$img")" "$(basename "$img").zst" >SHA256SUMS )
	printf 'digest(img.zst): %s\nzst size: %s\n' \
		"$(awk 'NR==2{print $1}' "$OUT/SHA256SUMS" || echo -)" \
		"$(du -h "$img.zst" | cut -f1)" >>"$OUT/MANIFEST.txt"
fi

# Secrets discipline on the assembled artifact, NATIVE and TEXT-ONLY:
# extract the operator-relevant trees from root.ext4 (debugfs, no
# loop) and scan them. Raw byte-scans of a 900 MB image are useless
# here — TLS libraries embed the very PEM markers we grep for, and
# Unicode libraries embed case-folding test runs — so any real
# system fails such a scan on day one. Text files are where operator
# secrets could actually live (§ Security).
scan=$(mktemp -d)
# rdump REQUIRES the destination directory to exist (it does not mkdir).
mkdir -p "$scan/etc" "$scan/share" "$scan/var"
debugfs -R "rdump /etc \"$scan/etc\"" "$OUT/root.ext4" >/dev/null 2>&1
debugfs -R "rdump /usr/share/docscan \"$scan/share\"" "$OUT/root.ext4" >/dev/null 2>&1
debugfs -R "rdump /var/lib/docscan \"$scan/var\"" "$OUT/root.ext4" >/dev/null 2>&1
if grep -rInE 'ghp_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,}|-----BEGIN [A-Z ]*PRIVATE KEY|xox[bap]-[A-Za-z0-9-]{10,}|AKIA[0-9A-Z]{16}' "$scan" >/dev/null 2>&1; then
	echo "REFUSING TO EMIT: secret-shaped strings in image text files (see a manual grep of $scan)" >&2
	rm -rf "$scan"
	rm -f "$img" "$img.zst" "$OUT/SHA256SUMS"
	exit 1
fi
rm -rf "$scan"
echo "==> text-file secrets scan of /etc, /usr/share/docscan, /var/lib/docscan: clean"

# The driver render SURVIVES the stage prune as the harness oracle
# (#98): qemu-test.sh proves the image against exactly these bytes.
# The last build's oracle is the current image's; a stage pruned by
# an interrupted build simply means "no profiles rendered".
rm -rf "$OUT/driver-oracle"
if [ -d "$STAGE/driver" ]; then
	cp -a "$STAGE/driver" "$OUT/driver-oracle"
fi

# Drop the big intermediates from the deliverables.
rm -rf "$OUT/stage" "$OUT/boot-tree"
echo "==> outputs in $OUT:"
ls -lh "$OUT" | awk 'NR>1 && $NF !~ /^(boot.fat|root.ext4|stage|boot-tree)$/'
