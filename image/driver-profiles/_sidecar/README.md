# `_sidecar` — the shared x86 sidecar template (issue #98)

One template, many devices. The template is every part of the
`net:`-fronted amd64 chroot path that is NOT device-specific (spec
§ Appliance image → Scanner drivers on arm64). **Profiles contribute
overlays and pins; nothing in this directory ever names a scanner.**

## What is here

| path | role |
|---|---|
| `build.sh` | builds the digest-pinned amd64 Debian bookworm rootfs running `saned` (one-shot debootstrap in an amd64 container — build-tool containers are precedent; the appliance itself runs no containers) → `dist/sidecar/sidecar-rootfs-<sha256>.tar.gz` |
| `service/docscan-sidecar` | the ONE OpenRC service: assembles one chroot per enabled sidecar slug, bind-mounts `/dev/bus/usb`, runs `saned` under qemu user-mode emulation on loopback:6566 |
| `service/docscan-sidecar.confd` | its knobs (defaults = the image layout; devices never edit) |

## How a profile uses the template

A profile with `route: sidecar` contributes ONLY (`profile.yaml`,
schema in [`../schema.md`](../schema.md)):

- `apk:` — the host pins the emulation + net frontend need, Alpine
  3.22 names: `qemu-x86_64` (the emulator), `qemu-openrc` (ships the
  `qemu-binfmt` service), `sane-backend-net` (the host `net:` frontend
  — installed explicitly; the metapackage's auto-dependency on it is
  not relied upon).
- `config:` — the host's `/etc/sane.d/net.conf` naming the sidecar
  endpoint (localhost), plus any udev rule the device needs.
- `sidecar:` — the pinned template digest (`rootfs_sha256` from
  `build.sh`'s output line), the vendor package bytes (`vendor_deb`),
  one `dll_conf_line` (the backend name, e.g. brscan5's `brother5`),
  and the backend's own `/etc/sane.d/<backend>.conf` files.

## Overlay contract (render → image → service)

`internal/driverprofiles` renders each sidecar profile to
`sidecar/overlays/<slug>.tar` with exactly:

```
opt/driver/vendor.deb        # extracted with `dpkg-deb -x` (no maintainer
                             # scripts run — registration is the next two entries)
opt/driver/dll.conf.line     # → /etc/sane.d/dll.d/<slug>.conf (non-destructive)
opt/driver/etc/sane.d/…      # → /etc/sane.d/… backend configs
opt/driver/meta              # slug + rootfs digest (provenance)
```

The service extracts the pinned rootfs to
`/var/lib/docscan/sidecar/<slug>/` (data partition, survives
re-image), replays the overlay, stamps `.assembled` with the overlay
digest, and re-assembles only when it changes.

## Security notes (each one is a spec line, not a nice-to-have)

- **Loopback only.** The service writes the chroot's `saned.conf` to
  `127.0.0.1`/`::1` (sane-net(5) host ACL). Nothing else on the LAN
  can reach the scanner's emulated daemon.
- **USB stays the kernel's business.** `/dev/bus/usb` is bind-mounted
  as-is; device permissions decide who opens the scanner. The
  `docscan` user is already in `scanner` (§ Accounts and paths) — the
  sidecar adds no setuid, no broader group (§ Security).
- **Vendor bytes are runtime artifacts.** The vendor `.deb` lives in
  the profile directory and lands only inside the chroot; it never
  enters the app's build (§ Limitations: SANE backends, never SDKs).
- **The digest is the pin.** `image/build.sh` refuses to stage a
  rootfs whose sha256 is not exactly what the profile pins; L1
  re-checks the staged bytes against the in-image `.info`.

## Known-unverified (flagged honestly, revisit on hardware, #78)

- Whether Alpine's `sane` umbrella already ships the `sane-port
  6566/tcp` `/etc/services` entry (the service's `saned -a saned`
  relies on it; explicit-port fallback if hardware says otherwise).
- Whether the specific vendor `.deb`'s postinst scripts matter beyond
  the dll.d registration (we skip maintainer scripts by design;
  #78's proof either stands this or amends the overlay contract).
