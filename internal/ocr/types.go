package ocr

import "context"

// Mode is the local-OCR control knob.
type Mode int

const (
	ModeOff Mode = iota
	ModeOn
	ModeAuto
)

// Options controls how tesseract is invoked and where its scratch output goes.
// Mode and DestType are required — the caller passes the configured mode and
// the destination type so Apply can resolve auto via ResolveMode.
type Options struct {
	Mode     Mode   // configured mode; ModeAuto is resolved internally
	DestType string // destination type, used when Mode is ModeAuto
	Language string // default "eng"
	// LookPath probes tesseract availability; a nil probe counts as unavailable.
	LookPath func() (string, error)
	// Run invokes tesseract (stdout bytes; error on non-zero exit). The
	// production wiring lives in exec.go; tests substitute a fake.
	Run func(ctx context.Context, args ...string) ([]byte, error)
	// TempDir is caller-created scratch space for the input copy and the
	// tesseract output; Apply writes scratch files there.
	TempDir string
	// Logger is an info-level log; may be nil.
	Logger func(msg string)
}

// Result describes the outcome of a single OCR stage. On success PDF holds
// the OCR'd document — one PDF whether tesseract read the assembled PDF
// (primary) or the page images (fallback, merged here). On skip PDF is nil
// and Reason explains why.
type Result struct {
	PDF     []byte // OCR'd document on success
	Skipped bool
	Reason  string
}

// PDFInput is the assembled image PDF (primary candidate) plus the fallback
// page images (PNG bytes, same count as the PDF's pages).
type PDFInput struct {
	PDF   []byte
	Pages [][]byte
}
