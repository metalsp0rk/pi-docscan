package ocr

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/pdfcpu/pdfcpu/pkg/api"
	"github.com/pdfcpu/pdfcpu/pkg/pdfcpu/model"
)

// pdfPageCount is the authoritative count for machine-built PDFs whose
// /Count entry may live inside compressed object streams that the repo's
// regex counter (validate.go) cannot see — merged output, chiefly.
func pdfPageCount(data []byte) (int, error) {
	return api.PageCount(context.Background(), bytes.NewReader(data), model.NewDefaultConfiguration())
}

// mergePagePDFs concatenates the per-page PDFs tesseract produced for the
// image fallback into one document, in order (issue #39: the fallback used
// to stop here because merging was thought to need a PDF tool — pdfcpu
// keeps it pure Go, so the fallback ships a searchable PDF exactly like
// the primary path).
//
// Each page PDF must be a real PDF; tesseract's own output always is, and
// the unit tests build theirs with the same assembly library the pipeline
// uses.
func mergePagePDFs(c context.Context, pagePDFs [][]byte) ([]byte, error) {
	switch len(pagePDFs) {
	case 0:
		return nil, fmt.Errorf("ocr: merge: nothing to merge")
	case 1:
		return pagePDFs[0], nil // a one-page document is already merged
	}
	rsc := make([]io.ReadSeeker, len(pagePDFs))
	for i, p := range pagePDFs {
		rsc[i] = bytes.NewReader(p)
	}
	var out bytes.Buffer
	if err := api.MergeRaw(c, rsc, &out, false, model.NewDefaultConfiguration()); err != nil {
		return nil, fmt.Errorf("ocr: merge: %w", err)
	}
	return out.Bytes(), nil
}
