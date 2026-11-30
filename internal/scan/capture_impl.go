package scan

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// scanOneShotPage runs a one-page scan (flatbed). It writes pages/%03d.png
// in jobRoot. Cancellation keeps partial pages; other errors discard them.
func (c *Capture) scanOneShotPage(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, pageN int, timeout time.Duration) error {
	tmp := filepath.Join(jobRoot, fmt.Sprintf(".oneshot-%03d.tmp.png", pageN))
	absTmp := tmp
	if abs, err := filepath.Abs(tmp); err == nil {
		absTmp = abs
	}
	fullArgs := make([]string, 0, len(args)+1)
	fullArgs = append(fullArgs, args...)
	fullArgs = append(fullArgs, "--output-file="+absTmp)
	err := c.Runner.RunScan(ctx, fullArgs, pagesDir, timeout, func() {})
	if err != nil {
		os.Remove(absTmp)
		return err
	}
	data, err := readFile(absTmp)
	os.Remove(absTmp)
	if err != nil {
		return fmt.Errorf("scan: read one-shot page: %w", err)
	}
	if len(data) == 0 {
		return errors.New("scan: one-shot scan produced no output")
	}
	if err := spool.WritePage(jobRoot, pageN, data); err != nil {
		return fmt.Errorf("scan: write page: %w", err)
	}
	return nil
}

// batchArgs appends the batch-mode flags. Page files are written into the
// dir passed to RunScan (cmd.Dir).
func batchArgs(args []string) []string {
	out := make([]string, 0, len(args)+3)
	out = append(out, args...)
	return append(out, "--batch", "--batch-start=1", "--batch=%03d.png")
}

// scanOneThisPage: one side, one page. Preferred: flatbed (already picked
// by BuildArgs).
func (c *Capture) scanOneThisPage(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration) (*Result, error) {
	err := c.scanOneShotPage(ctx, req, args, jobRoot, pagesDir, 1, timeout)
	if err != nil {
		if isCancelErr(err) {
			return c.partial(req, jobRoot, err)
		}
		clearPages(pagesDir)
		return nil, err
	}
	return c.assembleResult(req, jobRoot)
}

// scanOneSideWholeStackFeeder: the whole stack through a feeder, one side.
func (c *Capture) scanOneSideWholeStackFeeder(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration, prompt PromptHandler) (*Result, error) {
	if err := askFeeder(ctx, prompt); err != nil {
		return c.partial(req, jobRoot, err)
	}
	fullArgs := batchArgs(args)
	err := c.Runner.RunScan(ctx, fullArgs, pagesDir, timeout, func() {})
	if err != nil {
		if isCancelErr(err) {
			return c.partial(req, jobRoot, err)
		}
		clearPages(pagesDir)
		return nil, err
	}
	discardTmp(pagesDir)
	return c.assembleResult(req, jobRoot)
}

// askFeeder prompts "Put the pages in the feeder." and maps Done/Cancel to
// typed errors.
func askFeeder(ctx context.Context, prompt PromptHandler) error {
	action, err := promptFor(ctx, prompt, PromptFeederEmpty)
	if err != nil {
		return err
	}
	if action == Done || action == Cancel {
		return ErrCancelled
	}
	return nil
}

// discardTmp removes stray temp files from the pages dir (best effort).
func discardTmp(pagesDir string) {
	entries, err := os.ReadDir(pagesDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			os.Remove(filepath.Join(pagesDir, e.Name()))
		}
	}
}

// scanFlatbedStack: whole stack, flatbed only. Page 1 is scanned first, then
// "Add another sheet" per sheet until the person says Done.
func (c *Capture) scanFlatbedStack(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration, prompt PromptHandler) (*Result, error) {
	pageN := 1
	if err := c.scanOneShotPage(ctx, req, args, jobRoot, pagesDir, pageN, timeout); err != nil {
		if isCancelErr(err) {
			return c.partial(req, jobRoot, err)
		}
		clearPages(pagesDir)
		return nil, err
	}
	for {
		action, err := promptFor(ctx, prompt, PromptFlatbedAddAnother)
		if err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
		if action == Done {
			return c.assembleResult(req, jobRoot)
		}
		if action == Cancel {
			return c.partial(req, jobRoot, ErrCancelled)
		}
		pageN++
		if err := c.scanOneShotPage(ctx, req, args, jobRoot, pagesDir, pageN, timeout); err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
	}
}

// scanBothSidesDuplex: hardware duplex, one invocation, trust the device's
// page order.
func (c *Capture) scanBothSidesDuplex(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration, prompt PromptHandler) (*Result, error) {
	if err := askFeeder(ctx, prompt); err != nil {
		return c.partial(req, jobRoot, err)
	}
	fullArgs := batchArgs(args)
	err := c.Runner.RunScan(ctx, fullArgs, pagesDir, timeout, func() {})
	if err != nil {
		if isCancelErr(err) {
			return c.partial(req, jobRoot, err)
		}
		clearPages(pagesDir)
		return nil, err
	}
	discardTmp(pagesDir)
	return c.assembleResult(req, jobRoot)
}

