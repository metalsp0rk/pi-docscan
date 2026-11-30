package scan

import (
	"bytes"
	"image/png"
)

// IsBlank decodes a PNG and reports whether it is blank: mean luminance at
// or above BlankMeanBrightness. That threshold is documented on the const —
// a full-white page is ≈ 1.0 and a text page is ≈ 0.5, so a blank page is
// unmistakable and a faint page survives.
func IsBlank(img []byte) bool {
	r, err := png.Decode(bytes.NewReader(img))
	if err != nil {
		return false
	}
	b := r.Bounds()
	var sum, n float64
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := r.At(x, y)
			rr, gg, bb, _ := c.RGBA()
			lum := (0.2126*float64(rr) + 0.7152*float64(gg) + 0.0722*float64(bb)) / 0xFFFF
			sum += lum
			n++
		}
	}
	if n == 0 {
		return false
	}
	return sum/n >= BlankMeanBrightness
}
