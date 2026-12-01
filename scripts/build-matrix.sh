#!/usr/bin/env bash
# Build the four v1 acceptance binaries in containers (spec § Build and
# install). Containers are build tools only; nothing here ships one, and
# the appliance runs bare on systemd or OpenRC.
#
#   linux/amd64 glibc   golang:1.26-bookworm          (X11 + Wayland)
#   linux/arm64 glibc   golang:1.26-bookworm arm64    (X11 + Wayland)
#   linux/amd64 musl    golang:1.26-alpine            (Wayland only: nox11)
#   linux/arm64 musl    golang:1.26-alpine arm64      (Wayland only: nox11)
#
# musl targets are Wayland-only: Alpine ships no x11-xcb dev package, and
# the appliance is Wayland under cage anyway. Outputs land in dist/bin/.
#
# arm64 needs qemu binfmt once per host:
#   docker run --privileged --rm tonistiigi/binfmt --install arm64
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
GOIMAGE_TAG=${GOIMAGE_TAG:-1.26}
CACHE_VOL=${DOCSCAN_GOCACHE_VOLUME:-docscan-gomodcache}
mkdir -p dist/bin
docker volume create "$CACHE_VOL" >/dev/null 2>&1 || true

APT_DEPS="gcc pkg-config libwayland-dev libx11-dev libx11-xcb-dev \
libxkbcommon-x11-dev libgles2-mesa-dev libegl1-mesa-dev libffi-dev \
libxcursor-dev libvulkan-dev"
APK_DEPS="gcc musl-dev pkgconfig wayland-dev libxkbcommon-dev mesa-dev \
libdrm-dev libffi-dev vulkan-loader-dev vulkan-headers"

build_one() { # <arch> <libc> <image> <platform> <tags> <install-cmd>
	local arch=$1 libc=$2 image=$3 platform=$4 tags=$5 install=$6
	local out="dist/bin/docscan-${arch}-${libc}"
	if [ -n "${TARGET:-}" ] && [ "$TARGET" != "${arch}-${libc}" ]; then
		return
	fi
	if [ -x "$out" ] && [ -z "${FORCE:-}" ]; then
		echo "==> have $out (FORCE=1 to rebuild)"
		return
	fi
	echo "==> building linux/$arch $libc ($image)"
	docker run --rm --platform "$platform" \
		-v "$PWD:/src" -w /src \
		-v "$CACHE_VOL:/go/pkg/mod" \
		-e CGO_ENABLED=1 -e GOFLAGS=-buildvcs=false \
		-e DEBIAN_FRONTEND=noninteractive \
		"$image" sh -c \
		"$install && go build -trimpath ${tags:+-tags $tags} -ldflags '-X main.version=$VERSION' -o /src/$out ./cmd/docscan"
	chown --from=:0 ":$(id -u):$(id -g)" "$out" 2>/dev/null || true
	ls -l "$out"
}

build_one amd64 glibc "golang:${GOIMAGE_TAG}-bookworm" linux/amd64 "" \
	"apt-get update -qq >/dev/null && apt-get install -y -qq $APT_DEPS >/dev/null"
build_one arm64 glibc "golang:${GOIMAGE_TAG}-bookworm" linux/arm64 "" \
	"apt-get update -qq >/dev/null && apt-get install -y -qq $APT_DEPS >/dev/null"
build_one amd64 musl "golang:${GOIMAGE_TAG}-alpine" linux/amd64 nox11 \
	"apk add --no-cache $APK_DEPS tzdata >/dev/null"
build_one arm64 musl "golang:${GOIMAGE_TAG}-alpine" linux/arm64 nox11 \
	"apk add --no-cache $APK_DEPS tzdata >/dev/null"

echo "==> matrix complete:"
ls -l dist/bin/
