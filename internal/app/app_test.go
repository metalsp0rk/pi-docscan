package app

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

// --- test harness --------------------------------------------------------

type script struct {
	prompts        []scan.PromptKind // answered by the test via ResolvePrompt
	pages          int               // fabricated page files on success
	cancelledPages int               // pages kept when the scan ends cancelled
	err            error             // terminal failure (wraps scan.ErrScanFailed)
}

type harness struct {
	t        *testing.T
	c        *Controller
	store    *jobs.Store
	spoolDir string
	logs     *[]string
	logBuf   *LogBuf

	mu           sync.Mutex
	scripts      []script
	appendScript *script
	captured     []scan.ScanRequest
	deliverFn    func(ctx context.Context, job jobs.Job, pdf string, saveTaskID func(string)) error
	deliveries   []string // job ids delivered
	nowOverride  time.Time
}

func newHarness(t *testing.T, scripts ...script) *harness {
	t.Helper()
	dir := t.TempDir()
	spoolDir := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := jobs.Open(filepath.Join(dir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := fmt.Sprintf(`
scanner:
  device: auto
  timeout: 5s
pipeline:
  deskew: true
  sharpen: false
  ocr: auto
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
  - name: Receipt
    page_size: receipt
    mode: gray
    resolution: 200
destinations:
  - name: Paperless
    type: paperless
    base_url: https://paperless.example
    title: "{date} {profile}"
  - name: Share
    type: path
    path: %s/scans/{date}/{name}
spool:
  dir: %s
ui:
  default_profile: Receipt
  default_destination: Share
  return_home_after: 50ms
state:
  db: %s
`, spoolDir, spoolDir, filepath.Join(dir, "state.db"))
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}

	h := &harness{t: t, store: store, spoolDir: spoolDir, scripts: scripts, logs: &[]string{}, logBuf: NewLogBuf()}
	notify := make(chan struct{}, 16)
	deps := Deps{
		Store:      store,
		CaptureFor: func(spoolDir, jobID string) Capturer { return &fakeCapture{h: h, spoolDir: spoolDir} },
		Processor:  &fakeProcessor{h: h},
		Deliverer:  &fakeDeliverer{h: h},
		Now:        func() time.Time { return time.Now() },
		LogBuf:     h.logBuf,
		Log: func(level, msg string) {
			h.logBuf.Add(level, msg)
			h.mu.Lock()
			*h.logs = append(*h.logs, level+" "+msg)
			h.mu.Unlock()
		},
		Notify: func() {
			select {
			case notify <- struct{}{}:
			default:
			}
		},
	}
	c, err := New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	c.SetScanner(ScannerInfo{Available: true, Name: "epson:net"})
	h.c = c
	// The panel drives Tick on a timer; the harness must, too, or Sent
	// would never auto-return.
	tickerDone := make(chan struct{})
	go func() {
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				c.Tick(time.Now())
			case <-tickerDone:
				return
			}
		}
	}()
	t.Cleanup(func() { close(tickerDone) })
	t.Cleanup(h.drain) // must run BEFORE t.TempDir removes the spool
	return h
}

// drain waits for an abandoned scan to finish before the test's TempDir
// cleanup tears the spool out from under fakeCapture's page fixture (the
// fixture panics when its root vanishes mid-write — correct for a broken
// fixture, fatal for the whole package when a test simply ended while
// Working). LIFO: cleanups registered here run before TempDir removal.
func (h *harness) drain() {
	if h.c == nil {
		return
	}
	deadline := time.Now().Add(5 * time.Second)
	cancelled := false
	for time.Now().Before(deadline) {
		s := h.c.Snapshot()
		if s.Busy == BusyNone && s.Prompt == nil {
			return
		}
		// A test that skipped mid-scan left a scan running: cancel it
		// (the honest abort path) so the spool truly settles before
		// TempDir teardown. A skipped test must not fail cleanup.
		if !cancelled && (s.Busy == BusyScanning || s.Busy == BusyAppending) {
			h.c.CancelScan()
			cancelled = true
		}
		time.Sleep(2 * time.Millisecond)
	}
	h.t.Logf("harness drain: controller still busy/prompting at cleanup deadline; a test that skips mid-scan must do so BEFORE starting work")
}

