package process

import (
	"fmt"
	"image"
)

// DeskewConfidenceThreshold is the minimum profile standard deviation a
// page must reach before its rotation is applied. A flat or noisy page
// has no dominant profile — every candidate angle gives similar std — and
// the winning angle is an unremarkable fluke. A text page with sharp
// horizontal strokes gives a strongly alternating row profile, so the std
// is large. Chosen at 0.15 by measurement on the generated sample pages
// in the test suite: a flat page sits at ~0.01, noise at ~0.05, and a text
// page at ~0.35-0.40. Do not lower it without re-measuring.
const DeskewConfidenceThreshold = 0.15

// DeskewMinConfidenceImprovement is the minimum relative improvement the
// winning angle must show over the page's own 0° profile:
// (bestRatio − straightRatio) / bestRatio. A straight page improves nothing,
// a noisy page improves by a fraction of statistical fluctuation, and only
// a rotated text page improves meaningfully (≈0.15-0.5 in the test suite).
// Chosen at 0.08 — comfortably above the noise floor, comfortably below
// text-page signal. Do not lower it without re-measuring.
const DeskewMinConfidenceImprovement = 0.08

// DeskewStraightTolerance is how much worse a straight page's profile must be
// at the winning angle before it is treated as needing rotation. A page that
// is already straight wins the sweep at angle ≈ 0 with a ratio within this
// epsilon of the global peak; returning it unchanged is the spec's
// "unchanged when unsure" rule.
const DeskewStraightTolerance = 0.03

const (
	// DeskewDefaultAngleRange is the ± search range in degrees (spec § Deskew).
	DeskewDefaultAngleRange = 10.0
	// DeskewDefaultStep is the coarse search step in degrees.
	DeskewDefaultStep = 0.1
	// DeskewRefineStep is the fine search step used once around the best hit.
	DeskewRefineStep = 0.02
)

// DeskewResult is the outcome of one deskew pass on a single page.
type DeskewResult struct {
	Rotated    *image.RGBA // nil when the page was returned unchanged
	Angle      float64     // winning angle in degrees (signed), 0 when unchanged
	Confidence float64     // relative improvement of the winning angle over the 0° profile (higher = more confident)
	Changed    bool        // true when the rotated page was produced
}

// Deskew rotates img so its text lines are horizontal, returning the winning
// angle and the rotated image. If the best confidence is below the named
// threshold, or the page is already straight (best angle ≈ 0 and the winning
// ratio is within tolerance of the straight-page ratio), the page is returned
// unchanged with Angle 0 — never rotate by a wild guess.
//
// logger, when non-nil, is called with a one-line log message with the angle
// and confidence whenever rotation changed the image OR when the page was
// returned unchanged (spec § Deskew: "log that").
func Deskew(img *image.RGBA, logger func(msg string)) (DeskewResult, error) {
	return DeskewWith(img, 0, logger)
}

// DeskewWith is Deskew with a ± search range in degrees (issue #60's
// pipeline knob): a narrow range fixes small tilts fast and cannot
// "find" a tilt it was not asked to look for; range<=0 means the
// default. Confidence thresholds are unchanged — only the sweep bounds
// move.
func DeskewWith(img *image.RGBA, rangeDeg float64, logger func(msg string)) (DeskewResult, error) {
	if img == nil {
		return DeskewResult{}, fmt.Errorf("process: deskew called with a nil image")
	}
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 {
		return DeskewResult{}, fmt.Errorf("process: deskew called with an empty image")
	}

	log := func(msg string) {
		if logger != nil {
			logger(msg)
		}
	}

	if rangeDeg <= 0 {
		rangeDeg = DeskewDefaultAngleRange
	}
	gray := Gray(img)
	bestAngle, bestRatio := findBestAngle(gray, rangeDeg)
	straightRatio := confidenceOf(grayProjection(gray))
	improvement := 0.0
	if bestRatio > 0 {
		improvement = (bestRatio - straightRatio) / bestRatio
	}

	// Three guards, all returning the page unchanged:
	//  1. already straight — the winning angle is ≈0 and within tolerance
	//     of the 0° profile;
	//  2. no text signal — the best angle std is below the recorded floor;
	//  3. no meaningful improvement over the current page (noise wiggles).
	if straightRatio >= bestRatio-DeskewStraightTolerance ||
		bestRatio < DeskewConfidenceThreshold ||
		improvement < DeskewMinConfidenceImprovement {
		log(fmt.Sprintf("deskew: page unchanged (best angle %.2f°, ratio %.3f, improvement %.3f)", bestAngle, bestRatio, improvement))
		return DeskewResult{Rotated: nil, Angle: 0, Confidence: improvement, Changed: false}, nil
	}

	rotated := rotateImage(img, bestAngle)
	log(fmt.Sprintf("deskew: rotated page by %.2f° (ratio %.3f, improvement %.3f)", bestAngle, bestRatio, improvement))
	return DeskewResult{Rotated: rotated, Angle: bestAngle, Confidence: improvement, Changed: true}, nil
}

// findBestAngle sweeps candidate angles over the given ± range, then refines
// once around the best coarse hit. It returns the winning angle (degrees,
// clockwise-positive in image space) and the winning ratio.
func findBestAngle(gray *image.RGBA, rangeDeg float64) (angle float64, ratio float64) {
	for candidate := -rangeDeg; candidate <= rangeDeg+1e-9; candidate += DeskewDefaultStep {
		r := confidenceOf(grayProjection(rotateImage(gray, candidate)))
		if r > ratio {
			ratio = r
			angle = candidate
		}
	}
	// One refinement pass around the best coarse hit.
	low := angle - DeskewDefaultStep
	for candidate := low; candidate <= angle+DeskewDefaultStep+1e-9; candidate += DeskewRefineStep {
		r := confidenceOf(grayProjection(rotateImage(gray, candidate)))
		if r > ratio {
			ratio = r
			angle = candidate
		}
	}
	return angle, ratio
}
