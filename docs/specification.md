# docscan specification

Status: design. No application code is implied by this document yet.

This is the product and technical contract for a touch scanner appliance. It is written for three readers: the person standing at the panel, the person who will maintain the Go code, and the person who will install it on Alpine or Ubuntu.

Visual design is intentionally not here. Screen structure, control size, and what a control means are fixed. Color, type, and decoration are not. Those get decided when the panel is in front of us.

## What it is

A single compiled program, `docscan`, that turns a small touchscreen into a scanner front panel. The person at the screen picks where the document is going, what kind of paper it is, whether to scan one side or both, and whether this is one sheet or a stack. They press Scan. The program drives the scanner, optionally straightens and sharpens the pages, optionally adds a text layer, and sends one PDF to paperless-ngx or to a file destination.

It is meant to boot onto a 7-inch touch panel and stay there. An 800×480 official Raspberry Pi display is the layout reference. Larger panels get the same screens, not a different product.

It does not replace the scanner's driver, an OCR engine, or a file server. `scanimage` scans. `tesseract` reads text. The kernel mounts SMB, NFS, and AFP shares. `docscan` is the panel and the job runner in front of those tools.

## Goals

- A scan can be finished with a few large targets and no keyboard.
- Both sides, a multi-page stack, and page size are choices about the document, not SANE options.
- Deskew, sharpen, and OCR can each be turned on or off. A missing tool disables only that stage.
- The same program runs on Alpine and Ubuntu, on 64-bit ARM and on x86-64, installed as a binary and an init script. No container.
- A failed upload does not force a rescan. The PDF stays on the device and is retried.

## Non-goals

- A general image editor, a desktop application, or a multi-user login screen.
- Implementing SANE backends, Tesseract, or SMB, NFS, or AFP clients.
- Replacing paperless-ngx's own OCR when the destination is paperless. Local OCR remains available, and defaults off for that destination.
- A web administration UI, a phone client, or printer support.
- Containers, or a browser used as the panel.

## Terms

Use these words in the interface, the config, and the code. Do not invent synonyms.

| Term | Means |
| --- | --- |
| Sheet | One piece of paper. |
| Side | One face of a sheet. |
| Page | One image in the output PDF. Usually one side. |
| Stack | The sheets currently in the feeder, or the sheets the person will place one by one. |
| Profile | A named paper and processing preset. This is how page size is chosen; the Ready screen presents it as the page sizes of the configured profiles. |
| Destination | Where the finished PDF is sent. |
| Job | One press of Scan through a finished PDF that was sent or queued. |
| Stage | One optional step between capture and send: deskew, sharpen, or OCR. |
| Spool | The on-disk copy of a job that has not been confirmed sent. |

## Decisions

These are the choices that would be expensive to reverse. Each one is here because a simpler reading of the requirements points somewhere else.

### Go, not C or Rust

The maintainer will write this code. Go is the language they can read and change. The earlier C proposal existed only because "gcc and musl" was misread as "must be compiled by GCC." The real requirement is that an install on Alpine and an install on Ubuntu both work.

A pure-Go binary with `CGO_ENABLED=0` already runs on both, because it links neither libc. That is the rule for every package except the UI.

### The panel is a Wayland client under cage

