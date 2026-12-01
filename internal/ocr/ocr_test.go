package ocr

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/go-pdf/fpdf"
)

// fakePDF is a minimal stand-in that the page-count parser can read:
// a writeable "/Count N" tree, mirroring what process.AssemblePDF emits.
func fakePDF(pages int) []byte {
	return []byte(fmt.Sprintf(
		"%%PDF-1.4\n1 0 obj\n<</Type /Pages /Count %d>>\nendobj\n%%%%EOF\n",
		pages,
	))
}

// pngFixture is a tiny valid PNG written in the test, not from assets.
func pngFixture(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode fixture PNG: %v", err)
	}
	return buf.Bytes()
}

// fakeRunner builds a fake tesseract. The write callback receives the args
// passed by the production wiring and returns the bytes the fake "tesseract"
// produces for <outputbase>.pdf; a non-nil error simulates a failed run.
func fakeRunner(t *testing.T, write func(args []string) ([]byte, error)) func(context.Context, ...string) ([]byte, error) {
	t.Helper()
	return func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) < 2 {
			return nil, fmt.Errorf("fake tesseract: expected [input, outputbase, -l, lang, pdf]")
		}
		outBase := args[1]
		out, err := write(args)
		if err != nil {
			return nil, err
		}
		if out != nil {
			if err := os.WriteFile(outBase+".pdf", out, 0o600); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
}

func fakeOptions(tmp string, run func(context.Context, ...string) ([]byte, error)) Options {
	return Options{
		Mode:     ModeOn,
		DestType: "path",
		Language: "eng",
		LookPath: func() (string, error) { return "/usr/bin/tesseract", nil },
		Run:      run,
		TempDir:  tmp,
	}
}

func TestResolveModeMatrix(t *testing.T) {
	type row struct {
		mode  Mode
		dest  string
		avail bool
		want  Mode
	}
	rows := []row{
		{ModeOff, "paperless", true, ModeOff},
		{ModeOff, "paperless", false, ModeOff},
		{ModeOff, "path", true, ModeOff},
		{ModeOff, "sftp", false, ModeOff},
		{ModeOn, "paperless", true, ModeOn},
		{ModeOn, "path", false, ModeOn},
		{ModeOn, "sftp", true, ModeOn},
		{ModeAuto, "paperless", true, ModeOff},
		{ModeAuto, "paperless", false, ModeOff},
		{ModeAuto, "paperless-ngx", true, ModeOff},
		{ModeAuto, "path", true, ModeOn},
		{ModeAuto, "sftp", true, ModeOn},
		{ModeAuto, "path", false, ModeOff},
		{ModeAuto, "sftp", false, ModeOff},
	}
	for _, r := range rows {
		got := ResolveMode(r.mode, r.dest, r.avail)
		if got != r.want {
			t.Errorf("ResolveMode(%d, %q, avail=%v) = %d, want %d", r.mode, r.dest, r.avail, got, r.want)
		}
	}
}

// realPDFPage builds a genuine one-page PDF with the same assembly library
// the pipeline uses, so the fallback merge (pdfcpu) can actually parse what
// the fake tesseract "produces".
func realPDFPage(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	doc := fpdf.New("P", "pt", "letter", "")
	doc.AddPage()
	if err := doc.Output(&buf); err != nil {
		t.Fatalf("build real pdf page: %v", err)
	}
	return buf.Bytes()
}

func TestApplyHappyPath(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{PDF: fakePDF(1), Pages: [][]byte{pngFixture(t)}}
	// Fake tesseract accepts the PDF; writes a one-page PDF.
	res, err := Apply(context.Background(), in, fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return fakePDF(1), nil
	})))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Skipped {
		t.Fatalf("unexpected skip: %s", res.Reason)
	}
	if len(res.PDF) == 0 {
		t.Fatalf("expected PDF bytes")
	}
	if !bytes.Equal(res.PDF, fakePDF(1)) {
		t.Errorf("PDF bytes differ from what tesseract wrote")
	}
}

func TestApplyFallsBackToPageImages(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{
		PDF:   fakePDF(2),
		Pages: [][]byte{pngFixture(t), pngFixture(t)},
	}
	// Fake tesseract: rejects PDF input, OCRs the page images into real
	// one-page PDFs (issue #39: those are now merged into one document).
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		if strings.HasSuffix(args[0], ".pdf") {
			return nil, fmt.Errorf("unsupported input type: pdf")
		}
		return realPDFPage(t), nil
	}))
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Skipped {
		t.Fatalf("unexpected skip: %s", res.Reason)
	}
	if got, _ := pdfPageCount(res.PDF); got != 2 {
		t.Fatalf("merged PDF has %d pages, want 2", got)
	}
}

func TestApplyFallbackMergeFailureSkips(t *testing.T) {
	// A fake tesseract that "produces" unparseable page PDFs: the merge
	// fails, the stage skips honestly, the job still ships its image PDF.
	tmp := t.TempDir()
	in := PDFInput{
		PDF:   fakePDF(2),
		Pages: [][]byte{pngFixture(t), pngFixture(t)},
	}
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		if strings.HasSuffix(args[0], ".pdf") {
			return nil, fmt.Errorf("unsupported input type: pdf")
		}
		return fakePDF(1), nil // not a real PDF — merge will choke
	}))
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped || res.Reason != "ocr fallback output cannot be merged" {
		t.Fatalf("res = %+v, want skip with the merge reason", res)
	}
}

