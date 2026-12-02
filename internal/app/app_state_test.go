package app

// Screen state machine, press-guard, prompt-flow, merge-order, and timer
// tests for issue #18 (spec § Tests: "Screen state machine, duplex
// interleave, page-size mapping, retry-versus-fail — 100% of those
// decisions — table tests on pure functions and the controller").

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// profileDetail finds one profile's Settings row by name.
func profileDetail(t *testing.T, h *harness, name string) ProfileDetail {
	t.Helper()
	for _, p := range h.c.ProfileDetails() {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("profile %q not in Settings list", name)
	return ProfileDetail{}
}

// --- construction and defaults ---------------------------------------------

func TestNewValidation(t *testing.T) {
	store, err := jobs.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	newDeps := func() Deps {
		return Deps{
			Store:      store,
			CaptureFor: func(string, string) Capturer { return nil },
			Processor:  nopProcessor{},
			Deliverer:  nopDeliverer{},
		}
	}
	t.Run("missing arguments are refused", func(t *testing.T) {
		cases := []struct {
			name   string
			cfgNil bool
			mutCfg func(*config.Config)
			mut    func(*Deps)
		}{
			{name: "nil config", cfgNil: true},
			{name: "missing store", mut: func(d *Deps) { d.Store = nil }},
			{name: "missing capture factory", mut: func(d *Deps) { d.CaptureFor = nil }},
			{name: "missing processor", mut: func(d *Deps) { d.Processor = nil }},
			{name: "missing deliverer", mut: func(d *Deps) { d.Deliverer = nil }},
			{name: "no profiles", mutCfg: func(c *config.Config) { c.Profiles = nil }},
			{name: "no destinations", mutCfg: func(c *config.Config) { c.Destinations = nil }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var cfg *config.Config
				if !tc.cfgNil {
					cfg = baseControllerCfg(t)
					if tc.mutCfg != nil {
						tc.mutCfg(cfg)
					}
				}
				deps := newDeps()
				if tc.mut != nil {
					tc.mut(&deps)
				}
				if c, err := New(cfg, deps); err == nil {
					t.Fatalf("New must refuse (%s), got %+v", tc.name, c)
				}
			})
		}
	})
	t.Run("defaults fall back to the first entry", func(t *testing.T) {
		// The ui names a profile/destination that does not exist; the
		// controller must pick the first of each list, not fail.
		cfg := baseControllerCfg(t)
		c, err := New(cfg, newDeps())
		if err != nil {
			t.Fatal(err)
		}
		s := c.Snapshot()
		if s.Profile != "A" || s.Destination != "D1" {
			t.Fatalf("unknown ui defaults must resolve to the first entry, got %q / %q", s.Profile, s.Destination)
		}
	})
}

func TestSelectProfile(t *testing.T) {
	h := newHarnessMut(t, nil)
	if err := h.c.SelectProfile("Ghost"); err == nil {
		t.Fatal("unknown profile must be refused")
	} else if !strings.Contains(err.Error(), `unknown profile "Ghost"`) {
		t.Fatalf("err = %v", err)
	}
	if s := h.c.Snapshot(); s.Profile != "Receipt" {
		t.Fatalf("rejection changed the selection to %q", s.Profile)
	}
	if err := h.c.SelectProfile("Letter"); err != nil {
		t.Fatal(err)
	}
	if s := h.c.Snapshot(); s.Profile != "Letter" {
		t.Fatalf("profile = %q, want Letter", s.Profile)
	}
}

func TestSetDefaultDestinationAndProfile(t *testing.T) {
	h := newHarnessMut(t, nil)
	if err := h.c.SetDefaultDestination("Ghost"); err == nil {
		t.Fatal("unknown destination must be refused")
	}
	if err := h.c.SetDefaultProfile("Ghost"); err == nil {
		t.Fatal("unknown profile must be refused")
	}
	if s := h.c.Snapshot(); s.Destination != "Share" || s.Profile != "Receipt" {
		t.Fatalf("rejections changed selections: %q / %q", s.Destination, s.Profile)
	}
	if err := h.c.SetDefaultDestination("Paperless"); err != nil {
		t.Fatal(err)
	}
	if err := h.c.SetDefaultProfile("Letter"); err != nil {
		t.Fatal(err)
	}
	s := h.c.Snapshot()
	if s.Destination != "Paperless" || s.Profile != "Letter" {
		t.Fatalf("session default did not move the selection: %q / %q", s.Destination, s.Profile)
	}
	if h.c.cfg.UI.DefaultDestination != "Paperless" || h.c.cfg.UI.DefaultProfile != "Letter" {
		t.Fatalf("session defaults not recorded: %+v", h.c.cfg.UI)
	}
}

