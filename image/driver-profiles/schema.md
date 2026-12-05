# Driver profile schema (issue #98)

Device support is **data, not architecture**: one directory per
supported scanner under `image/driver-profiles/<slug>/`, consumed by
`internal/driverprofiles` (the ONE reader — validator, renderer,
fixture prover) and reaching the builder only as rendered staging. The
builder, the provisioning script and the harness contain no
device-specific code; adding a scanner is adding a directory and one
line in `enabled.txt`.

Spec anchor: § Appliance image → Scanner drivers on arm64 (the sidecar
route), § Scanner (capability floor vocabulary), § Limitations (no
SDKs — vendor bytes are runtime chroot artifacts).

## Files of a profile

```
image/driver-profiles/<slug>/
  profile.yaml            this schema (strict YAML: unknown keys FAIL)
  testdata/scanimage-L.txt   captured `scanimage -L` proving discovery
  testdata/scanimage-A.txt   captured `scanimage -A -d <dev>` proving the floor
  files/…                 host config (net.conf, udev rules) referenced by config:
  vendor/….deb            vendor package bytes (sidecar route only)
```

`<slug>`: `^[a-z0-9][a-z0-9-]{0,40}$`, must equal the directory name.

## profile.yaml

```yaml
slug: ads1200                    # optional; must equal the directory
route: sidecar                   # driverless | native | sidecar | unsupported

match:                           # alternatives: ANY identifies the device
  usb: ["04f9:b25a"]             # lowercase USB vvvv:pppp
  backend: brscan5-token         # in-tree/vendor backend name (native requires it)
  uri_pattern: "net:localhost"   # substring of the discovered device URI

apk:                             # pins contributed to the image (packages.txt grammar)
  - qemu-x86_64=8.2.0-r6         # Alpine 3.22 names (verified via pkgs.alpinelinux.org):
  - qemu-openrc=1.0-r0           #   ships /etc/init.d/qemu-binfmt
  - sane-backend-net=1.4.0-r0    #   the host's SANE `net:` frontend
  # versions above are the SHAPE; #78 pins the real ones.

config:                          # host files, installed verbatim
  - src: files/net.conf          # must exist in the profile directory
    dst: /etc/sane.d/net.conf    # allowed trees: /etc/sane.d/, /etc/udev/rules.d/,
                                 # /etc/conf.d/, /var/lib/docscan/ (clean path, no traversal)

sidecar:                         # REQUIRED iff route: sidecar, forbidden otherwise
  template: _sidecar             # the one shared template (see _sidecar/README.md)
  rootfs_sha256: "<64 hex>"      # the template digest this profile pins
  vendor_deb: vendor/brscan5.deb # runtime bytes; never in the app build
  dll_conf_line: brother5        # → chroot /etc/sane.d/dll.d/<slug>.conf
  files: [files/brscan5.conf]    # → chroot /etc/sane.d/<backend>.conf

capability_floor:                # what § Scanner may promise for this device
  feeder: true                   # must be visible in the -A fixture
  duplex: manual                 # none | manual | auto (auto requires proof)
  sizes: [A4, Letter]            # each must appear in the -A page-size values

fixtures:
  list: testdata/scanimage-L.txt # discovery proof (parsed by internal/scan)
  caps: testdata/scanimage-A.txt # floor proof   (parsed by internal/scan)
```

## Rules the validator enforces (all errors fail the build)

1. Strict YAML — an unknown key is a typo that would silently drop a
   requirement; it is rejected.
2. `route` is one of the four; `native` requires `match.backend`;
   `sidecar` requires the `sidecar:` block and vice versa.
3. Every `apk` entry is `name=version`; two enabled profiles pinning
   one package to different versions is refused (the build never
   arbitrates).
4. `config.src` exists inside the profile directory (no escaping it);
   `config.dst` is absolute, clean, inside an allowed tree; two
   profiles writing different bytes to one dst is refused.
5. `sidecar.rootfs_sha256` is 64 lowercase hex — the digest of the
   shared template rootfs, verified byte-for-byte by `image/build.sh`
   when staging and by L1 against the image.
6. Fixtures are required and must PROVE the claims: parsed by the
   app's own `internal/scan` parsers (`ParseDevices`,
   `ParseCapabilities`) — a -L that discovers nothing or a floor the
   -A doesn't show is a rejected profile, not a shipping bug.
7. `enabled.txt` names real directories, no duplicates; an empty
   enabled set is the honest default build.

## The pipeline (who consumes what)

```
enabled.txt + profiles/            human + probe.sh territory
        │  go run ./cmd/driverprofiles render
        ▼
stage/driver/                      THE contract into the builder
  pins.txt                         → mkimage.sh: appended to apk pins
  files/**                         → mkimage.sh: copied to $ROOT/
  sidecar-slugs.txt                → provision.sh: enable docscan-sidecar
  sidecar/overlays/<slug>.tar      → /opt/docscan/sidecar/overlays/
  profiles/<slug>.info             → /etc/docscan/driver-profiles/ (flat, beside
                                     sidecar-slugs.txt; the L1 oracle)
  manifest.txt                     → MANIFEST.txt block
```

`image/build.sh` additionally resolves each sidecar profile's pinned
rootfs (`dist/sidecar/sidecar-rootfs-<sha>.tar.gz`, building it via
`_sidecar/build.sh` if absent) and refuses a digest mismatch.

## Adding a scanner (the whole procedure)

1. `image/driver-profiles/probe.sh <slug>` on a host that can see the
   device — captures the fixtures and writes a draft profile
   (`route: unsupported` until classified; driverless is tried first).
2. Fill in `match`, `apk` pins, `config`, `sidecar` as the route needs.
3. `go run ./cmd/driverprofiles validate -dir image/driver-profiles -profiles <slug>`
   until green.
4. Add the slug to `enabled.txt`. Rebuild the image; L1 proves the
   render against the bytes. Zero pipeline code touched.
