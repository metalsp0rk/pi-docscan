package process

import (
	"context"
	"errors"
	"fmt"
	"image"
)

// DeskewStage rotates each page in-place (per spec, deskew precedes sharpen).
// Disabled stages are not called.
type DeskewStage struct {
	Enabled    bool
	Logger     func(msg string) // nil = silent
	AngleRange float64          // ± search range; 0 = default (issue #60)
}

func (s DeskewStage) Name() string    { return "deskew" }
func (s DeskewStage) Available() bool { return s.Enabled }

func (s DeskewStage) Apply(_ context.Context, in PageSet) (PageSet, error) {
	pages := make([]*image.RGBA, 0, len(in.Pages))
	for i, page := range in.Pages {
		if page == nil {
			return in, &ContractError{Stage: "deskew", Err: fmt.Errorf("page %d is nil", i)}
		}
		res, err := DeskewWith(page, s.AngleRange, s.Logger)
		if err != nil {
			// nil/empty image — a programmer error, not a job-level failure.
			return in, &ContractError{Stage: "deskew", Err: err}
		}
		if res.Changed && res.Rotated != nil {
			pages = append(pages, res.Rotated)
		} else {
			pages = append(pages, page)
		}
	}
	out := in
	out.Pages = pages
	return out, nil
}

// SharpenStage applies the in-process unsharp mask per page. Radius/Amount
// 0 selects the mild fixed defaults (SharpenDefaultRadius/Amount).
type SharpenStage struct {
	Enabled bool
	Radius  float64
	Amount  float64
}

func (s SharpenStage) Name() string    { return "sharpen" }
func (s SharpenStage) Available() bool { return s.Enabled }

func (s SharpenStage) Apply(_ context.Context, in PageSet) (PageSet, error) {
	radius := s.Radius
	if radius <= 0 {
		radius = SharpenDefaultRadius
	}
	amount := s.Amount
	if amount <= 0 {
		amount = SharpenDefaultAmount
	}
	pages := make([]*image.RGBA, 0, len(in.Pages))
	for i, page := range in.Pages {
		if page == nil {
			return in, &ContractError{Stage: "sharpen", Err: fmt.Errorf("page %d is nil", i)}
		}
		pages = append(pages, SharpenWith(page, radius, amount))
	}
	out := in
	out.Pages = pages
	return out, nil
}

// PDFStage assembles one PDF at the profile's resolution. Enabled is
// always true in practice; the controller can disable it (no assembly).
type PDFStage struct {
	Resolution int
	Title      string
	Enabled    bool
}

func (s PDFStage) Name() string    { return "pdf" }
func (s PDFStage) Available() bool { return s.Enabled }

func (s PDFStage) Apply(_ context.Context, in PageSet) (PageSet, error) {
	if s.Resolution <= 0 {
		return in, &ContractError{Stage: "pdf", Err: fmt.Errorf("invalid resolution %d", s.Resolution)}
	}
	if len(in.Pages) == 0 {
		return in, &ContractError{Stage: "pdf", Err: errors.New("no pages")}
	}
	for i, page := range in.Pages {
		if page == nil {
			return in, &ContractError{Stage: "pdf", Err: fmt.Errorf("page %d is nil", i)}
		}
	}
	pdf, err := AssemblePDF(in.Pages, PDFMeta{Resolution: s.Resolution, Title: s.Title})
	if err != nil {
		return in, &ContractError{Stage: "pdf", Err: err}
	}
	out := in
	out.PDF = pdf
	return out, nil
}
