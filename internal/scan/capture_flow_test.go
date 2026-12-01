package scan

// Capture-flow tests (issue #18): the guard clauses, per-branch failure
// handling, prompt outcomes, and the cleanup contract — a scan that fails
// mid-flight discards the pages captured so far (clearPages + staging
// removal via the injected runner), while a cancellation keeps what was
// accepted (partial assembly).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// stubRunner is a fully injectable Runner with typed failures and call
// bookkeeping (the matrix tests keep using fakeRunner; this one adds error
// seams without touching their harness).
type stubRunner struct {
	caps     *Capabilities
	capsErr  error
	run      func(ctx context.Context, args []string, dir string, onProgress func()) error
	calls    [][]string
	dirs     []string
	timeouts []time.Duration
}

func (s *stubRunner) LookPath() error { return nil }

func (s *stubRunner) ListDevices() ([]Device, error) {
	return nil, errors.New("stubRunner: ListDevices unused")
}

func (s *stubRunner) Capabilities(string) (*Capabilities, error) {
	if s.capsErr != nil {
		return nil, s.capsErr
	}
	return s.caps, nil
}

func (s *stubRunner) RunScan(ctx context.Context, cmd []string, dir string, timeout time.Duration, onProgress func()) error {
	s.calls = append(s.calls, append([]string(nil), cmd...))
	s.dirs = append(s.dirs, dir)
	s.timeouts = append(s.timeouts, timeout)
	if s.run != nil {
		return s.run(ctx, cmd, dir, onProgress)
	}
	return nil
}

func mustNotExist(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s should not exist, stat err = %v", path, err)
	}
}

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// TestScanGuards: every precondition is rejected before any runner contact.
func TestScanGuards(t *testing.T) {
	caps := capsFlatbedOnly()
	full := ScanRequest{JobID: "job", Device: "FLATBED", PageSize: "letter"}
	tests := []struct {
		name    string
		c       *Capture
		req     ScanRequest
		wantSub string
	}{
		{
			name:    "nil capture has no runner",
			c:       nil,
			req:     full,
			wantSub: "no runner configured",
		},
		{
			name:    "capture without runner",
			c:       &Capture{SpoolDir: t.TempDir()},
			req:     full,
			wantSub: "no runner configured",
		},
		{
			name:    "capture without spool dir",
			c:       &Capture{Runner: &stubRunner{caps: caps}},
			req:     full,
			wantSub: "no spool dir configured",
		},
		{
			name:    "request without job id",
			c:       &Capture{Runner: &stubRunner{caps: caps}, SpoolDir: t.TempDir()},
			req:     ScanRequest{Device: "FLATBED", PageSize: "letter"},
			wantSub: "job id required",
		},
		{
			name:    "request without device",
			c:       &Capture{Runner: &stubRunner{caps: caps}, SpoolDir: t.TempDir()},
			req:     ScanRequest{JobID: "job", PageSize: "letter"},
			wantSub: "device required",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.c.Scan(context.Background(), tc.req, nil)
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantSub)
			}
		})
	}
}

func TestScanCapabilitiesFailureIsWrapped(t *testing.T) {
	stub := &stubRunner{capsErr: errors.New("device offline")}
	c := &Capture{Runner: stub, SpoolDir: t.TempDir()}
	_, err := c.Scan(context.Background(), ScanRequest{JobID: "j", Device: "X"}, nil)
	if err == nil {
		t.Fatal("want capabilities error")
	}
	if !strings.Contains(err.Error(), "capabilities") || !strings.Contains(err.Error(), "device offline") {
		t.Errorf("err = %v, want it to name the capability step and the cause", err)
	}
	if len(stub.calls) != 0 {
		t.Errorf("runner must not be called, calls = %d", len(stub.calls))
	}
}

