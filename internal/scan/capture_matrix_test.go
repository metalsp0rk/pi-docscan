package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func batchContents(dir string, contents []string, onProgress func()) error {
	for i, content := range contents {
		name := fmt.Sprintf("%03d.png", i+1)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			return err
		}
		if onProgress != nil {
			onProgress()
		}
	}
	return nil
}

// TestMatrixOneSideThisPageFlatbed: one side, one page, flatbed preferred.
func TestMatrixOneSideThisPageFlatbed(t *testing.T) {
	caps := capsFeederBothSides()
	c, f := newCapture(t, caps, oneShotRespond([]string{"PAGE1"}))
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job1", Device: caps.Device, Side: OneSide, Pages: ThisPage,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 1 {
		t.Fatalf("expected 1 scan call, got %d", len(f.callLog))
	}
	args := f.callLog[0]
	if src := argSource(args); src != "Flatbed" {
		t.Errorf("flatbed should be preferred, source = %q", src)
	}
	if !contains(args, "--format=png") {
		t.Errorf("args should contain --format=png: %v", args)
	}
	if !contains(args, "--page-size=letter") {
		t.Errorf("letter should ride the page-size option: %v", args)
	}
	if got := readPages(t, res); !equalStrings(got, []string{"PAGE1"}) {
		t.Errorf("pages = %v, want [PAGE1]", got)
	}
}

// TestMatrixOneSideWholeStackFeeder: whole stack through the feeder.
func TestMatrixOneSideWholeStackFeeder(t *testing.T) {
	caps := capsFeederBothSides()
	c, f := newCapture(t, caps, batchRespond([]string{"P1", "P2"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job2", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 1 {
		t.Fatalf("expected 1 batch scan call, got %d", len(f.callLog))
	}
	if src := argSource(f.callLog[0]); src != "ADF" {
		t.Errorf("feeder source expected, got %q", src)
	}
	if !contains(f.callLog[0], "--batch") {
		t.Errorf("whole-stack feeder path must use batch mode: %v", f.callLog[0])
	}
	if got := readPages(t, res); !equalStrings(got, []string{"P1", "P2"}) {
		t.Errorf("pages = %v, want [P1 P2]", got)
	}
}

// TestMatrixOneSideWholeStackFlatbed: flatbed only, per-sheet prompts.
func TestMatrixOneSideWholeStackFlatbed(t *testing.T) {
	caps := capsFlatbedOnly()
	c, f := newCapture(t, caps, oneShotRespond([]string{"S1", "S2"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFlatbedAddAnother: {Proceed, Done},
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job3", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 2 {
		t.Fatalf("expected 2 one-shot scans, got %d", len(f.callLog))
	}
	if got := readPages(t, res); !equalStrings(got, []string{"S1", "S2"}) {
		t.Errorf("pages = %v", got)
	}
}

// TestMatrixBothSidesDuplex: one invocation, device order trusted.
func TestMatrixBothSidesDuplex(t *testing.T) {
	caps := capsDuplex()
	c, f := newCapture(t, caps, batchRespond([]string{"F1", "B1", "F2", "B2"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job4", Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 1 {
		t.Fatalf("expected 1 batch scan call, got %d", len(f.callLog))
	}
	if src := argSource(f.callLog[0]); src != "ADF Duplex" {
		t.Errorf("duplex source expected, got %q", src)
	}
	if got := readPages(t, res); !equalStrings(got, []string{"F1", "B1", "F2", "B2"}) {
		t.Errorf("pages = %v, device order must be trusted", got)
	}
}

// TestMatrixBothSidesFeeder: fronts → turn-over → backs → interleave.
func TestMatrixBothSidesFeeder(t *testing.T) {
	caps := capsFeederBothSides()
	phase := 0
	c, f := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
		phase++
		if phase == 1 {
			return batchContents(dir, []string{"FRONT1", "FRONT2"}, onProgress)
		}
		return batchContents(dir, []string{"BACK1", "BACK2"}, onProgress)
	})
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFeederEmpty:         {Proceed},
		PromptFeederTurnOverStack: {Proceed},
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job5", Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 2 {
		t.Fatalf("expected 2 scan calls (fronts + backs), got %d", len(f.callLog))
	}
	if got := readPages(t, res); !equalStrings(got, []string{"FRONT1", "BACK1", "FRONT2", "BACK2"}) {
		t.Errorf("pages = %v, want interleaved [F1 B1 F2 B2]", got)
	}
}

// TestMatrixBothSidesFeederReversed: adf_reverses_stack reverses the backs.
func TestMatrixBothSidesFeederReversed(t *testing.T) {
	caps := capsFeederBothSides()
	phase := 0
	c, f := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
		phase++
		if phase == 1 {
			return batchContents(dir, []string{"FRONT1", "FRONT2"}, onProgress)
		}
		return batchContents(dir, []string{"BACK1", "BACK2"}, onProgress)
	})
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFeederEmpty:         {Proceed},
		PromptFeederTurnOverStack: {Proceed},
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job6", Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300, ADFReversesStack: true,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 2 {
		t.Fatalf("expected 2 scan calls (fronts + backs), got %d", len(f.callLog))
	}
	if got := readPages(t, res); !equalStrings(got, []string{"FRONT1", "BACK2", "FRONT2", "BACK1"}) {
		t.Errorf("pages = %v, want reversed-back interleave [F1 B2 F2 B1]", got)
	}
}

