# pi-docscan

`docscan` turns a small touchscreen (reference: 7-inch 800×480 Raspberry Pi
display) into a scanner front panel. Pick a page size, one side or both, one
page or a stack — destination lives one button away — press Scan. The program
drives `scanimage`,
optionally deskews, sharpens, and adds a text layer via `tesseract`, and sends
one PDF per job to paperless-ngx or a file destination. A failed upload stays
on the device and retries; no rescan.

## Status

The core is implemented and merged: config loading and startup checks, scanner
discovery and capture, OCR, deskew/sharpen/PDF assembly, the job queue and
spool with retry backoff, and all three destination types (paperless-ngx API,
plain path, SFTP). The 800×480 Gio panel, the appliance service/install
scripts, and the hardened build matrix are the remaining milestones — see
the [issue tracker](https://github.com/metalsp0rk/pi-docscan/issues) for
what is open.

## Running from source

```
go build -o /tmp/docscan ./cmd/docscan
/tmp/docscan -config docscan.yaml -fullscreen=false -fonts fonts
```

- `-config` (or `$DOCSCAN_CONFIG`) picks the YAML; with neither it uses
  `/etc/docscan/config.yaml`, then `./docscan.yaml` for development.
- `-fonts` points at the directory holding `DejaVuSans.ttf`;
  the loader also checks the config file's directory and
  `/usr/share/docscan/fonts`. A missing panel font is a startup error.
- `-fullscreen=false` opens an ordinary window on a Wayland or X11 session;
  the appliance itself runs fullscreen under cage (the default).
- `SIGTERM`/Ctrl-C closes the window and exits cleanly.
- `--once` runs one job headless — the integration hook (spec § Code
  shape): `-images <dir>` feeds PNG/JPG pages (name order) through the
  real controller, spool, pipeline, and destination; with no `-images` it
  generates one blank letter page. Exit codes: `0` sent, `1` usage or
  startup, `2` job failed, `3` retryable failure — the job stays queued
  on disk, `4` interrupted.

## Build and package

The v1 acceptance matrix is four binaries: glibc and musl, each for
amd64 and arm64 (spec § Build and install — Gio links the distro libc, so
Alpine and Ubuntu are two builds). `make` drives it in containers so any
dev box produces the same bytes CI does:

```
make test       # the CI gates, locally
make matrix     # dist/bin/docscan-{amd64,arm64}-{glibc,musl}
make package    # + tarballs with init scripts, sample config, font; SHA256SUMS
```

Docker (with qemu for arm64: `docker run --privileged --rm
tonistiigi/binfmt --install arm64`) is the only extra requirement; it is a
build tool — nothing ships a container image. musl builds are Wayland-only
(`-tags nox11`): Alpine has no x11-xcb dev package, and the appliance is
Wayland under cage. Distro runtime packages (never vendored): `cage`,
`seatd`, Wayland/Mesa GLES, `sane-backends`; optional `tesseract` +
language data, `cifs-utils`/`nfs-utils`.

## Appliance image

`image/build.sh` turns a release tarball into the SD-card image
(spec § Appliance image): Alpine aarch64 with pinned packages, the
tarball's files at the spec paths, boot FAT + ext4 root, a single
idempotent provisioning script, and a build-time grep that refuses to
emit secret-shaped strings. `PROFILE=dev` adds sshd with a
build-log-only password; release ships none. Boot proof is the QEMU
ladder (#80) and the SD runbook (#81) — see `image/README.md`.

## Running as an appliance service

`init/` holds the service files (spec § Display and service): a systemd
unit, an OpenRC script + conf.d file, and the optional share-mount helpers.
In short:

1. Create the `docscan` user and group; add it to the seatd group **plus**
   `video input render scanner` — confirm the seatd group's name from your
   distro's seatd package rather than guessing udev rules.
2. Install the runtime packages: `cage`, `seatd`, Wayland/Mesa GLES,
   `sane-backends` (for `scanimage`), optionally `tesseract`,
   `cifs-utils`/`nfs-utils`.
3. Put the binary at `/usr/bin/docscan`, config at
   `/etc/docscan/config.yaml` (0640 root:docscan), secrets at
   `/etc/docscan/environment` (0600 docscan-owned, names referenced by the
   YAML), fonts at `/usr/share/docscan/fonts`.
4. Boot to multi-user with **no display manager** — DRM has one master and
   cage needs it. Enable seatd, then the panel:
   `systemctl enable --now seatd docscan`, or
   `rc-update add seatd default && rc-update add docscan default`.
5. Optional: if a `path` destination lives on a share this host mounts,
   copy `init/fstab.docscan.example` to `/etc/docscan/fstab.docscan` and
   enable `docscan-mount`. Shares already in `/etc/fstab` need no helper.
   Until the share is really mounted, its jobs queue ("Saved on this
   device. It will send when it can.") — the destination refuses to write
   when its configured root is not a mountpoint, so an unmounted share can
   never fill the local disk; `require_mount: false` opts out for bind
   mounts.

The panel never runs as root: the service drops to `docscan` before cage
opens the display. On stop it cancels the scanner and leaves any in-flight
upload queued for the next start.

## Wi-Fi from the panel

`config.yaml` opts the panel into a Settings **Network** section (spec
§ Settings → Network, issue #69):

```yaml
network:
  control: true   # show the section (default false)
  sudo: true      # run nmcli via `sudo -n` (default false; the appliance value)
```

On the appliance image that is the whole setup: provisioning installs the
narrow sudoers rule (`/etc/sudoers.d/docscan`, `visudo`-validated, mode
`0440`) that lets the `docscan` service account run **exactly** the
`nmcli` commands the section issues — nothing wider (`image/README.md` keeps
the full contract). Everywhere else, `sudo: false` simply asks
NetworkManager directly as the running user, and omitting the section
means the panel never runs `nmcli` at all.

The section toggles the Wi-Fi radio, lists access points, and connects or
disconnects **connections NetworkManager already stores** — Wi-Fi
passwords live only in NM's own root-only storage and never pass through
docscan, a config file, or a process argument. The first secret for a
brand-new SSID therefore still needs an operator channel (`nmcli --ask`,
a keyfile, or SSH on a dev image); after that the panel is enough. If the
tools are missing the section says so honestly ("Network control is not
installed.") and everything else keeps working.

## Specification

The full product and technical contract lives in
[`docs/specification.md`](docs/specification.md). When implementation and the
spec disagree, the spec is amended by PR — not quietly diverged from.

## Planning

All planning happens in [GitHub issues](https://github.com/metalsp0rk/pi-docscan/issues):
one issue per unit of work, ordered by milestones (M0 — Foundation through
M4 — Appliance & quality), filtered by area labels. If something needs to be
done, it is an issue.

## Layout

See the spec's [Code shape](docs/specification.md#code-shape) section. In
short: `cmd/docscan`, `internal/{app,ui,scan,process,ocr,dest,config,jobs,spool}`,
`init/{systemd,openrc}`, `image/` (appliance image tooling, #79). The UI
package (`internal/ui`) is the only package allowed to import Gio or use
cgo.

## License

MIT — see [LICENSE](LICENSE).
