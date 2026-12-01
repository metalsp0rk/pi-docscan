package ocr

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TesseractTimeout bounds a single tesseract invocation. OCR can legitimately
// run long (a page of a large stack), so this is generous — but a stalled
// tesseract must not hang the pipeline forever.
const TesseractTimeout = 10 * time.Minute

const (
	reasonOff          = "OCR is off"
	reasonNotInstalled = "tesseract not installed"
	reasonFailed       = "tesseract failed"
)

// Apply runs OCR on the assembled image PDF (primary), falling back to the
// page images when tesseract cannot accept the PDF, and validates the output.
// Caller copies the returned PDF into the spool; the image PDF is kept on
// failure (Result.Skipped). The job is never failed for OCR reasons.
func Apply(ctx context.Context, input PDFInput, opts Options) (Result, error) {
	if opts.TempDir == "" {
		return Result{}, fmt.Errorf("ocr: TempDir is required")
	}
	if opts.Mode == ModeOff {
		return Result{Skipped: true, Reason: reasonOff}, nil
	}
	if len(input.PDF) == 0 && len(input.Pages) == 0 {
		return Result{}, fmt.Errorf("ocr: no input PDF or page images")
	}
	language := opts.Language
	if language == "" {
		language = "eng"
	}
	log := func(msg string) {
		if opts.Logger != nil {
			opts.Logger(msg)
		}
	}
	log(fmt.Sprintf("ocr: language %s", language))

	available := tesseractAvailable(opts)
	mode := ResolveMode(opts.Mode, opts.DestType, available)
	if !available {
		return Result{Skipped: true, Reason: reasonNotInstalled}, nil
	}
	if mode == ModeOff {
		return Result{Skipped: true, Reason: reasonOff}, nil
	}

	if len(input.PDF) > 0 {
		log("ocr: primary path (PDF input)")
		res, done := applyPrimary(ctx, input, opts, language)
		if done {
			return res, nil
		}
		log("ocr: tesseract cannot accept the PDF; falling back to page images")
	}

	if len(input.Pages) == 0 {
		return Result{Skipped: true, Reason: reasonFailed}, nil
	}
	return applyFallback(ctx, input, opts, language), nil
}

func tesseractAvailable(opts Options) bool {
	if opts.LookPath == nil {
		return false
	}
	path, err := opts.LookPath()
	return err == nil && path != ""
}

// applyPrimary tries tesseract on the assembled image PDF. On success it logs
// and returns Result{PDF: data}; on any failure it returns done=false so the
// caller can fall back to page images. A validation mismatch is a definitive
// skip — it is returned as Result with done=true so no fallback is attempted
// (a mismatched PDF is kept exactly as-is per spec).
func applyPrimary(ctx context.Context, input PDFInput, opts Options, language string) (Result, bool) {
	outBase := filepath.Join(opts.TempDir, "ocr-primary")
	inPath := filepath.Join(opts.TempDir, "ocr-input.pdf")
	if err := os.WriteFile(inPath, input.PDF, 0o600); err != nil {
		return Result{Skipped: true, Reason: reasonFailed}, true
	}
	args := []string{inPath, outBase, "-l", language, "pdf"}
	if _, err := opts.Run(ctx, args...); err != nil {
		return Result{Skipped: true, Reason: reasonFailed}, false // fallback
	}
	data, err := os.ReadFile(outBase + ".pdf")
	if err != nil || len(data) == 0 {
		return Result{Skipped: true, Reason: reasonFailed}, false // fallback
	}
	expected := expectedPageCount(input)
	got := countPDFPages(data)
	if expected == 0 {
		return Result{Skipped: true, Reason: "cannot determine input page count"}, true
	}
	if got != expected {
		return Result{Skipped: true, Reason: fmt.Sprintf("page count mismatch: got %d, want %d", got, expected)}, true
	}
	return Result{PDF: data}, true
}

// applyFallback OCRs each page image individually, then merges the per-page
// PDFs into the document tesseract could not produce in one pass (issue
// #39). A merge or page-count failure skips the stage like any other OCR
// failure — the image PDF ships and the person sees "Skipped: text".
func applyFallback(ctx context.Context, input PDFInput, opts Options, language string) Result {
	var pagePDFs [][]byte
	for i, page := range input.Pages {
		outBase := filepath.Join(opts.TempDir, fmt.Sprintf("ocr-page-%d", i))
		inPath := filepath.Join(opts.TempDir, fmt.Sprintf("ocr-page-%d.png", i))
		if err := os.WriteFile(inPath, page, 0o600); err != nil {
			return Result{Skipped: true, Reason: fmt.Sprintf("tesseract failed (page %d): %s", i, err)}
		}
		args := []string{inPath, outBase, "-l", language, "pdf"}
		if _, err := opts.Run(ctx, args...); err != nil {
			return Result{Skipped: true, Reason: fmt.Sprintf("tesseract failed (page %d): %s", i, err)}
		}
		data, err := os.ReadFile(outBase + ".pdf")
		if err != nil || len(data) == 0 {
			return Result{Skipped: true, Reason: fmt.Sprintf("tesseract failed (page %d)", i)}
		}
		pagePDFs = append(pagePDFs, data)
	}
	merged, err := mergePagePDFs(ctx, pagePDFs)
	if err != nil {
		return Result{Skipped: true, Reason: "ocr fallback output cannot be merged"}
	}
	got, err := pdfPageCount(merged)
	if err != nil {
		return Result{Skipped: true, Reason: "ocr fallback output cannot be verified"}
	}
	if got != len(input.Pages) {
		return Result{Skipped: true, Reason: fmt.Sprintf("page count mismatch: got %d, want %d", got, len(input.Pages))}
	}
	return Result{PDF: merged}
}