func TestRescanScannerAndScannerView(t *testing.T) {
	t.Run("not wired", func(t *testing.T) {
		h := newHarnessMut(t, nil)
		if err := h.c.RescanScanner(context.Background()); err == nil {
			t.Fatal("RescanScanner without Discover must error")
		}
	})
	t.Run("found", func(t *testing.T) {
		h := newHarnessMut(t, nil)
		h.c.deps.Discover = func(context.Context) ScannerInfo {
			return ScannerInfo{Available: true, Name: "hp:usb"}
		}
		if err := h.c.RescanScanner(context.Background()); err != nil {
			t.Fatal(err)
		}
		d := h.c.Scanner()
		if !d.Available || d.Name != "hp:usb" || d.Reason != "" {
			t.Fatalf("Scanner() = %+v", d)
		}
	})
	t.Run("missing", func(t *testing.T) {
		h := newHarnessMut(t, nil)
		h.c.deps.Discover = func(context.Context) ScannerInfo {
			return ScannerInfo{Reason: SentenceNoScanner}
		}
		if err := h.c.RescanScanner(context.Background()); err != nil {
			t.Fatal(err)
		}
		d := h.c.Scanner()
		if d.Available || d.Reason != SentenceNoScanner {
			t.Fatalf("Scanner() = %+v", d)
		}
		if s := h.c.Snapshot(); s.ScanReason != SentenceNoScanner {
			t.Fatalf("ScanReason = %q", s.ScanReason)
		}
	})
}

func TestSetNotifyReplacesWakeHook(t *testing.T) {
	h := newHarnessMut(t, nil)
	var mu sync.Mutex
	calls := 0
	h.c.SetNotify(func() { mu.Lock(); calls++; mu.Unlock() })
	h.c.SetScanner(scannerAvailable)
	mu.Lock()
	if calls != 1 {
		mu.Unlock()
		t.Fatalf("notify calls = %d, want 1", calls)
	}
	mu.Unlock()
	h.c.SetNotify(nil)
	h.c.SetScanner(scannerAvailable)
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("notify fired after SetNotify(nil): calls = %d", calls)
	}
}

func TestScanReasonDefaultsWhenEmpty(t *testing.T) {
	h := newHarnessMut(t, nil)
	h.c.SetScanner(ScannerInfo{Available: false})
	s := h.c.Snapshot()
	if s.ScanEnabled || s.ScanReason != SentenceScannerConfigure {
		t.Fatalf("empty reason must default to the configure-in-Settings sentence: %+v", s)
	}
	if err := h.c.PressScan(context.Background()); err == nil || err.Error() != SentenceScannerConfigure {
		t.Fatalf("PressScan err = %v, want the default sentence", err)
	}
	h.c.SetScanner(ScannerInfo{Available: false, Reason: SentenceNoScanner})
	if err := h.c.PressScan(context.Background()); err == nil || err.Error() != SentenceNoScanner {
		t.Fatalf("PressScan err = %v, want the configured reason", err)
	}
}

// --- illegal presses from every screen ---------------------------------------

type pressCase struct {
	name string
	call func() error
}

func illegalPressCases(h *harness) []pressCase {
	return []pressCase{
		{"Scan", func() error { return h.c.PressScan(context.Background()) }},
		{"Send", func() error { return h.c.Send(context.Background()) }},
		{"AddSheet", func() error { return h.c.AddSheet(context.Background()) }},
		{"RemovePage", func() error { return h.c.RemovePage(1) }},
		{"DiscardJob", func() error { return h.c.DiscardJob() }},
	}
}

func assertAllRefused(t *testing.T, cases []pressCase) {
	t.Helper()
	for _, c := range cases {
		if err := c.call(); err == nil {
			t.Errorf("%s must be refused on this screen", c.name)
		}
	}
}

// withoutPress removes the named control from a case list (the controls
// that ARE legal on the current screen).
func withoutPress(cases []pressCase, names ...string) []pressCase {
	out := cases[:0:0]
	for _, c := range cases {
		keep := true
		for _, n := range names {
			if c.name == n {
				keep = false
			}
		}
		if keep {
			out = append(out, c)
		}
	}
	return out
}

