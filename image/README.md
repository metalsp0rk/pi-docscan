# Appliance image (`image/`)

One command builds the SD-card image the appliance ships on (spec
§ Appliance image): Alpine aarch64, pinned packages, the release
tarball's files at the spec paths, MBR with a FAT boot partition and
an ext4 root. No interactive steps.

```sh
image/build.sh                    # release image from a locally built tarball
```

Host prerequisites: **docker**, and arm64 binfmt once per host
(already needed for the release matrix):

```sh
docker run --privileged --rm tonistiigi/binfmt --install arm64
```

Everything after that happens inside an aarch64 Alpine container:
package **scriptlets run natively under emulation**, so the rootfs is
a real Alpine install (kernel hooks build the initramfs, seatd
creates its seat group, the bootloader package lays down the boot
files) — not a `--no-scripts` approximation.

## Inputs and profiles

| Env | Meaning |
| --- | --- |
| `DOCSCAN_TARBALL` | A #17 release tarball (spec: the image consumes the tarball). Absent: build.sh runs `scripts/build-matrix.sh` + `scripts/package.sh` for `arm64-musl`. |
| `PROFILE` | `release` (default): no sshd anywhere, root password locked. `dev`: installs openssh (pinned), enables sshd, sets the root password **printed to the build log only** — never a file, never the image. |
| `WITH_SHARES` | `1` adds the optional `cifs-utils`/`nfs-utils` mount helpers (spec § Mounts). |
| `VERSION`, `OUT`, `ALPINE_V` | Version string (default `git describe`), output dir (default `dist/image`), Alpine series (default `3.22`). |

## Outputs (`$OUT`)

- `docscan-<version>-alpine-aarch64-pi<profile>.img` (+ `.zst`)
- `SHA256SUMS`, `MANIFEST.txt` (version, profile, Alpine, kernel,
  partition layout, size, digest)

Partition layout (MBR, 1 MiB-aligned): p1 FAT32 256 MiB
(`DOCSCANBOOT`: kernel, initramfs, dtbs, overlays, vendor boot files,
our `cmdline.txt`), p2 ext4 (root, sized to content — a 16 GB card
grows into it on first boot).

## The one provisioning script

`provision.sh` runs identically inside the build (chroot) and on a
device (`/usr/share/docscan/image/provision.sh`). Idempotent;
operator-owned files (`/etc/docscan/config.yaml`, `environment`) are
created if absent and never overwritten. It lays out
§ Accounts and paths, creates `docscan` (probing the distro's seat
group name rather than hardcoding it, per § Seat), installs the
`init/openrc` units and enables services. `firstboot` (one-shot
service) grows p2 + `resize2fs` online and prints the honest state
line on tty1; it can never boot-loop.

## Secrets discipline

The build **refuses to emit** an image whose TEXT files contain
secret-shaped strings (`ghp_…`, private-key blocks, AKIA…) — scanned
twice: the container checks `/etc` config-VALUE assignments
(variable NAMES only, spec § Security; `environment` is empty 0600 by
construction), and the host extracts `/etc`, `/usr/share/docscan`,
`/var/lib/docscan` from the assembled rootfs with `debugfs` and scans
the text files natively. Deliberately NOT a raw byte-scan of the
image: TLS libraries embed the very PEM markers such a scan greps
for (`libnm.so` contains `-----BEGIN RSA PRIVATE KEY` because it
parses one), and Unicode libraries embed test runs that pattern-match
token grammars — a raw scan fails every real system on day one and
teaches nobody anything. Binaries are the distro's; text files are
where operator mistakes live.

## Pins and refresh

`packages.txt` pins every runtime package to a live-verified
`name=version` for the pinned Alpine series; refresh deliberately and
say so in the PR. Add-ons: `packages-dev.txt` (dev),
`packages-shares.txt` (`WITH_SHARES=1`), `packages-driver.txt`
(**empty on purpose** — the #78 driver decision fills it, see spec
§ Appliance image → Scanner drivers on arm64). The APK signing key
the aarch64 indexes need (2025 `616ae350`) is vendored under
`keys/`; the builder also copies the container's own keys.

## What is proven here, and what is proven where

Proven by the build itself: pinned install resolves and installs,
scriptlets run, boot tree complete (kernel+initramfs+dtbs for Pi
3/4/5+vendor files), fstab/units/services wired, secrets grep clean,
size budget met. Boot proof is **not** claimed here: that is #80's
QEMU ladder (L1 chroot smoke, L2/L3 boots) and #81's SD-card runbook
feeding #49. Do not call an image "bootable" until it has passed
those; this tooling produces the artifact they consume.

Operator knobs on a built card: `/boot/usercfg.txt` (Alpine's
config.txt includes it), `/etc/docscan/environment` (tokens),
`/etc/docscan/config.yaml`. First boot prints where to start.