func (h *harness) waitForSnap(what string, cond func(Snapshot) bool) Snapshot {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s := h.c.Snapshot()
		if cond(s) {
			return s
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timeout waiting for %s (screen=%d busy=%d prompt=%v err=%q)", what, s.Screen, s.Busy, s.Prompt, s.ErrLine)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (h *harness) jobState(id string) jobs.State {
	h.t.Helper()
	j, err := h.store.Get(context.Background(), id)
	if err != nil {
		h.t.Fatalf("get job: %v", err)
	}
	return j.State
}

func (h *harness) pressScanOK() {
	h.t.Helper()
	if err := h.c.PressScan(context.Background()); err != nil {
		h.t.Fatalf("PressScan: %v", err)
	}
}

// scanned drives PressScan to Check with the first script.
func (h *harness) toCheck() string {
	h.t.Helper()
	h.pressScanOK()
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	return h.c.ActiveJobID()
}

func (h *harness) setDeliver(fn func(context.Context, jobs.Job, string, func(string)) error) {
	h.mu.Lock()
	h.deliverFn = fn
	h.mu.Unlock()
}

func (h *harness) deliveredIDs() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.deliveries...)
}

// --- fakes ---------------------------------------------------------------

type fakeCapture struct {
	h        *harness
	spoolDir string
}

func (f *fakeCapture) Scan(ctx context.Context, req scan.ScanRequest, prompt scan.PromptHandler) (*scan.Result, error) {
	h := f.h
	h.mu.Lock()
	h.captured = append(h.captured, req)
	var sc script
	isAppend := strings.Contains(req.JobID, "/append-")
	if isAppend {
		if h.appendScript != nil {
			sc = *h.appendScript
			h.appendScript = nil
		}
	} else if len(h.scripts) > 0 {
		sc = h.scripts[0]
		h.scripts = h.scripts[1:]
	}
	h.mu.Unlock()

	for _, kind := range sc.prompts {
		act, err := prompt(ctx, kind)
		if err != nil {
			return nil, err
		}
		if act == scan.Cancel {
			return f.result(req, sc.cancelledPages), scan.ErrCancelled
		}
		if act == scan.Done {
			return f.result(req, 0), nil
		}
	}
	if sc.err != nil {
		if sc.cancelledPages > 0 || isCancelErr(sc.err) {
			return f.result(req, sc.cancelledPages), sc.err
		}
		return nil, sc.err
	}
	return f.result(req, sc.pages), nil
}

func isCancelErr(err error) bool {
	return errors.Is(err, scan.ErrCancelled) || errors.Is(err, context.Canceled)
}

func (f *fakeCapture) result(req scan.ScanRequest, n int) *scan.Result {
	jobRoot := spool.Root(f.spoolDir, req.JobID)
	res := &scan.Result{}
	if n == 0 {
		return res
	}
	for i := 1; i <= n; i++ {
		data := []byte(fmt.Sprintf("page-%s-%03d", req.JobID, i))
		if err := spool.WritePage(jobRoot, i, data); err != nil {
			panic(err) // in-test fixture failure
		}
		res.Pages = append(res.Pages, filepath.Join(jobRoot, "pages", fmt.Sprintf("%03d.png", i)))
	}
	return res
}

type fakeProcessor struct{ h *harness }

func (p *fakeProcessor) Process(ctx context.Context, req ProcessRequest) ([]string, error) {
	p.h.mu.Lock()
	defer p.h.mu.Unlock()
	if len(req.Pages) == 0 {
		return nil, errors.New("fake: no pages")
	}
	return nil, spool.WritePDF(req.SpoolDir, strings.NewReader("pdf-of-"+req.Profile))
}

type fakeDeliverer struct{ h *harness }