func TestScanGeometryRejectedBeforeAnyRun(t *testing.T) {
	small := &Capabilities{
		Device: "TINY", Sources: []string{"Flatbed"}, Modes: []string{"Gray"},
		Resolutions: []int{300}, Unit: "mm",
		BedWidth: 100, BedHeight: 100, BedUnit: "mm",
	}
	spoolDir := t.TempDir()
	stub := &stubRunner{caps: small}
	c := &Capture{Runner: stub, SpoolDir: spoolDir}
	_, err := c.Scan(context.Background(), ScanRequest{
		JobID: "rej", Device: "TINY", PageSize: "letter", Mode: "gray", Resolution: 300,
	}, nil)
	if err == nil || !errors.Is(err, ErrClosedForSize) {
		t.Fatalf("want ErrClosedForSize, got %v", err)
	}
	if len(stub.calls) != 0 {
		t.Errorf("a closed-for-size page must never start a scan, calls = %d", len(stub.calls))
	}
	mustNotExist(t, spool.Root(spoolDir, "rej"))
}

func TestScanSpoolUnwritable(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Capture{Runner: &stubRunner{caps: capsFlatbedOnly()}, SpoolDir: blocker}
	_, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job", Device: "FLATBED", PageSize: "letter", Mode: "gray", Resolution: 300,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "create pages dir") {
		t.Fatalf("err = %v, want a pages-dir creation failure", err)
	}
}

// TestScanOneShotFailureDiscardsPages: a hard (non-cancel) run failure on
// the single-page path removes every page captured so far and the one-shot
// temp file, and returns the failure itself.
func TestScanOneShotFailureDiscardsPages(t *testing.T) {
	caps := capsFeederBothSides()
	stub := &stubRunner{caps: caps, run: func(ctx context.Context, args []string, dir string, onProgress func()) error {
		// Simulate a half-written page already accepted into pages/.
		if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("GARBAGE"), 0o600); err != nil {
			return err
		}
		return errors.New("lamp died")
	}}
	c := &Capture{Runner: stub, SpoolDir: t.TempDir()}
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "fail1", Device: caps.Device, Side: OneSide, Pages: ThisPage,
		PageSize: "letter", Mode: "gray", Resolution: 300, Timeout: 5 * time.Second,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "lamp died") {
		t.Fatalf("err = %v, want the runner failure", err)
	}
	if res != nil {
		t.Errorf("result = %v, want nil on a hard failure", res)
	}
	pagesDir := filepath.Join(spool.Root(c.SpoolDir, "fail1"), "pages")
	if got := dirEntries(t, pagesDir); len(got) != 0 {
		t.Errorf("pages dir must be cleared, still has %v", got)
	}
	jobRoot := spool.Root(c.SpoolDir, "fail1")
	for _, name := range dirEntries(t, jobRoot) {
		if strings.Contains(name, ".oneshot") {
			t.Errorf("one-shot temp file %q must be removed", name)
		}
	}
	if len(stub.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(stub.calls))
	}
	// The request's explicit timeout reaches the runner verbatim.
	if stub.timeouts[0] != 5*time.Second {
		t.Errorf("runner timeout = %v, want the request's 5s", stub.timeouts[0])
	}
}

// TestScanOneShotCancelKeepsPartialPages: cancellation is not a failure —
// the pages accepted before the stop are assembled and returned.
func TestScanOneShotCancelKeepsPartialPages(t *testing.T) {
	caps := capsFeederBothSides()
	c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
		if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("KEEP"), 0o600); err != nil {
			return err
		}
		return fmt.Errorf("scanimage: %w", context.Canceled)
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "cancel1", Device: caps.Device, Side: OneSide, Pages: ThisPage,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, nil)
	if err == nil || !isCancelErr(err) {
		t.Fatalf("err = %v, want a cancellation", err)
	}
	if got := readPages(t, res); !equalStrings(got, []string{"KEEP"}) {
		t.Errorf("pages = %v, want the accepted page kept", got)
	}
}

// TestScanOneShotEmptyOrMissingOutput: a run that exits cleanly but produced
// nothing is an error, not an empty success.
func TestScanOneShotEmptyOrMissingOutput(t *testing.T) {
	t.Run("empty output file", func(t *testing.T) {
		caps := capsFeederBothSides()
		c, _ := newCapture(t, caps, oneShotRespond([]string{""}))
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "empty", Device: caps.Device, Side: OneSide, Pages: ThisPage,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "no output") {
			t.Fatalf("err = %v, want the no-output error", err)
		}
	})
	t.Run("missing output file", func(t *testing.T) {
		caps := capsFeederBothSides()
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			return nil // exits clean, writes nothing
		})
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "missing", Device: caps.Device, Side: OneSide, Pages: ThisPage,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "read one-shot page") {
			t.Fatalf("err = %v, want the read-one-shot error", err)
		}
		jobRoot := spool.Root(c.SpoolDir, "missing")
		for _, name := range dirEntries(t, jobRoot) {
			if strings.Contains(name, ".oneshot") {
				t.Errorf("one-shot temp file %q must be removed after the failed read", name)
			}
		}
	})
}