func TestApplyFallbackSinglePage(t *testing.T) {
	// One page: the merge shortcut returns tesseract's PDF untouched.
	tmp := t.TempDir()
	real := realPDFPage(t)
	in := PDFInput{
		PDF:   fakePDF(1),
		Pages: [][]byte{pngFixture(t)},
	}
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		if strings.HasSuffix(args[0], ".pdf") {
			return nil, fmt.Errorf("unsupported input type: pdf")
		}
		return real, nil
	}))
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Skipped {
		t.Fatalf("unexpected skip: %s", res.Reason)
	}
	if !bytes.Equal(res.PDF, real) {
		t.Errorf("single-page fallback must pass the PDF through unchanged")
	}
}

func TestApplyPageCountMismatch(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{PDF: fakePDF(1), Pages: [][]byte{pngFixture(t)}}
	// Fake tesseract writes a 2-page PDF despite a 1-page input.
	res, err := Apply(context.Background(), in, fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return fakePDF(2), nil
	})))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped {
		t.Fatalf("expected skip on page-count mismatch")
	}
	if !strings.Contains(res.Reason, "mismatch") {
		t.Errorf("reason = %q, want it to mention the mismatch", res.Reason)
	}
	if len(res.PDF) != 0 {
		t.Errorf("mismatch must not return a PDF")
	}
}

func TestApplyEmptyOutput(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{PDF: fakePDF(1)} // no fallback pages
	// Fake tesseract exits 0 but produces nothing.
	res, err := Apply(context.Background(), in, fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return nil, nil
	})))
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped {
		t.Fatalf("expected skip on empty output")
	}
}

func TestApplyMissingTesseract(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{PDF: fakePDF(1)}
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		t.Fatal("never invoked when tesseract is missing")
		return nil, nil
	}))
	opts.LookPath = func() (string, error) { return "", fmt.Errorf("exec: not found") }
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped || res.Reason != "tesseract not installed" {
		t.Fatalf("got %+v, want skipped tesseract not installed", res)
	}
}

func TestApplyOCRFailureSkipped(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{
		PDF:   fakePDF(1),
		Pages: [][]byte{pngFixture(t), pngFixture(t)},
	}
	// Fake tesseract fails on every invocation (PDF primary and pages).
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return nil, fmt.Errorf("boom")
	}))
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped {
		t.Fatalf("expected skipped on absolute OCR failure")
	}
	if !strings.Contains(res.Reason, "tesseract failed") {
		t.Errorf("reason = %q, want tesseract failed", res.Reason)
	}
}

func TestApplyModeOff(t *testing.T) {
	tmp := t.TempDir()
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		t.Fatal("never invoked when OCR is off")
		return nil, nil
	}))
	opts.Mode = ModeOff
	in := PDFInput{PDF: fakePDF(1), Pages: [][]byte{pngFixture(t)}}
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped || res.Reason != "OCR is off" {
		t.Fatalf("got %+v, want skipped OCR is off", res)
	}
}

func TestApplyAutoPaperlessSkipped(t *testing.T) {
	tmp := t.TempDir()
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		t.Fatal("never invoked for paperless auto")
		return nil, nil
	}))
	opts.Mode = ModeAuto
	opts.DestType = "paperless"
	in := PDFInput{PDF: fakePDF(1), Pages: [][]byte{pngFixture(t)}}
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !res.Skipped || res.Reason != "OCR is off" {
		t.Fatalf("got %+v, want skipped OCR is off", res)
	}
}

func TestApplyBadInput(t *testing.T) {
	tmp := t.TempDir()
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return nil, nil
	}))
	if _, err := Apply(context.Background(), PDFInput{}, opts); err == nil {
		t.Fatalf("expected error for empty PDF and no pages")
	}
	if _, err := Apply(context.Background(), PDFInput{PDF: fakePDF(1)}, Options{}); err == nil {
		t.Fatalf("expected error for missing TempDir")
	}
}

func TestApplyPagesFallbackOnlyInput(t *testing.T) {
	tmp := t.TempDir()
	in := PDFInput{Pages: [][]byte{pngFixture(t), pngFixture(t)}}
	opts := fakeOptions(tmp, fakeRunner(t, func(args []string) ([]byte, error) {
		return realPDFPage(t), nil
	}))
	res, err := Apply(context.Background(), in, opts)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Skipped {
		t.Fatalf("unexpected skip: %s", res.Reason)
	}
	if got, _ := pdfPageCount(res.PDF); got != 2 {
		t.Fatalf("merged PDF has %d pages, want 2", got)
	}
}

func TestExpectedPageCount(t *testing.T) {
	if got := expectedPageCount(PDFInput{PDF: fakePDF(2)}); got != 2 {
		t.Errorf("expected 2, got %d", got)
	}
	if got := expectedPageCount(PDFInput{Pages: [][]byte{pngFixture(t), pngFixture(t)}}); got != 2 {
		t.Errorf("expected 2 from Pages, got %d", got)
	}
	if got := expectedPageCount(PDFInput{PDF: []byte("not a pdf")}); got != 0 {
		t.Errorf("expected 0 for unparsable PDF, got %d", got)
	}
}

func TestCountPDFPages(t *testing.T) {
	if got := countPDFPages(fakePDF(3)); got != 3 {
		t.Errorf("got %d, want 3", got)
	}
	// A PDF without /Count falls back to counting /Type /Page objects.
	txt := "%PDF-1.4\n<</Type /Pages>>\n<</Type /Page>>\n<</Type /Page>>\n"
	if got := countPDFPages([]byte(txt)); got != 2 {
		t.Errorf("got %d, want 2", got)
	}
}
