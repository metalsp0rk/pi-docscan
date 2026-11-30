// Package process holds the in-process pipeline stages — deskew, sharpen,
// and one-PDF-per-job assembly — built over the standard image package and
// the pure-Go github.com/go-pdf/fpdf writer. It never shells out to an image
// tool, a PDF tool, or any other external binary
// (spec § Processing, § Decisions → Deskew and sharpen stay in-process).
//
// Order of stages: Deskew then Sharpen (sharpening a skewed page makes the
// skew costlier to measure — spec § Processing). PDF assembly consumes the
// processed images after both stages.
//
// Deskew uses a projection-profile sweep on a grayscale copy: the candidate
// rotation with the strongest row-wise brightness contrast wins, after a
// single refinement pass around the best hit. Pages whose best confidence is
// below the named threshold (or already straight) are returned unchanged.
//
// Sharpen is an unsharp mask with mild, named, fixed parameters — enough to
// help a 300 dpi text page without halos on photos. Photo profiles ship with
// the sharpen stage disabled at the pipeline level; this package only
// provides the fixed-parameter operation.
//
// PDF is assembled with one page per processed image, at the profile's
// resolution, with a white background where rotation created corners.
package process