// TestScanFlatbedStackPaths: prompt errors abort and discard, prompt cancel
// keeps what was scanned, and a later sheet failing discards everything.
func TestScanFlatbedStackPaths(t *testing.T) {
	caps := capsFlatbedOnly()

	t.Run("prompt error discards all pages", func(t *testing.T) {
		c, f := newCapture(t, caps, oneShotRespond([]string{"S1"}))
		bad := func(ctx context.Context, kind PromptKind) (PromptAction, error) {
			return Proceed, errors.New("panel gone")
		}
		res, err := c.Scan(context.Background(), ScanRequest{
			JobID: "pe", Device: caps.Device, Side: OneSide, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, bad)
		if err == nil || !strings.Contains(err.Error(), "panel gone") {
			t.Fatalf("err = %v, want the prompt error", err)
		}
		if res != nil {
			t.Errorf("res = %v, want nil", res)
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "pe"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared, got %v", got)
		}
		if len(f.callLog) != 1 {
			t.Errorf("calls = %d, want 1 (stopped at the prompt)", len(f.callLog))
		}
	})

	t.Run("prompt deadline-exceeded keeps accepted pages", func(t *testing.T) {
		c, _ := newCapture(t, caps, oneShotRespond([]string{"S1"}))
		expired := func(ctx context.Context, kind PromptKind) (PromptAction, error) {
			return Proceed, fmt.Errorf("screen: %w", context.DeadlineExceeded)
		}
		res, err := c.Scan(context.Background(), ScanRequest{
			JobID: "pd", Device: caps.Device, Side: OneSide, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, expired)
		if err == nil || !isCancelErr(err) {
			t.Fatalf("err = %v, want a cancellation verdict", err)
		}
		if got := readPages(t, res); !equalStrings(got, []string{"S1"}) {
			t.Errorf("pages = %v, want [S1] kept", got)
		}
	})

	t.Run("cancel at add-another keeps accepted pages", func(t *testing.T) {
		c, _ := newCapture(t, caps, oneShotRespond([]string{"S1"}))
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFlatbedAddAnother: {Cancel}})
		res, err := c.Scan(context.Background(), ScanRequest{
			JobID: "pc", Device: caps.Device, Side: OneSide, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
		if got := readPages(t, res); !equalStrings(got, []string{"S1"}) {
			t.Errorf("pages = %v, want [S1] kept", got)
		}
	})

	t.Run("second sheet failure discards everything", func(t *testing.T) {
		phase := 0
		c, f := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			phase++
			var path string
			for _, a := range args {
				if strings.HasPrefix(a, "--output-file=") {
					path = strings.TrimPrefix(a, "--output-file=")
				}
			}
			if path == "" {
				return errors.New("fake: missing --output-file")
			}
			content := "S1"
			if phase == 2 {
				content = "S2-BAD"
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				return err
			}
			if phase == 2 {
				return errors.New("paper jam")
			}
			if onProgress != nil {
				onProgress()
			}
			return nil
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFlatbedAddAnother: {Proceed}})
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "sf", Device: caps.Device, Side: OneSide, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if err == nil || !strings.Contains(err.Error(), "paper jam") {
			t.Fatalf("err = %v, want the second-sheet failure", err)
		}
		if len(f.callLog) != 2 {
			t.Errorf("calls = %d, want 2", len(f.callLog))
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "sf"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared after a mid-stack failure, got %v", got)
		}
	})
}

