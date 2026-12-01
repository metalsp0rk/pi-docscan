package ui

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"sync"
	"time"

	"gioui.org/layout"
	"gioui.org/op/paint"
	"gioui.org/widget"
)

// Thumbnail cache: spooled pages are large (300 dpi PNGs); each path is
// decoded once and downscaled to the box Check draws. A missing or broken
// page draws a placeholder card instead of failing the screen — the person
// can still remove it or send (the page bytes live in the spool; the panel
// only renders).

type thumbKey struct {
	path string
	mod  time.Time
}

type thumbCache struct {
	mu    sync.Mutex
	order []thumbKey
	data  map[thumbKey]*image.RGBA
	max   int
}

func newThumbCache(max int) *thumbCache {
	return &thumbCache{data: map[thumbKey]*image.RGBA{}, max: max}
}

// image returns the thumbnail for path fitted into box (aspect preserved),
// decoded and scaled on first use.
func (tc *thumbCache) image(path string, box image.Point) *image.RGBA {
	fi, err := os.Stat(path)
	if err != nil {
		return placeholder(box)
	}
	key := thumbKey{path: path, mod: fi.ModTime()}
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if img, ok := tc.data[key]; ok {
		return img
	}
	img := decodeScaled(path, box)
	tc.data[key] = img
	tc.order = append(tc.order, key)
	for len(tc.order) > tc.max {
		delete(tc.data, tc.order[0])
		tc.order = tc.order[1:]
	}
	return img
}

func decodeScaled(path string, box image.Point) *image.RGBA {
	f, err := os.Open(path)
	if err != nil {
		return placeholder(box)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return placeholder(box)
	}
	return scaleFit(src, box)
}

// scaleFit nearest-neighbour downscales src into a box-fitted RGBA:
// thumbnails on an 800×480 panel need speed and crisp edges, not
// photographic quality.
func scaleFit(src image.Image, box image.Point) *image.RGBA {
	b := src.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 || box.X <= 0 || box.Y <= 0 {
		return placeholder(box)
	}
	scale := float64(box.X) / float64(b.Dx())
	if h := float64(box.Y) / float64(b.Dy()); h < scale {
		scale = h
	}
	if scale > 1 {
		scale = 1
	}
	w, h := int(float64(b.Dx())*scale), int(float64(b.Dy())*scale)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*b.Dy()/h
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*b.Dx()/w
			dst.Set(x, y, src.At(sx, sy))
		}
	}
	return dst
}

var placeholderColor = color.NRGBA{R: 0x3a, G: 0x3a, B: 0x3a, A: 0xff}

func placeholder(box image.Point) *image.RGBA {
	w, h := box.X/2, box.Y*3/4
	if w < 8 {
		w = 8
	}
	if h < 8 {
		h = 8
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: placeholderColor}, image.Point{}, draw.Src)
	return img
}

// thumbWidget draws one cached thumbnail centered in the current area.
func (st *panelState) thumbWidget(gtx layout.Context, path string, box image.Point) layout.Dimensions {
	img := st.thumbs.image(path, box)
	im := widget.Image{Src: paint.NewImageOp(img)}
	return layout.Center.Layout(gtx, im.Layout)
}
