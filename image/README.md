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

## Network control (#69 — the image half)

The panel talks to NetworkManager through `nmcli`, always under
`sudo -n` — the same shell-out stance the app already takes toward
`scanimage` and `tesseract`. That needs three things in the image, and
the `networkmanager` package alone provides none of them:

- **The packages** (`packages.txt`, reasons inline in that file):
  `networkmanager-openrc` owns `/etc/init.d/networkmanager` — until now
  it arrived only implicitly via an apk `install-if` trigger, and the
  pins' "EXACTLY these" policy means the init script is pinned, not
  triggered; `networkmanager-cli` is `/usr/bin/nmcli`, which no trigger
  ever pulled — `nmcli` was simply absent from the image; `networkmanager-wifi` is the Wi-Fi device plugin at
  `/usr/lib/NetworkManager/<nm-version>/libnm-device-plugin-wifi.so`;
  `wireless-regdb` is the regulatory DB (and the reason that plugin's
  trigger would ever have fired); `wpa_supplicant` provides
  `nm-wifi-backend`, without which NM cannot talk to a wlan; and `sudo`
  enforces the rule below.
- **The sudoers contract** `/etc/sudoers.d/docscan` — mode `0440`,
  `root:root`, re-written from the canonical text in `provision.sh` on
  every run, so it is provision-owned: a hand-edit can be restored but
  never widened. It lets `docscan` run, without a password, EXACTLY the
  argv shapes the app uses: the status/device/list reads, `radio wifi
  on|off`, and `connection up|down uuid <uuid>` where the wildcard class
  is `[0-9a-f-]*` — hex and dash only, so it cannot grow into a path, a
  flag or a separator (the app validates the uuid shape too). `nmcli`
  then runs as uid 0, which NetworkManager always authorizes: this
  narrow, statically verifiable rule is the enforcement we ship, not
  polkit (Alpine builds NM with polkit on, but the shipped distro rule
  grants `settings.modify.system` only to `plugdev`, and a `nologin`
  service started by an init script has no login session for polkit to
  authorize against). Provisioning also ensures `/etc/sudoers` carries an
  `@includedir /etc/sudoers.d` — Alpine's stock file may have none, in
  which case the file above is simply never read — appending that one
  line and otherwise leaving the operator's file alone, and **every**
  sudoers write is validated with `visudo -cf` before it lands: a
  syntactically broken sudoers file locks out every sudo user, so an
  invalid rule is a hard provision failure, never an installed file.
- **NM's own secret store**: `/etc/NetworkManager/system-connections`,
  created `0700 root:root` with mode and owner re-asserted on every run.
  Wi-Fi PSKs live only there, in NM-managed `0600` keyfiles — never in
  `/etc/docscan`, never in a process argument, never read or written by
  the app (spec § Security).

**Operator note.** Once NetworkManager already knows a network, the panel
can toggle Wi-Fi and connect to or disconnect from the stored
connections. The first secret for a brand-new SSID still needs an
operator channel until the panel supports secret entry: SSH in on a
**dev** image, or place a keyfile in
`/etc/NetworkManager/system-connections` by whatever means the
deployment already uses (`nmcli --ask connection add` does it
interactively). The panel never asks for a password, and the appliance
never puts one in argv.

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
say so in the PR. The network-control additions (`networkmanager-openrc`,
`-cli`, `-wifi`, `wireless-regdb`, `wpa_supplicant`, `sudo`; verified
against the v3.22 repos 2026-12-04) carry their reasons in the file —
`networkmanager` by itself installs neither `nmcli` nor the Wi-Fi plugin.
Add-ons: `packages-dev.txt` (dev),
`packages-shares.txt` (`WITH_SHARES=1`), `packages-driver.txt`
(**empty on purpose** — device pins now flow from driver profiles
below; this file stays as the manual emergency lever). The APK signing
key the aarch64 indexes need (2025 `616ae350`) is vendored under
`keys/`; the builder also copies the container's own keys.

## Driver profiles (`image/driver-profiles/`)

Device support is data (#98, spec § Appliance image → Driver
profiles). `image/driver-profiles/enabled.txt` names the profiles the
release ships — **empty today**, and that is the honest build. Each
enabled profile is validated and rendered by
`go run ./cmd/driverprofiles` (`internal/driverprofiles`, schema in
`image/driver-profiles/schema.md`) into `stage/driver/`: pins, host
config files, sidecar overlays and per-profile `.info` oracles.
`mkimage.sh`, `provision.sh` and the harness consume only that
render; nothing in the pipeline names a device.
`DOCSCAN_DRIVER_PROFILES=slug,slug` overrides the enabled set for dev
builds and harness probes (that is how the synthetic
`driverless-stub` exercises the whole path without hardware).
Sidecar profiles pin the shared template rootfs
(`image/driver-profiles/_sidecar/build.sh`) by digest; the image
build refuses a mismatch.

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
through a real filesystem. The network-control contract is checked twice:
the static layer asserts `/usr/bin/nmcli`, `/usr/sbin/wpa_supplicant`,
NM's versioned Wi-Fi plugin path and `/etc/sudoers.d/docscan`
(`0440`, `0:0`) through `debugfs`; the live layer re-reads the same files
on the mounted rootfs and greps the sudoers rule for `nmcli`, so a rule
that ships without the contract fails here. The live layer then
proves the **driver-profile render against the image** (#98): the
exact render the builder consumed (`build.sh` persists it as
`dist/image/driver-oracle`), staged as the oracle, and every profile
must appear in the image with identical `.info` bytes, its pins in
apk world, its files on disk, and sidecar overlays plus
digest-named rootfs byte-true. An empty render must produce an empty
image — no profiles, no sidecar service.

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
in qemu). The same boot runs the **priv-smoke**: as `docscan`,
`sudo -n /usr/bin/nmcli -t radio wifi` must exit 0 — the whole #69 chain,
unprivileged user → the sudoers rule → NetworkManager answering, on a
real boot. QEMU has no wlan, so a clean `disabled` is a pass: the path is
under test, not the radio state. `assert_report` fails the tier on a
missing or failed `priv-smoke` line.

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