func TestIllegalPressesFromReady(t *testing.T) {
	h := newHarnessMut(t, nil)
	h.c.SetScanner(scannerAvailable)
	assertAllRefused(t, withoutPress(illegalPressCases(h), "Scan"))
	if s := h.c.Snapshot(); s.Screen != ScreenReady || s.Busy != BusyNone {
		t.Fatalf("refusals must not move the screen: %+v", s)
	}
}

func TestIllegalPressesFromWorkingScan(t *testing.T) {
	h := newHarnessMut(t, nil, script{prompts: []scan.PromptKind{scan.PromptFlatbedFlip}, pages: 3})
	h.c.SetScanner(scannerAvailable)
	h.pressScanOK()
	h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	assertAllRefused(t, withoutPress(illegalPressCases(h), "DiscardJob"))
	// Leave through the legal door so no goroutine outlives the test.
	h.c.ResolvePrompt(scan.Cancel)
	h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
}

func TestIllegalPressesFromWorkingSend(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	entered := make(chan struct{})
	release := make(chan struct{})
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		close(entered)
		<-release
		return nil
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("deliverer never entered")
	}
	assertAllRefused(t, withoutPress(illegalPressCases(h), "DiscardJob"))
	close(release)
	h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
}

func TestIllegalPressesFromCheck(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 2})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	assertAllRefused(t, withoutPress(illegalPressCases(h), "Send", "AddSheet", "RemovePage", "DiscardJob"))
	if s := h.c.Snapshot(); s.Screen != ScreenCheck {
		t.Fatalf("refusals must not move Check: %+v", s)
	}
}

func TestIllegalPressesFromSent(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return dest.NewTerminalError("Not allowed.", errors.New("rejected"))
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("sticky Sent", func(s Snapshot) bool { return s.Screen == ScreenSent && s.SentSticky })
	assertAllRefused(t, illegalPressCases(h))
	// ResolvePrompt with nothing pending is a no-op, not a panic.
	h.c.ResolvePrompt(scan.Proceed)
	h.c.AckSent()
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatal("tap must return to Ready")
	}
	// AckSent from Ready is a no-op.
	h.c.AckSent()
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatal("AckSent from Ready must not move the screen")
	}
}

func TestCancelScanFromIdleIsNoop(t *testing.T) {
	h := newHarnessMut(t, nil)
	h.c.SetScanner(scannerAvailable)
	h.c.CancelScan() // no cancel channel: must not panic
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatal("CancelScan must not move the screen")
	}
}

// --- cancel and discard supersede the in-flight scan --------------------------

func TestCancelScanMidPromptDiscardsCleanly(t *testing.T) {
	h := newHarnessMut(t, nil, script{prompts: []scan.PromptKind{scan.PromptFlatbedFlip}, pages: 9})
	h.c.SetScanner(scannerAvailable)
	h.pressScanOK()
	h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	id := h.c.ActiveJobID()
	h.c.CancelScan()
	h.c.CancelScan() // idempotent: the run sees cancellation once
	if got := h.c.ActiveJobID(); got != id {
		t.Fatalf("CancelScan must not clear the active job itself: %q", got)
	}
	snap := h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
	if snap.Busy != BusyNone {
		t.Fatalf("busy = %d after cancel", snap.Busy)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s, want discarded", got)
	}
	if _, err := os.Stat(spool.Root(h.spoolDir, id)); !os.IsNotExist(err) {
		t.Fatalf("spool dir left behind: %v", err)
	}
}

func TestDiscardDuringScanSupersedesTheRun(t *testing.T) {
	h := newHarnessMut(t, nil, script{prompts: []scan.PromptKind{scan.PromptFlatbedFlip}, pages: 9})
	h.c.SetScanner(scannerAvailable)
	h.pressScanOK()
	h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	id := h.c.ActiveJobID()
	if err := h.c.DiscardJob(); err != nil {
		t.Fatal(err)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s, want discarded", got)
	}
	if s := h.c.Snapshot(); s.Screen != ScreenReady || s.Busy != BusyNone {
		t.Fatalf("screen = %d busy = %d, want Ready/None", s.Screen, s.Busy)
	}
	// Let the scan goroutine observe supersession; it must write nothing
	// and must not move the panel.
	time.Sleep(20 * time.Millisecond)
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("superseded run changed the job to %s", got)
	}
	if s := h.c.Snapshot(); s.Screen != ScreenReady || s.Busy != BusyNone {
		t.Fatalf("superseded run moved the panel: %+v", s)
	}
	if got := h.c.ActiveJobID(); got != "" {
		t.Fatalf("superseded run resurrected an active job: %q", got)
	}
}