// interleave merges fronts and backs into reading order: front0, back0,
// front1, back1... With reverseBacks, the backs list is reversed before
// the merge (spec § Scanner: what the device feeds out).
func interleave(fronts, backs []string, reverseBacks bool) []string {
	if reverseBacks {
		mirrored := make([]string, len(backs))
		for i, b := range backs {
			mirrored[len(backs)-1-i] = b
		}
		backs = mirrored
	}
	n := len(fronts)
	if len(backs) < n {
		n = len(backs)
	}
	out := make([]string, 0, len(fronts)+len(backs))
	for i := 0; i < n; i++ {
		out = append(out, fronts[i], backs[i])
	}
	if len(fronts) > n {
		out = append(out, fronts[n:]...)
	}
	if len(backs) > n {
		out = append(out, backs[n:]...)
	}
	return out
}

// scanBothSidesFeeder: fronts → turn-over prompt → backs → interleave.
func (c *Capture) scanBothSidesFeeder(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration, prompt PromptHandler) (*Result, error) {
	frontsDir := filepath.Join(jobRoot, "fronts")
	backsDir := filepath.Join(jobRoot, "backs")
	if err := os.MkdirAll(frontsDir, 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(backsDir, 0o700); err != nil {
		return nil, err
	}
	if err := askFeeder(ctx, prompt); err != nil {
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return c.partial(req, jobRoot, err)
	}
	fullArgs := batchArgs(args)
	if err := c.Runner.RunScan(ctx, fullArgs, frontsDir, timeout, func() {}); err != nil {
		if isCancelErr(err) {
			os.RemoveAll(backsDir)
			os.RemoveAll(frontsDir)
			return c.partial(req, jobRoot, err)
		}
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	fronts, err := stagedPages(frontsDir)
	if err != nil {
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	action, err := promptFor(ctx, prompt, PromptFeederTurnOverStack)
	if err != nil {
		if isCancelErr(err) {
			os.RemoveAll(backsDir)
			os.RemoveAll(frontsDir)
			return c.partial(req, jobRoot, err)
		}
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	if action == Cancel || action == Done {
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return c.partial(req, jobRoot, ErrCancelled)
	}
	if err := c.Runner.RunScan(ctx, fullArgs, backsDir, timeout, func() {}); err != nil {
		if isCancelErr(err) {
			os.RemoveAll(backsDir)
			os.RemoveAll(frontsDir)
			return c.partial(req, jobRoot, err)
		}
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	backs, err := stagedPages(backsDir)
	if err != nil {
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	order := interleave(fronts, backs, req.ADFReversesStack)
	if err := c.writeInterleaved(order, jobRoot, pagesDir); err != nil {
		os.RemoveAll(backsDir)
		os.RemoveAll(frontsDir)
		return nil, err
	}
	os.RemoveAll(backsDir)
	os.RemoveAll(frontsDir)
	return c.assembleResult(req, jobRoot)
}

// stagedPages lists NNN.png files in a staging dir, sorted by page number
// (zero-padded names sort correctly).
func stagedPages(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("scan: list staging pages: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".png") {
			paths = append(paths, filepath.Join(dir, e.Name()))
		}
	}
	return paths, nil
}

// writeInterleaved writes the ordered paths into pages/NNN.png.
func (c *Capture) writeInterleaved(order []string, jobRoot, pagesDir string) error {
	clearPages(pagesDir)
	for i, src := range order {
		data, err := readFile(src)
		if err != nil {
			return fmt.Errorf("scan: read staged page %s: %w", src, err)
		}
		if err := spool.WritePage(jobRoot, i+1, data); err != nil {
			return fmt.Errorf("scan: write page %d: %w", i+1, err)
		}
	}
	return nil
}

// scanBothSidesFlatbed: per sheet, front → flip prompt → back → next sheet.
func (c *Capture) scanBothSidesFlatbed(ctx context.Context, req ScanRequest, args []string, jobRoot, pagesDir string, timeout time.Duration, prompt PromptHandler) (*Result, error) {
	pageN := 1
	for {
		if err := c.scanOneShotPage(ctx, req, args, jobRoot, pagesDir, pageN, timeout); err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
		pageN++
		action, err := promptFor(ctx, prompt, PromptFlatbedFlip)
		if err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
		if action == Cancel {
			return c.partial(req, jobRoot, ErrCancelled)
		}
		if action == Done {
			return c.assembleResult(req, jobRoot)
		}
		if err := c.scanOneShotPage(ctx, req, args, jobRoot, pagesDir, pageN, timeout); err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
		pageN++
		if req.Pages == ThisPage {
			return c.assembleResult(req, jobRoot)
		}
		action, err = promptFor(ctx, prompt, PromptFlatbedAddAnother)
		if err != nil {
			if isCancelErr(err) {
				return c.partial(req, jobRoot, err)
			}
			clearPages(pagesDir)
			return nil, err
		}
		if action == Done {
			return c.assembleResult(req, jobRoot)
		}
		if action == Cancel {
			return c.partial(req, jobRoot, ErrCancelled)
		}
	}
}
