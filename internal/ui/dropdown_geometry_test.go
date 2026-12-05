//go:build linux

package ui

import (
	"image"
	"image/color"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/op"
)

// TestDropdownRowTextIsCenteredAndInset is the pixel proof for issue #93.
// It renders the dropdown body alone (no app harness needed) at the
// reference 1 px/dp and reads real framebuffer pixels:
//
//   - the pending row's label ink and its status note share one centerline
//     (the mixed 22sp/16sp pair was top-pinned before the fix),
//   - that centerline sits at the middle of the row cell, and
//   - the note's right edge lands statusInsetDp from the row cell's edge.
//
// Geometry by construction (dropdownBody): each row = 2·chipPad + a
// tapRow cell of 12 + 64 + 12 = 88px — Gio's Inset only shrinks Max and
// keeps Min.Y under a large Max.Y, so the 64dp floor applies to the row
// FACE and the cell is 88 tall; pitch = 92. Row k: cell [92k+2, 92k+90),
// face [92k+14, +64), cell mid-Y = 92k+46. The list column is 800−64(rail)
// wide; the rail's own text starts at x=736 and never enters a scan.
func TestDropdownRowTextIsCenteredAndInset(t *testing.T) {
	const (
		W, H      = 800, 480
		listRight = W - 64 // the pinned 64dp rail starts here
		faceTop0  = 14
		faceH     = 64
		mid0      = 46
		mid1      = 46 + 92
		inkTol    = 60 // sum-of-channels, AA text cores
		fillTol   = 6  // solid fills, as render_pixels_test
		// labels are left-aligned and short; the note is the only ink
		// to the right of this line:
		noteZoneLeft = 400
	)

	gl, err := headless.NewWindow(W, H)
	if err != nil {
		t.Skip("no headless GPU context here:", err)
	}
	defer gl.Release()

	th := testTheme(t)
	a := &App{}
	var d dropdownState
	d.openWith("Capture", false, []dropdownOption{
		{ID: "a", Label: "Letter", Note: "active"}, // row 0: pending → primary band
		{ID: "b", Label: "Legal", Note: ""},        // row 1: label only
	}, []string{"a"}, func([]string) {})

	ops := new(op.Ops)
	gtx := frameCtx(ops)
	a.dropdownBody(th, gtx, &d)
	if err := gl.Frame(ops); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	if err := gl.Screenshot(img); err != nil {
		t.Fatal(err)
	}

	closeTo := func(x, y int, want color.NRGBA, tol int) bool {
		i := img.PixOffset(x, y)
		return absdiff(img.Pix[i], want.R)+absdiff(img.Pix[i+1], want.G)+
			absdiff(img.Pix[i+2], want.B) <= tol
	}

	// Anchors first: if the constructed geometry is wrong, say so HERE,
	// not through a dozen downstream ink assertions.
	if !closeTo(300, mid0, T.primary, fillTol) {
		t.Fatalf("pending row band not the primary token at y=%d — geometry drifted", mid0)
	}
	if !closeTo(300, mid1, T.bg, fillTol) {
		t.Fatalf("second row band not the bg token at y=%d — geometry drifted", mid1)
	}

	type ink struct{ minY, maxY, maxX, n int }
	scan := func(y0, y1, x0, x1 int, want color.NRGBA) ink {
		it := ink{minY: 1 << 30, maxY: -1}
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if closeTo(x, y, want, inkTol) {
					it.n++
					if y < it.minY {
						it.minY = y
					}
					if y > it.maxY {
						it.maxY = y
					}
					if x > it.maxX {
						it.maxX = x
					}
				}
			}
		}
		return it
	}
	center := func(i ink) int { return (i.minY + i.maxY) / 2 }

	// Row 0 (pending): label in onPrimary ink, note "✓ active" in faint.
	label := scan(faceTop0, faceTop0+faceH, 4, noteZoneLeft, T.onPrimary)
	if label.n == 0 {
		t.Fatal("no label ink found in the pending row")
	}
	note := scan(faceTop0, faceTop0+faceH, noteZoneLeft, listRight, T.faint)
	if note.n == 0 {
		t.Fatal("no status-note ink found in the pending row")
	}

	// 1) Shared centerline: label and note must read as one row of text
	// despite the mixed sizes (pre-fix both pinned to the face's top
	// edge at different heights — centres ~7px apart).
	if d := center(label) - center(note); d > 3 || d < -3 {
		t.Errorf("label centre y=%d vs note centre y=%d: %d px apart; a dropdown row shares one centerline",
			center(label), center(note), d)
	}
	// 2) That centerline is the CELL's middle, not a dead-banded top
	// (pre-fix both sat ~15px above it).
	if d := center(note) - mid0; d > 5 || d < -5 {
		t.Errorf("note centre y=%d, row mid-Y %d: off by %d px; rows are vertically centered",
			center(note), mid0, d)
	}
	if d := center(label) - mid0; d > 5 || d < -5 {
		t.Errorf("label centre y=%d, row mid-Y %d: off by %d px", center(label), mid0, d)
	}
	// 3) Status inset (owner spec): the note's right edge sits
	// statusInsetDp from the row cell's right edge. Allow 2px of AA
	// overshoot, and bound it from below so the note cannot "pass" by
	// floating nowhere near the right side at all.
	const noteLimit = listRight - 20 // 716
	if note.maxX > noteLimit+2 {
		t.Errorf("note reaches x=%d; its right edge must stay ≥20dp from the row edge (limit %d; tapRow's inset alone is 12dp)",
			note.maxX, noteLimit)
	}
	if note.maxX < noteLimit-60 {
		t.Errorf("note right edge x=%d is nowhere near the inset position %d — did the note right-align at all?",
			note.maxX, noteLimit)
	}

	// Row 1 (label only): the lone label keeps the same cell centerline.
	lab1 := scan(faceTop0+92, faceTop0+92+faceH, 4, noteZoneLeft, T.text)
	if lab1.n == 0 {
		t.Fatal("no label ink found in the second row")
	}
	if d := center(lab1) - mid1; d > 5 || d < -5 {
		t.Errorf("second-row label centre y=%d, row mid-Y %d: off by %d px", center(lab1), mid1, d)
	}
}