// TestScanFeederStackRunFailure: a batch run that dies discards the batch
// pages and reports the failure; a zero request timeout selects the
// documented default.
func TestScanFeederStackRunFailure(t *testing.T) {
	caps := capsFeederBothSides()
	stub := &stubRunner{caps: caps, run: func(ctx context.Context, args []string, dir string, onProgress func()) error {
		if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("HALF"), 0o600); err != nil {
			return err
		}
		return errors.New("feeder motor stalled")
	}}
	c := &Capture{Runner: stub, SpoolDir: t.TempDir()}
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
	_, err := c.Scan(context.Background(), ScanRequest{
		JobID: "ff", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err == nil || !strings.Contains(err.Error(), "feeder motor stalled") {
		t.Fatalf("err = %v, want the runner failure", err)
	}
	if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "ff"), "pages")); len(got) != 0 {
		t.Errorf("pages must be cleared, got %v", got)
	}
	// Zero request timeout → the single-invocation default (spec § Scanner).
	if len(stub.timeouts) != 1 || stub.timeouts[0] != defaultRunTimeout {
		t.Errorf("runner timeouts = %v, want [%v]", stub.timeouts, defaultRunTimeout)
	}
	// Batch mode was requested on the wire.
	if len(stub.calls) != 1 || !contains(stub.calls[0], "--batch") {
		t.Errorf("calls = %v, want one batch invocation", stub.calls)
	}
}

// TestScanDuplexFailurePaths: duplex cancel-at-prompt keeps (empty) partial
// state; a hard run failure clears the pages dir.
func TestScanDuplexFailurePaths(t *testing.T) {
	caps := capsDuplex()
	t.Run("cancel at feeder prompt", func(t *testing.T) {
		c, f := newCapture(t, caps, batchRespond([]string{"X"}))
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Cancel}})
		res, err := c.Scan(context.Background(), ScanRequest{
			JobID: "dc", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
		if len(res.Pages) != 0 {
			t.Errorf("pages = %v, want none", res.Pages)
		}
		if len(f.callLog) != 0 {
			t.Errorf("no scan should launch after cancel, calls = %d", len(f.callLog))
		}
	})
	t.Run("run failure clears pages", func(t *testing.T) {
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("HALF"), 0o600); err != nil {
				return err
			}
			return errors.New("duplex unit jammed")
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "df", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if err == nil || !strings.Contains(err.Error(), "jammed") {
			t.Fatalf("err = %v, want the run failure", err)
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "df"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared, got %v", got)
		}
	})
}

// TestScanBothSidesFeederAbortPaths: every abort point removes the fronts/
// backs staging directories and keeps the partial-acceptance contract.
func TestScanBothSidesFeederAbortPaths(t *testing.T) {
	caps := capsFeederBothSides()
	req := ScanRequest{Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300}

	abortRuns := func(t *testing.T, c *Capture, jobID string) {
		t.Helper()
		root := spool.Root(c.SpoolDir, jobID)
		mustNotExist(t, filepath.Join(root, "fronts"))
		mustNotExist(t, filepath.Join(root, "backs"))
	}

	t.Run("cancel at feeder prompt removes staging dirs", func(t *testing.T) {
		c, f := newCapture(t, caps, batchRespond([]string{"F"}))
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Cancel}})
		req.JobID = "bf1"
		res, err := c.Scan(context.Background(), req, p)
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
		if len(res.Pages) != 0 {
			t.Errorf("pages = %v, want none", res.Pages)
		}
		if len(f.callLog) != 0 {
			t.Errorf("scan launched after cancel: %d calls", len(f.callLog))
		}
		abortRuns(t, c, "bf1")
	})

	t.Run("fronts run failure removes staging dirs", func(t *testing.T) {
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("HALF"), 0o600); err != nil {
				return err
			}
			return errors.New("front pass jammed")
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
		req.JobID = "bf2"
		res, err := c.Scan(context.Background(), req, p)
		if err == nil || !strings.Contains(err.Error(), "front pass jammed") {
			t.Fatalf("err = %v, want the run failure", err)
		}
		if res != nil {
			t.Errorf("res = %v, want nil on hard failure", res)
		}
		abortRuns(t, c, "bf2")
	})

	t.Run("mid-fronts cancellation keeps partial contract", func(t *testing.T) {
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			return fmt.Errorf("scanimage: %w", context.Canceled)
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
		req.JobID = "bf3"
		_, err := c.Scan(context.Background(), req, p)
		if !isCancelErr(err) {
			t.Fatalf("err = %v, want cancellation", err)
		}
		abortRuns(t, c, "bf3")
	})

	t.Run("done at turn-over is a cancellation", func(t *testing.T) {
		c, f := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			return batchContents(dir, []string{"F1"}, onProgress)
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{
			PromptFeederEmpty:         {Proceed},
			PromptFeederTurnOverStack: {Done},
		})
		req.JobID = "bf4"
		_, err := c.Scan(context.Background(), req, p)
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled when Done is tapped at turn-over", err)
		}
		if len(f.callLog) != 1 {
			t.Errorf("backs scan must not run, calls = %d", len(f.callLog))
		}
		abortRuns(t, c, "bf4")
	})

	t.Run("mid-backs cancellation removes staging dirs", func(t *testing.T) {
		phase := 0
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			phase++
			if phase == 1 {
				return batchContents(dir, []string{"F1"}, onProgress)
			}
			return fmt.Errorf("scanimage: %w", context.Canceled)
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{
			PromptFeederEmpty:         {Proceed},
			PromptFeederTurnOverStack: {Proceed},
		})
		req.JobID = "bf5"
		_, err := c.Scan(context.Background(), req, p)
		if !isCancelErr(err) {
			t.Fatalf("err = %v, want cancellation", err)
		}
		abortRuns(t, c, "bf5")
	})
}

