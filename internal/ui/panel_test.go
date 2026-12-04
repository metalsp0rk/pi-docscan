package ui

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gioui.org/io/input"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// Panel tests: the pure helpers are table-tested, and every screen is laid
// out headlessly (no window, no GPU, zero-value input router) through a
// real controller — so a render panic or a dead layout fails CI the same
// way a wrong sentence does. Clicks use widget.Clickable.Click(), the
// programmatic path Gio itself uses for headless widget tests.

// --- harness ----------------------------------------------------------------

type harness struct {
	t    *testing.T
	cfg  *config.Config
	ctrl *app.Controller
	a    *App
	st   *panelState

	logBuf    *app.LogBuf // the Log tab's ring (issue #66), fed by Deps.Log
	db        *jobs.Store
	deliverer *scriptedDeliverer
	frame     *op.Ops
	devGate   chan struct{} // feed a token to complete one device enumeration
	net       *networkStub  // the Network tab's fake world (nil unless netOn; issue #69)
	netGate   chan struct{} // feed a token to complete one gated network status read
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessCapture(t, func(root, jobID string) app.Capturer {
		return &scriptedCapture{root: root}
	})
}

func newHarnessCapture(t *testing.T, captureFor func(root, jobID string) app.Capturer) *harness {
	t.Helper()
	return newHarnessNet(t, captureFor, false)
}

// newHarnessNetwork is the second fixture variant for the Network tab
// (issue #69): the same controller and spool, network.control ON and the
// six network Deps wired to a stub whose status read is gated exactly
// like devGate gates device enumeration. The DEFAULT fixture stays
// exactly what every existing test assumed — no network wiring, no
// Network tab — so the default's behavior is unchanged by construction.
func newHarnessNetwork(t *testing.T) *harness {
	t.Helper()
	return newHarnessNet(t, func(root, jobID string) app.Capturer {
		return &scriptedCapture{root: root}
	}, true)
}

func newHarnessNet(t *testing.T, captureFor func(root, jobID string) app.Capturer, netOn bool) *harness {
	t.Helper()
	dir := t.TempDir()
	spoolDir := filepath.Join(dir, "spool")
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "state.db")
	cfgPath := filepath.Join(dir, "config.yaml")
	netYaml := ""
	if netOn {
		netYaml = "network:\n  control: true\n"
	}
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
  - name: Share
    type: path
    path: %s/scans/{date}/{name}
spool:
  dir: %s
ui:
  default_profile: Letter
  default_destination: Share
  return_home_after: 1h
state:
  db: %s
