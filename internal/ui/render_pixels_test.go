//go:build linux

package ui

import (
	"image"
	"testing"

	"gioui.org/gpu/headless"
	"gioui.org/layout"
	"gioui.org/op"
)

// TestWindowFillHasColor is the pixel-level regression test for the white
// panel (issue: "bg color is definitely dark, yet everything is white").
// It renders a real frame through a real GPU context (EGL surfaceless)
// into a real image and asserts the window background token reaches the
// framebuffer. Headless ops tests cannot catch a missing root fill — this
// can, because it reads pixels.
func TestWindowFillHasColor(t *testing.T) {
	w, err := headless.NewWindow(800, 480)
	if err != nil {
		t.Skip("no headless GPU context here:", err)
	}
	defer w.Release()

	ops := new(op.Ops)
	gtx := layout.Context{
		Ops:         ops,
		Constraints: layout.Exact(image.Pt(800, 480)),
	}
	// The fill half of render(), verbatim: push a clip over Max
	// constraints, paint the bg token, pop.
	paintWindowBackground(gtx)
	if err := w.Frame(ops); err != nil {
		t.Fatal(err)
	}
	bounds := image.Rect(0, 0, 800, 480)
	dst := image.NewRGBA(bounds)
	if err := w.Screenshot(dst); err != nil {
		t.Fatal(err)
	}
	for _, pt := range []image.Point{{1, 1}, {400, 240}, {798, 478}} {
		i := dst.PixOffset(pt.X, pt.Y)
		gotR, gotG, gotB, gotA := dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3]
		want := T.bg
		// GPU render + sRGB paths allow ±2/255; alpha must be opaque.
		if d := absdiff(gotR, want.R) + absdiff(gotG, want.G) + absdiff(gotB, want.B); d > 6 || gotA < 250 {
			t.Errorf("pixel %v = (%d,%d,%d,%d), want the bg token (%d,%d,%d,255) "+
				"— unpainted surface reads as white on real compositors",
				pt, gotR, gotG, gotB, gotA, want.R, want.G, want.B)
		}
	}
}

func absdiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
