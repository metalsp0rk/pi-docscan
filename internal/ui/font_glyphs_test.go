package ui

// Glyph coverage guard (issue #88): the panel ships exactly one face and
// Gio paints .notdef (a tofu box) SILENTLY for any rune it lacks — no
// panic, no log, tests that only count colors keep passing while the
// glass shows squares. These tests parse the shipped font's cmap (a
// minimal format 4/12 reader, stdlib only) and assert coverage for
// every rune the panel actually draws.

import (
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// panelGoldenGlyphs pins the contract set named in issue #88 plus every
// additional runtime rune found by the AST scan below. Adding a glyph to
// the panel without covering it fails TestEveryPanelStringLiteralIsCovered
// automatically; this list additionally pins the grammar glyphs even if a
// future refactor builds their strings dynamically.
const panelGoldenGlyphs = "✓✕▲▼◀▶→…—±°·×÷‹›“”⇧⌫"

func loadShippedFontCmap(t *testing.T) *panelCmap {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "fonts", FontFileName))
	if err != nil {
		t.Fatalf("read shipped font: %v", err)
	}
	c, err := parseFontCmap(data)
	if err != nil {
		t.Fatalf("parse cmap of %s: %v", FontFileName, err)
	}
	return c
}

func TestShippedFontCoversPanelGlyphs(t *testing.T) {
	c := loadShippedFontCmap(t)
	for _, r := range panelGoldenGlyphs {
		if !c.has(r) {
			t.Errorf("shipped font %s has no glyph for %q (U+%04X) — it renders as tofu",
				FontFileName, r, r)
		}
	}
	for o := rune(0x20); o < 0x7f; o++ {
		if !c.has(o) {
			t.Errorf("shipped font %s is missing printable ASCII %q", FontFileName, o)
		}
	}
}

// TestEveryPanelStringLiteralIsCovered walks this package's runtime
// source (non-test files) and requires a glyph for every rune in every
// string/char literal. This is the guard the old harness could not be:
// Gio renders missing glyphs without failing anything, so the only
// reliable proof is "the font knows the characters we draw."
func TestEveryPanelStringLiteralIsCovered(t *testing.T) {
	c := loadShippedFontCmap(t)
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("cannot glob package sources")
	}
	fset := token.NewFileSet()
	missing := map[rune][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue // test-only strings never reach the glass
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || (lit.Kind != token.STRING && lit.Kind != token.CHAR) {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, r := range s {
				if r > 0x7f && !c.has(r) {
					missing[r] = append(missing[r], fmt.Sprintf("%s:%d",
						name, fset.Position(lit.Pos()).Line))
				}
			}
			return true
		})
	}
	if len(missing) > 0 {
		var rs []rune
		for r := range missing {
			rs = append(rs, r)
		}
		sort.Slice(rs, func(i, j int) bool { return rs[i] < rs[j] })
		var b strings.Builder
		for _, r := range rs {
			fmt.Fprintf(&b, "\n  %q (U+%04X) in %v", r, r, missing[r])
		}
		t.Fatalf("panel string literals use glyphs the shipped font %s does not cover:"+
			"\n%s\nFix: pick a covered character, or ship a face that covers it and update fonts/.",
			FontFileName, b.String())
	}
}

// TestFontCmapParserSanity proves the parser discriminates: known-covered
// runes read as present, and unassigned/private-use codepoints — which no
// sane font covers — read as absent. Without this, a parser bug that
// reports "everything covered" would silently defang both guards above.
func TestFontCmapParserSanity(t *testing.T) {
	c := loadShippedFontCmap(t)
	for _, r := range "AWaz09 .:/;" {
		if !c.has(r) {
			t.Fatalf("parser claims %q is missing from %s", r, FontFileName)
		}
	}
	for _, r := range []rune{0x0378, 0x0530, 0x05EB, 0xE000, 0xF8FF} {
		if c.has(r) {
			t.Fatalf("parser claims unassigned/private-use U+%04X is covered — parser bug", r)
		}
	}
}

// --- minimal sfnt cmap reader (formats 4 and 12) -----------------------

type panelCmap struct {
	f4  []byte // format 4 subtable (BMP), may be nil
	f12 []byte // format 12 subtable (full Unicode), may be nil
}

