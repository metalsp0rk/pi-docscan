# pi-docscan

`docscan` turns a small touchscreen (reference: 7-inch 800×480 Raspberry Pi
display) into a scanner front panel. Pick a destination, a paper profile, one
side or both, one page or a stack — press Scan. The program drives `scanimage`,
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
- `-fonts` points at the directory holding `LiberationSans-Regular.ttf`;
  the loader also checks the config file's directory and
  `/usr/share/docscan/fonts`. A missing panel font is a startup error.
- `-fullscreen=false` opens an ordinary window on a Wayland or X11 session;
  the appliance itself runs fullscreen under cage (the default).
- `SIGTERM`/Ctrl-C closes the window and exits cleanly.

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
`init/{systemd,openrc}`. The UI package (`internal/ui`) is the only package
allowed to import Gio or use cgo.

## License

MIT — see [LICENSE](LICENSE).
