package process

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"

	"github.com/go-pdf/fpdf"
)

// PDFMeta describes one finished job's PDF.
type PDFMeta struct {
	Resolution int // e.g. 300 — pixels per inch
	Title      string
}

// AssemblePDF builds one PDF from the processed pages in order. Each page is
// the processed image, placed at the profile's resolution (page size in
// points = pixels / resolution × 72), over a white background — the white
// covers the corners that deskew rotation created. Images are embedded as PNG
// via github.com/go-pdf/fpdf (pure Go, no cgo); the choice is recorded in the
// commit that adds the dependency.
//
// fpdf's Image() re-reads the registered image on first use, so the PNG is
// registered via RegisterImageReader and the pages are then placed. Output is
// written to an in-memory buffer.
func AssemblePDF(pages []*image.RGBA, meta PDFMeta) ([]byte, error) {
	if len(pages) == 0 {
		return nil, errors.New("process: assemble PDF: no pages")
	}
	if meta.Resolution <= 0 {
		return nil, fmt.Errorf("process: assemble PDF: invalid resolution %d", meta.Resolution)
	}
	if pages[0] == nil {
		return nil, errors.New("process: assemble PDF: page 0 is nil")
	}

	wPt0 := pagePoints(pages[0], meta.Resolution)
	pdf := fpdf.NewCustom(&fpdf.InitType{
		OrientationStr: "P",
		UnitStr:        "pt",
		Size:           fpdf.SizeType{Wd: wPt0.width, Ht: wPt0.height},
	})
	if meta.Title != "" {
		pdf.SetTitle(meta.Title, true)
	}

	for i, page := range pages {
		if page == nil {
			return nil, fmt.Errorf("process: assemble PDF: page %d is nil", i)
		}
		pt := pagePoints(page, meta.Resolution)
		pdf.AddPageFormat("P", fpdf.SizeType{Wd: pt.width, Ht: pt.height})

		// White page background — the rotation margin.
		pdf.SetFillColor(255, 255, 255)
		pdf.Rect(0, 0, pt.width, pt.height, "F")

		var buf bytes.Buffer
		if err := png.Encode(&buf, page); err != nil {
			return nil, fmt.Errorf("process: assemble PDF: encode page %d: %w", i, err)
		}
		name := fmt.Sprintf("page-%d", i)
		pdf.RegisterImageReader(name, "png", bytes.NewReader(buf.Bytes()))
		pdf.Image(name, 0, 0, pt.width, pt.height, false, "png", 0, "")
	}

	var out bytes.Buffer
	if err := pdf.Output(&out); err != nil {
		return nil, fmt.Errorf("process: assemble PDF: %w", err)
	}
	return out.Bytes(), nil
}

type pagePointsT struct{ width, height float64 }

func pagePoints(page *image.RGBA, resolution int) pagePointsT {
	b := page.Bounds()
	return pagePointsT{
		width:  float64(b.Dx()) / float64(resolution) * 72,
		height: float64(b.Dy()) / float64(resolution) * 72,
	}
}
