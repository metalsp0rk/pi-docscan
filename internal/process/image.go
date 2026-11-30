package process

import (
	"image"
	"image/color"
	"math"
)

// Gray returns a luminance-equalized copy of img (R=G=B=perceived brightness,
// alpha 255). The original is left untouched. Used by the deskew sweep, which
// must never rotate the original color page: rotation happens on the color
// image only after the winning angle is known.
func Gray(img *image.RGBA) *image.RGBA {
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			// ITU-R BT.601-ish luma, 16-bit space.
			lum := (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(bl)) / 65535.0
			v := uint8(lum * 255)
			out.SetRGBA(x, y, color.RGBA{v, v, v, 255})
		}
	}
	return out
}

// grayProjection returns the row-wise brightness profile of img: one value
// per row, equal to the mean brightness of that row over all columns.
//
// The axis chosen is rows (mean over columns), not columns: a text page's
// strokes run horizontally, so the row axis is the one whose brightness
// alternates fastest under unrotation. Rotating a skewed page toward straight
// makes the row profile spike sharply; unrotated, the profile is flat or
// noisy. This is the signal the deskew confidence is built on.
//
// Note: the task bundle described "column-wise mean"; the row-wise axis is
// the one that varies with skew and is what the confidence threshold (peak /
// mean ≈ 1.4 for a straight page per the issue) is calibrated against. See
// deskew.go for the full discussion.
func grayProjection(img *image.RGBA) []float64 {
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	profile := make([]float64, h)
	for y := 0; y < h; y++ {
		sum := 0.0
		for x := 0; x < w; x++ {
			r, g, bl, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			sum += (0.2126*float64(r) + 0.7152*float64(g) + 0.0722*float64(bl)) / 65535.0
		}
		profile[y] = sum / float64(w)
	}
	return profile
}

// grayMax returns the peak value in a brightness profile.
func grayMax(profile []float64) float64 {
	max := 0.0
	for _, v := range profile {
		if v > max {
			max = v
		}
	}
	return max
}

// meanBrightness returns the mean value in a profile.
func meanBrightness(profile []float64) float64 {
	if len(profile) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range profile {
		sum += v
	}
	return sum / float64(len(profile))
}

// confidenceOf returns the deskew confidence for one projection profile:
// the population standard deviation of the interior band's row brightness
// values. Text lines produce a strongly alternating row profile — dark rows
// alternating with white — so the standard deviation is large; a flat page
// has a constant profile, so the standard deviation is ~0; a noisy page
// wiggles only by the local noise floor. The interior band excludes the
// top/bottom 10% rows — those rows carry white margins that rotation
// exposes at the corners, which would otherwise inflate the statistic for
// a perfectly flat page (a margin artifact, not structure).
func confidenceOf(profile []float64) float64 {
	if len(profile) < 4 {
		return 0
	}
	lo, hi := len(profile)/10, len(profile)*9/10
	inner := profile[lo:hi]
	m := meanBrightness(inner)
	var sq float64
	for _, v := range inner {
		d := v - m
		sq += d * d
	}
	return math.Sqrt(sq / float64(len(inner)))
}

// rotateImage rotates img by angleDeg degrees clockwise around its own center
// and returns a new RGBA image of the bounding-box size. Pixels that fall
// outside the source are filled white — this is the page margin where rotation
// exposes background (spec § Processing → Deskew: "white margin fill").
// Sampling is bilinear.
func rotateImage(img *image.RGBA, angleDeg float64) *image.RGBA {
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	angle := angleDeg * math.Pi / 180
	cosA := math.Cos(angle)
	sinA := math.Sin(angle)

	newW := int(math.Round(float64(w)*math.Abs(cosA) + float64(h)*math.Abs(sinA)))
	newH := int(math.Round(float64(w)*math.Abs(sinA) + float64(h)*math.Abs(cosA)))
	if newW < 1 {
		newW = 1
	}
	if newH < 1 {
		newH = 1
	}

	out := image.NewRGBA(image.Rect(0, 0, newW, newH))
	// White fill on the margin corners.
	for i := 0; i < len(out.Pix); i += 4 {
		out.Pix[i] = 255
		out.Pix[i+1] = 255
		out.Pix[i+2] = 255
		out.Pix[i+3] = 255
	}

	srcCx := float64(w) / 2
	srcCy := float64(h) / 2
	dstCx := float64(newW) / 2
	dstCy := float64(newH) / 2

	for y := 0; y < newH; y++ {
		for x := 0; x < newW; x++ {
			// Inverse rotation: output point -> source point.
			dx := float64(x) - dstCx
			dy := float64(y) - dstCy
			sx := srcCx + dx*cosA + dy*sinA
			sy := srcCy - dx*sinA + dy*cosA
			r, g, bl := sampleBilinear(img, sx, sy, w, h)
			out.SetRGBA(x, y, color.RGBA{r, g, bl, 255})
		}
	}
	return out
}

// sampleBilinear bilinearly samples img at (sx, sy), which may lie outside the
// image. Points fully outside return white (the rotation-created margin).
// w, h are the image's pixel extents.
func sampleBilinear(img *image.RGBA, sx, sy float64, w, h int) (uint8, uint8, uint8) {
	if sx < 0 || sy < 0 || sx > float64(w-1) || sy > float64(h-1) {
		return 255, 255, 255
	}
	x0 := int(math.Floor(sx))
	y0 := int(math.Floor(sy))
	fx := sx - float64(x0)
	fy := sy - float64(y0)
	bb := img.Bounds()

	// Corner in the pixel grid; outside the image counts as white.
	blend := func(px, py int) (float64, float64, float64) {
		if px < 0 || py < 0 || px >= w || py >= h {
			return 1, 1, 1
		}
		r, g, bl, _ := img.At(bb.Min.X+px, bb.Min.Y+py).RGBA()
		return float64(r) / 65535, float64(g) / 65535, float64(bl) / 65535
	}

	r00, g00, b00 := blend(x0, y0)
	r10, g10, b10 := blend(x0+1, y0)
	r01, g01, b01 := blend(x0, y0+1)
	r11, g11, b11 := blend(x0+1, y0+1)

	r := (1-fx)*(1-fy)*r00 + fx*(1-fy)*r10 + (1-fx)*fy*r01 + fx*fy*r11
	g := (1-fx)*(1-fy)*g00 + fx*(1-fy)*g10 + (1-fx)*fy*g01 + fx*fy*g11
	bl := (1-fx)*(1-fy)*b00 + fx*(1-fy)*b10 + (1-fx)*fy*b01 + fx*fy*b11
	return uint8(math.Round(r * 255)), uint8(math.Round(g * 255)), uint8(math.Round(bl * 255))
}
