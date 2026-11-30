package process

import (
	"image"
	"image/color"
	"math"
	"testing"
)

// makeTextPage builds a straight "text" page: a white page with solid,
// near-black horizontal lines in the central column (side margins, as a
// real page has). The centered column is what makes the skew visible to a
// projection profile — a full-width line is symmetric under ±rotation and
// carries no orientation information. Brightness 0.05 means the lines are
// almost black on a white page.
func makeTextPage(w, h, lineHeight, gap int, brightness float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = 255
		img.Pix[i+1] = 255
		img.Pix[i+2] = 255
		img.Pix[i+3] = 255
	}
	line := uint8(brightness * 255)
	// Margins: lines inset from both sides as a real page would be.
	margin := max(w/12, 20)
	for y := 20; y+lineHeight < h-20; y += lineHeight + gap {
		for yy := y; yy < y+lineHeight && yy < h; yy++ {
			for x := margin; x < w-margin; x++ {
				img.SetRGBA(x, yy, color.RGBA{line, line, line, 255})
			}
		}
	}
	return img
}

// makeFlatPage builds a uniform-gray page.
func makeFlatPage(w, h int, tone float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	v := uint8(tone * 255)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return img
}

// makeNoisePage builds a texture-noise page: deterministic per-pixel gray
// values in [lo, hi].
func makeNoisePage(w, h int, seed uint64, lo, hi float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	state := seed
	next := func() float64 {
		// 64-bit LCG (Numerical Recipes constants).
		state = state*6364136223846793005 + 1442695040888963407
		return float64(state>>33) / float64(1<<31)
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := lo + (hi-lo)*next()
			c := uint8(v * 255)
			img.SetRGBA(x, y, color.RGBA{c, c, c, 255})
		}
	}
	return img
}

// captureLogger returns a func that records every message.
func captureLogger(msgs *[]string) func(msg string) {
	return func(msg string) { *msgs = append(*msgs, msg) }
}

func TestDeskewStraightPage(t *testing.T) {
	img := makeTextPage(240, 320, 10, 10, 0.05)
	var logged []string
	res, err := Deskew(img, captureLogger(&logged))
	if err != nil {
		t.Fatalf("Deskew: %v", err)
	}
	if res.Changed {
		t.Errorf("straight page should not be changed, got angle %.2f (confidence %.3f)", res.Angle, res.Confidence)
	}
	if res.Angle != 0 {
		t.Errorf("unchanged page angle = %.2f, want 0", res.Angle)
	}
	if res.Rotated != nil {
		t.Errorf("unchanged page Rotated = %v, want nil", res.Rotated)
	}
	if len(logged) == 0 {
		t.Errorf("expected a log message for the unchanged page")
	}
}

func TestDeskewRotatedPage(t *testing.T) {
	cases := []struct {
		name     string
		rotation float64
	}{
		{"+2 degrees", 2.0},
		{"-3 degrees", -3.0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := makeTextPage(240, 320, 10, 10, 0.05)
			rotated := rotateImage(base, tc.rotation)

			var logged []string
			res, err := Deskew(rotated, captureLogger(&logged))
			if err != nil {
				t.Fatalf("Deskew: %v", err)
			}
			if !res.Changed {
				t.Fatalf("rotated page should be changed (confidence %.3f)", res.Confidence)
			}
			if len(logged) == 0 {
				t.Errorf("expected a log message for the changed page")
			}
			// The winning angle is the inverse of the skew: to straighten a
			// page rotated by +2° we rotate by −2°.
			want := -tc.rotation
			if math.Abs(res.Angle-want) > 0.35 {
				t.Errorf("angle = %.2f°, want %.2f° (±0.35°)", res.Angle, want)
			}
			if res.Rotated == nil {
				t.Fatalf("rotated page must carry the rotated image")
			}
			if res.Rotated.Bounds().Dx() <= 0 || res.Rotated.Bounds().Dy() <= 0 {
				t.Errorf("rotated image has empty bounds")
			}
		})
	}
}

func TestDeskewFlatPage(t *testing.T) {
	img := makeFlatPage(200, 260, 0.5)
	var logged []string
	res, err := Deskew(img, captureLogger(&logged))
	if err != nil {
		t.Fatalf("Deskew: %v", err)
	}
	if res.Changed {
		t.Errorf("uniform gray page should not be changed, got angle %.2f (confidence %.3f)", res.Angle, res.Confidence)
	}
	if res.Angle != 0 {
		t.Errorf("unchanged page angle = %.2f, want 0", res.Angle)
	}
	if res.Rotated != nil {
		t.Errorf("unchanged page Rotated should be nil")
	}
	if len(logged) == 0 {
		t.Errorf("expected a log message for the unchanged page")
	}
}

func TestDeskewNoisePage(t *testing.T) {
	// Texture noise that has no dominant structure must never be "fixed".
	img := makeNoisePage(220, 300, 12345, 0.40, 0.60)
	var logged []string
	res, err := Deskew(img, captureLogger(&logged))
	if err != nil {
		t.Fatalf("Deskew: %v", err)
	}
	if res.Changed {
		t.Errorf("noise page should not be changed, got angle %.2f (confidence %.3f)", res.Angle, res.Confidence)
	}
	if res.Rotated != nil {
		t.Errorf("unchanged page Rotated should be nil")
	}
}

// TestDeskewNoRotationAroundCenter guards against the deskew hallucinating a
// large angle on an already-straight-ish page — the spec's "unchanged when
// unsure" rule, with the explicit tolerance from the issue (|angle| < 1.5°).
// The table covers zero rotation, tiny rotation, flat and noise pages.
func TestDeskewNoRotationAroundCenter(t *testing.T) {
	base := makeTextPage(240, 320, 10, 10, 0.05)
	cases := []struct {
		name string
		img  *image.RGBA
	}{
		{"straight page", base},
		{"tiny 0.3 degree rotation", rotateImage(base, 0.3)},
		{"flat page", makeFlatPage(200, 260, 0.5)},
		{"noise page", makeNoisePage(220, 300, 99, 0.40, 0.60)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Deskew(tc.img, nil)
			if err != nil {
				t.Fatalf("Deskew: %v", err)
			}
			if math.Abs(res.Angle) >= 1.5 {
				t.Errorf("angle = %.2f° exceeds the 1.5° tolerance: %s", res.Angle, tc.name)
			}
		})
	}
}
