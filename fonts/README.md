# Panel font

`DejaVuSans.ttf` is the one open font the panel ships with (spec § Build
and install → Fonts): Gio draws all panel text with it, and the program
must not depend on fontconfig finding a face.

- **Font:** DejaVu Sans, Regular — **upstream release 2.37**, upstream
  tarball `dejavu-fonts-ttf-2.37.tar.bz2` (SourceForge dejavu project),
  file taken from `ttf/DejaVuSans.ttf`.
  - tarball SHA256 `fa9ca4d13871dd122f61258a80d01751d603b4d3ee14095d65453b4e846e17d7`
  - font SHA256 `7da195a74c55bef988d0d48f9508bd5d849425c1770dba5d7bfc6ce9ed848954`
- **Why DejaVu (issue #88):** the previous shipped face, Liberation Sans,
  has no glyphs for `✓ ✕ ⇧ ⌫ ▶ ◀` — Gio paints `.notdef` tofu silently
  for those. DejaVu covers every rune the panel draws (one face — the
  panel emphasizes with size, not weight). A unit test
  (`internal/ui/font_glyphs_test.go`) asserts each runtime rune exists in
  this file's cmap, so a future glyph addition cannot ship uncovered.
- **License:** DejaVu copyfont (Bitstream Vera notice + public-domain
  DejaVu changes + Arev notice), full text bundled as
  `LICENSE-DejaVu.txt`, as the license requires.
- **Install locations searched at startup** (in order, by
  `internal/ui.LoadPanelFont`): the directory given on the command line
  for development, then next to the `docscan` binary, then
  `/usr/share/docscan/fonts`. Packaging (issue #17) installs it to
  `/usr/share/docscan/fonts`; a missing font is a startup error naming the
  paths searched. Appliance image builds additionally verify the installed
  file's SHA256 matches this repository's copy (`image/verify.sh`).
