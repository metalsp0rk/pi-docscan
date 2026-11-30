package scan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// Capture.Scan runs the panel-intent matrix (spec § Scanner) and writes
// one PNG per page into the spool dir. Pages are numbered 1-based,
// zero-padded 3 (pages/NNN.png).
func (c *Capture) Scan(ctx context.Context, req ScanRequest, prompt PromptHandler) (*Result, error) {
	if c == nil || c.Runner == nil {
		return nil, errors.New("scan: no runner configured")
	}
	if c.SpoolDir == "" {
		return nil, errors.New("scan: no spool dir configured")
	}
	if req.JobID == "" {
		return nil, errors.New("scan: job id required")
	}
	if req.Device == "" {
		return nil, errors.New("scan: device required")
	}

	caps, err := c.Runner.Capabilities(req.Device)
	if err != nil {
		return nil, fmt.Errorf("scan: capabilities: %w", err)
	}
	geom, err := c.ResolveGeometry(req, caps)
	if err != nil {
		return nil, err // ErrClosedForSize; Scan may not start
	}
	args, err := c.BuildArgs(req, caps, geom)
	if err != nil {
		return nil, err
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}

	ctx2, cancel := context.WithCancel(ctx)
	defer cancel()

	jobRoot := spool.Root(c.SpoolDir, req.JobID)
	pagesDir := filepath.Join(jobRoot, "pages")
	if err := os.MkdirAll(pagesDir, 0o700); err != nil {
		return nil, fmt.Errorf("scan: create pages dir: %w", err)
	}

	switch {
	case req.Side == OneSide && req.Pages == ThisPage:
		return c.scanOneThisPage(ctx2, req, args, jobRoot, pagesDir, timeout)
	case req.Side == OneSide && req.Pages == WholeStack && caps.Feeder:
		return c.scanOneSideWholeStackFeeder(ctx2, req, args, jobRoot, pagesDir, timeout, prompt)
	case req.Side == OneSide && req.Pages == WholeStack:
		return c.scanFlatbedStack(ctx2, req, args, jobRoot, pagesDir, timeout, prompt)
	case req.Side == BothSides && caps.Duplex:
		return c.scanBothSidesDuplex(ctx2, req, args, jobRoot, pagesDir, timeout, prompt)
	case req.Side == BothSides && caps.Feeder:
		return c.scanBothSidesFeeder(ctx2, req, args, jobRoot, pagesDir, timeout, prompt)
	default:
		return c.scanBothSidesFlatbed(ctx2, req, args, jobRoot, pagesDir, timeout, prompt)
	}
}

// logf forwards a line to the optional Logger.
func (c *Capture) logf(msg string) {
	if c.Logger != nil {
		c.Logger(msg)
	}
}

// clearPages removes every page in pagesDir (best-effort). Used when a scan
// fails mid-flight: the job-so-far pages are discarded rather than shipped.
func clearPages(pagesDir string) {
	entries, err := os.ReadDir(pagesDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".png") || strings.HasSuffix(e.Name(), ".tmp") {
			os.Remove(filepath.Join(pagesDir, e.Name()))
		}
	}
}

// readPageBytes reads a file into memory (missing file is an error).
func readFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// promptFor runs the panel prompt; Done/Cancel propagate semantics.
func promptFor(ctx context.Context, prompt PromptHandler, kind PromptKind) (PromptAction, error) {
	if prompt == nil {
		return Proceed, nil
	}
	return prompt(ctx, kind)
}

// isCancelErr reports whether err was caused by cancellation.
func isCancelErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	return errors.Is(err, ErrCancelled)
}

// partial assembles the pages accepted so far and pairs them with the
// cancellation error. A read failure is a genuine error.
func (c *Capture) partial(req ScanRequest, jobRoot string, err error) (*Result, error) {
	res, rerr := c.assembleResult(req, jobRoot)
	if rerr != nil {
		return nil, rerr
	}
	return res, err
}

// assembleResult filters blank pages (when requested), returns the pages
// and the skipped log lines.
func (c *Capture) assembleResult(req ScanRequest, jobRoot string) (*Result, error) {
	pages, err := spool.ListPages(jobRoot)
	if err != nil {
		return nil, err
	}
	skipped := []string(nil)
	if req.SkipBlankPages {
		kept := make([]string, 0, len(pages))
		for _, p := range pages {
			data, err := readFile(p)
			if err != nil {
				return nil, fmt.Errorf("scan: read page %s: %w", p, err)
			}
			if IsBlank(data) {
				os.Remove(p)
				skipped = append(skipped, p)
				c.logf(fmt.Sprintf("blank page skipped: %s", filepath.Base(p)))
				continue
			}
			kept = append(kept, p)
		}
		pages = kept
	}
	return &Result{Pages: pages, Skipped: skipped}, nil
}
