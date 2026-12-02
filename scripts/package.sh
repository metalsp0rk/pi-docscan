#!/usr/bin/env bash
# Package the v1 deliverable: a tarball per target — binary + init scripts
# + sample config + font (spec § Build and install: "Packaging is a
# tarball of the binary plus the init/ scripts"). No distro packages yet;
# no container image, ever.
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
DIST=dist
[ -d "$DIST/bin" ] || { echo "run scripts/build-matrix.sh first"; exit 1; }

staged_for() { # <arch> <libc>
	local arch=$1 libc=$2
	local stage="$DIST/stage/docscan-${VERSION}-linux-${arch}-${libc}"
	rm -rf "$stage"
	mkdir -p "$stage/bin" "$stage/share/docscan/fonts"

	cp "dist/bin/docscan-${arch}-${libc}" "$stage/bin/docscan"
	chmod 0755 "$stage/bin/docscan"
	cp -R init "$stage/init"
	cp config.example.yaml "$stage/share/docscan/config.example.yaml"
	cp fonts/LiberationSans-Regular.ttf fonts/LICENSE-OFL-1.1.txt "$stage/share/docscan/fonts/"
	cp LICENSE "$stage/LICENSE" 2>/dev/null || true
	cp README.md "$stage/README.md"

	cat >"$stage/INSTALL.md" <<EOF
# Installing docscan ${VERSION} (linux/${arch}, ${libc})

Spec § Install sketch. Run as root; create the user first. Confirm the
seatd group name from your distro's seatd package (often \`seat\`).

    useradd -r -m -G video,input,render,scanner,<seatd-group> -s /usr/sbin/nologin docscan
    install -d -o docscan -g docscan -m 0700 /var/spool/docscan /var/lib/docscan
    install -d -m 0755 /etc/docscan
    install -m 0640 -g docscan share/docscan/config.example.yaml /etc/docscan/config.yaml
    install -m 0600 -o docscan /dev/null /etc/docscan/environment   # then put the token in
    install -m 0755 bin/docscan /usr/bin/docscan
    install -d -m 0755 /usr/share/docscan/fonts
    install -m 0644 share/docscan/fonts/LiberationSans-Regular.ttf /usr/share/docscan/fonts/

Install the init/systemd/* units (or init/openrc/* + /etc/conf.d/docscan),
then enable seatd and docscan. Read init/README-free comments in the units
for seat/mount details. No display manager: cage needs DRM master.
EOF

	tar --owner=0 --group=0 -czf "$DIST/docscan-${VERSION}-linux-${arch}-${libc}.tar.gz" -C "$DIST/stage" "docscan-${VERSION}-linux-${arch}-${libc}"
	rm -rf "$stage"
	echo "$DIST/docscan-${VERSION}-linux-${arch}-${libc}.tar.gz"
}

# TARGET=<arch>-<libc> packages one combo (the appliance image consumes a
# single tarball); unset packages the full matrix, as CI does.
sums="$DIST/SHA256SUMS"; : >"$sums"
for combo in "amd64 glibc" "arm64 glibc" "amd64 musl" "arm64 musl"; do
	set -- $combo
	if [ -n "${TARGET:-}" ] && [ "$TARGET" != "$1-$2" ]; then
		continue
	fi
	[ -x "dist/bin/docscan-$1-$2" ] || { echo "missing dist/bin/docscan-$1-$2"; exit 1; }
	archive=$(staged_for "$1" "$2")
	(cd "$DIST" && sha256sum "${archive#dist/}") >>"$sums"
done
echo "==> packaged:"
cat "$sums"
