//go:build linux

package ui

import (
	"context"
	"image"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/op"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// Geometry regression guards for issue #52. A color census passes even
// when the layout is broken — the live shell once drew every token but
// stacked them all on the left, the action column off-screen and the
// choices at zero width. These tests push the real shell through a real
// GPU context and assert WHERE the colors land: the big button in the
// right half, the status strip spanning the bottom, the chips on the
// left.

const (
	px = 800
	py = 480
)

type shot struct{ img *image.RGBA }

// glWindow must be created BEFORE a test starts controller work: a skip
// mid-scan would strand a busy controller (nothing writes, but the
// harness must still untangle it at cleanup, and a skipped test should
// never have side effects at all).
func glWindow(t *testing.T) *headless.Window {
	t.Helper()
	w, err := headless.NewWindow(px, py)
	if err != nil {
		t.Skip("no headless GPU context here:", err)
	}
	return w
}

func shellScreenshot(t *testing.T, h *harness, w *headless.Window) *shot {
	t.Helper()
	ops := new(op.Ops)
	h.a.render(testTheme(t), h.st, frameCtx(ops))
	if err := w.Frame(ops); err != nil {
		t.Fatal("Frame:", err)
	}
	img := image.NewRGBA(image.Rect(0, 0, px, py))
	if err := w.Screenshot(img); err != nil {
		t.Fatal(err)
	}
	return &shot{img}
}

// countNear counts pixels matching col (±tol, opaque) inside [x0,x1)×[y0,y1).
func (s *shot) countNear(x0, y0, x1, y1 int, col [3]int, tol int) int {
	n := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			i := s.img.PixOffset(x, y)
			if s.img.Pix[i+3] < 200 {
				continue
			}
			ok := true
			for c := 0; c < 3; c++ {
				d := int(s.img.Pix[i+c]) - col[c]
				if d < -tol || d > tol {
					ok = false
					break
				}
			}
			if ok {
				n++
			}
		}
	}
	return n
}

func (s *shot) isNear(x, y int, col [3]int, tol int) bool {
	i := s.img.PixOffset(x, y)
	if s.img.Pix[i+3] < 200 {
		return false
	}
	for c := 0; c < 3; c++ {
		d := int(s.img.Pix[i+c]) - col[c]
		if d < -tol || d > tol {
			return false
		}
	}
	return true
}

var (
	rgbPrimary  = [3]int{0x7a, 0xa2, 0xf7}
	rgbDanger   = [3]int{0xf7, 0x76, 0x8e}
	rgbSurface  = [3]int{0x24, 0x28, 0x3b}
	rgbInk      = [3]int{0xa9, 0xb1, 0xd6}
	rgbPanelBg2 = [3]int{0x1a, 0x1b, 0x26}
)

// rightBox is where the action column lives on the 800×480 shell: the
// last scanW(260)+pad(12) before the right padding.
var rightBox = []int{px - 260 - 12 - 8, 70, px - 4, py - 90}

// TestReadyShellGeometryPutsScanOnTheRight: the Scan button (primary
// blue) must occupy the right half; the status strip must span the
// bottom edge; the page-size chips (surface cards) must paint the upper
// left. This failed when the unpinned action column measured the whole
// panel and Flexed the choices to zero.
func TestReadyShellGeometryPutsScanOnTheRight(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })

	s := shellScreenshot(t, h, gl)

	if n := s.countNear(rightBox[0], rightBox[1], rightBox[2], rightBox[3], rgbPrimary, 8); n < 8000 {
		t.Errorf("Scan button primary pixels in right column = %d, want a big blue button (>= 8000); shell collapsed?", n)
	}
	if n := s.countNear(rightBox[0], rightBox[1], rightBox[2], rightBox[3], rgbDanger, 8); n > 100 {
		t.Errorf("danger red %d px on the Ready shell: Abort must not paint while idle", n)
	}

	// Status strip: a surface card touching the bottom inset, full width.
	for _, x := range []int{60, 400, px - 60} {
		if !s.isNear(x, py-30, rgbSurface, 8) && !s.isNear(x, py-30, rgbInk, 24) {
			i := s.img.PixOffset(x, py-30)
			t.Errorf("no status strip at x=%d, bottom pixel = %v,%v,%v",
				x, s.img.Pix[i], s.img.Pix[i+1], s.img.Pix[i+2])
		}
	}

	// Chips on the upper left: the first size row paints surface cards
	// there (and the selected one blue), while the old broken layout
	// left the right half plain bg.
	if n := s.countNear(10, 24, 520, 150, rgbSurface, 8); n < 3000 {
		t.Errorf("surface pixels in the chip band = %d, want the choices painted upper-left", n)
	}
}

