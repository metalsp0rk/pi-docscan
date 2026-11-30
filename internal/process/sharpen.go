package process

import (
	"image"
	"image/color"
	"math"
)

// SharpenDefaultRadius is the mild default blur radius, in pixels, for the
// unsharp mask. Sized for 300 dpi text: a 2–3px box kernel that lifts stroke
// edges without halos on photos. Photo profiles ship with the sharpen stage
// off at the pipeline level; this package only provides the fixed-parameter
// operation.
const SharpenDefaultRadius = 1.5

// SharpenDefaultAmount is the mild default sharpen amount: the fraction of
// the local (orig − blur) delta added back. 0.35 lifts text edges visibly
// without starring artifacts on photographs.
const SharpenDefaultAmount = 0.35

// Sharpen returns an unsharp-masked copy of img with the mild fixed default
// parameters. The input is not modified.
func Sharpen(img *image.RGBA) *image.RGBA {
	return SharpenWith(img, SharpenDefaultRadius, SharpenDefaultAmount)
}

// SharpenWith is the explicit-parameter variant of Sharpen:
//
//	out = orig + (orig − blur(orig)) × amount
//
// applied channel-wise with a white-point-preserving box blur (clamped edges).
// Values are clamped to uint8. White stays white: orig = blur = 255 ⇒ out = 255.
// Returns a new image; the input is untouched.
func SharpenWith(img *image.RGBA, radius, amount float64) *image.RGBA {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	blurred := boxBlur(img, radius)

	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			br, bg, bb, _ := blurred.At(x, y).RGBA()

			nr := int(math.Round(float64(r) + (float64(r)-float64(br))*amount))
			ng := int(math.Round(float64(g) + (float64(g)-float64(bg))*amount))
			nb := int(math.Round(float64(bl) + (float64(bl)-float64(bb))*amount))
			if nr < 0 {
				nr = 0
			} else if nr > 65535 {
				nr = 65535
			}
			if ng < 0 {
				ng = 0
			} else if ng > 65535 {
				ng = 65535
			}
			if nb < 0 {
				nb = 0
			} else if nb > 65535 {
				nb = 65535
			}
			out.SetRGBA(x, y, color.RGBA{uint8(nr >> 8), uint8(ng >> 8), uint8(nb >> 8), 255})
		}
	}
	return out
}

// boxBlur approximates a Gaussian blur with a single two-pass separable box
// blur, with clamped edges, in image space. Kernel half-width is round(radius)
// (minimum 1); the kernel is 2×half+1 taps per axis. Box blur is a
// deliberately cheap Gaussian approximation — plenty for mild sharpening and
// far cheaper than a real Gaussian at the sizes produced by the pipeline.
func boxBlur(img *image.RGBA, radius float64) *image.RGBA {
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	half := int(math.Round(radius))
	if half < 1 {
		half = 1
	}
	nTaps := float64(2*half + 1)

	// Horizontal pass.
	tmp := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sr, sg, sb float64
			for dx := -half; dx <= half; dx++ {
				xx := x + dx
				if xx < 0 {
					xx = 0
				} else if xx >= w {
					xx = w - 1
				}
				r, g, bl, _ := img.At(b.Min.X+xx, b.Min.Y+y).RGBA()
				sr += float64(r)
				sg += float64(g)
				sb += float64(bl)
			}
			n := nTaps
			tmp.SetRGBA(x, y, color.RGBA{uint8(math.Round(sr / n / 256)), uint8(math.Round(sg / n / 256)), uint8(math.Round(sb / n / 256)), 255})
		}
	}

	// Vertical pass.
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sr, sg, sb float64
			for dy := -half; dy <= half; dy++ {
				yy := y + dy
				if yy < 0 {
					yy = 0
				} else if yy >= h {
					yy = h - 1
				}
				r, g, bl, _ := tmp.At(x, yy).RGBA()
				sr += float64(r)
				sg += float64(g)
				sb += float64(bl)
			}
			n := nTaps
			out.SetRGBA(x, y, color.RGBA{uint8(math.Round(sr / n / 256)), uint8(math.Round(sg / n / 256)), uint8(math.Round(sb / n / 256)), 255})
		}
	}
	return out
}
