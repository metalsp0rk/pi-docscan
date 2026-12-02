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

## The proof ladder (`image/qemu-test.sh`)

```sh
image/qemu-test.sh --tier L1    # rootfs smoke, no boot (seconds)
image/qemu-test.sh --tier L2    # OUR rootfs boots for real under qemu
image/qemu-test.sh --tier L3    # + the fixture pipeline inside the VM
```

`--tier L1`: `verify.sh`'s static layer, then a **live chroot** in the
emulated container — the shipped binary executes (this tier found the
missing Gio wayland/EGL runtime pins), runlevels and ownership read
through a real filesystem.

`--tier L2`: a **real kernel boot** of the image's rootfs — qemu
`-M virt` + EDK2 (OVMF pflash) + GRUB + virtio-blk. That chain is
exactly how Alpine runs its own aarch64 cloud images, and it is the
*only* chain that works: Alpine aarch64 kernels ship **only as
PE/COFF EFI binaries** (no raw ARM64 `Image` inside — verified), while
qemu's `raspi3b`/`raspi4b` models load `-kernel` the way the Broadcom
firmware does (raw blob, jump to file start). Feeding them
`vmlinuz-rpi` executes `MZ` as an instruction: a silent, serial-less
dead boot on every DTB variant tried. `linux-rpi` also has no virtio
at all (`CONFIG_VIRTIO_* is not set`), so the image's own kernel
cannot see a virt disk. Inside the VM the generic `linux-virt` kernel
(alpine package, modules copied in at staging time) boots OUR rootfs:
OpenRC reaches multi-user, `seatd`/`dbus`/`networkmanager` start, and
the panel's failure is asserted to be **display-shaped only** (no GPU
in qemu).

`--tier L3`: L2's boot plus the full pipeline in-guest: SANE
enumeration (`scanimage -L` runs clean; device *presence* is hardware
proof, bench item #78 — Alpine's sane ships no `plustest` fixture
backend) and the `--once` headless run (#19 hook) as the panel user to
a path destination (staged config: `Share` → `/tmp/dest`, mount guard
off). Capture input is a committed raster test page
(`image/qemu/l3images/`) fed via `--once -images` — the png shape
`scanimage` produces, OCR-verified to read in one tesseract pass; the
synthetic fixture PDF renders near-empty text and needlessly trips
the per-page OCR fallback loop (×3 passes) under emulation. TCG runs
the pipeline ~50× slower than the Pi, so the run raises the hook's
default bound via `-once-timeout 40m` and the harness budget to match;
report lines carry UTC timestamps so stage durations are auditable.
Assertions run **in-guest** via a
harness-installed report service, write `/QEMU-REPORT.txt`, and power
the VM off; the harness reads it back through a journal-replaying
read-only loop mount. All boot tiers run from a **throwaway copy** —
the real artifact is mounted read-only and never written.

Host requirements: docker; the boot tiers additionally need the
arm64 binfmt handler (one `alpine/arm64` helper container builds the
GRUB EFI binary **and** the generic-kernel boot assets — an amd64
scratch root silently produces an amd64 vmlinuz, which AARCH64 OVMF
refuses). Boot artifacts (serial log, report) survive each run under
`dist/image/qemu-artifacts/`.

Known limitations (in-VM by construction, hardware tier = #49): no
Pi silicon boot chain, no KMS/GLES — the panel's actual pixels, real
`scanimage` hardware and real mounts stay bench-checklist territory.

Operator knobs on a built card: `/boot/usercfg.txt` (Alpine's
config.txt includes it), `/etc/docscan/environment` (tokens),
`/etc/docscan/config.yaml`. First boot prints where to start.