func (d *fakeDeliverer) Send(ctx context.Context, job jobs.Job, pdfPath string, saveTaskID func(string)) error {
	h := d.h
	h.mu.Lock()
	fn := h.deliverFn
	h.deliveries = append(h.deliveries, job.ID)
	h.mu.Unlock()
	if _, err := os.Stat(pdfPath); err != nil {
		return fmt.Errorf("fake deliverer: missing pdf: %w", err)
	}
	if fn != nil {
		return fn(ctx, job, pdfPath, saveTaskID)
	}
	return nil
}

// --- scan flow -----------------------------------------------------------

func TestPressScanOnlyFromReady(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	if err := h.c.PressScan(context.Background()); err != nil {
		t.Fatalf("first press: %v", err)
	}
	if err := h.c.PressScan(context.Background()); err == nil {
		t.Fatal("second press during Working must be refused")
	}
	// Finish what we started before returning: abandoning the goroutine
	// races TempDir cleanup against fakeCapture's page writes.
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
}

func TestPressScanDisabledWithoutScanner(t *testing.T) {
	h := newHarness(t)
	h.c.SetScanner(ScannerInfo{Available: false, Reason: SentenceScanNotInstalled})
	err := h.c.PressScan(context.Background())
	if err == nil || err.Error() != SentenceScanNotInstalled {
		t.Fatalf("err = %v, want the panel sentence", err)
	}
}

func TestPressScanFreezesDestinationSnapshot(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	j, err := h.store.Get(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if j.DestinationName != "Share" {
		t.Fatalf("snapshot picked %q, want the ui.default_destination", j.DestinationName)
	}
	if !strings.Contains(j.DestinationSnapshot, "scans/{date}/{name}") {
		t.Fatalf("snapshot does not carry the Share template: %s", j.DestinationSnapshot)
	}
	// Changing the selection afterwards must not affect the stored job.
	if err := h.c.SelectDestination("Paperless"); err != nil {
		t.Fatal(err)
	}
	j2, _ := h.store.Get(context.Background(), id)
	if j2.DestinationName != "Share" {
		t.Fatal("job destination followed a later selection change")
	}
	if !strings.Contains(j2.DestinationSnapshot, "scans/{date}/{name}") {
		t.Fatal("stored snapshot mutated after selection change")
	}
}

func TestScanHappyPathWritesStateBeforeTransitions(t *testing.T) {
	h := newHarness(t, script{pages: 2})
	h.pressScanOK()
	// captured exists before capture completes: the row is created at press.
	id := h.c.ActiveJobID()
	if id == "" {
		t.Fatal("job row must exist the moment Scan is pressed")
	}
	if got := h.jobState(id); got != jobs.Captured {
		t.Fatalf("state at start = %s, want captured", got)
	}
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	j, _ := h.store.Get(context.Background(), id)
	if j.State != jobs.Captured || j.PageCount != 2 {
		t.Fatalf("after capture: state=%s pages=%d", j.State, j.PageCount)
	}
	snap := h.c.Snapshot()
	if len(snap.CheckPages) != 2 || snap.CheckPages[0].Number != 1 {
		t.Fatalf("Check pages = %v", snap.CheckPages)
	}
}

func TestCancelWithNoPagesLeavesNoJob(t *testing.T) {
	h := newHarness(t, script{err: scan.ErrCancelled})
	h.pressScanOK()
	id := h.c.ActiveJobID()
	// Answer nothing; just cancel: zero pages accepted.
	h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s, want discarded", got)
	}
	if _, err := os.Stat(spool.Root(h.spoolDir, id)); !os.IsNotExist(err) {
		t.Fatalf("spool dir left behind: %v", err)
	}
}