func parseFontCmap(data []byte) (*panelCmap, error) {
	if len(data) < 12 {
		return nil, fmt.Errorf("truncated sfnt header")
	}
	numTables := int(binary.BigEndian.Uint16(data[4:6]))
	for i := 0; i < numTables; i++ {
		off := 12 + i*16
		if len(data) < off+16 {
			return nil, fmt.Errorf("truncated table directory")
		}
		if string(data[off:off+4]) != "cmap" {
			continue
		}
		tOff := int(binary.BigEndian.Uint32(data[off+8 : off+12]))
		tLen := int(binary.BigEndian.Uint32(data[off+12 : off+16]))
		if tOff+tLen > len(data) || tLen < 4 {
			return nil, fmt.Errorf("cmap table out of bounds")
		}
		tbl := data[tOff : tOff+tLen]
		c := &panelCmap{}
		n := int(binary.BigEndian.Uint16(tbl[2:4]))
		for j := 0; j < n; j++ {
			e := 4 + j*8
			if len(tbl) < e+8 {
				return nil, fmt.Errorf("cmap subtable directory truncated")
			}
			subOff := tOff + int(binary.BigEndian.Uint32(tbl[e+4:e+8]))
			if subOff+4 > len(data) {
				continue
			}
			sub := data[subOff:]
			switch binary.BigEndian.Uint16(sub[:4]) {
			case 4:
				if c.f4 == nil && len(sub) >= 6 {
					if l := int(binary.BigEndian.Uint16(sub[2:4])); l > 0 && subOff+l <= len(data) {
						c.f4 = data[subOff : subOff+l]
					}
				}
			case 12:
				if c.f12 == nil && len(sub) >= 8 {
					if l := int(binary.BigEndian.Uint32(sub[4:8])); l > 0 && subOff+l <= len(data) {
						c.f12 = data[subOff : subOff+l]
					}
				}
			}
		}
		if c.f4 == nil && c.f12 == nil {
			return nil, fmt.Errorf("no format 4/12 cmap subtable")
		}
		return c, nil
	}
	return nil, fmt.Errorf("no cmap table found")
}

func (c *panelCmap) has(r rune) bool {
	if c.f12 != nil && cmapHasF12(c.f12, r) {
		return true
	}
	return c.f4 != nil && cmapHasF4(c.f4, r)
}

func cmapHasF12(b []byte, r rune) bool {
	if len(b) < 16 {
		return false
	}
	ng := int(binary.BigEndian.Uint32(b[12:16]))
	for g := 0; g < ng; g++ {
		o := 16 + g*12
		if len(b) < o+12 {
			return false
		}
		lo := binary.BigEndian.Uint32(b[o : o+4])
		hi := binary.BigEndian.Uint32(b[o+4 : o+8])
		if uint32(r) < lo {
			continue
		}
		if uint32(r) <= hi {
			return binary.BigEndian.Uint32(b[o+8:o+12]) != 0
		}
	}
	return false
}

func cmapHasF4(b []byte, r rune) bool {
	if len(b) < 14 || r > 0xFFFF {
		return false
	}
	segX2 := int(binary.BigEndian.Uint16(b[6:8]))
	segs := segX2 / 2
	ends := 14
	starts := ends + segX2 + 2
	deltas := starts + segX2
	ranges := deltas + segX2
	if len(b) < ranges+segX2 {
		return false
	}
	for s := 0; s < segs; s++ {
		if int(r) > int(binary.BigEndian.Uint16(b[ends+s*2:][:2])) {
			continue
		}
		start := int(binary.BigEndian.Uint16(b[starts+s*2:][:2]))
		if int(r) < start {
			return false
		}
		delta := int16(binary.BigEndian.Uint16(b[deltas+s*2:][:2]))
		ro := int(binary.BigEndian.Uint16(b[ranges+s*2:][:2]))
		if ro == 0 {
			return (int(r)+int(delta))&0xFFFF != 0
		}
		gi := ranges + s*2 + ro + (int(r)-start)*2
		if gi+2 > len(b) {
			return false
		}
		gid := int(binary.BigEndian.Uint16(b[gi : gi+2]))
		if gid == 0 {
			return false
		}
		return (gid+int(delta))&0xFFFF != 0
	}
	return false
}