// TestMatrixBothSidesFlatbed: per sheet front+back; whole stack stops at Done.
func TestMatrixBothSidesFlatbed(t *testing.T) {
	caps := capsFlatbedOnly()
	c, f := newCapture(t, caps, oneShotRespond([]string{"FRONT", "BACK"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFlatbedFlip:       {Proceed},
		PromptFlatbedAddAnother: {Done},
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job7", Device: caps.Device, Side: BothSides, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 2 {
		t.Fatalf("expected 2 one-shot scans, got %d", len(f.callLog))
	}
	if got := readPages(t, res); !equalStrings(got, []string{"FRONT", "BACK"}) {
		t.Errorf("pages = %v", got)
	}
}

// TestMatrixBothSidesFlatbedThisPage: exactly one sheet.
func TestMatrixBothSidesFlatbedThisPage(t *testing.T) {
	caps := capsFlatbedOnly()
	c, f := newCapture(t, caps, oneShotRespond([]string{"FRONT", "BACK"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{
		PromptFlatbedFlip: {Proceed},
	})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job8", Device: caps.Device, Side: BothSides, Pages: ThisPage,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(f.callLog) != 2 {
		t.Fatalf("expected 2 one-shot scans, got %d", len(f.callLog))
	}
	if got := readPages(t, res); !equalStrings(got, []string{"FRONT", "BACK"}) {
		t.Errorf("pages = %v", got)
	}
}

// TestInterleave: pure function test, with and without reversal.
func TestInterleave(t *testing.T) {
	fronts := []string{"F1", "F2", "F3"}
	backs := []string{"B1", "B2", "B3"}
	if got := interleave(fronts, backs, false); !equalStrings(got, []string{"F1", "B1", "F2", "B2", "F3", "B3"}) {
		t.Errorf("no reversal: got %v", got)
	}
	if got := interleave(fronts, backs, true); !equalStrings(got, []string{"F1", "B3", "F2", "B2", "F3", "B1"}) {
		t.Errorf("reversal: got %v", got)
	}
}

// TestBlankSkip: blank page is skipped; non-blank is kept.
func TestBlankSkip(t *testing.T) {
	caps := capsFeederBothSides()
	c := &Capture{Runner: &fakeRunner{caps: caps, respond: func(ctx context.Context, args []string, dir string, onProgress func()) error {
		for i, data := range [][]byte{blankPNG(), textPNG()} {
			name := fmt.Sprintf("%03d.png", i+1)
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				return err
			}
			if onProgress != nil {
				onProgress()
			}
		}
		return nil
	}}, SpoolDir: t.TempDir()}
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "job9", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300, SkipBlankPages: true,
	}, p)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(res.Skipped) != 1 {
		t.Errorf("expected 1 skipped page, got %v", res.Skipped)
	}
	if len(res.Pages) != 1 {
		t.Errorf("expected 1 kept page, got %v", res.Pages)
	}
	if len(res.Skipped) == 1 && filepath.Base(res.Skipped[0]) != "001.png" {
		t.Errorf("skipped page should be the blank first page, got %s", res.Skipped[0])
	}
}

// argSource extracts the value of --source=<name> from scanimage args.
func argSource(args []string) string {
	for _, a := range args {
		if strings.HasPrefix(a, "--source=") {
			return strings.TrimPrefix(a, "--source=")
		}
	}
	return ""
}

func contains(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestCancelKeepsPartialPages: cancel during scan keeps what was accepted.
func TestCancelKeepsPartialPages(t *testing.T) {
	caps := capsFeederBothSides()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := newCapture(t, caps, func(ctx context.Context, args []string, dir string, onProgress func()) error {
		if err := os.WriteFile(filepath.Join(dir, "001.png"), []byte("PARTIAL"), 0o600); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	})
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Proceed}})
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	res, err := c.Scan(ctx, ScanRequest{
		JobID: "jc", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err == nil {
		t.Fatal("expected cancel error")
	}
	if !isCancelErr(err) {
		t.Errorf("error %v should be cancel-ish", err)
	}
	if got := readPages(t, res); !equalStrings(got, []string{"PARTIAL"}) {
		t.Errorf("pages = %v, want [PARTIAL]", got)
	}
}

// TestFeederEmptyPromptCancel: cancel at the feeder prompt aborts cleanly.
func TestFeederEmptyPromptCancel(t *testing.T) {
	caps := capsFeederBothSides()
	c, f := newCapture(t, caps, batchRespond([]string{"P1"}))
	p := scriptedPrompt(map[PromptKind][]PromptAction{PromptFeederEmpty: {Cancel}})
	res, err := c.Scan(context.Background(), ScanRequest{
		JobID: "jc2", Device: caps.Device, Side: OneSide, Pages: WholeStack,
		PageSize: "letter", Mode: "gray", Resolution: 300,
	}, p)
	if err == nil {
		t.Fatal("expected cancel error")
	}
	if !isCancelErr(err) {
		t.Errorf("error %v should be cancel-ish", err)
	}
	if len(res.Pages) != 0 {
		t.Errorf("pages = %v, want none", res.Pages)
	}
	if len(f.callLog) != 0 {
		t.Errorf("no scan should have been launched, calls = %d", len(f.callLog))
	}
}