// --- prompt flow ---------------------------------------------------------------

func TestPromptTextSentences(t *testing.T) {
	cases := []struct {
		kind scan.PromptKind
		want string
	}{
		{scan.PromptFeederEmpty, SentenceFeederEmpty},
		{scan.PromptFlatbedFlip, SentenceFlatbedFlip},
		{scan.PromptFlatbedAddAnother, SentenceFlatbedAddMore},
		{scan.PromptFeederTurnOverStack, SentenceTurnStackOver},
		{scan.PromptKind(42), ""},
	}
	for _, tc := range cases {
		if got := promptText(tc.kind); got != tc.want {
			t.Errorf("promptText(%d) = %q, want %q", tc.kind, got, tc.want)
		}
	}
}

func TestPromptDoneEndsFlatbedScan(t *testing.T) {
	h := newHarnessMut(t, nil, script{prompts: []scan.PromptKind{scan.PromptFlatbedAddAnother}})
	h.c.SetScanner(scannerAvailable)
	h.pressScanOK()
	h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	h.c.ResolvePrompt(scan.Done)
	// Done means the capture ends with what it has: Check, no error line.
	snap := h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	if snap.ErrLine != "" {
		t.Fatalf("ErrLine = %q on the Done path", snap.ErrLine)
	}
}

// --- check screen edge failures -------------------------------------------------

func TestRemovePageDiskFailures(t *testing.T) {
	t.Run("unreadable page file", func(t *testing.T) {
		requireNonRoot(t)
		h := newHarnessMut(t, nil, script{pages: 3})
		h.c.SetScanner(scannerAvailable)
		id := h.toCheck()
		// The page still exists (so it is still listed) but cannot be
		// read: the rewrite must abort, not silently drop the page.
		page2 := filepath.Join(h.spoolDir, id, "pages", "002.png")
		if err := os.Chmod(page2, 0o000); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(page2, 0o600)
		if err := h.c.RemovePage(1); err == nil {
			t.Fatal("RemovePage must fail when a kept page cannot be read")
		}
		if s := h.c.Snapshot(); s.Screen != ScreenCheck || len(s.CheckPages) != 3 {
			t.Fatalf("failed RemovePage must leave Check intact: %+v", s)
		}
	})
	t.Run("pages dir gone", func(t *testing.T) {
		h := newHarnessMut(t, nil, script{pages: 2})
		h.c.SetScanner(scannerAvailable)
		id := h.toCheck()
		if err := os.RemoveAll(filepath.Join(h.spoolDir, id, "pages")); err != nil {
			t.Fatal(err)
		}
		if err := h.c.RemovePage(1); err == nil {
			t.Fatal("RemovePage must fail when the pages dir is gone")
		}
	})
	t.Run("out of range is a no-op", func(t *testing.T) {
		h := newHarnessMut(t, nil, script{pages: 2})
		h.c.SetScanner(scannerAvailable)
		h.toCheck()
		if err := h.c.RemovePage(9); err != nil {
			t.Fatalf("RemovePage(9) = %v, want no-op", err)
		}
		if s := h.c.Snapshot(); len(s.CheckPages) != 2 {
			t.Fatalf("pages = %d, want 2", len(s.CheckPages))
		}
	})
}

// --- append: merge order, cleanup ordering, failure return ------------------------

