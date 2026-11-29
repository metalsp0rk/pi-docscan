# pi-docscan

`docscan` turns a small touchscreen (reference: 7-inch 800×480 Raspberry Pi
display) into a scanner front panel. Pick a destination, a paper profile, one
side or both, one page or a stack — press Scan. The program drives `scanimage`,
optionally deskews, sharpens, and adds a text layer via `tesseract`, and sends
one PDF per job to paperless-ngx or a file destination. A failed upload stays
on the device and retries; no rescan.

## Status

Design phase. The [specification](docs/specification.md) is the v1 contract;
no application code yet.

## Specification

The full product and technical contract lives in
[`docs/specification.md`](docs/specification.md). When implementation and the
spec disagree, the spec is amended by PR — not quietly diverged from.

## Planning

All planning happens in [GitHub issues](https://github.com/metalsp0rk/pi-docscan/issues):
one issue per unit of work, ordered by milestones (M0 — Foundation through
M4 — Appliance & quality), filtered by area labels. If something needs to be
done, it is an issue.

## Planned layout

See the spec's [Code shape](docs/specification.md#code-shape) section. In
short: `cmd/docscan`, `internal/{app,ui,scan,process,ocr,dest,config,jobs,spool}`,
`init/{systemd,openrc}`. The UI package (`internal/ui`) is the only package
allowed to import Gio or use cgo.

## License

MIT — see [LICENSE](LICENSE).