%s`, spoolDir, spoolDir, dbPath, netYaml)
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := jobs.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	del := &scriptedDeliverer{}
	// Same single-sink contract as the appliance: Deps.Log is the
	// feed, the ring is the Log tab's read-only window.
	logBuf := app.NewLogBuf()
	// Device enumeration stub, gated: a refresh only completes once the
	// test hands it a token. Buffer 1; tests seed or hold as needed.
	devGate := make(chan struct{}, 1)
	t.Cleanup(func() {
		select {
		case devGate <- struct{}{}: // never strand the stub goroutine
		default:
		}
	})
	// Network stub (issue #69): the six network Deps with recorders,
	// gated like devGate so spinner tests choose when a read completes.
	// Buffer 1; the token feed below keeps a gated read from stranding.
	var stub *networkStub
	var netGate chan struct{}
	deps := app.Deps{
		Store:      store,
		CaptureFor: captureFor,
		Processor:  scriptedProcessor{},
		Deliverer:  del,
		Discover: func(ctx context.Context) app.ScannerInfo {
			return app.ScannerInfo{Available: true, Name: "Test Scanner"}
		},
		DiscoverDevices: func(ctx context.Context) []app.DeviceInfo {
			select {
			case <-devGate:
			case <-ctx.Done():
				return nil
			}
			return []app.DeviceInfo{{Name: "stub:dev", Caps: &app.DeviceCaps{
				Modes:       []string{"color", "gray"},
				Resolutions: []int{100, 300, 1200},
				PageSizes:   []string{"letter", "a4"},
				Sources:     []string{"Flatbed", "ADF"},
			}}}
		},
		Now:    time.Now,
		LogBuf: logBuf,
		Log:    func(level, msg string) { logBuf.Add(level, msg) },
	}
	if netOn {
		stub = &networkStub{gate: make(chan struct{}, 1)}
		netGate = stub.gate
		t.Cleanup(func() {
			select {
			case netGate <- struct{}{}: // never strand the gated reader
			default:
			}
		})
		nd := stub.deps()
		deps.NetworkStatus = nd.NetworkStatus
		deps.NetworkAPs = nd.NetworkAPs
		deps.NetworkSaved = nd.NetworkSaved
		deps.NetworkSetRadio = nd.NetworkSetRadio
		deps.NetworkConnect = nd.NetworkConnect
		deps.NetworkDisconnect = nd.NetworkDisconnect
	}
	ctrl, err := app.New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	ctrl.SetScanner(app.ScannerInfo{Available: true, Name: "Test Scanner"})
	a := New(cfg, ctrl)
	a.runCtx = context.Background()
	// Same contract as the app harness: no abandoned scan may outlive the
	// temp spool (fixture writes panic if the root vanishes).
	t.Cleanup(func() {
		deadline := time.Now().Add(5 * time.Second)
		cancelled := false
		for time.Now().Before(deadline) {
			s := ctrl.Snapshot()
			if s.Busy == app.BusyNone && s.Prompt == nil {
				return
			}
			if !cancelled && (s.Busy == app.BusyScanning || s.Busy == app.BusyAppending) {
				ctrl.CancelScan()
				cancelled = true
			}
			time.Sleep(2 * time.Millisecond)
		}
		t.Logf("harness drain: controller still busy/prompting at cleanup deadline")
	})

	return &harness{t: t, cfg: cfg, ctrl: ctrl, a: a, st: newPanelState(), logBuf: logBuf, db: store, deliverer: del, frame: new(op.Ops), devGate: devGate, net: stub, netGate: netGate}
}

// scriptedCapture spools two placeholder pages. Contents never matter:
// the panel thumbnail is nil-safe on undecodable data.
type scriptedCapture struct{ root string }

func (c *scriptedCapture) Scan(ctx context.Context, req scan.ScanRequest, prompt scan.PromptHandler) (*scan.Result, error) {
	root := spool.Root(c.root, req.JobID)
	res := &scan.Result{}
	for i := 1; i <= 2; i++ {
		if err := spool.WritePage(root, i, []byte("not a real png")); err != nil {
			return nil, err
		}
		res.Pages = append(res.Pages, filepath.Join(root, "pages", fmt.Sprintf("%03d.png", i)))
	}
	return res, nil
}

// promptCapture writes one page, asks the panel what to do, and writes a
// second page only when the panel confirms.
type promptCapture struct{ root string }

func (c *promptCapture) Scan(ctx context.Context, req scan.ScanRequest, prompt scan.PromptHandler) (*scan.Result, error) {
	root := spool.Root(c.root, req.JobID)
	res := &scan.Result{}
	page := func(n int) error {
		if err := spool.WritePage(root, n, []byte("not a real png")); err != nil {
			return err
		}
		res.Pages = append(res.Pages, filepath.Join(root, "pages", fmt.Sprintf("%03d.png", n)))
		return nil
	}
	if err := page(1); err != nil {
		return nil, err
	}
	act, err := prompt(ctx, scan.PromptFlatbedAddAnother)
	if err != nil {
		return nil, err
	}
	if act == scan.Proceed {
		if err := page(2); err != nil {
			return nil, err
		}
	}
	return res, nil
}

type scriptedProcessor struct{}

func (scriptedProcessor) Process(ctx context.Context, req app.ProcessRequest) ([]string, error) {
	return nil, spool.WritePDF(req.SpoolDir, strings.NewReader("fake pdf"))
}

type scriptedDeliverer struct {
	mu   sync.Mutex
	err  error
	sent int
}

func (d *scriptedDeliverer) Send(ctx context.Context, job jobs.Job, pdfPath string, saveTaskID func(string)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	d.sent++
	return nil
}

func (d *scriptedDeliverer) setErr(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func (d *scriptedDeliverer) sentCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sent
}

// frameCtx lays out one headless 800×480 frame at 1 px/dp: the reference
// panel (spec § The panel). The zero-value input router delivers no events,
// exactly as documented for layout.Context.
func frameCtx(ops *op.Ops) layout.Context {
	var r input.Router
	return layout.Context{
		Ops:         ops,
		Source:      r.Source(),
		Metric:      unit.Metric{PxPerDp: 1, PxPerSp: 1},
		Constraints: layout.Exact(image.Pt(800, 480)),
		Now:         time.Now(),
	}
}

// render lays out the current snapshot exactly as the window loop would.
// The theme embeds the shipped face and shapes with no system fonts, so a
// panic here means the panel reached outside its font.
func (h *harness) render() {
	h.frame.Reset()
	h.a.render(testTheme(h.t), h.st, frameCtx(h.frame))
}

// waitFor polls a snapshot predicate (the controller drives goroutines),
// rendering every round so intermediate screens are exercised too.
func (h *harness) waitFor(what string, cond func(app.Snapshot) bool) app.Snapshot {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s := h.ctrl.Snapshot()
		if cond(s) {
			return s
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timeout waiting for %s (screen=%d busy=%d settings=%v)", what, s.Screen, s.Busy, s.SettingsOpen)
		}
		h.render()
		time.Sleep(2 * time.Millisecond)
	}
}

func testTheme(t *testing.T) *material.Theme {
	t.Helper()
	th, err := buildTheme(mustRepoFont(t))
	if err != nil {
		t.Fatalf("theme: %v", err)
	}
	return th
}

func mustRepoFont(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "fonts", FontFileName))
	if err != nil {
		t.Fatalf("repo font: %v", err)
	}
	return data
}

// --- pure helpers -----------------------------------------------------------

func TestWorkLineTable(t *testing.T) {
	tests := []struct {
		busy       app.Busy
		wantLine   string
		wantCancel bool
	}{
		{app.BusyScanning, "Scanning…", true},
		{app.BusyAppending, "Scanning one more sheet…", true},
		{app.BusySending, "Sending…", false},
		{app.BusyNone, "Scanning…", true},
	}
	for _, tc := range tests {
		line, cancel := workLine(tc.busy)
		if line != tc.wantLine || cancel != tc.wantCancel {
			t.Errorf("workLine(%v) = %q/%v, want %q/%v", tc.busy, line, cancel, tc.wantLine, tc.wantCancel)
		}
	}
}

func TestPromptButtonsTable(t *testing.T) {
	tests := []struct {
		kind       scan.PromptKind
		wantLabel  string
		wantSecond bool
	}{
		{scan.PromptFeederEmpty, "Start scanning", false},
		{scan.PromptFlatbedFlip, "Done", false},
		{scan.PromptFlatbedAddAnother, "Add another sheet", true},
		{scan.PromptFeederTurnOverStack, "Done", false},
	}
	for _, tc := range tests {
		label, second := promptButtons(tc.kind)
		if label != tc.wantLabel || second != tc.wantSecond {
			t.Errorf("promptButtons(%v) = %q/%v, want %q/%v", tc.kind, label, second, tc.wantLabel, tc.wantSecond)
		}
	}
}

func TestPromptActions(t *testing.T) {
	if got := promptAction(scan.PromptFlatbedFlip, false); got != scan.Proceed {
		t.Errorf("primary = %v, want Proceed", got)
	}
	if got := promptAction(scan.PromptFlatbedAddAnother, true); got != scan.Done {
		t.Errorf("alternate = %v, want Done", got)
	}
}

func TestReadyChoiceLabelsAreTheSpecWords(t *testing.T) {
	if sidesLabel(scan.OneSide) != "One side" || sidesLabel(scan.BothSides) != "Both sides" {
		t.Error("sides labels drifted from the spec")
	}
	if pagesLabel(scan.ThisPage) != "One page" || pagesLabel(scan.WholeStack) != "Whole stack" {
		t.Error("pages labels drifted from the spec")
	}
}

func TestQueueRowLabel(t *testing.T) {
	r := app.QueueRow{Profile: "Letter", Destination: "Share", Pages: 3, DueNow: true}
	if got := queueRowLabel(r); got != "Letter → Share · 3p · due" {
		t.Errorf("due row = %q", got)
	}
	r.DueNow, r.WaitingFor = false, 90*time.Second
	if got := queueRowLabel(r); !strings.HasSuffix(got, "in 1m") {
		t.Errorf("waiting row = %q", got)
	}
}

func TestShortDur(t *testing.T) {
	for d, want := range map[time.Duration]string{
		45 * time.Second: "45s",
		5 * time.Minute:  "5m",
		3 * time.Hour:    "3h",
	} {
		if got := shortDur(d); got != want {
			t.Errorf("shortDur(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestStateText(t *testing.T) {
	for _, tc := range []struct {
		in   app.TriState
		want string
	}{{app.StageOn, "on"}, {app.StageOff, "off"}, {app.StageUnavailable, "unavailable"}} {
		if s, _ := stateText(tc.in); s != tc.want {
			t.Errorf("stateText(%v) = %q, want %q", tc.in, s, tc.want)
		}
	}
}

// TestTapButtonRespectsTouchMinimum: the shared control enforces 64×64
// (spec § The panel), whatever the label fits in.
func TestTapButtonRespectsTouchMinimum(t *testing.T) {
	th := testTheme(t)
	gtx := frameCtx(new(op.Ops))
	gtx.Constraints = layout.Exact(image.Pt(20, 20)) // hostile: smaller than the target
	var b widget.Clickable
	dims, _ := tapButton(th, gtx, &b, "x", T.primary, T.onPrimary, sizeBodySp)
	if dims.Size.X < 64 || dims.Size.Y < 64 {
		t.Fatalf("tapButton laid out %v, want at least 64×64", dims.Size)
	}
}

func TestThemeUsesShippedFontOnly(t *testing.T) {
	th := testTheme(t)
	if th.Face == "" {
		t.Fatal("theme must select the shipped face")
	}
	if th.FingerSize != minTouchDp {
		t.Errorf("FingerSize = %v, want %v", th.FingerSize, minTouchDp)
	}
	// The palette mirrors the one token set: no screen may hardcode colors.
	if th.Bg != T.bg || th.Fg != T.text || th.ContrastBg != T.primary || th.ContrastFg != T.onPrimary {
		t.Error("material palette drifted from the token set")
	}
}

// --- headless screen renders --------------------------------------------------

// TestAllScreensRenderHeadless walks the whole scan path and renders every
// screen plus overlays: any panic or infinite layout fails here.
func TestAllScreensRenderHeadless(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })

	// Ready overlays: the destination screen and the queue sheet.
	h.st.ready.destPicker.open = true
	h.render()
	h.st.ready.destPicker.open = false
	h.st.ready.queueSheet.open = true
	h.render()
	h.st.ready.queueSheet.open = false

	// Settings.
	h.ctrl.OpenSettings()
	h.render()
	h.ctrl.CloseSettings()

	// Scan → Working → Check → Working (sending) → Sent → Ready.
	if err := h.ctrl.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("Check", func(s app.Snapshot) bool { return s.Screen == app.ScreenCheck })
	if err := h.ctrl.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.render()
	h.waitFor("Sent", func(s app.Snapshot) bool { return s.Screen == app.ScreenSent })
	h.render()
	h.ctrl.AckSent()
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
}

func TestDisabledScanRendersReason(t *testing.T) {
	h := newHarness(t)
	h.ctrl.SetScanner(app.ScannerInfo{Available: false, Reason: app.SentenceNoScanner})
	h.render()
	snap := h.ctrl.Snapshot()
	if snap.ScanEnabled || snap.ScanReason != app.SentenceNoScanner {
		t.Fatalf("scan state: %v %q", snap.ScanEnabled, snap.ScanReason)
	}
}

// TestScanFlowViaClicks drives the flow through the real widgets: the
// Scan chip, the Check chips, Send, the Sent tap.
func TestScanFlowViaClicks(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })

	// Ready choices: switch to Both sides through the chip row.
	h.render() // lays out the chips
	h.st.ready.sides.clicks[1].Click()
	h.waitFor("sides", func(s app.Snapshot) bool { return s.Sides == scan.BothSides })

	// Press Scan through the button.
	h.st.ready.scan.Click()
	h.waitFor("Check", func(s app.Snapshot) bool { return s.Screen == app.ScreenCheck })
	s := h.ctrl.Snapshot()
	if len(s.CheckPages) != 2 {
		t.Fatalf("Check pages = %d, want 2", len(s.CheckPages))
	}

	// Remove one page through its × button.
	h.render() // lays out the remove buttons
	h.st.check.remove[0].Click()
	h.waitFor("removed", func(s app.Snapshot) bool { return len(s.CheckPages) == 1 })

	// Send → Sent, then tap to go home.
	h.render()
	h.st.check.send.Click()
	s = h.waitFor("Sent", func(s app.Snapshot) bool { return s.Screen == app.ScreenSent })
	if s.SentSticky {
		t.Error("successful send must not be sticky")
	}
	if got := h.deliverer.sentCount(); got != 1 {
		t.Fatalf("deliverer calls = %d, want 1", got)
	}
	h.render()
	h.st.sent.Click()
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
}

// TestPageSizeSwitchViaChips: page sizes are chips on Ready (issue #52);
// The Profile dropdown (issue #67) replaces the page-size chips: open
// the popup, tap a profile (pending highlight only), confirm with ✓.
func TestProfileSwitchViaDropdown(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()
	if got := h.ctrl.Snapshot().Profile; got != "Letter" {
		t.Fatalf("initial profile = %q, want Letter", got)
	}
	h.st.ready.profPick.Click()
	h.render() // the frame that consumed the tap
	if !h.st.ready.profDD.open {
		t.Fatal("the profile button must open the dropdown")
	}
	h.render()                        // popup lays out its rows
	h.st.ready.profDD.rows[1].Click() // Receipt
	h.render()
	if h.ctrl.Snapshot().Profile != "Letter" {
		t.Fatal("a tap must NOT apply: selection is pending until ✓")
	}
	h.st.ready.profDD.confirm.Click()
	h.render()
	h.waitFor("profile", func(s app.Snapshot) bool { return s.Profile == "Receipt" })
	if h.st.ready.profDD.open {
		t.Fatal("✓ must close the popup")
	}
}

// ✕ keeps what was set before the popup opened (owner spec).
func TestProfileDropdownCancelKeepsPrevious(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()
	h.st.ready.profPick.Click()
	h.render() // consume
	h.render() // popup lays out
	h.render()
	h.st.ready.profDD.cancel.Click()
	h.render()
	if h.st.ready.profDD.open {
		t.Fatal("✕ must close the popup")
	}
	if got := h.ctrl.Snapshot().Profile; got != "Letter" {
		t.Fatalf("cancel must keep the previous choice, profile = %q", got)
	}
}

// slowCapture blocks until its context is cancelled: the shell stays busy
// with nothing spooled yet, which is exactly the Abort button's case.
type slowCapture struct{ root string }

func (c *slowCapture) Scan(ctx context.Context, _ scan.ScanRequest, _ scan.PromptHandler) (*scan.Result, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// TestAbortDuringScan: while a scan runs the shell's big button is Abort,
// and tapping it cancels — zero pages landed, so we return to Ready with
// the job discarded (spec § Jobs: cancel is a person's choice, not a
// failure).
func TestAbortDuringScan(t *testing.T) {
	h := newHarnessCapture(t, func(root, _ string) app.Capturer {
		return &slowCapture{root: root}
	})
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	if err := h.ctrl.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("Working", func(s app.Snapshot) bool { return s.Screen == app.ScreenWorking })
	h.render() // the busy shell lays out (disabled choices, Abort)
	h.st.ready.abort.Click()
	s := h.waitFor("Ready after abort", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	if s.Busy != app.BusyNone {
		t.Errorf("still busy after abort: %v", s.Busy)
	}
	if id := h.ctrl.ActiveJobID(); id != "" {
		t.Errorf("aborted job left active: %s", id)
	}
}

func TestStatusForTable(t *testing.T) {
	base := app.Snapshot{Profile: "Letter", Destination: "Share"}
	cases := []struct {
		name     string
		snap     app.Snapshot
		busy     bool
		wantMsg  string
		wantProg float32
	}{
		{"idle", base, false, "Ready: Letter → Share", 0},
		{"scan disabled", app.Snapshot{ScanReason: "no scanner"}, false, "no scanner", 0},
		{"err line", app.Snapshot{ErrLine: "boom"}, false, "boom", 0},
		{"scanning quiet", app.Snapshot{Busy: app.BusyScanning}, true, "Scanning…", 0.04},
		{"scanning 3 pages", app.Snapshot{Busy: app.BusyScanning, ProgressPages: 3}, true, "Scanning… 3 pages", 0.75},
		{"appending", app.Snapshot{Busy: app.BusyAppending}, true, "Scanning one more sheet…", 0.04},
		{"sending", app.Snapshot{Busy: app.BusySending}, true, "Sending…", 1},
	}
	for _, tc := range cases {
		msg, prog := statusFor(tc.snap, tc.busy)
		if msg != tc.wantMsg || prog != tc.wantProg {
			t.Errorf("%s: statusFor = (%q, %v), want (%q, %v)", tc.name, msg, prog, tc.wantMsg, tc.wantProg)
		}
	}
}

func TestPageLadderNeverClaimsDone(t *testing.T) {
	if pageLadder(1000) >= 1 {
		t.Error("the ladder must stay below full before the pipeline finishes by itself")
	}
	if pageLadder(0) <= 0 {
		t.Error("even with no pages the bar shows a sliver of life")
	}
	prev := float32(-1)
	for n := 0; n <= 18; n++ { // below the cap the ladder strictly rises
		if v := pageLadder(n); v <= prev {
			t.Fatalf("ladder not increasing at %d: %v after %v", n, v, prev)
		} else {
			prev = v
		}
	}
}

// TestPromptFlowThroughPanel: the capture pauses on a prompt; the panel's
// confirm button resolves it and the scan continues.
func TestPromptFlowThroughPanel(t *testing.T) {
	h := newHarnessCapture(t, func(root, jobID string) app.Capturer {
		return &promptCapture{root: root}
	})
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	if err := h.ctrl.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("prompt", func(s app.Snapshot) bool { return s.Prompt != nil })
	h.render() // the prompt buttons exist only in this state
	h.st.working.confirm.Click()
	s := h.waitFor("Check", func(s app.Snapshot) bool { return s.Screen == app.ScreenCheck })
	if len(s.CheckPages) != 2 {
		t.Fatalf("Proceed must add the second sheet: %d pages", len(s.CheckPages))
	}
}

func TestTerminalFailureShowsStickySent(t *testing.T) {
	h := newHarness(t)
	h.deliverer.setErr(dest.NewTerminalError("nope", errors.New("rejected")))
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	if err := h.ctrl.PressScan(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.waitFor("Check", func(s app.Snapshot) bool { return s.Screen == app.ScreenCheck })
	if err := h.ctrl.Send(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := h.waitFor("Sent", func(s app.Snapshot) bool { return s.Screen == app.ScreenSent })
	h.render()
	if !s.SentSticky {
		t.Fatal("terminal failure must be sticky")
	}
	if s.SentLine == "" {
		t.Error("failure screen needs a sentence")
	}
	// The whole surface is the tap target (spec § Sent).
	h.st.sent.Click()
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
}

func TestSettingsRendersAndRescans(t *testing.T) {
	h := newHarness(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	h.render()
	h.st.ready.gear.Click()
	h.waitFor("settings", func(s app.Snapshot) bool { return s.SettingsOpen })
	// The scanner card is the first list item, so it lays out: press Rescan.
	h.render()
	h.st.settings.device.rescan.Click()
	h.waitFor("rescan settled", func(s app.Snapshot) bool { return s.Scanner.Available })
	h.render()
	h.st.settings.back.Click()
	h.waitFor("home", func(s app.Snapshot) bool { return !s.SettingsOpen })
}

// TestQueueViewsRenderWithRows renders the Ready badge, the queue sheet,
// and the Settings section with a real waiting row.
func TestQueueViewsRenderWithRows(t *testing.T) {
	h := newHarness(t)
	seedQueuedJob(t, h)
	h.ctrl.ProcessQueue(context.Background(), time.Now()) // refreshes QueueCount

	h.waitFor("badge", func(s app.Snapshot) bool { return s.QueueCount > 0 })
	// The badge opens the sheet.
	h.render()
	h.st.ready.queue.Click()
	h.render() // consumes the tap
	h.render() // lays out the sheet rows
	if !h.st.ready.queueSheet.open {
		t.Fatal("badge tap must open the queue sheet")
	}
	// Settings queue section as well (sheet closed: it is a Ready overlay).
	h.st.ready.queueSheet.open = false
	h.ctrl.OpenSettings()
	h.render()
	h.ctrl.CloseSettings()

	// Discard removes the row through the real button.
	h.st.ready.queueSheet.open = true
	h.render()
	h.st.ready.queueSheet.list.cells[0].discard.Click()
	h.render() // this frame consumes the tap
	waitStoreEmpty(t, h)
}

// TestQueueRetryKeepsRow: Retry forces an immediate redelivery attempt;
// with the scripted deliverer it succeeds and the row leaves the queue.
func TestQueueRetrySendsTheJob(t *testing.T) {
	h := newHarness(t)
	seedQueuedJob(t, h)
	h.ctrl.ProcessQueue(context.Background(), time.Now())
	h.waitFor("badge", func(s app.Snapshot) bool { return s.QueueCount > 0 })
	h.render()
	h.st.ready.queue.Click()
	h.render() // consumes the tap
	h.render() // lays out the sheet rows
	h.st.ready.queueSheet.list.cells[0].retry.Click()
	h.render()
	deadline := time.Now().Add(5 * time.Second)
	for h.deliverer.sentCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("Retry did not reach the deliverer")
		}
		h.render()
		time.Sleep(2 * time.Millisecond)
	}
	waitStoreEmpty(t, h)
}

// seedQueuedJob walks a fresh job into the queued-with-backoff state in
// the same SQLite file the controller reads.
func seedQueuedJob(t *testing.T, h *harness) {
	t.Helper()
	snap, err := h.cfg.Destinations[0].Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	j, err := h.db.CreateJob(context.Background(), jobs.Spec{
		Profile: "Letter", DestinationName: "Share", DestinationSnapshot: snap,
		PageCount: 2, CreatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []jobs.State{jobs.Processing, jobs.Ready, jobs.Uploading} {
		if _, err := h.db.SetState(context.Background(), j.ID, st); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.db.MarkRetry(context.Background(), j.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func waitStoreEmpty(t *testing.T, h *harness) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		rows, err := h.db.QueuedJobs(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("queue rows still present")
		}
		time.Sleep(2 * time.Millisecond)
	}
}