// TestScanBothSidesFeederStagedReadFailure: an unreadable staged page is a
// hard failure, and staging is still cleaned up.
func TestScanBothSidesFeederStagedReadFailure(t *testing.T) {
	caps := capsFeederBothSides()
	phase := 0
	c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
		phase++
		if phase == 1 {
			// One real page and one directory wearing a page's name:
			// reading it back must fail.
			if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("F1"), 0o600); err != nil {
				return err
			}
			if err := os.Mkdir(filepath.Join(dir, "002.png"), 0o700); err != nil {
				return err
			}
			return nil
		}
		return batchContents(dir, []string{"B1"}, nil)
	})
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFeederEmpty:         {Proceed},
		PromptFeederTurnOverStack: {Proceed},
	})
	jobID := "bfr"
	_, err := c.Scan(context.Background(), ScanRequest{
		JobID: jobID, Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err == nil || !strings.Contains(err.Error(), "read staged page") {
		t.Fatalf("err = %v, want the staged-read failure", err)
	}
	root := spool.Root(c.SpoolDir, jobID)
	mustNotExist(t, filepath.Join(root, "fronts"))
	mustNotExist(t, filepath.Join(root, "backs"))
}

// TestScanBothSidesFlatbedAbortPaths: flip cancel keeps the front, flip
// error and back-sheet failure discard, add-another error discards.
func TestScanBothSidesFlatbedAbortPaths(t *testing.T) {
	caps := capsFlatbedOnly()

	t.Run("cancel at flip keeps the front", func(t *testing.T) {
		c, f := newCapture(t, caps, oneShotRespond([]string{"FRONT"}))
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFlatbedFlip: {Cancel}})
		res, err := c.Scan(context.Background(), ScanRequest{
			JobID: "fb", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
		if got := readPages(t, res); !equalStrings(got, []string{"FRONT"}) {
			t.Errorf("pages = %v, want the accepted front kept", got)
		}
		if len(f.callLog) != 1 {
			t.Errorf("calls = %d, want 1 (stop at flip prompt)", len(f.callLog))
		}
	})

	t.Run("flip prompt error discards", func(t *testing.T) {
		c, _ := newCapture(t, caps, oneShotRespond([]string{"FRONT"}))
		bad := func(ctx context.Context, kind PromptKind) (PromptAction, error) {
			return Proceed, errors.New("screen touch lost")
		}
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "fe", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, bad)
		if err == nil || !strings.Contains(err.Error(), "screen touch lost") {
			t.Fatalf("err = %v, want the prompt error", err)
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "fe"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared, got %v", got)
		}
	})

	t.Run("back sheet failure discards", func(t *testing.T) {
		phase := 0
		c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
			phase++
			var path string
			for _, a := range args {
				if strings.HasPrefix(a, "--output-file=") {
					path = strings.TrimPrefix(a, "--output-file=")
				}
			}
			if path == "" {
				return errors.New("fake: missing --output-file")
			}
			content := "FRONT"
			if phase == 2 {
				content = "BACKBAD"
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				return err
			}
			if phase == 2 {
				return errors.New("sheet slipped")
			}
			if onProgress != nil {
				onProgress()
			}
			return nil
		})
		p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFlatbedFlip: {Proceed}})
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "fbf", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if err == nil || !strings.Contains(err.Error(), "sheet slipped") {
			t.Fatalf("err = %v, want the back-sheet failure", err)
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "fbf"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared, got %v", got)
		}
	})

	t.Run("add-another prompt error discards the finished sheet", func(t *testing.T) {
		c, _ := newCapture(t, caps, oneShotRespond([]string{"FRONT", "BACK"}))
		p := func(ctx context.Context, kind PromptKind) (PromptAction, error) {
			if kind == PromptFlatbedFlip {
				return Proceed, nil
			}
			return Proceed, errors.New("person walked away")
		}
		_, err := c.Scan(context.Background(), ScanRequest{
			JobID: "fae", Device: caps.Device, Side: BothSides, Pages: WholeStack,
			PageSize: "letter", Mode: "gray", Resolution: 300,
		}, p)
		if err == nil || !strings.Contains(err.Error(), "person walked away") {
			t.Fatalf("err = %v, want the prompt error", err)
		}
		if got := dirEntries(t, filepath.Join(spool.Root(c.SpoolDir, "fae"), "pages")); len(got) != 0 {
			t.Errorf("pages must be cleared, got %v", got)
		}
	})
}

