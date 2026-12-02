package process

import (
	"context"
	"fmt"
	"image"
)

// PageSet carries the pages (and the assembled PDF once built) through the
// pipeline. Images are in reading order; the PDF is produced at the pipeline's
// PDF stage.
type PageSet struct {
	Pages      []*image.RGBA
	ImagePaths []string // spool page paths in order ("pages/001.png")
	PDF        []byte   // the assembled image PDF; overwritten by OCR on success
	Resolution int      // profile resolution (stored for the PDF page size)
	Profile    string   // profile name (for logging and the panel)
	SpoolDir   string   // {spool.dir}/{job-id}
	JobID      string
}

// Stage is the pipeline's unit of work. Apply must be idempotent: a stage
// that returns a stage error does NOT fail the job — the pipeline records
// the skip and continues (Check shows the skipped stage). Errors that are
// programmer errors (nil image, etc.) are propagated as *ContractError.
type Stage interface {
	Name() string
	Available() bool
	Apply(ctx context.Context, in PageSet) (PageSet, error)
}

// ContractError marks a Stage error as a contract violation — a nil image,
// an invalid resolution, a missing required input — rather than a job-level
// failure. The pipeline propagates it; every other Apply error is recorded
// as a skip.
type ContractError struct {
	Stage string
	Err   error
}

func (e *ContractError) Error() string {
	return fmt.Sprintf("process: %s: %s", e.Stage, e.Err)
}

func (e *ContractError) Unwrap() error { return e.Err }

// OCR seam (documented, not implemented here): internal/ocr's Apply returns
// Result{PDF, Pages, Skipped, Reason} on the assembled PDF. The controller
// owns OCR — it maps the profile's OCR mode and tesseract availability onto
// an OCR-backed Stage via a small adapter (in internal/ocr or the controller)
// and appends it after the pdf stage, or keeps OCR as its own call. The
// pipeline deliberately does not import internal/ocr; adding a stage must
// not require editing the screen code.
//
// Capture is likewise not a Stage: it talks to hardware and can pause for a
// prompt. The controller calls it separately, before the pipeline.

// StageSelection is the profile-ish data the selection helper needs. It is a
// plain struct, so internal/process does not import internal/config — the
// controller maps config.ResolvedProfile onto it.
type StageSelection struct {
	Resolution int    // profile resolution (PDF page size)
	Deskew     bool   // profile deskew on
	Sharpen    bool   // profile sharpen on
	PDFTitle   string // PDF metadata title (e.g. the job title)
	// Pipeline knobs (issue #60): 0 means the built-in defaults.
	DeskewAngleRange float64 // ± search degrees
	SharpenAmount    float64 // unsharp strength
}

// SelectStages returns the ordered built-in stage list selected by the
// profile: deskew (if sel.Deskew) → sharpen (if sel.Sharpen) → pdf (always
// included; Available is pdfAvailable). OCR is intentionally not selected
// here — see the OCR seam above.
//
// Selection logic is deliberately thin: the controller decides which stages
// exist; this only builds the three in-process stages from profile values.
func SelectStages(sel StageSelection, pdfAvailable bool, log func(msg string)) []Stage {
	stages := make([]Stage, 0, 3)
	if sel.Deskew {
		stages = append(stages, DeskewStage{Enabled: true, Logger: log, AngleRange: sel.DeskewAngleRange})
	}
	if sel.Sharpen {
		amount := sel.SharpenAmount
		if amount <= 0 {
			amount = SharpenDefaultAmount
		}
		stages = append(stages, SharpenStage{
			Enabled: true,
			Radius:  SharpenDefaultRadius,
			Amount:  amount,
		})
	}
	stages = append(stages, PDFStage{
		Resolution: sel.Resolution,
		Title:      sel.PDFTitle,
		Enabled:    pdfAvailable,
	})
	return stages
}