func TestCancelKeepsAcceptedPagesGoesToCheck(t *testing.T) {
	h := newHarness(t, script{err: scan.ErrCancelled, cancelledPages: 3})
	h.pressScanOK()
	id := h.c.ActiveJobID()
	snap := h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	if len(snap.CheckPages) != 3 {
		t.Fatalf("Check pages = %d, want 3 kept", len(snap.CheckPages))
	}
	if j, _ := h.store.Get(context.Background(), id); j.PageCount != 3 {
		t.Fatalf("page count = %d", j.PageCount)
	}
}

func TestScanFailureReadyWithErrorLine(t *testing.T) {
	h := newHarness(t, script{err: fmt.Errorf("%w: exit 1", scan.ErrScanFailed)})
	h.pressScanOK()
	id := h.c.ActiveJobID()
	snap := h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
	if snap.ErrLine != SentenceScanFailed {
		t.Fatalf("ErrLine = %q", snap.ErrLine)
	}
	if got := h.jobState(id); got != jobs.Failed {
		t.Fatalf("state = %s, want failed", got)
	}
	// The next action clears the line.
	h.pressScanOK()
	h.waitForSnap("Working", func(s Snapshot) bool { return s.Busy == BusyScanning })
	if s := h.c.Snapshot(); s.ErrLine != "" {
		t.Fatalf("ErrLine = %q, want cleared", s.ErrLine)
	}
}

func TestPromptRoundTrip(t *testing.T) {
	h := newHarness(t, script{prompts: []scan.PromptKind{scan.PromptFlatbedFlip}, pages: 2})
	h.pressScanOK()
	snap := h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	if snap.Prompt.Text != SentenceFlatbedFlip {
		t.Fatalf("prompt text = %q", snap.Prompt.Text)
	}
	if snap.Prompt.Kind != scan.PromptFlatbedFlip {
		t.Fatalf("prompt kind = %v", snap.Prompt.Kind)
	}
	h.c.ResolvePrompt(scan.Proceed)
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
}

func TestPromptCancelEndsScan(t *testing.T) {
	h := newHarness(t, script{prompts: []scan.PromptKind{scan.PromptFlatbedAddAnother}, cancelledPages: 2})
	h.pressScanOK()
	h.waitForSnap("prompt", func(s Snapshot) bool { return s.Prompt != nil })
	h.c.ResolvePrompt(scan.Cancel)
	h.waitForSnap("Check", func(s Snapshot) bool { return s.Screen == ScreenCheck })
	if s := h.c.Snapshot(); len(s.CheckPages) != 2 {
		t.Fatalf("pages = %d, want the accepted 2", len(s.CheckPages))
	}
}

func TestScanRequestCarriesProfileAndSelection(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	// defaults: Receipt / Share from ui config
	h.c.SetSides(scan.BothSides)
	h.c.SetPages(scan.WholeStack)
	h.toCheck()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.captured) != 1 {
		t.Fatalf("captured %d requests", len(h.captured))
	}
	req := h.captured[0]
	if req.PageSize != "receipt" || req.Mode != "gray" || req.Resolution != 200 {
		t.Fatalf("profile values not applied: %+v", req)
	}
	if req.Side != scan.BothSides || req.Pages != scan.WholeStack {
		t.Fatalf("selection not applied: %+v", req)
	}
	if req.Device != "epson:net" || req.Timeout != 5*time.Second {
		t.Fatalf("scanner wiring: %+v", req)
	}
}

// --- send ----------------------------------------------------------------

func TestSendHappyPath(t *testing.T) {
	h := newHarness(t, script{pages: 2})
	id := h.toCheck()
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	snap := h.c.Snapshot()
	if snap.SentLine != SentenceSent || snap.SentSticky {
		t.Fatalf("sent state = %q sticky=%v", snap.SentLine, snap.SentSticky)
	}
	if got := h.jobState(id); got != jobs.Uploaded {
		t.Fatalf("state = %s, want uploaded", got)
	}
	// auto return after ui.return_home_after (50ms in the test config)
	h.waitForSnap("Ready", func(s Snapshot) bool { return s.Screen == ScreenReady })
	if got := h.jobState(id); got != jobs.Uploaded {
		t.Fatalf("state after auto-return = %s", got)
	}
}

