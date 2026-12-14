# Panel design standards

Patterns this panel ships by. They came out of real walks of the running
kiosk — every rule here exists because something read wrong without it.
Code that violates one is a bug; a pattern that earns an exception gets
this file changed in the same PR first.

## Language

- **Speak the person's words, not the config's.** The Ready screen offers
  page sizes, not profile names; a profile stays the config unit behind
  the choice. If an operator knob has a plain noun ("page size", "one
  page"), the panel says the noun, not the file format.
- **Spec words are exact.** Chip and button strings (`One page`,
  `Whole stack`, `Both sides`, …) are pinned by label tests against
  spec § The panel. Renaming a word is a spec change first, code second.
- **Honest progress.** Speak in pages, never driver percentages. The bar
  is a page ladder (`pageLadder`): a sliver before the first page, each
  page closes half the remaining distance, and it never reaches full
  while the pipeline still runs. No fake numbers.
- **Never promise what cannot happen.** Abort is red and only ever
  cancels what is cancellable (the scan). A send cannot be cancelled in
  v1, so sending shows an inert `Sending…` — not a red button that would
  lie.

## Tokens and paint

- One token set, one home: `internal/ui/theme.go` (bg, surface, primary,
  onPrimary, text, faint, danger, ok, placeholder). Screens never
  hardcode a color (spec § Code shape).
- **Sizes are tokens too.** `pad` (shell inset), `scanW` (action column
  width), `chipPad` (breathing room around every tap surface) live beside
  the colors. A literal spacing value repeated twice is a bug.
- **Fill the window yourself, draw with Fill.** `render()` paints the bg
  token via `paintWindowBackground` before anything else — Gio fills
  nothing on its own — and every solid shape goes through `paint.Fill` /
  `FillShape`. A bare `paint.ColorOp{}.Add()` records content that never
  draws (the original white-panel bug; guarded by
  `render_pixels_test.go`, which reads real framebuffer pixels).

## Tap surfaces

- **Adjacent targets are separated, always.** Every discrete chip,
  toggle, and picker row carries `chipPad` (2dp) on all sides; the
  surfaces must never touch or read as one connected bar.
- **Minimum touch size** (`minTouchDp`, 64dp) applies to the whole
  clickable cell — padding belongs to the cell, so the visible chip may
  shrink but the tap zone never does.
- **Nav cells spend the floor from the inside** (`navRow`, issue #94):
  the Settings root list is six `minTouchDp` cells plus a header inside
  480dp, so its face is the cell minus the seam and the interior
  padding lives inside the floor. The wider interactive rows
  (`tapRow`) currently stack insets ON TOP of the floor (88px cells —
  the Gio `Inset`-does-not-lower-Min quirk, see #93); that is fine for
  popups and short lists, and wrong for the nav list. A row helper
  that must fit N cells on screen subtracts its insets from the floor
  by hand.
- **Disabled means drained.** A disabled control renders muted and
  consumes its own clicks (`chipBar.disable`, `inert`): the look must
  never leak a tap into the controller.
- **The same grammar goes dense inside cards** (Network tab walk of the
  running panel): a list dense enough to need its own actions lives in
  a recessed **well** — a band of the bg token inside the surface card,
  the root list's surface-cell-on-bg seam carried indoors (rows painted
  `surface` on a `surface` card are invisible geometry). The card's
  buttons ride the well's top band, ABOVE the list: on a 480dp panel a
  tall column buries anything under it. On the well a secondary button
  shows its `surface` face; the card's one action may wear
  `primary`/`onPrimary`; disabled stays inert (muted AND drained).
  Proof: `settings_network_geometry_test.go`.
- **Header action cells pin their width** (`netBackW` for Settings
  Back): a tap target that resizes with the title is a target that
  moves between frames.

## Layout discipline (Gio)

- **Pin columns that hold `Flexed` children.** `Flex` hands `Flexed`
  children `mainMax` and measures a `Rigid` child by what it asks for:
  an unpinned column with `Flexed` rows measures the whole window and
  starves its siblings to zero. Fixed columns set `Min.X == Max.X`
  before laying children out (`shellActions` pins `scanW`).
- **Hardware speaks only through the device object.** The
  capability-bearing cache the scan subsystem feeds is the single
  UI↔hardware boundary (issue #68): the UI reads names, capabilities
  and status from it, and every setting change goes back through the
  controller, which re-validates against what the device actually
  offers. A dropdown populated from a live `scanimage` call — or a
  setting accepted because a view rendered it — is the bug this rule
  kills.
- **Layout never blocks.** The UI reads in-memory state only; anything
  shell- or hardware-shaped (device enumeration, service restarts,
  destination tests, scanner probes) runs as an async request with a
  busy state — for lists that means emptied + spinner + drained
  controls, fed through the controller's cache. A `scanimage -L` inside
  a layout pass freezes the whole panel (the Device page's original
  sluggishness; `TestDeviceOptionsNeverCallsDepsDirectly` pins it).
- **`widget.List` gives elements unbounded width.** Anything doing
  width math inside a list must see the viewport width, captured
  outside the list and clamped back in (`settingsScroll`'s `vpW`);
  otherwise a chip row computes a 333k-pixel cell and paints one
  page-wide strip. The Settings geometry test fails on any primary
  run wider than a generous cell.
- **Rows center their content; mixed sizes share a baseline.** A
  dropdown/list row is taller than its text (≥64dp cells), so label and
  status note must center as a block (`layout.Center`, which clears the
  vertical minimum) and align `Flex{Alignment: Baseline}` — one
  centerline at 22sp/16sp. The trap: a material label clamps its
  reported size to the context MINIMUM and draws at its box top, so
  cross-aligning children inside the full-height box cannot move ink
  (`#93`; `dropdown_geometry_test.go` is the pixel proof).
- **Popups share one rail grammar.** Dropdowns, the keyboard, and any
  future popup pin the SAME right rail: ✕ (cancel, previous state
  stands) above ✓ (commit), fixed-width column, content beside it.
  The keyboard is plain buttons only — never a text field expecting a
  physical keyboard the appliance does not have.
- **Popup selectors commit on ✓, not on tap.** A dropdown's rows are
  *pending* highlights; the ✓ checkbox on the rail commits and the ✕
  just above it closes with the previous choice untouched (owner
  spec, issue #67). The rail order is fixed: scroll arrows on top,
  ✕ then ✓ at the bottom, everything in its own pinned column. The
  list itself carries no drag claim (the `widget.List` tap-death
  rule), and a disabled dropdown is muted and drained.
- **Chrome takes a rail, never an overlay.** Page arrows, spinners,
  and any always-visible control live in a pinned sibling column that
  claims its own width; content lays out beside it. Overlay chrome
  painted over a scrolling column hides the first and last rows (the
  first Settings rail covered the scanner status line — owner report).
- **Fixed cell width beats per-row stretching.** The page-size block
  lays chips on cells of row-width ÷ `sizePerRow` (3), remainder padded
  empty: short rows keep chips at grid width. A lone stretched chip
  under a full row reads as a mistake.
- **Common sense ordering is the product's, not the config's.** Sizes
  render common-first (Letter, A4, Legal, Business card, …) regardless
  of YAML order; unknown/custom sizes come last in config order, never
  hidden.
- The one Scan button holds the column's remaining height; navigation
  (Destination, Settings, queue) sits above it, never below.

## The same set, everywhere

- A size name must exist in the geometry table, config validation, the
  backend option list, and the panel's short list — all four, or it
  exists nowhere (`id` once lived in exactly one of them; tests pin it
  as unknown everywhere).
- If only one destination exists, show the name and do not pretend
  there is a choice. Same for sizes.

## Proof by pixels

- Layout bugs hide from color counts: the broken shell drew every token
  and stacked them on the wrong side of the window. Tests assert **where
  colors land** — `shell_geometry_test.go` renders the full shell
  through a real GPU context and fails unless Scan is blue in the right
  column, Abort is red there while busy, and the status strip spans the
  bottom edge; the Settings root list must be its full stack of
  64px-pitch cells, unclipped
  (`TestSettingsRootListGeometryIsAStackOfBigRows`). New layout claims
  need a pixel assertion that fails without them.
- **No test strands a scan.** The harnesses (app and ui) drain the
  controller — wait for `BusyNone`, no prompt — before cleanup; cleanups
  are LIFO, so the drain runs before `t.TempDir` removes the spool. A
  test that ends during `Working` lets the scan goroutine write pages
  into a deleted temp dir, and the fixture's (correct) panic kills the
  whole package — this is exactly how CI once died. Tests that reach
  `Working` explicitly reach a terminal state too (usually by tapping
  the same Abort the shell advertises). If the drain still finds a
  scan, it CANCELS it before teardown. And anything optional that can
  skip must probe BEFORE doing work: a GL-gated test that skipped
  mid-scan turned a clean skip into a cleanup failure. Skips must be
  side-effect-free.
- **Async completions wake through `invalidate()`.** It is nil-safe;
  the raw window `wake` is not, and a goroutine that panics on a
  harness frame kills an unrelated test. No UI goroutine may call
  `a.wake` directly.
- **Local writes wake too.** Only controller changes fire `notify()`;
  nav pages, selections, dialogs, and sheet/picker flags are UI-local,
  and the frame that CONSUMES the tap has already committed to painting
  the old state. Every local write must invalidate — Settings does it
  with a whole-screen signature diff (`settingsSig`) so no future card
  can forget, and idle frames provably do NOT wake (the wake-loop
  guard). Harnesses render manually and hide this bug; the wake-count
  tests are the proof.