func TestAppendMergeOrderAcrossRoundsAndCleanup(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 2})
	h.c.SetScanner(scannerAvailable)
	h.c.SetSides(scan.BothSides)
	h.c.SetPages(scan.WholeStack)
	id := h.toCheck()
	appendDir := func(n int) string { return filepath.Join(h.spoolDir, id, fmt.Sprintf("append-%d", n)) }

	// Round 1: one sheet lands as page 3.
	h.mu.Lock()
	h.appendScript = &script{pages: 1}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("merged 3", func(s Snapshot) bool {
		return s.Screen == ScreenCheck && len(s.CheckPages) == 3
	})
	// Regression guard (issue #18): the append subtree removal must precede
	// publishing the merged Check state, so nothing can ever observe the
	// merged pages while the subtree still exists on disk.
	if _, err := os.Stat(appendDir(1)); !os.IsNotExist(err) {
		t.Fatalf("append-1 subtree still present while Check shows the merged set: %v", err)
	}

	// Round 2: two more pages, canonical reading order preserved.
	h.mu.Lock()
	h.appendScript = &script{pages: 2}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap = h.waitForSnap("merged 5", func(s Snapshot) bool {
		return s.Screen == ScreenCheck && len(s.CheckPages) == 5
	})
	if _, err := os.Stat(appendDir(2)); !os.IsNotExist(err) {
		t.Fatalf("append-2 subtree still present while Check shows the merged set: %v", err)
	}
	for i, cp := range snap.CheckPages {
		if cp.Number != i+1 {
			t.Fatalf("CheckPages numbering = %+v", snap.CheckPages)
		}
	}

	got, err := spool.ListPages(spool.Root(h.spoolDir, id))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		fmt.Sprintf("page-%s-001", id),
		fmt.Sprintf("page-%s-002", id),
		fmt.Sprintf("page-%s/append-1-001", id),
		fmt.Sprintf("page-%s/append-2-001", id),
		fmt.Sprintf("page-%s/append-2-002", id),
	}
	if len(got) != len(want) {
		t.Fatalf("pages = %d, want %d", len(got), len(want))
	}
	for i, p := range got {
		b, _ := os.ReadFile(p)
		if string(b) != want[i] {
			t.Errorf("page %d = %q, want %q", i+1, b, want[i])
		}
	}
	if j, _ := h.store.Get(context.Background(), id); j.PageCount != 5 {
		t.Fatalf("page count = %d, want 5", j.PageCount)
	}

	// The capture requests carry the append identity and the reading-order
	// decisions: this-page capture regardless of the Ready choice, sides
	// passed through.
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.captured) != 3 {
		t.Fatalf("captured %d requests", len(h.captured))
	}
	if h.captured[1].JobID != id+"/append-1" || h.captured[2].JobID != id+"/append-2" {
		t.Fatalf("append ids = %q, %q", h.captured[1].JobID, h.captured[2].JobID)
	}
	for _, req := range h.captured[1:] {
		if req.Pages != scan.ThisPage {
			t.Errorf("append must capture exactly one sheet: Pages = %d", req.Pages)
		}
		if req.Side != scan.BothSides {
			t.Errorf("append sides = %d, want the current selection", req.Side)
		}
	}
}

func TestAppendEmptySheetReturnsToCheckUnchanged(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 2})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	h.mu.Lock()
	h.appendScript = &script{pages: 0}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("back to Check", func(s Snapshot) bool {
		return s.Screen == ScreenCheck && s.Busy == BusyNone
	})
	if len(snap.CheckPages) != 2 {
		t.Fatalf("pages = %d, want the original 2", len(snap.CheckPages))
	}
}

func TestAppendScanFailureReturnsToCheckUnchanged(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 2})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	h.mu.Lock()
	h.appendScript = &script{err: fmt.Errorf("%w: feeder jam", scan.ErrScanFailed)}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("back to Check", func(s Snapshot) bool {
		return s.Screen == ScreenCheck && s.Busy == BusyNone
	})
	// spec § Check: "Add another sheet … comes back here" — the sheet is
	// simply not added; the existing pages and the job survive.
	if len(snap.CheckPages) != 2 || snap.ErrLine != "" {
		t.Fatalf("Check after failed append = %d pages, err %q", len(snap.CheckPages), snap.ErrLine)
	}
}

func TestDiscardDuringAppendSupersedesTheRun(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 2})
	h.c.SetScanner(scannerAvailable)
	id := h.toCheck()
	h.mu.Lock()
	h.appendScript = &script{prompts: []scan.PromptKind{scan.PromptFlatbedFlip}, pages: 1}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("append prompt", func(s Snapshot) bool {
		return s.Prompt != nil && s.Busy == BusyAppending
	})
	if err := h.c.DiscardJob(); err != nil {
		t.Fatal(err)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s, want discarded", got)
	}
	h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
	time.Sleep(20 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(h.spoolDir, id, "append-1")); !os.IsNotExist(err) {
		t.Fatalf("superseded append subtree not cleaned: %v", err)
	}
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatalf("superseded append moved the panel: %+v", s)
	}
	if got := h.c.ActiveJobID(); got != "" {
		t.Fatalf("superseded append resurrected a job: %q", got)
	}
}