func TestSendQueueErrorRequeuesAndSendsWhenItCan(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return &dest.QueueError{Reason: SentenceQueued, Err: errors.New("no such device")}
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	if snap.SentLine != SentenceQueued || snap.SentSticky {
		t.Fatalf("sent = %q sticky=%v, want queued sentence non-sticky", snap.SentLine, snap.SentSticky)
	}
	j, _ := h.store.Get(context.Background(), id)
	if j.State != jobs.Queued || j.NextAttemptAt == nil || j.Attempts != 1 {
		t.Fatalf("queued job = %+v", j)
	}
	if s := h.c.Snapshot(); s.QueueCount != 1 {
		t.Fatalf("queue count = %d, want 1", s.QueueCount)
	}
	// Later: the queue driver delivers it.
	h.setDeliver(nil)
	h.c.ProcessQueue(context.Background(), time.Now().Add(time.Hour))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if h.jobState(id) == jobs.Uploaded {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("queued job never sent; state %s", h.jobState(id))
}

func TestSendTerminalFailureStaysUntilTapped(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return errors.New("dest: Not allowed to send to Paperless.")
	})
	// The classifier sees an unknown error: terminal fail-closed. The
	// sentence path is dest.ReasonFor; for non-dest errors the panel gets
	// the generic line.
	_ = id
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	if !snap.SentSticky {
		t.Fatal("terminal failure must stay on Sent until tapped")
	}
	before := snap.SentLine
	h.c.Tick(time.Now().Add(time.Minute))
	if s := h.c.Snapshot(); s.Screen != ScreenSent || s.SentLine != before {
		t.Fatal("sticky Sent must ignore the auto-return tick")
	}
	h.c.AckSent()
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatal("tap returns to Ready")
	}
	if got := h.jobState(id); got != jobs.Failed {
		t.Fatalf("state = %s, want failed", got)
	}
}

func TestSendReasonFromDestContract(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	h.toCheck()
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return dest.NewTerminalError("Already in Paperless.", errors.New("duplicate_of 7"))
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	if snap.SentLine != "Already in Paperless." {
		t.Fatalf("SentLine = %q, want the dest sentence", snap.SentLine)
	}
}

func TestSendStoresPaperlessTaskIDImmediately(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	h.setDeliver(func(_ context.Context, _ jobs.Job, _ string, saveTaskID func(string)) error {
		saveTaskID("550e8400-e29b-41d4-a716-446655440000")
		return &dest.QueueError{Reason: SentenceQueued, Err: errors.New("poll timeout")}
	})
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	stored, err := h.store.PaperlessTaskID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if stored != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("stored task id = %q", stored)
	}
	// Queue driver resumes with the stored id visible to the deliverer.
	var sawID string
	h.setDeliver(func(_ context.Context, j jobs.Job, _ string, _ func(string)) error {
		sawID = j.PaperlessTaskID
		return nil
	})
	h.c.ProcessQueue(context.Background(), time.Now().Add(time.Hour))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.jobState(id) != jobs.Uploaded {
		time.Sleep(2 * time.Millisecond)
	}
	if sawID == "" {
		t.Fatal("retry deliverer did not see the stored task id")
	}
}

