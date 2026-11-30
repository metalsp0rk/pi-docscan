package process

import (
	"image"
	"image/color"
	"testing"
)

// halfEdgePage builds a page whose left half is bright gray and whose right
// half is dark gray with a sharp vertical edge in the middle.
func halfEdgePage(w, h int, leftColor, rightColor uint8) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w/2; x++ {
		for y := 0; y < h; y++ {
			img.SetRGBA(x, y, color.RGBA{leftColor, leftColor, leftColor, 255})
		}
	}
	for x := w / 2; x < w; x++ {
		for y := 0; y < h; y++ {
			img.SetRGBA(x, y, color.RGBA{rightColor, rightColor, rightColor, 255})
		}
	}
	return img
}

// meanLuminance of the pixels within column [x0, x1).
func meanLuminance(img *image.RGBA, x0, x1, y0, y1 int) float64 {
	var sum float64
	var count int
	b := img.Bounds()
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			sum += (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(bl)) / 65535.0
			count++
		}
	}
	if count == 0 {
		return 0
	}
	return sum / float64(count)
}

// edgeContrast is the difference between the mean luminance of the ten pixels
// immediately left of the edge and the ten pixels immediately right of it.
func edgeContrast(img *image.RGBA, edge int, y0, y1 int) float64 {
	left := meanLuminance(img, edge-10, edge, y0, y1)
	right := meanLuminance(img, edge, edge+10, y0, y1)
	return left - right
}

func TestSharpenIncreasesEdgeContrast(t *testing.T) {
	img := halfEdgePage(120, 80, 217, 38) // left ~0.85, right ~0.15

	was := edgeContrast(img, 60, 0, 80)
	if was <= 0 {
		t.Fatalf("precondition failed: edge contrast %.3f", was)
	}

	// Stronger-than-default parameters so local edge enhancement is clearly
	// measurable; the defaults are mild by design (see SharpenDefaultRadius).
	out := SharpenWith(img, 3.0, 0.5)
	after := edgeContrast(out, 60, 0, 80)

	if after <= was {
		t.Errorf("edge contrast did not increase: before %.3f, after %.3f", was, after)
	} else if after < was*1.05 {
		t.Errorf("edge contrast increased only marginally: before %.3f, after %.3f (want >= %.3f)", was, after, was*1.05)
	}

	// The sharpened output must differ from the input — otherwise this test
	// would pass vacuously.
	changed := 0
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			a, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			ra, ga, bla, _ := out.At(x, y).RGBA()
			if a != ra || g != ga || bl != bla {
				changed++
			}
		}
	}
	if changed == 0 {
		t.Errorf("expected some pixels to change after sharpening")
	}
}

func TestSharpenPreservesInput(t *testing.T) {
	img := halfEdgePage(64, 48, 217, 38)
	before := make([]uint8, len(img.Pix))
	copy(before, img.Pix)
	_ = Sharpen(img)
	for i := range img.Pix {
		if img.Pix[i] != before[i] {
			t.Fatalf("Sharpen modified the input image at index %d", i)
		}
	}
}