func TestDiscardDuringSendLeavesReady(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	id := h.toCheck()
	entered := make(chan struct{})
	release := make(chan struct{})
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		close(entered)
		<-release
		return nil
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("deliverer never entered")
	}
	if err := h.c.DiscardJob(); err != nil {
		t.Fatal(err)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s, want discarded", got)
	}
	close(release)
	// The upload now "succeeds" but the job is already terminal: the
	// finish write is refused and the Sent screen never claims the panel
	// (arriveSent supersede).
	h.waitForLog("finish uploaded job")
	time.Sleep(20 * time.Millisecond)
	s := h.c.Snapshot()
	if s.Screen != ScreenReady || s.Busy != BusyNone {
		t.Fatalf("discarded send must leave Ready: %+v", s)
	}
	if got := h.c.ActiveJobID(); got != "" {
		t.Fatalf("discarded send left an active job: %q", got)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state drifted to %s", got)
	}
}

// --- return-home timer math with the injected clock -----------------------------

func TestSentReturnHomeTimerMath(t *testing.T) {
	clk := newFrozenClock()
	h := newHarnessMut(t, func(d *Deps, _ *jobs.Store) { d.Now = clk.now }, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	h.c.Tick(clk.at(time.Hour)) // Tick on Ready is inert
	h.toCheck()
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	until := clk.at(50 * time.Millisecond) // ui.return_home_after in the test config
	s := h.c.Snapshot()
	if !s.SentUntil.Equal(until) {
		t.Fatalf("SentUntil = %v, want %v (clock + return_home_after)", s.SentUntil, until)
	}
	if s.SentSticky {
		t.Fatal("success must not be sticky")
	}
	h.c.Tick(until.Add(-time.Millisecond))
	if got := h.c.Snapshot().Screen; got != ScreenSent {
		t.Fatalf("Tick just before the boundary returned home (screen %d)", got)
	}
	h.c.Tick(until) // exact boundary: auto-return
	s = h.c.Snapshot()
	if s.Screen != ScreenReady {
		t.Fatalf("Tick at the boundary must return home, screen = %d", s.Screen)
	}
	if !s.SentUntil.IsZero() {
		t.Fatalf("sent state not reset: %v", s.SentUntil)
	}
}

func TestSentStickyIgnoresTheReturnTimer(t *testing.T) {
	clk := newFrozenClock()
	h := newHarnessMut(t, func(d *Deps, _ *jobs.Store) { d.Now = clk.now }, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return dest.NewTerminalError("Rejected by the archive.", errors.New("duplicate"))
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	h.c.Tick(clk.at(time.Hour))
	s := h.c.Snapshot()
	if s.Screen != ScreenSent || !s.SentSticky || s.SentLine != "Rejected by the archive." {
		t.Fatalf("sticky Sent must wait for the person: %+v", s)
	}
	h.c.AckSent()
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatalf("tap must return home, screen = %d", s.Screen)
	}
}

// --- scan request mapping (page size, blank skip, ADF) ----------------------------

func TestScanRequestMapsProfileOverrides(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 1}, script{pages: 1})
	h.c.SetScanner(scannerAvailable)
	h.c.cfg.Scanner.ADFReversesStack = true

	// Photo size with configured dimensions: both millimetres reach the
	// capture request; profile-level skip_blank_pages overrides the
	// pipeline default (spec § Configuration).
	if err := h.c.SetProfileSize("Receipt", "photo", "gray", 200); err != nil {
		t.Fatal(err)
	}
	w, hh := 105.0, 148.0
	skip := true
	h.c.mu.Lock()
	recID := ""
	for id, lab := range h.c.labels {
		if lab == "Receipt" {
			recID = id
			break
		}
	}
	h.c.prof[recID].WidthMm = &w
	h.c.prof[recID].HeightMm = &hh
	h.c.prof[recID].SkipBlankPages = &skip
	h.c.mu.Unlock()
	if err := h.c.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	if err := h.c.DiscardJob(); err != nil {
		t.Fatal(err)
	}

	// Photo without dimensions: the pair is only copied when both exist.
	if err := h.c.SelectProfile("Letter"); err != nil {
		t.Fatal(err)
	}
	if err := h.c.SetProfileSize("Letter", "photo", "color", 300); err != nil {
		t.Fatal(err)
	}
	if err := h.c.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("second Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })

	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.captured) != 2 {
		t.Fatalf("captured %d requests", len(h.captured))
	}
	r0, r1 := h.captured[0], h.captured[1]
	if r0.PageSize != "photo" || r0.WidthMm != 105 || r0.HeightMm != 148 {
		t.Fatalf("photo dimensions not mapped: %+v", r0)
	}
	if !r0.SkipBlankPages {
		t.Fatal("profile skip_blank_pages override not applied")
	}
	if !r0.ADFReversesStack {
		t.Fatal("adf_reverses_stack not passed through")
	}
	if r1.PageSize != "photo" || r1.WidthMm != 0 || r1.HeightMm != 0 {
		t.Fatalf("photo without configured dimensions must send no geometry: %+v", r1)
	}
	if r1.SkipBlankPages {
		t.Fatal("nil profile override must fall back to the pipeline default")
	}
}

