// Package ui renders the panel screens from controller state: Ready,
// Working, Check, Sent, and Settings. It is the only package allowed to
// import gioui.org; every other package must build with CGO_ENABLED=0
// (spec § The panel, § Code shape).
//
// The loader in this file (font.go) is Gio-free on purpose: startup checks
// run before any GL context exists and must build cgo-free.
package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// FontFileName is the single shipped panel font (spec § Build and install
// → Fonts). One open face in the repository: DejaVu Sans Regular 2.37,
// chosen for full coverage of every glyph the panel draws (issue #88),
// license bundled in fonts/. The cmap coverage guard lives in
// font_glyphs_test.go.
const FontFileName = "DejaVuSans.ttf"

// SystemFontsDir is the packaged install location for the panel font.
const SystemFontsDir = "/usr/share/docscan/fonts"

// LoadPanelFont finds and reads the panel font (spec § Build and install →
// Fonts): never a fontconfig lookup, never a silent fallback. Search order
// is extraDirs (dev overrides, e.g. a repo checkout), the directory of the
// running binary, then SystemFontsDir. The missing-font error names every
// path tried so the operator can fix it without strace.
func LoadPanelFont(extraDirs ...string) (data []byte, path string, err error) {
	dirs := append([]string{}, extraDirs...)
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	dirs = append(dirs, SystemFontsDir)

	var tried []string
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, FontFileName)
		tried = append(tried, candidate)
		data, err := os.ReadFile(candidate)
		if err != nil {
			continue
		}
		if err := ValidatePanelFont(data); err != nil {
			return nil, "", fmt.Errorf("panel font %s is unreadable: %w", candidate, err)
		}
		return data, candidate, nil
	}
	return nil, "", fmt.Errorf("panel font %s not found: looked in %s — install it to %s (repo copy: fonts/%s)",
		FontFileName, strings.Join(tried, ", "), SystemFontsDir, FontFileName)
}

// ValidatePanelFont rejects empty files and anything that is not a sfnt
// container (TrueType or CFF/OTTO flavor) before Gio is asked to parse it.
// It is a sanity gate, not a parser: a damaged-but-plausible TTF still
// fails later in face parsing, with a clear startup error either way.
func ValidatePanelFont(data []byte) error {
	if len(data) < 1024 {
		return fmt.Errorf("too small to be the panel font (%d bytes)", len(data))
	}
	tag := string(data[:4])
	switch tag {
	case "\x00\x01\x00\x00", "true", "ttcf", "OTTO", "typ1":
		return nil
	}
	return fmt.Errorf("not a TrueType/OpenType sfnt (found %q)", strings.ToValidUTF8(tag, "?"))
}
