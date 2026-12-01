# Panel font

`LiberationSans-Regular.ttf` is the one open font the panel ships with
(spec § Build and install → Fonts): Gio draws all panel text with it, and
the program must not depend on fontconfig finding a face.

- **Font:** Liberation Sans, Regular, v2.1.5 (ASCII + Latin + symbol
  coverage adequate for the fixed panel sentences; one face — the panel
  emphasizes with size, not weight).
- **License:** SIL Open Font License 1.1 — full text in
  `LICENSE-OFL-1.1.txt`, bundled as the license requires. The font's own
  metadata carries the same notice.
- **Install locations searched at startup** (in order, by
  `internal/ui.LoadPanelFont`): the directory given on the command line
  for development, then next to the `docscan` binary, then
  `/usr/share/docscan/fonts`. Packaging (issue #17) installs it to
  `/usr/share/docscan/fonts`; a missing font is a startup error naming the
  paths searched.