// --- views and clamps ---------------------------------------------------------------

func TestToggleProfileStageClamps(t *testing.T) {
	h := newHarnessMut(t, nil)
	if err := h.c.ToggleProfileStage("Receipt", "collate", true); err == nil {
		t.Fatal("unknown stage must be refused")
	}
	if err := h.c.ToggleProfileStage("Ghost", StageText, true); err == nil {
		t.Fatal("unknown profile must be refused")
	}
	// The text toggle maps to explicit on/off; it never lands back on
	// "auto", and it clamps ahead of the destination's auto rule.
	if err := h.c.SelectDestination("Paperless"); err != nil {
		t.Fatal(err)
	}
	if err := h.c.ToggleProfileStage("Receipt", StageText, true); err != nil {
		t.Fatal(err)
	}
	if got := profileDetail(t, h, "Receipt").Text; got != StageOn {
		t.Fatalf("text on a paperless destination = %v, want on (explicit beats auto)", got)
	}
	if err := h.c.ToggleProfileStage("Receipt", StageText, false); err != nil {
		t.Fatal(err)
	}
	if got := profileDetail(t, h, "Receipt").Text; got != StageOff {
		t.Fatalf("text off must clamp to off: %v", got)
	}
	// Deskew/sharpen toggles override the pipeline defaults for that
	// profile only.
	if err := h.c.ToggleProfileStage("Receipt", StageDeskew, false); err != nil {
		t.Fatal(err)
	}
	if err := h.c.ToggleProfileStage("Letter", StageSharpen, true); err != nil {
		t.Fatal(err)
	}
	r, l := profileDetail(t, h, "Receipt"), profileDetail(t, h, "Letter")
	if r.Deskew {
		t.Error("Receipt deskew toggle-off not applied")
	}
	if r.Sharpen {
		t.Error("Receipt sharpen must keep the pipeline default (off)")
	}
	if !l.Sharpen {
		t.Error("Letter sharpen toggle-on not applied")
	}
	if !l.Deskew {
		t.Error("Letter deskew must inherit the pipeline default (on)")
	}
}

func TestMarksFromLiveProfileEdits(t *testing.T) {
	h := newHarnessMut(t, nil, script{pages: 1})
	// Ready marks follow the selected profile: Receipt (auto OCR + Share).
	if s := h.c.Snapshot(); s.Marks.Text != StageOn {
		t.Fatalf("auto OCR on the path destination must mark text on, got %v", s.Marks.Text)
	}
	if err := h.c.SelectProfile("Letter"); err != nil {
		t.Fatal(err)
	}
	if err := h.c.ToggleProfileStage("Letter", StageDeskew, false); err != nil {
		t.Fatal(err)
	}
	s := h.c.Snapshot()
	if s.Marks.Deskew != StageOff || s.Marks.Sharpen != StageOff {
		t.Fatalf("marks did not follow the live edit: %+v", s.Marks)
	}
	// The Check screen carries the same marks for the job's profile.
	if err := h.c.ToggleProfileStage("Letter", StageDeskew, true); err != nil {
		t.Fatal(err)
	}
	h.c.SetScanner(scannerAvailable)
	h.toCheck()
	if s := h.c.Snapshot(); s.Marks.Deskew != StageOn {
		t.Fatalf("Check marks = %+v, want deskew on", s.Marks)
	}
}