func TestSendFailedWritesTerminalState(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	// Make PDF assembly fail by making document.pdf unwritable: pre-create
	// it as a directory.
	doc := filepath.Join(h.spoolDir, id, "document.pdf")
	if err := os.Mkdir(doc, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := h.c.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("Sent", func(s Snapshot) bool { return s.Screen == ScreenSent })
	if snap.SentLine != SentenceAssembleFailed || !snap.SentSticky {
		t.Fatalf("sent = %q sticky=%v", snap.SentLine, snap.SentSticky)
	}
	if got := h.jobState(id); got != jobs.Failed {
		t.Fatalf("state = %s, want failed", got)
	}
}

// --- check screen ops ----------------------------------------------------

func TestRemovePageRenumbers(t *testing.T) {
	h := newHarness(t, script{pages: 3})
	id := h.toCheck()
	if err := h.c.RemovePage(2); err != nil {
		t.Fatal(err)
	}
	snap := h.c.Snapshot()
	if len(snap.CheckPages) != 2 {
		t.Fatalf("pages = %d", len(snap.CheckPages))
	}
	got, err := spool.ListPages(spool.Root(h.spoolDir, id))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("spool pages = %v", got)
	}
	first, _ := os.ReadFile(got[0])
	second, _ := os.ReadFile(got[1])
	if !strings.HasSuffix(string(first), "-001") || !strings.HasSuffix(string(second), "-003") {
		t.Fatalf("renumber kept wrong order: %q %q", first, second)
	}
	j, _ := h.store.Get(context.Background(), id)
	if j.PageCount != 2 {
		t.Fatalf("page count = %d", j.PageCount)
	}
}

func TestRemoveLastPageDiscardsJob(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	if err := h.c.RemovePage(1); err != nil {
		t.Fatal(err)
	}
	if s := h.c.Snapshot(); s.Screen != ScreenReady {
		t.Fatalf("screen = %d, want Ready", s.Screen)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s", got)
	}
}

func TestAddSheetMergesInOrder(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	h.mu.Lock()
	h.appendScript = &script{pages: 2}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("3 pages", func(s Snapshot) bool {
		return s.Screen == ScreenCheck && len(s.CheckPages) == 3
	})
	if snap.Busy != BusyNone {
		t.Fatal("should be back on Check")
	}
	got, err := spool.ListPages(spool.Root(h.spoolDir, id))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("pages = %v", got)
	}
	contents := make([]string, 3)
	for i, p := range got {
		b, _ := os.ReadFile(p)
		contents[i] = string(b)
	}
	want0 := fmt.Sprintf("page-%s-001", id)
	if contents[0] != want0 {
		t.Fatalf("page 1 = %q, want the original %q", contents[0], want0)
	}
	if !strings.Contains(contents[2], "append-1") {
		t.Fatalf("page 3 = %q, want an appended sheet page", contents[2])
	}
	j, _ := h.store.Get(context.Background(), id)
	if j.PageCount != 3 {
		t.Fatalf("page count = %d, want 3", j.PageCount)
	}
	// The append subtree is cleaned up.
	if _, err := os.Stat(filepath.Join(h.spoolDir, id, "append-1")); !os.IsNotExist(err) {
		t.Fatalf("append dir not cleaned: %v", err)
	}
}