`docscan` does not talk to DRM itself, and it does not bring up X11. [cage](https://github.com/cage-kiosk/cage) is a single-application Wayland compositor: it owns the display, runs one program fullscreen, and has no desktop. It is packaged on Alpine and on Debian/Ubuntu. The init script starts cage, and cage starts `docscan`. Development still runs `docscan` as an ordinary window on a desktop Wayland or X11 session. cage is the appliance path, not a development dependency.

This is the trade we accepted by choosing Go. A toolkit that draws straight to the framebuffer would have forced C, or a Go UI stack that cannot stay cgo-free. cage is a distro package in the same way `scanimage` is.

### Gio is the UI toolkit, and the display build is not fully static

[Gio](https://gioui.org/) is the Go toolkit that can be a Wayland client with a small widget set, which matches a panel of large buttons. Its Linux backend is not cgo-free. The current install documentation requires a C compiler and development files for Wayland, xkbcommon, and GLES/EGL. Those libraries are built against the distro libc, so a binary linked on Ubuntu will not start on Alpine.

Consequence, stated plainly: the scan, process, and upload packages build with `CGO_ENABLED=0` and must not import Gio or any other cgo package. The final `docscan` binary is built twice per architecture, once against glibc and once against musl. Both builds run under cage. We do not pretend the linked Wayland and GLES libraries can be one static file for both libcs.

If a later Gio release can drive a Wayland `wl_shm` buffer with `CGO_ENABLED=0`, switch to that and drop the second build. Do not block the product on it.

### Do not reimplement scanimage or tesseract

SANE backends are plugins loaded at runtime. Linking them into this program would fight the portable-binary goal and would still fail on scanners whose backend we did not compile in. Tesseract needs language data and a large native library for the same reason. Both already have a stable command-line interface and are packaged on Alpine and Ubuntu.

`docscan` shells out. It never links libsane or libtesseract. Capability discovery is `scanimage -L` and `scanimage -A`. A scan is `scanimage` with options chosen from that discovery, not from a table of scanner models. OCR is `tesseract` asked for PDF output. Versions of those tools vary; the drivers parse the capability list and fail a stage with a clear error when a needed option is absent. They do not hardcode one vendor's option names as the only path.

### Deskew and sharpen stay in-process

They are small, they have no single standard tool we are obliged to preserve, and they must remain available when optional packages are not installed. Implement them in pure Go over the standard `image` package. An unsharp mask and a projection-profile deskew are enough. Do not shell out to ImageMagick for v1. If a page's skew cannot be measured confidently, leave the page unchanged and log that. Never rotate a page by a wild guess.

### YAML for settings, SQLite for jobs, environment for secrets

Project security practice is to take secrets from the environment. That still holds. Everything else an operator edits by hand is YAML, because an appliance is usually provisioned by dropping a file, and because the panel should not be the only way to fix a hostname.

SQLite holds the job queue, retry state, and history. It is operational state, not configuration. Use a cgo-free driver (`modernc.org/sqlite` unless a maintained replacement is chosen at implementation time) so the database does not add a second libc build. The UI build may use cgo because of Gio; the jobs package itself must still build and test with `CGO_ENABLED=0`.

SMB, NFS, and AFP are not implemented. They are directories. The operator mounts them, with fstab or with the mount helper this repository ships. SFTP is implemented in-process, because `golang.org/x/crypto/ssh` and `github.com/pkg/sftp` are pure Go and do not need a kernel mount. "SSH" in the destination list means SFTP over SSH. The program does not open a shell on the remote host.

### One PDF per job

Every successful job produces one PDF, one output page per scanned side, in reading order. Image files are intermediate spool data, not what gets uploaded. paperless-ngx and a file share then receive the same kind of object.

### Local OCR defaults to auto

`auto` means: off when the selected destination is paperless-ngx, on when the destination is a file or SFTP path and `tesseract` is installed. paperless reads the document again on ingest, so a local text layer is wasted time on a small board unless the operator turns it on. A file share has no such second pass, so the text layer has to be made here. A profile can force `on` or `off` and override `auto`.

## The panel

Designed for 800×480, touched with a finger. Every tappable control is at least 64×64 pixels. The Scan and Send controls are larger than that. There is no hover, no right-click, and no gesture the person has to know. The primary text is short enough to read at arm's length.

Four screens. Settings is not a fifth mode in the scan path. It is a gear.
Panel visual patterns — spacing, tap surfaces, layout rules, pixel proof —
are recorded in `docs/design-standards.md`.

### Ready

This is the screen the device sits on. (The layout refresh here is issue #52; the profile became the first-class knob in issue #67: destination on its own screen, everything lifted above a docked status strip.)

- Profile: one button naming the active profile. It opens a dropdown
  that pops over the main display: a vertically scrolling list of every
  profile — YAML and panel-created alike — scroll arrows, an ✕ that
  closes without applying (the previous choice stands), and a ✓ that
  commits. Tapping a row only highlights it; nothing changes until ✓.
  The profile is the config unit (it carries mode and resolution);
  selecting by identity, not by size, is the point.
- A Destination button naming the current destination, beside Settings. With more than one destination it opens a dedicated destination screen (current highlighted, Back to Ready). With one, it shows the name and does not pretend there is a choice.
- Sides: `One side` or `Both sides`. Always available. Hardware duplex is an optimization, not a requirement. See Scanner.
- Pages: `One page` or `Whole stack`.
- A queue count, only when at least one job is waiting to send. Tap to retry or discard.
- One Scan button. It is disabled — muted, drained, and refused by the
  controller, not just greyed by the view — when no scanner is
  available, and the status box then reads
  "Scanner not ready — configure in Settings." While a scan runs it is a red **Abort** (see Working); while sending it is an inert `Sending…` — a send cannot be cancelled, so the panel never offers an abort that cannot abort.
- Docked at the very bottom: a progress bar and a status message box. While busy the bar advances per landed page (the panel speaks in pages, not driver percentages) and the box carries the work sentence ("Scanning… 3 pages", "Sending…"). At rest the box carries the current selection ("Ready: Letter → Share") or the one-line reason/error.

The deskew/sharpen/text stage marks are not on Ready: they only navigated to Settings, and Settings remains where stages are edited.

If only one destination exists, show the name and do not pretend there is a choice.

### Working

Working is the Ready shell while a job runs: the choices render disabled, Scan is the red Abort, and the bottom strip shows the progress bar and the work sentence. When the device needs a person, replace this with a single prompt and a single confirmation:

- Flatbed, both sides: "Turn this sheet over." Then Ready.
- Flatbed, whole stack: after each sheet, "Add another sheet" or Done.
- Feeder, both sides, no hardware duplex: "Turn the stack over, keep the same order, and put it back." Then Ready.
- Feeder empty at the start of Whole stack: "Put the pages in the feeder."

Abort (the Scan button while busy) stops the current `scanimage` process, keeps any pages already accepted, and goes to Check if at least one page exists. Otherwise it returns to Ready and leaves no job.

### Check

The only review step. Thumbnails in order. Remove a page. Add another sheet, which returns to Working for one sheet and comes back here. Send, or discard the job.

No filename field, no tag picker, and no keyboard. The title is generated. Metadata beyond the destination's defaults is configuration, not a per-scan interview.

### Sent

One line: sent, or saved and waiting. Then return to Ready after a few seconds (`ui.return_home_after`, default 5s). A failure that will be retried uses the queue mark on Ready, not a new mode. A failure that will not be retried (authentication, permission, rejected file) stays on Sent until the person taps Ready, and the reason is one sentence. No stack traces, no URLs with tokens, no response bodies.

### Settings

Reachable from the gear on Ready. It may use a keyboard later. v1 does not need one for scanning, and free-text setup is the YAML file, edited over SSH or another channel the operator already has.

Settings is a hierarchical menu (issue #94, replacing the tab strip of
issue #58). Opening it shows a **root item list** — one full-width row
per section, in this order: Device, Capture, Pipeline, Destinations,
Network, Profiles, Log. The Network row exists only when
`network.control` is on (issue #69), and rows are identified by their
section, never by position, so a growing list never shifts a tap
sideways. Tapping a row opens that section as its own full page; a
section's content and popups behave as one screen.

**Back is three-level**: while a popup is open it belongs to the popup
(the #67 modality) and Back does nothing else; on a section page — or a
section's sub-menu — Back returns to the root item list; on the list,
Back leaves Settings. The gear always reopens at the root list; nav
depth never hides behind a reopen.

**Capture** (issue #68, the old "Settings of PROFILE_NAME" pane, now its
own section): pick which profile to configure, then set its page size, mode
and resolution with dropdown popups (the #67 component: pending until
✓, ✕ keeps the previous choice). The options come from the connected
device's **stored capabilities** — captured during discovery and re-scan
into the device object, the panel's only window onto the hardware. A
device that cannot feed A4 does not offer A4; a 600-dpi device does not
offer 1200; the profile's own values always stay offered. Where
capabilities are unknown the config short lists stand, and the card
says so in one line. Apply is the same gate the old editor used: values
the panel has no words or geometry for are refused whatever the driver
claims. A **Source** dropdown appears when the device reports its
sources: "Auto" (the matrix) or one of the device's own names — the
pin the driver enforces (§ Scanner). Update lives on Profiles.

**Device.** The connected scanner's name (or "None") with an honest
status: **Ready**, **Not ready**, or **Error**. "None" is never
**Ready**: a scanner without a device name is Not ready, whatever the
probe reported. Below, the detected and configured devices; tap selects
one. **Retry** re-probes the current
choice, **Re-scan** re-enumerates devices, and **Service restart**
restarts `scanner.services` (an honest sentence when none are
configured). The section reads an in-memory device list the scan subsystem
feeds asynchronously (once at startup, then on Re-scan); while a probe
runs the list is empty and a spinner says "Searching for devices…" —
the panel never waits on hardware.

**Pipeline.** One padded row per stage — Deskew, Sharpen, Text
recognition — with an on/off toggle and an **Options** button opening
that stage's sub-menu (Back returns to this section). Edits land on the
profile Ready is scanning with, and the card says so. OCR's sub-menu
picks Auto/On/Off. Deskew's offers the ± **search range** and Sharpen's
the **strength** (issue #60), both as dropdown popups over the same
vocabulary as `pipeline.deskew_angle_range` /
`pipeline.sharpen_strength` (§ Processing); these are machine-wide,
apply to the next scan, and the sub-menu says plainly that a restart
restores the config value. A stage with nothing real to configure
still says so instead of inventing knobs.

**Destinations.** Tap selects the destination; **Test** answers "does
the host respond" (required for paperless and SFTP; a path has no host
to answer); **Make default** sets what a fresh boot pre-selects.

**Network** (issue #69; the section exists only when `network.control` is on,
§ Configuration). Three cards, the Device section's async discipline point for
point: layout reads a cached snapshot, every `nmcli` read or change runs
as an async request with the controls muted-and-drained and a spinner —
"Searching for networks…" while the first read runs. **Wi-Fi**: On/Off
chips flip the radio ("Turning Wi-Fi on…", "Turning Wi-Fi off…").
**Connection**: exactly one honest line, in this precedence —
"Network control is not installed.", "Network control is not allowed from
the panel.", "The network service is not running.", "No wireless adapter
was found.", "Wi-Fi is off.", "Connected to ⟨name⟩.", "Not connected." —
plus **Disconnect** while connected. **Networks**: one row per
**network** — the strongest-signal access point represents its SSID
(connected marks carry over from any of its access points), hidden
networks keep their own row per access point, and the list is ordered
strongest signal first ("Hidden network" for a hidden SSID) with signal,
security, and a `connected`/`saved` mark; **Rescan** and tap-to-select;
**Connect** acts on the selection. The two actions ride the top of the list, above it —
never below, where a long list would bury them — and **Connect** is the
section's primary action. Only a **saved** row selects: tapping a
network with no stored secret says "That network needs a password. Set
it over SSH." and leaves Connect drained — the panel never asks for,
stores, or passes a password (§ Security), and the on-screen keyboard
stays off this section. Connections are addressed by their
NetworkManager UUID, which the panel never displays.

**Profiles.** A scrollable list (tap selects; the active profile is
marked) with **New**, **Rename**, **Delete**, **Apply**, **Update**. New
opens the **on-screen keyboard** (issue #59 — the appliance has no
physical one): tap in a name, ✓ creates the panel profile copying the
current settings, ✕ creates nothing; names are trimmed and capped at 40
runes and may repeat (IDs are the keys). **Rename** re-opens the
keyboard prefilled with the current name and renames in place; a YAML
profile keeps the rename for the session until Update. Delete asks for
confirmation first, and a deleted YAML profile stays deleted via a
tombstone; Apply activates the selection; Update saves the current
settings into it so they survive restart.
The device object behind the Device and Capture sections holds, per
discovered device, its name and — when `scanimage -A` answered — its
sources, modes, resolutions and page sizes. Nothing in the panel asks
the driver directly (design standards: layout never blocks; hardware
only through the device object).

Panel-managed profiles and explicit Updates live in the state database
and overlay the YAML list; the YAML file itself is never written by the
panel. Panel profiles persist every edit; a YAML profile keeps edits for
the session until Update. The last profile cannot be deleted.

**Log.** The service's own lines — job transitions, destination
results, device probes, stage notes — newest first, read from a
fixed-size in-memory ring (issue #66). The ring is fed ONLY by the
logging sink (§ Logging); the section is a viewer and cannot feed itself:
a rendered line is not an event, and anything emitted from the log
view's own path carries the reserved `ui.log:` category, which the
sink keeps out of the ring (the journal still records it). **Show**
sets the verbosity floor — Normal hides debug lines, Debug shows them
— as a dropdown popup; **Clear** empties the in-memory window (the
journal on disk keeps everything, and the section says so); paging uses
page buttons, never a drag claim, so taps stay alive on touch. When
the caps had to drop lines the section reports the count honestly. The
Log section belongs to Settings and never appears on Ready, Working, or
Check.

The queue lives on Ready (badge → sheet with retry/discard), not in
Settings.

Creating a destination or a password stays a YAML change. Profile names
are typed on the on-screen keyboard (§ Settings → Profiles: New and
Rename); it belongs to Settings and must never leak onto Ready,
Working, or Check.

## How a scan runs

The controller that decides which screen is showing, and what Scan means, is ordinary Go with no Gio imports. The UI renders that state and sends events back. This split is what makes the scan flow testable on a machine with no panel and no scanner.

```
Ready --Scan--> Working --pages--> Check --Send--> Uploading --> Sent --> Ready
                   |                  |
                   Cancel             Discard
                   |                  |
                   Check or Ready     Ready
```

A job moves through these states, stored in SQLite before each transition that would matter after a power loss:

`captured` → `processing` → `ready` → `uploading` → `uploaded`

`queued` replaces `uploading` when the destination cannot be reached and the error is retryable. `failed` is terminal for errors that a retry will not fix. `discarded` is the person's choice.

Capture writes images into the spool first, then processing reads them. A crash during a scan loses at most the page that was in flight. Pages already in the spool are still a job.

### Pipeline

Stages run in this order. A stage that is off is not called. A stage whose tool is missing is skipped, the job continues, and Check shows which stage did not run.

1. Capture, via `scanimage`. Not optional. If it cannot run, Scan is disabled.
2. Deskew, in-process, per page.
3. Sharpen, in-process, per page.
4. Assemble one PDF.
5. OCR, via `tesseract`, on the assembled PDF or on the page images if the installed `tesseract` cannot accept the PDF. The output of this stage replaces the PDF when it succeeds. If it fails, keep the image PDF and mark the stage skipped. Do not fail the job.
6. Upload.

Deskew before sharpen, because sharpening a skewed page makes the skew more expensive to measure and does not help the reader. OCR last, so the text layer matches the pages that will actually be sent.

Each stage implements a small interface. The pipeline is a list of stages selected from the profile. Adding a stage later must not require editing the screen code.

```go
type Stage interface {
    Name() string
    Available() bool
    Apply(ctx context.Context, in PageSet) (PageSet, error)
}
```

`Available` is false when the feature is toggled off or the external tool is absent. `Apply` is not called in that case. Capture is a different interface, because it talks to hardware and can pause for a prompt.

## Scanner

The scanner driver has two jobs: describe what the device can do, and perform a document-level request. Screens never see a SANE option name.

### Discovery

On startup, and when Settings asks for a rescan:

- `scanimage -L` lists devices. `scanner.device: auto` uses the only device, or the first, and Settings shows which. Zero devices disables Scan.
- `scanimage -A -d <device>` is parsed into a capability set: sources, modes, resolutions, geometry units, whether a duplex source or duplex option exists, whether a feeder exists, whether a page-size option exists.
- The raw listing is cached in memory, not in SQLite. It is a property of the hardware currently plugged in.

Parsing must tolerate backends that spell the same idea differently (`ADF Duplex`, `Duplex`, `ADF Front`). Match on the discovered option list. If nothing looks like a feeder, the device is flatbed-only. If nothing looks like duplex, software duplex is used. Record the matched option names in the log at info level so a new scanner can be diagnosed without a code change.

### What the panel asked for, and what the driver does

| Panel | Device can | Driver does |
| --- | --- | --- |
| One side, one page | Flatbed or feeder | One scan of one side. Prefer the flatbed if both exist and the person did not choose Whole stack. |
| One side, whole stack | Feeder | Scan until the feeder is empty, or until `scanimage` exits for that reason. |
| One side, whole stack | Flatbed only | Prompt for each next sheet until Done. |
| Both sides | Hardware duplex | One invocation with the duplex source or option. Trust the device's page order. Do not interleave again. |
| Both sides | Feeder, no duplex | Scan all fronts. Prompt to turn the stack over, same order. Scan all backs. Interleave front i with back i. |
| Both sides | Flatbed only | For each sheet: front, prompt to turn that sheet over, back. Then the next sheet, if Whole stack. |

A profile may **pin the source** (issue #75): `source: "Flatbed"` (or
any name the device reports, learned from the Capture section). A pin
replaces the matrix above for the first pass, matched case-insensitively
and replayed in the device's own spelling; a pin the connected device
does not report is an honest failure at scan start — never a silent
fallback to the flatbed, because scanning the wrong glass loses the
page a person meant to feed. `"auto"`, empty, or absent keeps the
matrix. Duplex second passes follow the duplex rules unchanged.

ADF stack reversal is device-specific. `scanner.adf_reverses_stack` defaults to false. When true, the second pass is reversed before interleave. The prompt text does not change. Getting this wrong pairs the wrong sides, so it is a scanner setting, not a guess the driver makes from the brand name.

Blank backs are common with duplex. Skipping them is a profile option, `skip_blank_pages`, default false. A wrong skip throws away a faint page, so it is never inferred.

### Page size

A profile names a size. The driver converts the name to millimeters and applies it with whatever the backend actually offers, in this order: a discovered page-size option whose values include that name, otherwise geometry (`-x`, `-y`, and origin) in the unit `scanimage -A` reported. Named sizes:

| Name | Millimeters |
| --- | --- |
| letter | 215.9 × 279.4 |
| legal | 215.9 × 355.6 |
| a4 | 210 × 297 |
| a5 | 148 × 210 |
| receipt | 80 wide, length left to the feeder or the bed |
| auto | Full bed, or the backend's detect option if one exists |
| photo | 152.4 × 101.6 (6×4 in), unless the profile overrides `width_mm` and `height_mm` |
| card | 85.6 × 54.0 (business card, CR80/ID-1) |

The Settings short list and this table are the same set. A name in one that is not in the other is a bug (the short list once offered `id`, which existed nowhere else).

If the requested size is larger than the reported bed, Scan does not start. The profile row explains why. Do not clip silently.

Resolution and mode come from the profile (`color`, `gray`, `lineart`, and 200, 300, or 600). If the device does not offer that exact value, use the closest offered value and show it on the profile. Do not fail a scan because 300 was asked and the device offers 299.

Output of capture is one image file per page in the spool, PNG or the lossless format `scanimage` can write. The PDF is produced later so deskew and sharpen see pixels, not a compressed page.

### Timeouts and cancel

`scanner.timeout` (default 120s) bounds a single `scanimage` invocation that has produced no output. A long ADF run is not killed for being long. It is killed if the process stops making progress, or if the person taps Cancel. Cancel is `SIGTERM`, then `SIGKILL` after a short grace. Orphaned `scanimage` processes are a defect.

## Processing

### Deskew

Projection-profile deskew on a grayscale copy of the page. Search a small angle range (`pipeline.deskew_angle_range`, one of ±2, ±5, ±10 — the shipped default — or ±15 degrees, step 0.1, refined once around the best hit; the Pipeline section's Deskew options offer the same set). Rotate the original color page by the winning angle and fill the margins with white. If the confidence is below the implementation's recorded threshold, return the page unchanged. The threshold is a named constant with a comment that says how it was chosen, not a magic number scattered through the function.

### Sharpen

Unsharp mask with named parameters (issue #60): `pipeline.sharpen_strength`
— `gentle`, `default` (the shipped amount), or `strong` — mapped to the
driver's amount by one table shared with the panel. Defaults are mild:
enough to help a 300 dpi text page, not enough to halo a photo. Photo
profiles ship with sharpen off.

### PDF

One PDF per job. Pages are the processed images in order, at the profile's resolution, with a white background where rotation created corners. Use a pure-Go PDF writer. Pin it in `go.mod` and record why it was chosen in the commit that adds it. Do not shell out to a PDF tool for the no-OCR path.

When OCR runs, `tesseract` produces the text layer and its PDF replaces the image PDF only after the output is checked (non-empty, page count unchanged). A mismatch keeps the image PDF and skips OCR for that job.

Language is `ocr.language`, default `eng`. Additional language packs are an operator install, not something this program downloads.

### Titles and filenames

```
{date} {profile}
```

for the paperless title, and

```
{date}-{time}-{profile}-{job}.pdf
```

for file destinations. `{date}` is `YYYY-MM-DD` local time. `{time}` is `HHMMSS`. `{job}` is the first 8 hex characters of the job id. `{profile}` is the profile name sanitized to a single path segment.

Templates are in the destination (`title` for paperless, `path` for file and SFTP). Unknown placeholders are a config error at startup, not a surprise at upload time. `..`, absolute segments inside a relative template, and NUL are rejected. The resolved path must stay under the destination root.

## Destinations

A destination has a `name` and a `type`. The panel shows `name`. Exactly one destination is selected per job, copied onto the job when Scan is pressed, so a later config edit does not redirect a queued job.

### paperless

HTTP client in the standard library. Design target is paperless-ngx 3.5.1, API version 10. Re-read `{base}/api/schema/view/` before implementation if the server is newer. Do not send a version other than 10.

Every request:

```
Accept: application/json; version=10
Authorization: Token <token>
```

The token is `DOCSCAN_PAPERLESS_TOKEN`. The scheme is literally `Token`, one space, not `Bearer`. Do not send a session cookie or a CSRF header. Do not call `POST /api/token/` on boot. That endpoint is rate-limited (default 5 per minute) and fails closed when the account has MFA. The operator creates a token in the paperless profile UI and puts it in the environment file.

Upload:

```
POST {base_url}/api/documents/post_document/
Content-Type: multipart/form-data
```

`base_url` has no trailing slash. Every path does. The file part is named `document`. Optional parts, omitted when unset:

| Part | Value |
| --- | --- |
| `title` | Rendered title template. |
| `created` | `YYYY-MM-DD` local date of the scan. paperless keeps the date and drops the time. |
| `correspondent` | Integer id from config. |
| `document_type` | Integer id. |
| `storage_path` | Integer id. |
| `tags` | Repeated, once per integer id. Not a JSON array, not a comma-separated string. |
| `archive_serial_number` | Integer, only if configured. Range 0 through 4294967295. Uniqueness is paperless's problem later, not a reason to block the scan. |
| `custom_fields` | One part, JSON text. Either `[1,2]` or `{"1":"value"}`. Omit unless configured. |

Do not send `from_webui`.

Success is HTTP 200 and a JSON string, not an object:

```json
"550e8400-e29b-41d4-a716-446655440000"
```

That UUID means the consume task was queued. Store it on the job before doing anything else. A retry that already has a task id polls. It does not post again. Posting again is how a lost response becomes a duplicate document.

Poll:

```
GET {base_url}/api/tasks/?task_id={uuid}
```

Read `results[0].status`. Version 10 uses lowercase `pending`, `started`, `success`, `failure`, `revoked`. Stop on `success`, `failure`, or `revoked`.

- `success` with `result_data.document_id` is uploaded.
- `success` with only `result_data.reason` is not uploaded. Tell the person consumption stopped, and do not retry automatically.
- `failure` with `result_data.duplicate_of` means paperless rejected a duplicate (`PAPERLESS_CONSUMER_DELETE_DUPLICATES` is on). Tell the person it is already there. Do not retry.
- Any other `failure` or `revoked` is a failed job. Retry only if the message looks like a transient consumer error. When unsure, do not retry. A duplicate document is worse than a job that waits for the person.

HTTP behavior:

| Code | Meaning | Retry |
| --- | --- | --- |
| 200 | Task queued. Body is the UUID string. | Poll, do not post again. |
| 400 | Validation or rejected file type. | No. |
| 401 | Token missing or wrong. | No. |
| 403 | Authenticated, but not allowed to add documents. Body may be plain text, not JSON. | No. |
| 406 | `Accept` version was not 9 or 10. This program only sends 10, so this is a bug. | No. |
| 415 | Not a documented paperless file-type error. It means the body was not multipart. A bug. | No. |

Network timeout, connection reset, and 5xx are retryable. There is no documented upload size limit. A reverse proxy in front of paperless may impose one. If the upload fails for that reason, the job fails with "the server refused the file" and is not retried in a loop.

TLS certificates are verified. `tls_insecure: true` exists for a lab with a private certificate and must log a warning at startup. It is not the default.

The appliance user needs `documents.add_document` and `documents.view_paperlesstask`. Listing tags or correspondents for a future picker also needs the matching `documents.view_*` permission. v1 does not need that list, because ids are configured, not picked per scan. Acknowledging tasks is unnecessary and is not done.

A paperless consume directory is not a special destination type. Point a `path` destination at the mounted consume folder. That path cannot carry title, tags, or correspondent. Use the API destination when those matter. paperless only sees metadata on the API path.

### path

Write the PDF to a local directory. SMB, NFS, and AFP are this type after the operating system has mounted them. Write to a temporary name in the same directory, fsync, then rename into place, so a consumer never reads a partial file. The mount must already be present. If it is not, the job is queued, not failed, when the error is "no such device" or a timeout. Permission errors fail the job.

"The mount must already be present" is checked, not trusted: before writing, the static root of the `path` template (the text before its first placeholder) must be a mountpoint — a different device or filesystem id from its parent. An empty mountpoint would otherwise take `mkdir -p` at its word and land documents on internal storage. A root that fails the check queues the job like a down share. `require_mount: false` on the destination turns the check off, for a bind mount on purpose (a bind mount shares its filesystem's device id, so the check cannot tell it apart from an empty mountpoint).

### sftp

Pure-Go SSH. Host key verification is required against `known_hosts` (default `/etc/docscan/known_hosts`). No silent trust-on-first-use. Authentication is a private key (`key_path`) or a password from the environment. The environment variable is named on the destination (`password_env`, default `DOCSCAN_SFTP_PASSWORD`) so two SFTP destinations do not share a secret by accident. Passphrases use `passphrase_env` the same way.

Upload is write-temp, then rename, on the remote directory. The resolved path stays under the destination's remote root.

## Configuration

Default path `/etc/docscan/config.yaml`, mode `0640`, group `docscan`. Override with `--config` or `DOCSCAN_CONFIG`. The process validates the whole file before opening the panel. Invalid config is a startup error, printed to the log and, if the panel can come up, shown full screen with the file path and the field. Do not start half-configured and fail on the first scan.

Secrets are not in this file. A comment in the sample config says so.

```yaml
# /etc/docscan/config.yaml
# Tokens and passwords live in /etc/docscan/environment, not here.

display:
  width: 800
  height: 480

scanner:
  device: auto
  timeout: 120s
  adf_reverses_stack: false
  services: [saned]   # optional; what "Service restart" restarts (Device section)

pipeline:
  deskew: true
  sharpen: false
  ocr: auto          # off for paperless, on for file/sftp when tesseract exists
  ocr_language: eng
  skip_blank_pages: false
  deskew_angle_range: 10  # ± search degrees: 2, 5, 10 (default) or 15 (issue #60)
  sharpen_strength: default # gentle | default | strong (issue #60)

profiles:
  - name: Letter
    id: 3f1a2b3c-4d5e-4f60-8a71-92b3c4d5e6f7   # optional; a stable UUID key
    page_size: letter
    mode: gray
    resolution: 300
    # source: Flatbed   # optional pin (issue #75); "auto"/absent = the matrix decides
  - name: Receipt
    page_size: receipt
    mode: gray
    resolution: 300
    sharpen: false
    ocr: on

destinations:
  - name: Paperless
    type: paperless
    base_url: https://paperless.example
    tags: [4, 9]
    correspondent: 3
    document_type: 2
    title: "{date} {profile}"
  - name: Archive
    type: sftp
    host: files.example
    port: 22
    user: scans
    key_path: /etc/docscan/keys/archive
    password_env: DOCSCAN_SFTP_ARCHIVE_PASSWORD
    path: /incoming/{date}/{name}
    known_hosts: /etc/docscan/known_hosts
  - name: Share
    type: path
    path: /mnt/scans/{date}/{name}

spool:
  dir: /var/spool/docscan
  retain_after_success: 24h

ui:
  default_profile: Letter
  default_destination: Paperless
  return_home_after: 5s

state:
  db: /var/lib/docscan/state.db

# network:                  # optional; omitted = both false = no Network section
#   control: false          # on the appliance: true (issue #69)
#   sudo: false             # on the appliance: true — the narrow sudoers contract
```

`{name}` in a path template is the generated filename. A profile field overrides the matching `pipeline` default. Omitted fields inherit.

Profiles are keyed by a UUID (`profiles[].id`), and the name is for display
only: two profiles may share a name. A YAML profile without an id gets one
on load; once the panel Updates a profile, the assigned id is kept in the
state database so it stops moving. `scanner.services` lists the service
units (systemd or OpenRC) that the Device section's "Service restart"
restarts; empty (default) means the button honestly reports that nothing
is configured.

`network.control` (default false) shows the Settings **Network** section
(issue #69); `network.sudo` (default false) runs its `nmcli` commands via
`sudo -n`, which is how the appliance reaches NetworkManager under the
narrow sudoers rule (§ Appliance image → First boot). Omitted, the panel
never shells out to `nmcli` at all. Neither key ever takes a password:
Wi-Fi secrets live only in NetworkManager's own storage (§ Security).

Startup also checks, without failing the process unless noted:

| Check | If it fails |
| --- | --- |
| Config schema | Do not start. |
| State directory writable | Do not start. |
| Spool directory writable | Do not start. |
| `scanimage` on `PATH` | Start. Scan disabled. |
| A scanner device | Start. Scan disabled. |
| `tesseract` on `PATH` | Start. OCR toggles show unavailable. |
| `nmcli` — with `sudo` too when `network.sudo` — when `network.control` is on | Start. The Network section reports itself unavailable. |
| Destination host | Start. That destination can still be selected. Jobs queue. |

Environment file `/etc/docscan/environment`, mode `0600`, owner `docscan`:

```
DOCSCAN_PAPERLESS_TOKEN=...
DOCSCAN_SFTP_ARCHIVE_PASSWORD=...
```

Loaded by systemd `EnvironmentFile` and by the OpenRC conf. Never log the values, the file contents, or an HTTP header that contains them. Connection tests log the host and the result, not the credential.

## Jobs and spool

A job id is a UUID. The spool directory is `{spool.dir}/{job-id}/`:

```
pages/001.png
pages/002.png
document.pdf
meta.json
```

`meta.json` is a convenience copy. SQLite is the source of truth for state. On startup, a job whose files exist and whose state is `uploading` without a stored paperless task id goes back to `queued`. A job with a stored task id resumes polling.

Retry backoff for retryable errors: 30s, 2m, 10m, then every 30m. Cap is not a give-up. The queue mark stays until the person discards the job or it sends. Successful spool files are removed after `retain_after_success` (default 24h) so a recent send can be inspected. Failed and queued files are kept.

History keeps the last 100 jobs' metadata after the files are gone: time, profile, destination name, page count, final state. Not the PDF, and not the token.

## Display and service

### Seat

Use seatd on both Alpine and Ubuntu, with `LIBSEAT_BACKEND=seatd`. logind and elogind grant a seat to a logged-in user, which is a different setup on systemd and on OpenRC. seatd is the same shape on both. The `docscan` user is a member of the seatd group (often `seat`; confirm from the distro package rather than hardcoding a udev rule) and of `video`, `input`, `render`, and `scanner`.

No display manager. The DRM device has one master. If a desktop is already running, cage will not get the screen. The appliance image boots to multi-user, not to a graphical login.

cage's own manual: it runs one maximized application. `-s` allows switching virtual terminals, which an operator needs when the panel is wedged. The unit passes `-s`.

### systemd

`init/systemd/docscan.service`:

```
[Unit]
Description=Document scan panel
After=seatd.service network-online.target
Wants=seatd.service network-online.target

[Service]
Type=simple
User=docscan
Group=docscan
SupplementaryGroups=video input render scanner seat
Environment=LIBSEAT_BACKEND=seatd
EnvironmentFile=-/etc/docscan/environment
ExecStart=/usr/bin/cage -s -- /usr/bin/docscan
Restart=on-failure
RestartSec=2
TimeoutStopSec=30

[Install]
WantedBy=multi-user.target
```

`TimeoutStopSec` lets the current page land in the spool. On stop, the process cancels `scanimage`, flushes job state, and exits. It does not try to finish an upload during shutdown. That job is `queued` and resumes on the next start.

### OpenRC

`init/openrc/docscan` is an init script with the same order: seatd, then cage, then `docscan`. `init/openrc/docscan.confd` holds `command_args` and the environment file path. `supervisor=supervise-daemon` restarts the panel. The script does not assume systemd unit names.

### Mounts

`init/systemd/docscan-mount.service` and an OpenRC equivalent are optional oneshots that mount configured shares before the panel. They call the distro mount helpers (`mount -t cifs`, `mount -t nfs`). Credentials for CIFS come from a `credentials=` file mode `0600`, not from the YAML. AFP is the same idea only when the distro actually has a mount helper. The sample documents the command. It does not vendor an AFP client.

A share listed in fstab needs no helper. The `path` destination does not know which of these mounted it.

### Accounts and paths

| Path | Purpose | Mode |
| --- | --- | --- |
| `/usr/bin/docscan` | The binary. | `0755` |
| `/etc/docscan/config.yaml` | Settings. | `0640` root:docscan |
| `/etc/docscan/environment` | Secrets. | `0600` docscan:docscan |
| `/etc/docscan/known_hosts` | SFTP host keys. | `0644` |
| `/var/lib/docscan/state.db` | Queue and history. | `0600` docscan |
| `/var/spool/docscan/` | Page images and PDFs. | `0700` docscan |
| `/usr/share/docscan/config.example.yaml` | Sample, no secrets. | `0644` |

The service drops to `docscan` before cage opens the display. It does not run as root.

On the appliance image these paths live on a data filesystem that a
re-image leaves in place (§ Appliance image → Updates).

## Build and install

Supported targets for v1:

| GOOS | GOARCH | libc | Where it runs |
| --- | --- | --- | --- |
| linux | amd64 | glibc | Ubuntu and other glibc x86-64 |
| linux | arm64 | glibc | Ubuntu and Raspberry Pi OS 64-bit |
| linux | amd64 | musl | Alpine x86-64 |
| linux | arm64 | musl | Alpine aarch64 |

`linux/arm` (32-bit Pi) is best-effort. It is not a v1 acceptance target. The official 7-inch panel is used on boards that can run 64-bit.

The UI build sets `CC` to a gcc that matches the target libc (`musl-gcc`, or a cross gcc). `CGO_ENABLED=1` is allowed only in `cmd/docscan` and the UI package. `go test` on `internal/...` runs with `CGO_ENABLED=0`. A CI job fails if a non-UI package imports `gioui.org` or uses cgo.

Runtime packages, installed by the distro, not vendored:

| Package | Required | Role |
| --- | --- | --- |
| cage | yes | Fullscreen Wayland session. |
| seatd | yes | DRM and input seat without a desktop login. |
| wayland, mesa / GLES | yes | Gio's Linux backend. |
| sane-backends, which provides `scanimage` | yes, for scanning | Capture. |
| SANE `net:` frontend to a driver sidecar | no | Only on arm64 appliances, for a scanner whose vendor driver is x86-only (§ Appliance image). Still one `scanimage` to the app. |
| tesseract and language data | no | OCR stage. |
| NetworkManager: `networkmanager` plus its `openrc`, `cli` and `wifi` subpackages | yes, on the appliance image | The image's network manager, and what the panel's network control (#69) talks to through `nmcli`. The subpackages are not optional: the base package installs no `nmcli`, no Wi-Fi device plugin, and no init script. |
| wpa_supplicant, wireless-regdb | yes, on the appliance image | `nm-wifi-backend` — NM's only route to a wlan — and the regulatory database the Wi-Fi plugin needs. |
| sudo | yes, on the appliance image | Runs the panel's narrow `nmcli` argv set as root (§ Appliance image → First boot). The narrow sudoers rule, not polkit, is the enforcement this product ships (§ Security). |
| cifs-utils, nfs-utils | no | Only if a share destination is mounted by this host. |

No container image is built. No Dockerfile is added "for convenience." Packaging is a tarball of the binary plus the `init/` scripts, or a distro package later. The tarball is enough for v1.

Fonts: Gio needs to draw text. Ship one open font in the repository —
`fonts/DejaVuSans.ttf`, one face, its license bundled beside it — and
load it from disk next to the binary or from `/usr/share/docscan/fonts`.
Do not depend on fontconfig finding a suitable face. A missing font is a
startup error, not a fallback to an unreadable default. The shipped face
must cover every glyph the panel draws: Gio paints missing glyphs as
`.notdef` silently, so tests pin each runtime rune's presence in the
shipped font's cmap (issue #88), and image builds verify the installed
font byte-matches the repository copy (§ Appliance image → Contents).

## Appliance image

The product ships as an SD-card image for the Raspberry Pi 3B, 4, and
5 (§ Build and install stays the build matrix: the image consumes its
musl-arm64 tarball artifact, it is not a third build). One universal
image for all three boards — the board is picked by firmware/DTB at
boot; the artifact is named by app version and build profile, never
by board. SD cards are 16 GB or larger.

**Base.** Alpine aarch64 with OpenRC is the acceptance target: it
packages every runtime row above (cage, seatd, wayland/mesa,
sane-backends, tesseract and language data, mount helpers) plus
NetworkManager and Raspberry Pi boot firmware, and the OpenRC units
(§ Display and service) already speak its supervisor. Ubuntu
(systemd) is a documented fallback recipe, not a second pipeline for
v1. A distro package stays deferred (§ Deferred); the image consumes
the tarball, which does not change that.

**Contents.** The tarball's files at the § Accounts and paths
locations; the panel font at `/usr/share/docscan/fonts`, its installed
bytes verified against the repository copy at build time (issue #88);
the `init/openrc` units; the runtime packages from the § Build and
install table, pinned by version; nothing else. No container image,
no Dockerfile (§ Build and install). Scanner driver code — which is
always a SANE backend, never an SDK linked into the app
(§ Limitations) — is a runtime artifact with its own section below,
and vendor bytes never enter the app's build.

**Provisioning.** One idempotent script, derived from the § Install
sketch, runs identically inside the image build and at first boot:
two provisioning paths drift. The image is built from a pinned app
version plus a pinned package list, is reproducible, and gets a
published digest. Secrets are never baked in: `/etc/docscan/environment`
starts as an empty `0600` file and the operator injects it after boot
(§ Security — config references variable names only). No SSH key, no
password, no token, and no host key ever ships inside an image.

**First boot.** Multi-user, no display manager (§ Seat). Operator
inputs — an SSH public key, the network connection, the environment
file — are injected outside the image. **Dev** builds enable `sshd`
with a per-build random password printed to the build log only.
**Release** builds ship `sshd` disabled and account passwords locked
until the operator provisions them. Panel-side SSH and network
control is the #69–#71 stretch; the image contract does not wait for
it. NetworkManager is the image's network manager: its `openrc`, `cli`
and `wifi` subpackages, `wpa_supplicant`, `wireless-regdb` and the
narrow `sudoers` rule that the panel's `nmcli` argv runs under
(§ Security) all ship in the image, so #69's app PR lands with no OS
change; the panel-side control itself is that PR.

**Updates.** v1 is re-image: write a new card, swap the card. No A/B
partitions, no OTA. The partition layout puts `/etc/docscan`,
`/var/lib/docscan`, and `/var/spool/docscan` on a data filesystem
that the re-image leaves in place, so settings, state, and history
survive the swap.

**Scanner drivers on arm64.** The v1 target scanner, the wired-USB
Brother ADS-1200, has no arm64 vendor driver: brscan5 ships x86
binaries only, and no upstream SANE backend speaks its dialect
(#76's research). The image carries the SANE path proven for the
target model by #78. The planned route is an **x86 sidecar**: a
pinned, recipe-built amd64 chroot running brscan5 and `saned` under
`qemu-x86_64` binfmt user-mode emulation, reached by the host
through SANE's `net:` frontend, with USB access as ordinary file I/O
to `/dev/bus/usb`. The sidecar is a runtime chroot artifact, not a
container image; the host — and the app — see one more SANE device
and nothing else. The app's contract is untouched: `scanimage -L`
and `-A` parsing, no vendor SDK (§ Scanner, § Limitations). If the
proof in #78 fails, the honest outcome is "scanner SANE cannot
drive" — a hardware revisit (§ Scanner), not a silent workaround.
The ADS-1200's feeder is simplex; the spec's manual and software
duplex paths (§ Scanner) are that device's only duplex story.

**Driver profiles.** Device support is data, not architecture. Each
supported scanner is a *driver profile*: a directory under
`image/driver-profiles/<slug>/` with a strict-YAML `profile.yaml`
(the schema is `image/driver-profiles/schema.md`), captured
`scanimage -L`/`-A` fixtures proving the route and the capability
floor (§ Scanner), and the host-side configuration the device needs.
`internal/driverprofiles` is the one reader: it validates the schema,
proves each profile's fixtures through the app's own discovery
parsers, and renders the enabled set (`enabled.txt`;
`DOCSCAN_DRIVER_PROFILES` overrides for dev builds and probes) into a
generic staging tree — pins, files, sidecar overlays, per-profile
oracles — that the builder, provisioning and the harness consume. The
pipeline carries no device-specific conditionals ever, and an empty
enabled set is the honest default release. The sidecar route shares
one template (`image/driver-profiles/_sidecar`): a digest-pinned
amd64 rootfs that profiles overlay with vendor bytes and backend
registration, plus one OpenRC service assembling and serving every
enabled sidecar slug. The image build refuses a digest mismatch, and
the L1 harness proves the built image against the exact render
byte-for-byte.

## Security

- No secret in YAML, SQLite, logs, process arguments, or the panel.
- Environment file mode `0600`. Config contains names of variables, never values.
- TLS verified by default. SFTP host keys pinned in `known_hosts`.
- Path templates cannot escape the destination root. Spool paths are joined to the spool root and cleaned.
- The service user owns the spool and the database and nothing else of consequence. Group membership is the minimum for the seat, the input devices, and the scanner (`scanner`).
- Uploaded bytes are the PDF this program just wrote, not a path the panel can be talked into opening.
- Wi-Fi secrets live only in NetworkManager's own storage (`/etc/NetworkManager/system-connections`, root-only `0600` keyfiles). The panel activates connections NetworkManager already stores, addressed by UUID; it never accepts, writes, or displays a password, and no secret ever enters a process argument (§ Settings → Network, § Errors). The service's whole network privilege is a provision-owned sudoers rule naming the exact `nmcli` argv shapes it may run as root (§ Appliance image → First boot): NM authorizes root clients unconditionally, so that narrow, statically checkable rule — not polkit, which expects interactive desktop sessions this appliance never has — is the enforcement.
- Errors shown on the panel are fixed sentences plus at most a destination name or a scanner name. paperless response bodies are logged at debug with tokens redacted, and are not shown.

## Errors the person sees

| Situation | Panel |
| --- | --- |
| No `scanimage` | Scan disabled. "Scanning is not installed." |
| Scanner probe fails | Scan disabled. "No scanner found. Check the cable." |
| No scanner (none found, or none configured) | Scan disabled, Scan button muted and drained. "Scanner not ready — configure in Settings." |
| Scanner busy | "Scanner is in use." |
| Paper size larger than the bed | Scan disabled on that profile. "This scanner cannot take Letter." |
| Feeder empty | "Put the pages in the feeder." |
| Stage skipped | Small mark on Check. "Text recognition is not installed." The send still happens. |
| Upload retryable | "Saved on this device. It will send when it can." Queue count on Ready. |
| Upload rejected | "Paperless refused this document." or "Not allowed to send to Paperless." No retry loop. |
| Duplicate on paperless | "Already in Paperless." No retry. |
| Network control not installed (nmcli/sudo absent) | Network section: "Network control is not installed." Everything else works. |
| NetworkManager not running | Network section: "The network service is not running." |
| The sudoers rule refuses the panel | Network section: "Network control is not allowed from the panel." |
| Wi-Fi target has no stored password | Network section: "That network needs a password. Set it over SSH." No prompt, no retry. |
| No wireless adapter | Network section: "No wireless adapter was found." |

Internal errors keep a stable code in the log (`scan_failed`, `dest_unauthorized`, `spool_full`) so support can ask for one word. The panel does not show the code.

## Logging

Logging levels: debug for argv and HTTP status, info for job started, page count, destination name, and final state, warning for a skipped stage or a retry, error for a failed job. Debug is off in the appliance unit.

The same lines also pour into the panel's in-memory ring (issue #66,
§ Settings → Log): 500 lines, overflow drops the OLDEST, a per-second
rate cap refuses new lines from runaway writers rather than blocking
them, and the whole ring is fed at the one logging sink every
subsystem already funnels through. The reserved `ui.log:` category is
filtered out of the ring at that sink, so the Log view can never feed
itself. Whatever the sanitizer strips upstream of the sink stays
stripped — secrets never reach the ring (§ Security).

## Code shape

Go layout. Package names are single lowercase words, which is what the Go tools expect. Repository files that are not Go (docs, init scripts, samples) use lowercase-with-dashes.

```
cmd/docscan/            main: config, logging, open the panel or run one job headless
internal/app/           screen state machine, no Gio
internal/ui/            Gio screens, the only package allowed to import Gio
internal/scan/          scanimage discovery and capture
internal/network/       nmcli argv, terse parsing, stable error codes (panel Wi-Fi, #69)
internal/process/       deskew, sharpen, pdf assemble
internal/ocr/           tesseract invocation
internal/dest/          paperless, sftp, path
internal/config/        load and validate YAML
internal/jobs/          sqlite state
internal/spool/         files for one job
init/systemd/           units
init/openrc/            init script and conf.d
docs/specification.md   this file
```

Dependencies are explicit. The app controller receives interfaces for capture, stages, and upload. It does not call `exec` or `http` itself. Functions stay small enough to test without scrolling, with 50 lines as the point where a function should be split. No package owns "the application." No global config variable. No mutable shared scanner handle without a mutex or, better, confinement to one goroutine.

Errors are returned, not panics, except for programmer errors in initialization of tables that cannot fail in production. The panel receives an error code and a sentence. It does not receive `err.Error()` from `net/http` or from `scanimage` stderr verbatim.

### Tests

Test behavior, not Gio's drawing. Arrange, act, assert. No test depends on another, and none needs a scanner, a network, or a display.

| Area | Bar | How |
| --- | --- | --- |
| Screen state machine, duplex interleave, page-size mapping, path templates, config rejection, retry-versus-fail | 100% of those decisions | Table tests on pure functions and the controller. |
| paperless request construction, task-status interpretation, scanimage `-A` parsing | 90%+ of the public functions | Fixtures checked into `testdata/`. Assert the multipart field names, the `Token` header, the version header, and the trailing slash. |
| Deskew and sharpen | 90%+ | Small generated images. Assert "straightened" and "unchanged when unsure," not pixel-identical output across library upgrades. |
| Helpers | 80%+ | |
| Gio widgets, cage, seatd, real `scanimage`, real paperless | Not tested here | A manual checklist in the install notes, when those exist |

The bars are a CI gate: a script runs the cgo-free packages with coverage and fails below a per-package floor recorded in that script. Raising a floor is routine; lowering one needs an argument in the pull request. The panel package runs its own tests under `CGO_ENABLED=1` (it is the cgo boundary), but Gio drawing stays unmeasured on purpose — the floors cover the core, which is where the behavior lives. `go test` for the core runs with `CGO_ENABLED=0`, which is only possible because nothing outside the UI package touches cgo (that is the cgo-boundary CI job's whole job).

A headless subcommand, `docscan --once`, runs one job from a directory of images or from a fixture scanner and exits. That is the integration hook. It is not required for the panel to be real, and it must use the same controller as the panel. The whole run is bounded (10 minutes by default) so a wedged job exits with a code; `-once-timeout` overrides the bound for emulated hardware, where every stage legitimately runs slower.

The appliance image has a proof ladder of its own (`image/qemu-test.sh`, details in `image/README.md`), outside the Go bars above. `L1` inspects the rootfs without booting: static contract checks plus a live chroot of the shipped binary. `L2` boots the image's own rootfs for real under QEMU (virt hardware, OVMF firmware, GRUB — the Pi machine models cannot boot Alpine's EFI-stub-only kernels), asserting the service chain reaches multi-user and that the panel's child fails only in display-shaped ways. `L3` adds SANE enumeration (the enumeration path; device presence is hardware proof, bench item #78) and a `--once` run of the full pipeline to a path destination as the panel user, fed a committed raster test page through `-images`. What QEMU cannot prove stays the manual row: Pi silicon, GPU pixels, real `scanimage` hardware.

## Limitations

- Gio ties the shipped binary to a libc. Alpine and Ubuntu are two builds, not one file.
- Scanners that SANE cannot drive are out of scope. There is no vendor-SDK path in v1.
- Software duplex can pair the wrong sides if the stack is put back in a different order, or if `adf_reverses_stack` is wrong. The prompt reduces that. It does not remove it.
- paperless metadata is whatever the destination was configured with. The panel does not ask for tags per scan in v1.
- OCR quality is Tesseract's, for the configured language only.
- A share that is not mounted looks like a destination that is temporarily down. The program will not mount it itself from the panel.
- Visual design is a token pass, not a per-screen invention. The theme lives in one token set (background, surface, primary/on-primary, text, faint, danger, ok, placeholder) in `internal/ui/theme.go`; the current palette is Tokyo Night, chosen on real hardware. No screen hardcodes a color; a redesign changes the token file only.

## Deferred

- Creating destinations from the panel. (The on-screen keyboard exists
  since #59, for profile names; destination creation may reuse it.)
- Picking paperless tags per scan.
- Blank-page skip turned on by default for duplex. The option exists. The default stays off until we have seen real failures.
- 32-bit ARM as a supported build.
- A distro package (apk, deb). The tarball and the init scripts come first.
- Theme, type, and the final look of the four screens.

## Install sketch

Not normative beyond the paths and units above. The expected shape, so the init scripts and the binary agree:

```
install -d -o docscan -g docscan -m 0700 /var/spool/docscan /var/lib/docscan
install -d -m 0755 /etc/docscan
install -m 0640 -g docscan config.example.yaml /etc/docscan/config.yaml
install -m 0600 -o docscan /dev/null /etc/docscan/environment
install -m 0755 docscan /usr/bin/docscan
```

Then enable `seatd` and `docscan`, plug in a scanner, put a token in the environment file, and reboot. The panel should be on Ready, Scan disabled until `scanimage -L` sees a device, and enabled after that without a config change.
