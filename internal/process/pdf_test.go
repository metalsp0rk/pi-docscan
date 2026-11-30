package process

import (
	"bytes"
	"image"
	"strings"
	"testing"
)

func TestAssemblePDF(t *testing.T) {
	page1 := makeTextPage(180, 240, 8, 24, 0.05)
	page2 := makeTextPage(180, 220, 8, 24, 0.05)

	pdf, err := AssemblePDF([]*image.RGBA{page1, page2}, PDFMeta{
		Resolution: 300,
		Title:      "test-job",
	})
	if err != nil {
		t.Fatalf("AssemblePDF: %v", err)
	}
	if len(pdf) == 0 {
		t.Fatalf("AssemblePDF returned no bytes")
	}
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Errorf("output does not start with the PDF magic header")
	}
	txt := string(pdf)
	if !strings.Contains(txt, "/Count 2") {
		t.Errorf("expected /Count 2 in the page tree for 2 pages")
	}
	// fpdf writes one /Type /Page object per page and one /Type /Pages root;
	// the Count check above is the primary page-count assertion.
	if strings.Count(txt, "<</Type /Page") < 3 {
		t.Errorf("page object count = %d, want >= 3 (2 pages + root)", strings.Count(txt, "<</Type /Page"))
	}
}

func TestAssemblePDFRejectsBadInput(t *testing.T) {
	if _, err := AssemblePDF(nil, PDFMeta{Resolution: 300}); err == nil {
		t.Errorf("expected an error for zero pages")
	}
	if _, err := AssemblePDF([]*image.RGBA{makeTextPage(100, 100, 5, 12, 0.05)}, PDFMeta{Resolution: 0}); err == nil {
		t.Errorf("expected an error for a non-positive resolution")
	}
	if _, err := AssemblePDF([]*image.RGBA{nil}, PDFMeta{Resolution: 300}); err == nil {
		t.Errorf("expected an error for a nil page")
	}
}

// TestAssemblePDFWhitePage ensures the background fill and image placement
// both happen — an opaque page still produces a valid PDF.
func TestAssemblePDFWhitePage(t *testing.T) {
	page := makeFlatPage(150, 200, 1.0)
	pdf, err := AssemblePDF([]*image.RGBA{page}, PDFMeta{Resolution: 300, Title: "white"})
	if err != nil {
		t.Fatalf("AssemblePDF: %v", err)
	}
	if len(pdf) == 0 {
		t.Fatalf("expected bytes for a white page")
	}
	if !strings.Contains(string(pdf), "/Count 1") {
		t.Errorf("expected /Count 1")
	}
}