func TestAddSheetCancelKeepsCheck(t *testing.T) {
	h := newHarness(t, script{pages: 2})
	h.toCheck()
	h.mu.Lock()
	h.appendScript = &script{err: scan.ErrCancelled}
	h.mu.Unlock()
	if err := h.c.AddSheet(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := h.waitForSnap("back to Check", func(s Snapshot) bool {
		return s.Screen == ScreenCheck
	})
	if len(snap.CheckPages) != 2 {
		t.Fatalf("pages = %d, want the original 2", len(snap.CheckPages))
	}
}

func TestAddSheetOnlyFromCheck(t *testing.T) {
	h := newHarness(t)
	if err := h.c.AddSheet(context.Background()); err == nil {
		t.Fatal("want error from Ready")
	}
}

func TestDiscardFromCheck(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	id := h.toCheck()
	if err := h.c.DiscardJob(); err != nil {
		t.Fatal(err)
	}
	if got := h.jobState(id); got != jobs.Discarded {
		t.Fatalf("state = %s", got)
	}
	if s := h.c.Snapshot(); s.Screen != ScreenReady || s.Busy != BusyNone {
		t.Fatalf("screen = %d busy = %d", s.Screen, s.Busy)
	}
}

// --- queue ---------------------------------------------------------------

func queueJob(t *testing.T, h *harness) jobs.Job {
	t.Helper()
	d, err := config.ParseDestinationSnapshot(`{"version":1,"name":"Share","type":"path","path":"/mnt/scans/{date}/{name}"}`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := d.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	j, err := h.store.CreateJob(context.Background(), jobs.Spec{
		Profile: "Letter", DestinationName: d.Name, DestinationSnapshot: raw,
		PageCount: 1, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	// walk it to queued: processing → ready → uploading → MarkRetry
	for _, st := range []jobs.State{jobs.Processing, jobs.Ready, jobs.Uploading} {
		if _, err := h.store.SetState(context.Background(), j.ID, st); err != nil {
			t.Fatal(err)
		}
	}
	pdfDir := spool.Root(h.spoolDir, j.ID)
	if err := os.MkdirAll(pdfDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := spool.WritePDF(pdfDir, strings.NewReader("queued-pdf")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.MarkRetry(context.Background(), j.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestStartRecoversAndCountsQueue(t *testing.T) {
	h := newHarness(t)
	j := queueJob(t, h)
	c2, err := New(h.c.cfg, Deps{
		Store:      h.store,
		CaptureFor: func(string, string) Capturer { return &fakeCapture{h: h} },
		Processor:  &fakeProcessor{h: h},
		Deliverer:  &fakeDeliverer{h: h},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := c2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s := c2.Snapshot(); s.QueueCount == 0 {
		t.Fatalf("queue count = %d after Start with job %s queued", s.QueueCount, j.ID)
	}
}

func TestProcessQueueOnlyDueJobs(t *testing.T) {
	h := newHarness(t)
	j := queueJob(t, h) // due after 30s backoff
	h.c.ProcessQueue(context.Background(), time.Now())
	if got := h.jobState(j.ID); got != jobs.Queued {
		t.Fatalf("not-yet-due job moved to %s", got)
	}
	if ids := h.deliveredIDs(); len(ids) != 0 {
		t.Fatalf("delivered before due: %v", ids)
	}
	h.c.ProcessQueue(context.Background(), time.Now().Add(time.Hour))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.jobState(j.ID) != jobs.Uploaded {
		time.Sleep(2 * time.Millisecond)
	}
	if got := h.jobState(j.ID); got != jobs.Uploaded {
		t.Fatalf("due job state = %s", got)
	}
}

func TestQueueRetryAndDiscard(t *testing.T) {
	h := newHarness(t)
	j := queueJob(t, h)
	// Discard the queued job.
	if err := h.c.DiscardQueueJob(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	if got := h.jobState(j.ID); got != jobs.Discarded {
		t.Fatalf("state = %s", got)
	}
	// Non-queued jobs refuse both operations.
	if err := h.c.DiscardQueueJob(context.Background(), j.ID); err == nil {
		t.Fatal("terminal job must refuse discard")
	}
	if err := h.c.RetryJob(context.Background(), j.ID); err == nil {
		t.Fatal("terminal job must refuse retry")
	}
}

func TestQueueRetryImmediate(t *testing.T) {
	h := newHarness(t)
	j := queueJob(t, h)
	if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && h.jobState(j.ID) != jobs.Uploaded {
		time.Sleep(2 * time.Millisecond)
	}
	if got := h.jobState(j.ID); got != jobs.Uploaded {
		t.Fatalf("immediate retry state = %s", got)
	}
}

// --- snapshot & settings ---------------------------------------------------

func TestSnapshotDefaultsAndSingles(t *testing.T) {
	h := newHarness(t)
	s := h.c.Snapshot()
	if s.Screen != ScreenReady {
		t.Fatalf("screen = %d", s.Screen)
	}
	if s.Destination != "Share" || s.Profile != "Receipt" {
		t.Fatalf("defaults not applied: %q %q", s.Destination, s.Profile)
	}
	if !s.ScanEnabled || s.ScanReason != "" {
		t.Fatalf("scan state: %v %q", s.ScanEnabled, s.ScanReason)
	}
	if s.Marks.Text != StageOn { // auto + file destination + tesseract present ⇒ on
		t.Fatalf("auto OCR on a file destination should mark Text on, got %v", s.Marks.Text)
	}
}

func TestMarksAutoOCRByDestination(t *testing.T) {
	h := newHarness(t)
	if err := h.c.SelectDestination("Paperless"); err != nil {
		t.Fatal(err)
	}
	if s := h.c.Snapshot(); s.Marks.Text != StageOff {
		t.Fatalf("paperless auto OCR = %v, want off", s.Marks.Text)
	}
	h.c.deps.OCRAvailable = func() bool { return false }
	if s := h.c.Snapshot(); s.Marks.Text != StageUnavailable {
		t.Fatalf("no tesseract → %v, want unavailable", s.Marks.Text)
	}
}

func TestSettingsGuardsScanPath(t *testing.T) {
	h := newHarness(t)
	h.c.OpenSettings()
	if s := h.c.Snapshot(); !s.SettingsOpen {
		t.Fatal("settings flag")
	}
	if err := h.c.PressScan(context.Background()); err == nil {
		t.Fatal("Scan must be refused while Settings is open")
	}
	h.c.CloseSettings()
	if err := h.c.PressScan(context.Background()); err != nil {
		t.Fatalf("Scan after CloseSettings: %v", err)
	}
}

func TestProfileEditsValidateLists(t *testing.T) {
	h := newHarness(t)
	if err := h.c.SetProfileSize("Receipt", "letter", "gray", 200); err != nil {
		t.Fatal(err)
	}
	if err := h.c.SetProfileSize("Receipt", "tabloid", "gray", 300); err == nil {
		t.Fatal("unknown page size must be refused")
	}
	if err := h.c.SetProfileSize("Receipt", "letter", "gray", 450); err == nil {
		t.Fatal("free numeric resolution must be refused")
	}
	if err := h.c.ToggleProfileStage("Ghost", StageDeskew, true); err == nil {
		t.Fatal("unknown profile must be refused")
	}
	if err := h.c.ToggleProfileStage("Letter", StageDeskew, false); err != nil {
		t.Fatal(err)
	}
}

func TestDestinationTestWiring(t *testing.T) {
	h := newHarness(t)
	if err := h.c.TestDestination(context.Background(), "Share"); err == nil {
		t.Fatal("unwired TestDest must error")
	}
	called := ""
	h.c.deps.TestDest = func(_ context.Context, d config.Destination) error {
		called = d.Name
		return nil
	}
	if err := h.c.TestDestination(context.Background(), "Share"); err != nil {
		t.Fatal(err)
	}
	if called != "Share" {
		t.Fatalf("tested %q", called)
	}
	if err := h.c.TestDestination(context.Background(), "Nope"); err == nil {
		t.Fatal("unknown destination must error")
	}
}

// Issue #75: the pinned profile source rides the request end to end —
// YAML/panel pin → controller → scan.ScanRequest (the scan layer then
// refuses devices that lack it; see source_pin_test.go).
func TestScanRequestCarriesPinnedSource(t *testing.T) {
	h := newHarness(t, script{pages: 1})
	name := h.c.Snapshot().Scanner.Name
	if name == "" {
		name = "dev-src"
		h.c.SetScanner(ScannerInfo{Available: true, Name: name})
	}
	h.c.deps.DiscoverDevices = func(context.Context) []DeviceInfo {
		return []DeviceInfo{{Name: name, Caps: &DeviceCaps{Sources: []string{"Flatbed", "ADF"}}}}
	}
	h.c.RequestDeviceRefresh(context.Background())
	waitDevicesIdle(t, h.c)
	if err := h.c.SetProfileSource("Receipt", "adf"); err != nil {
		t.Fatalf("device-offered source must be accepted: %v", err)
	}
	h.toCheck()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.captured) != 1 {
		t.Fatalf("captured %d requests", len(h.captured))
	}
	if got := h.captured[0].Source; got != "ADF" {
		t.Fatalf("req.Source = %q, want the device spelling %q", got, "ADF")
	}
}