// TestPromptFor: a missing handler silently proceeds; a handler's answer is
// passed through verbatim (kind included).
func TestPromptFor(t *testing.T) {
	got, err := promptFor(context.Background(), nil, PromptFeederEmpty)
	if err != nil || got != Proceed {
		t.Fatalf("nil prompt = %v, %v, want Proceed, nil", got, err)
	}
	var saw PromptKind = -1
	handler := func(ctx context.Context, kind PromptKind) (PromptAction, error) {
		saw = kind
		return Done, errors.New("handler verdict")
	}
	got, err = promptFor(context.Background(), handler, PromptFlatbedFlip)
	if saw != PromptFlatbedFlip {
		t.Errorf("kind = %d, want PromptFlatbedFlip", saw)
	}
	if got != Done || err == nil || err.Error() != "handler verdict" {
		t.Fatalf("pass-through broken: %v, %v", got, err)
	}
}

func TestIsCancelErr(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"bare canceled", context.Canceled, true},
		{"bare deadline", context.DeadlineExceeded, true},
		{"wrapped canceled", fmt.Errorf("run: %w", context.Canceled), true},
		{"wrapped deadline", fmt.Errorf("watchdog: %w", context.DeadlineExceeded), true},
		{"typed cancelled", ErrCancelled, true},
		{"wrapped typed cancelled", fmt.Errorf("prompt: %w", ErrCancelled), true},
		{"unrelated error", errors.New("lamp died"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCancelErr(tc.err); got != tc.want {
				t.Errorf("isCancelErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// TestClearPages: only page images and temp files go; other files and a
// missing directory are safe.
func TestClearPages(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"001.png", "002.png", "003.tmp", "notes.txt", "keep.pdf"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "empty.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "full.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "full.png", "inner"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	clearPages(dir)

	left := dirEntries(t, dir)
	want := []string{"full.png", "keep.pdf", "notes.txt"}
	if !equalStrings(left, want) {
		t.Errorf("remaining = %v, want %v", left, want)
	}
	// Best-effort: a missing directory must not panic.
	clearPages(filepath.Join(dir, "does-not-exist"))
}

// TestDiscardTmp: batch temp files go, real pages stay.
func TestDiscardTmp(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"001.png", "stray.tmp", "batch.tmp"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	discardTmp(dir)
	left := dirEntries(t, dir)
	if !equalStrings(left, []string{"001.png"}) {
		t.Errorf("remaining = %v, want only the page", left)
	}
	discardTmp(filepath.Join(dir, "nope"))
}

// TestAssembleResultBlankSkipLogging: skipped blanks are reported, logged
// through Capture.logf, and removed from disk; a nil logger is silent but
// still functional.
func TestAssembleResultBlankSkipLogging(t *testing.T) {
	run := func(logger func(string)) (string, *Result, error) {
		root := t.TempDir()
		if err := spool.WritePage(root, 1, blankPNG()); err != nil {
			t.Fatal(err)
		}
		if err := spool.WritePage(root, 2, textPNG()); err != nil {
			t.Fatal(err)
		}
		c := &Capture{Logger: logger}
		res, err := c.assembleResult(ScanRequest{SkipBlankPages: true}, root)
		return root, res, err
	}

	var logged []string
	root, res, err := run(func(msg string) { logged = append(logged, msg) })
	if err != nil {
		t.Fatalf("assembleResult: %v", err)
	}
	if len(res.Pages) != 1 || filepath.Base(res.Pages[0]) != "002.png" {
		t.Errorf("pages = %v, want only 002.png", res.Pages)
	}
	if len(res.Skipped) != 1 || filepath.Base(res.Skipped[0]) != "001.png" {
		t.Errorf("skipped = %v, want [001.png]", res.Skipped)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "blank page skipped: 001.png") {
		t.Errorf("log lines = %v, want one blank-skip line", logged)
	}
	pagesDir := filepath.Join(root, "pages")
	for _, name := range dirEntries(t, pagesDir) {
		if name == "001.png" {
			t.Errorf("the skipped blank must be removed from disk")
		}
	}

	// Nil logger: same behaviour, no log line, no panic.
	_, res, err = run(nil)
	if err != nil || len(res.Skipped) != 1 {
		t.Fatalf("nil-logger assemble = %v, %v", res, err)
	}

	// Without SkipBlankPages nothing is skipped or logged.
	root = t.TempDir()
	if err := spool.WritePage(root, 1, blankPNG()); err != nil {
		t.Fatal(err)
	}
	called := false
	res, err = (&Capture{Logger: func(string) { called = true }}).assembleResult(ScanRequest{}, root)
	if err != nil || len(res.Pages) != 1 || len(res.Skipped) != 0 || called {
		t.Fatalf("no-skip assemble = %+v err %v called %v", res, err, called)
	}
}

// TestAssembleResultUnreadablePage: a page that cannot be read during blank
// filtering is a genuine error, and it only matters when pages are read.
func TestAssembleResultUnreadablePage(t *testing.T) {
	root := t.TempDir()
	pagesDir := filepath.Join(root, "pages")
	if err := os.MkdirAll(pagesDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// A directory named like a page: ListPages accepts it, reading fails.
	if err := os.Mkdir(filepath.Join(pagesDir, "002.png"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &Capture{}
	if _, err := c.assembleResult(ScanRequest{SkipBlankPages: true}, root); err == nil ||
		!strings.Contains(err.Error(), "read page") {
		t.Fatalf("err = %v, want the read-page error", err)
	}
	// Without blank filtering the page is never read: listing succeeds.
	res, err := c.assembleResult(ScanRequest{}, root)
	if err != nil {
		t.Fatalf("assemble without skip: %v", err)
	}
	if len(res.Pages) != 1 {
		t.Errorf("pages = %v, want the entry listed", res.Pages)
	}
}

// TestPartial: cancellation pairs the accepted pages with the error; a
// genuine read failure of the assembly itself outranks the passed error.
func TestPartial(t *testing.T) {
	root := t.TempDir()
	if err := spool.WritePage(root, 1, []byte("P1")); err != nil {
		t.Fatal(err)
	}
	c := &Capture{}
	res, err := c.partial(ScanRequest{}, root, ErrCancelled)
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want the passed cancellation", err)
	}
	if len(res.Pages) != 1 {
		t.Errorf("pages = %v, want the accepted page", res.Pages)
	}

	res, err = c.partial(ScanRequest{}, filepath.Join(t.TempDir(), "no-such-job"), errors.New("run died"))
	if res != nil {
		t.Errorf("res = %v, want nil when assembly fails", res)
	}
	if err == nil || strings.Contains(err.Error(), "run died") || !strings.Contains(err.Error(), "list pages") {
		t.Fatalf("err = %v, want the assembly failure to outrank the passed error", err)
	}
}
