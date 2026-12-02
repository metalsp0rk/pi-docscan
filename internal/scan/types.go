package scan

import (
	"context"
	"errors"
	"time"
)

// Side is how many sides of the document are scanned in one request.
type Side int

const (
	// OneSide scans a single side of the pages.
	OneSide Side = iota
	// BothSides scans both sides of the pages (front and back).
	BothSides
)

// PagesIntent is how many pages the panel asked for.
type PagesIntent int

const (
	// ThisPage scans a single page (or one sheet of two sides).
	ThisPage PagesIntent = iota
	// WholeStack scans until the feeder is empty or the person stops.
	WholeStack
)

// ScanRequest is one document-level capture request from the panel.
type ScanRequest struct {
	JobID            string
	Device           string // resolved by SelectDevice; required
	Side             Side
	Pages            PagesIntent
	PageSize         string // letter|legal|a4|a5|receipt|auto|photo
	WidthMm          float64
	HeightMm         float64
	Mode             string // color|gray|lineart
	Resolution       int    // 200|300|600
	ADFReversesStack bool
	SkipBlankPages   bool
	Source           string        // profile-pinned source (issue #75); "" = the matrix below
	Timeout          time.Duration // single invocation; default 120s
}

// PromptKind is one of the panel interactions a scan needs mid-flight.
type PromptKind int

const (
	PromptFeederEmpty         PromptKind = iota // "Put the pages in the feeder." — Whole stack, feeder
	PromptFlatbedFlip                           // "Turn this sheet over."
	PromptFlatbedAddAnother                     // "Add another sheet" — Whole stack
	PromptFeederTurnOverStack                   // "Turn the stack over, keep the same order..."
)

// PromptAction is what the person chose for a prompt.
type PromptAction int

const (
	Proceed PromptAction = iota
	Done
	Cancel
)

// PromptHandler asks the panel for a decision. Errors abort the scan.
type PromptHandler func(ctx context.Context, kind PromptKind) (PromptAction, error)

// Result is the accepted outcome of a scan: page paths in reading order.
type Result struct {
	Pages   []string
	Skipped []string // blank pages skipped (log), when SkipBlankPages
}

// Typed errors, surfaced via wrapping; callers use errors.Is.
var (
	// ErrScanFailed wraps a non-zero exit from scanimage.
	ErrScanFailed = errors.New("scan: scanimage failed")
	// ErrTimeout wraps a single invocation that produced no progress.
	ErrTimeout = errors.New("scan: no progress within timeout")
	// ErrCancelled wraps a scan the person stopped (prompting Cancel).
	ErrCancelled = errors.New("scan: cancelled")
	// ErrClosedForSize wraps a page size the bed cannot hold.
	ErrClosedForSize = errors.New("scan: page size exceeds bed")
)

// Geometry is a resolved page size in millimeters.
type Geometry struct {
	WidthMm  float64
	HeightMm float64
}

// Runner is the seam for shelling out to scanimage. Production impl is
// ExecRunner; tests substitute fakes. All methods take the device either
// explicitly or from the request.
type Runner interface {
	LookPath() error
	ListDevices() ([]Device, error)
	Capabilities(device string) (*Capabilities, error)
	// RunScan runs scanimage in dir. On progress (byte output or a new file
	// appearing in dir) the watchdog resets; no progress within timeout ⇒
	// SIGTERM, 3s grace, SIGKILL, and an ErrTimeout-wrapped return.
	// Cancellation via ctx does the same and returns ErrCancelled-wrapped.
	// Note: Go forbids a variadic mid-signature, so cmd is a []string and
	// carries the full argv (sans `scanimage`).
	RunScan(ctx context.Context, cmd []string, dir string, timeout time.Duration, onProgress func()) error
}

// Capture performs document-level scans. All fields are injected; the
// struct is safe for one request at a time.
type Capture struct {
	Runner   Runner
	SpoolDir string // {spool.dir}/{job-id}
	Logger   func(msg string)
}

// defaultRunTimeout bounds a single progress-less invocation (spec § Scanner).
const defaultRunTimeout = 120 * time.Second

// BlankMeanBrightness is the mean luminance at/above which a page is treated
// as blank. Rationale (spec § Scanner): a full-white 300 dpi page averages
// ≈ 1.0; a grayscale scanned text page averages ≈ 0.5; the gap between
// them leaves 0.95 a clean, conservative cut that does not throw away
// faint content. Only a background-dominant page crosses it.
const BlankMeanBrightness = 0.95

// signGrace is the window between SIGTERM and SIGKILL on an invocation
// that has stopped making progress. Kept a package variable so tests can
// shorten it.
var signGrace = 3 * time.Second