func TestProfileDetailsAndDestinationDetails(t *testing.T) {
	h := newHarnessMut(t, nil)
	h.c.deps.OCRAvailable = func() bool { return false }
	pds := h.c.ProfileDetails()
	if len(pds) != 2 {
		t.Fatalf("profile details = %+v", pds)
	}
	for _, p := range pds {
		if p.Text != StageUnavailable {
			t.Fatalf("no tesseract must mark text unavailable: %+v", p)
		}
	}
	h.c.deps.OCRAvailable = nil
	byName := map[string]ProfileDetail{}
	for _, p := range h.c.ProfileDetails() {
		byName[p.Name] = p
	}
	if r := byName["Receipt"]; r.PageSize != "receipt" || r.Mode != "gray" || r.Resolution != 200 || r.Text != StageOn {
		t.Fatalf("Receipt details = %+v", r)
	}
	if err := h.c.SelectDestination("Paperless"); err != nil {
		t.Fatal(err)
	}
	for _, p := range h.c.ProfileDetails() {
		if p.Text != StageOff {
			t.Fatalf("auto text on paperless = %v (%s), want off", p.Text, p.Name)
		}
	}

	dds := h.c.DestinationDetails()
	if len(dds) != 2 {
		t.Fatalf("destination details = %+v", dds)
	}
	for _, d := range dds {
		switch d.Name {
		case "Paperless":
			// Selected above, so it is the current row; API destinations
			// can be tested from the panel.
			if !d.Testable || !d.IsCurrent {
				t.Errorf("paperless row wrong: %+v", d)
			}
		case "Share":
			// Not current (we selected Paperless), config default, and a
			// path destination has no host to answer a test scan.
			if d.Testable || d.IsCurrent || !d.IsDefault {
				t.Errorf("path row wrong: %+v", d)
			}
		default:
			t.Errorf("unexpected destination %q", d.Name)
		}
	}
}

func TestQueueViewBackoffAndDueNow(t *testing.T) {
	t.Run("waiting", func(t *testing.T) {
		h := newHarnessMut(t, nil)
		j := queueJob(t, h) // queued with a 30s backoff from real now
		rows, err := h.c.Queue(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("rows = %+v", rows)
		}
		r := rows[0]
		if r.ID != j.ID || r.Profile != "Letter" || r.Destination != "Share" || r.Pages != 1 || r.Attempts != 1 {
			t.Fatalf("row = %+v", r)
		}
		if r.DueNow || r.WaitingFor <= 0 || r.WaitingFor > 30*time.Second {
			t.Fatalf("freshly backed-off row = %+v", r)
		}
	})
	t.Run("due now", func(t *testing.T) {
		h := newHarnessMut(t, func(d *Deps, _ *jobs.Store) {
			d.Now = func() time.Time { return time.Now().Add(time.Hour) }
		})
		queueJob(t, h)
		rows, err := h.c.Queue(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || !rows[0].DueNow || rows[0].WaitingFor != 0 {
			t.Fatalf("due rows = %+v", rows)
		}
	})
}

// --- startup recovery narration ----------------------------------------------------

func TestStartNarratesRecoveredJobs(t *testing.T) {
	h := newHarnessMut(t, nil)
	ctx := context.Background()
	bare, err := h.store.CreateJob(ctx, jobSpec("Letter"))
	if err != nil {
		t.Fatal(err)
	}
	walkToUploading(t, h, bare.ID)
	withTask, err := h.store.CreateJob(ctx, jobSpec("Letter"))
	if err != nil {
		t.Fatal(err)
	}
	walkToUploading(t, h, withTask.ID)
	if err := h.store.SetPaperlessTaskID(ctx, withTask.ID, "task-77"); err != nil {
		t.Fatal(err)
	}
	if err := h.c.Start(ctx); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	n := 0
	for _, l := range *h.logs {
		if strings.Contains(l, "startup: job") {
			n++
		}
	}
	h.mu.Unlock()
	if n != 2 {
		t.Fatalf("recovered jobs logged = %d, want 2 (re-queued + resume-polling)", n)
	}
	if s := h.c.Snapshot(); s.QueueCount != 1 {
		t.Fatalf("queue count = %d, want 1 (only the bare job re-queued)", s.QueueCount)
	}
	if got := h.jobState(withTask.ID); got != jobs.Uploading {
		t.Fatalf("resume-polling job state = %s, want uploading", got)
	}
}

// "None" and "Ready" together is a lie (owner report): a scanner marked
// Available without a Name is normalized to Not ready at the single
// choke point, latching Scan and pointing the strip at Settings.
func TestScannerNoneIsNeverReady(t *testing.T) {
	h := newHarnessMut(t, nil)
	h.c.SetScanner(ScannerInfo{Available: true, Name: "", State: ScannerReady})
	s := h.c.Snapshot()
	if s.ScanEnabled {
		t.Fatal("a nameless scanner must not enable Scan")
	}
	if s.ScanReason != SentenceScannerConfigure {
		t.Fatalf("strip must point at Settings: %q", s.ScanReason)
	}
	if got := h.c.ScannerStatusLine(); got != "Not ready" {
		t.Fatalf("status = %q, want Not ready", got)
	}
	if err := h.c.PressScan(context.Background()); err == nil {
		t.Fatal("the latch must refuse: PressScan returned nil")
	}
}