// TestBusyShellGeometryAbortOnTheRight: while a scan runs, the red
// Abort occupies the same right column (and no blue Scan remains).
func TestBusyShellGeometryAbortOnTheRight(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarnessCapture(t, func(root, _ string) app.Capturer {
		return &slowCapture{root: root}
	})
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	if err := h.ctrl.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("Working", func(s app.Snapshot) bool { return s.Screen == app.ScreenWorking })

	s := shellScreenshot(t, h, gl)

	if n := s.countNear(rightBox[0], rightBox[1], rightBox[2], rightBox[3], rgbDanger, 8); n < 8000 {
		t.Errorf("Abort red pixels in right column = %d, want >= 8000", n)
	}
	if n := s.countNear(rightBox[0], rightBox[1], rightBox[2], rightBox[3], rgbPrimary, 8); n > 3000 {
		t.Errorf("%d primary px beside the Abort — the shell must swap Scan for Abort, not stack", n)
	}
	// Progress bar: the strip carries the primary ladder sliver across
	// the bottom (no pages landed yet → a sliver, not full; spec § The
	// panel: never fake completion).
	if n := s.countNear(30, py-80, px-30, py-50, rgbPrimary, 8); n < 100 {
		t.Errorf("progress bar primary px = %d, want the bar visible in the strip while busy", n)
	}

	// Leave no scan behind (the harness drain holds cleanup to this):
	// Abort is what the busy shell advertises, so use it.
	h.st.ready.abort.Click()
	h.waitFor("Ready after abort", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
}

// TestSettingsGeometryBackIsSeparated: the Settings header's Back button
// must paint its own surface card in the upper-right corner, separated
// from the title (chipPad rule), and the section cards must span the
// column full-width below the header.
func TestSettingsGeometryBackIsSeparated(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.ctrl.OpenSettings()

	s := shellScreenshot(t, h, gl)

	// Back: a surface card hugging the upper-right corner.
	if n := s.countNear(px-260, 12, px-8, 70, rgbSurface, 8); n < 3000 {
		t.Errorf("Back button surface px = %d, want a real card in the upper right", n)
	}
	// The title area left of it must stay bg (separation, not one bar).
	if n := s.countNear(20, 12, 300, 70, rgbPanelBg2, 6); n < 5000 {
		t.Errorf("title row left of Back has only %d bg px: title and Back may be fusing", n)
	}
	// First section card spans the column: surface on BOTH sides of the
	// midline just under the header.
	for _, band := range [][4]int{{20, 80, 380, 150}, {420, 80, 780, 150}} {
		if n := s.countNear(band[0], band[1], band[2], band[3], rgbSurface, 8); n < 4000 {
			t.Errorf("section card missing in band %v (surface px %d)", band, n)
		}
	}

	// No chip may paint a full-width strip. widget.List hands elements
	// UNBOUNDED width; a grid that trusts Max.X once drew every row as
	// one 760px bar (the "cells far too wide" report, in its purest
	// form). A selected chip must be cell-sized: no primary run wider
	// than a generous cell (340px) anywhere on the page.
	for y := 80; y < py-8; y += 3 {
		if w := s.longestRun(y, rgbPrimary, 20, 340, 8); w > 340 {
			t.Fatalf("primary strip %d px wide at y=%d: chips must be cell-sized, not page-sized (widget.List gives elements unbounded width — clamp the element to the viewport)", w, y)
			break
		}
	}
}

// TestSettingsRootListGeometryIsAStackOfBigRows (issue #94): the root
// item list replaced the tab strip. Proof by pixels that it is a
// vertical stack of full-width cells — each at least the 64dp touch
// floor, visibly separated, all below the header — measured down the
// mid-column, where the default fixture paints nothing but row faces.
func TestSettingsRootListGeometryIsAStackOfBigRows(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarness(t)
	openSettings(t, h)

	s := shellScreenshot(t, h, gl)

	type run struct{ top, bottom int }
	var runs []run
	in, top := false, 0
	for y := 0; y < py; y++ {
		on := s.isNear(400, y, rgbSurface, 8)
		if on && !in {
			in, top = true, y
		} else if !on && in {
			in = false
			runs = append(runs, run{top, y - 1})
		}
	}
	if in {
		runs = append(runs, run{top, py - 1})
	}
	if want := len(h.a.tabStrip()); len(runs) != want {
		t.Fatalf("mid-column surface runs = %d (%v), want %d root rows", len(runs), runs, want)
	}
	// The touch target is the CELL: face + its chipPad seam, measured
	// as the pitch between row tops (navRow spends the 64dp floor from
	// the inside so six cells fit the panel; see controls.go).
	for i, r := range runs {
		if r.top < 44 {
			t.Errorf("row %d starts at y=%d, want below the header", i, r.top)
		}
		if hh := r.bottom - r.top + 1; hh < 58 {
			t.Errorf("row %d face is %dpx tall, want ≥58 (64dp cell minus its seam)", i, hh)
		}
	}
	for i := 1; i < len(runs); i++ {
		if pitch := runs[i].top - runs[i-1].top; pitch < 64 {
			t.Errorf("cell pitch between rows %d and %d is %dpx, want ≥64 (min touch)", i-1, i, pitch)
		}
		if seam := runs[i].top - runs[i-1].bottom - 1; seam < 2 || seam > 8 {
			t.Errorf("seam %d = %dpx, want a visible 2-8px separator", i, seam)
		}
	}
	// Six cells + header FIT the 480 panel: no row may be clipped.
	if last := runs[len(runs)-1]; last.bottom > py-8 {
		t.Errorf("last row ends at y=%d (panel is %d tall): the root list does not fit without scrolling", last.bottom, py)
	}

	// Tapping a row opens its section: the Capture page (visual row 2)
	// carries cards below the header and stayed inside Settings.
	if h.st.settings.rootOrder[1] != tabCapture {
		t.Fatalf("visual row 1 is section %d, want Capture", h.st.settings.rootOrder[1])
	}
	rootRowTap(t, h, 1)
	s2 := shellScreenshot(t, h, gl)
	if n := s2.countNear(20, 80, 780, 160, rgbSurface, 8); n < 4000 {
		t.Errorf("Capture page top card band has only %d surface px; the section page did not lay out", n)
	}
	if !h.ctrl.Snapshot().SettingsOpen {
		t.Fatal("opening a section must stay in Settings")
	}
	if h.st.settings.page != tabCapture {
		t.Fatalf("page = %d, want Capture", h.st.settings.page)
	}
}

// longestRun measures the longest horizontal run of col at row y,
// early-exiting above `maxw` with the window width so a strip is caught.
func (s *shot) longestRun(y int, col [3]int, x0, maxw, tol int) int {
	best, run := 0, 0
	for x := x0; x < px-8; x++ {
		if s.isNear(x, y, col, tol) {
			run++
			if run > best {
				best = run
				if best > maxw {
					return best
				}
			}
			continue
		}
		run = 0
	}
	return best
}
