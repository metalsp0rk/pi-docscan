#!/usr/bin/env bash
# _sidecar/build.sh — build the SHARED sidecar template rootfs (issue
# #98, spec § Appliance image): a pinned amd64 glibc Debian bookworm
# chroot carrying saned, which the sidecar service runs under qemu
# user-mode emulation on the arm64 appliance. Vendor bytes are NOT
# baked in here — profiles contribute overlays (see README.md); this
# file is the plumbing, built once for all profiles.
#
# The build runs debootstrap in ONE SHOT inside an amd64-pulled Docker
# container (build-tool containers are established precedent: the
# image build itself runs in an aarch64 container; the appliance ships
# no container anything — spec § Build and install). Host needs docker
# and cross-arch binfmt once (same prerequisite as image/build.sh):
#
#   docker run --privileged --rm tonistiigi/binfmt --install amd64
#
# Output: dist/sidecar/sidecar-rootfs-<sha256>.tar.gz — the file is
# NAMED by its own digest, and profiles pin that digest
# (sidecar.rootfs_sha256). Rebuilding intentionally (new base, new
# saned) produces a new digest; profiles move deliberately.
#
# Determinism, honestly: the tar is byte-stable (gzip -n, sorted
# entries, fixed time) for identical package bytes, but debootstrap
# re-resolves package lists, so a rebuild on a different day may differ
# by design. The digest, not the recipe date, is the pin.
set -euo pipefail
cd "$(dirname "$0")/../../.."

DEBIAN_MIRROR=${DEBIAN_MIRROR:-http://deb.debian.org/debian}
OUT=${OUT:-dist/sidecar}
ARCHIVE="$OUT/sidecar-rootfs.tar.gz.building"
mkdir -p "$OUT"

# debootstrap --variant=minbase bookworm inside the amd64 container;
# merged-/usr is bookworm's default, so no extra flags. The container
# runtime mounts /proc itself (debootstrap manpage note).
docker run --rm --platform linux/amd64 \
	-v "$PWD/$OUT:/out" debian:bookworm-slim \
	/sh -eu -c '
		export DEBIAN_FRONTEND=noninteractive
		apt-get update -qq
		apt-get install -yqq --no-install-recommends debootstrap ca-certificates
		debootstrap --variant=minbase bookworm /root "$1"
		# saned (the daemon the sidecar runs) + the shared SANE
		# machinery vendor backends load against. On bookworm `saned`
		# depends on libsane1 and pulls the /etc/sane.d vocabulary
		# (libsane-common); dpkg itself is the base of any Debian
		# rootfs, so the assembly-time `dpkg-deb -x` of vendor debs
		# needs nothing more installed here.
		chroot /root /sh -eu -c "
			export DEBIAN_FRONTEND=noninteractive
			apt-get update -qq
			apt-get install -yqq --no-install-recommends saned libsane-common
			apt-get clean
			rm -rf /var/lib/apt/lists/*
		"
		tar -C /root --sort=name --mtime=@0 --owner=0 --group=0 \
			--numeric-owner -cf - . | gzip -n -9 >"/out/$(basename "$2")"
	' _ "$DEBIAN_MIRROR" "$ARCHIVE"

# Name the artifact by its own digest (the profile pin).
sha=$(sha256sum "$ARCHIVE" | cut -d' ' -f1)
final="$OUT/sidecar-rootfs-$sha.tar.gz"
mv "$ARCHIVE" "$final"
chmod 0644 "$final"
echo "sidecar template rootfs: $final"
echo "pin this digest in profile.yaml: sidecar.rootfs_sha256: $sha"
