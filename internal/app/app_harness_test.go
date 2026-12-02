package app

// Shared helpers for the issue #18 coverage tests: a Deps-mutating harness
// variant (no ticker, so an injected clock owns all time behavior), a frozen
// clock for exact return-home timer math, a log waiter, a store wrapper for
// fault injection, and no-op services for New()'s validation table.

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
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
)

var scannerAvailable = ScannerInfo{Available: true, Name: "epson:net"}

// requireNonRoot guards the rare test whose fault injection relies on
// permission bits (root ignores them).
func requireNonRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission bits do not apply")
	}
}

// newHarnessMut mirrors newHarness but lets the test rewrite Deps (store
// wrapper, injected clock) before the controller is built. Unlike newHarness
// it does NOT run the panel ticker and does NOT set the scanner: tests that
// inject a clock drive Tick themselves, and every test here declares its
// scanner state explicitly.
func newHarnessMut(t *testing.T, mut func(*Deps, *jobs.Store), scripts ...script) *harness {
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

	h := &harness{t: t, store: store, spoolDir: spoolDir, scripts: scripts, logs: &[]string{}}
	deps := Deps{
		Store:      store,
		CaptureFor: func(spoolDir, jobID string) Capturer { return &fakeCapture{h: h, spoolDir: spoolDir} },
		Processor:  &fakeProcessor{h: h},
		Deliverer:  &fakeDeliverer{h: h},
		Now:        func() time.Time { return time.Now() },
		Log:        func(level, msg string) { h.mu.Lock(); *h.logs = append(*h.logs, level+" "+msg); h.mu.Unlock() },
	}
	if mut != nil {
		mut(&deps, store)
	}
	c, err := New(cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	t.Cleanup(h.drain) // quiesce before TempDir teardown
	return h
}

// waitForLog blocks until a logged line contains sub.
func (h *harness) waitForLog(sub string) {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		h.mu.Lock()
		var found bool
		for _, l := range *h.logs {
			if strings.Contains(l, sub) {
				found = true
				break
			}
		}
		h.mu.Unlock()
		if found {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timeout waiting for log %q", sub)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// pollStore polls f until it reports done or the deadline passes.
func (h *harness) pollStore(what string, f func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if f() {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timeout waiting for store condition: %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// frozenClock is the Deps.Now injection for exact timer math: SentUntil must
// be c.now() + ui.return_home_after measured on THIS clock, and tests Tick
// with explicit instants around that boundary.
type frozenClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFrozenClock() *frozenClock {
	return &frozenClock{t: time.Date(2026, 7, 1, 9, 0, 0, 0, time.UTC)}
}

func (f *frozenClock) now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *frozenClock) at(d time.Duration) time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t.Add(d)
}

// flakyStore wraps the real store and fails selected calls so store-failure
// decision branches (log-and-continue vs. return-error) are testable without
// corrupting the database.
type flakyStore struct {
	*jobs.Store
	errOn func(op, id string) error
}

var _ JobStore = (*flakyStore)(nil)

func (f *flakyStore) fail(op, id string) error {
	if f.errOn == nil {
		return nil
	}
	return f.errOn(op, id)
}

func (f *flakyStore) RecoverStartup(ctx context.Context, now time.Time) (jobs.Recovery, error) {
	if err := f.fail("RecoverStartup", ""); err != nil {
		return jobs.Recovery{}, err
	}
	return f.Store.RecoverStartup(ctx, now)
}

func (f *flakyStore) DueJobs(ctx context.Context, now time.Time) ([]jobs.Job, error) {
	if err := f.fail("DueJobs", ""); err != nil {
		return nil, err
	}
	return f.Store.DueJobs(ctx, now)
}

func (f *flakyStore) QueuedJobs(ctx context.Context) ([]jobs.Job, error) {
	if err := f.fail("QueuedJobs", ""); err != nil {
		return nil, err
	}
	return f.Store.QueuedJobs(ctx)
}

func (f *flakyStore) QueueCount(ctx context.Context) (int, error) {
	if err := f.fail("QueueCount", ""); err != nil {
		return 0, err
	}
	return f.Store.QueueCount(ctx)
}

func (f *flakyStore) SetState(ctx context.Context, id string, st jobs.State) (jobs.Job, error) {
	if err := f.fail("SetState", id); err != nil {
		return jobs.Job{}, err
	}
	return f.Store.SetState(ctx, id, st)
}

func (f *flakyStore) FinishJob(ctx context.Context, id string, st jobs.State) (jobs.Job, error) {
	if err := f.fail("FinishJob", id); err != nil {
		return jobs.Job{}, err
	}
	return f.Store.FinishJob(ctx, id, st)
}

func (f *flakyStore) MarkRetry(ctx context.Context, id string, now time.Time) (jobs.Job, error) {
	if err := f.fail("MarkRetry", id); err != nil {
		return jobs.Job{}, err
	}
	return f.Store.MarkRetry(ctx, id, now)
}

// nopProcessor and nopDeliverer exist only to satisfy New()'s "all Deps
// services" validation in the construction table.
type nopProcessor struct{}

func (nopProcessor) Process(context.Context, ProcessRequest) ([]string, error) { return nil, nil }

type nopDeliverer struct{}

func (nopDeliverer) Send(context.Context, jobs.Job, string, func(string)) error { return nil }

// baseControllerCfg is a hand-built config for the New() table (spec §
// Configuration: defaults resolve to the first entry when the ui default
// names nothing real).
func baseControllerCfg(t *testing.T) *config.Config {
	t.Helper()
	return &config.Config{
		Pipeline: config.Pipeline{Deskew: true, Sharpen: true, OCR: config.OCRAuto, OCRLanguage: "eng"},
		Profiles: []config.Profile{
			{Name: "A", PageSize: "letter", Mode: "gray", Resolution: 300},
			{Name: "B", PageSize: "a4", Mode: "color", Resolution: 300},
		},
		Destinations: []config.Destination{
			{Name: "D1", Type: config.DestinationPath, Path: "/mnt/scans/{date}/{name}"},
		},
		Spool: config.Spool{Dir: t.TempDir()},
		UI:    config.UI{DefaultProfile: "Ghost", DefaultDestination: "Ghost", ReturnHomeAfter: time.Second},
	}
}

// jobSpec is a frozen-destination job spec for store seeding in the queue
// and startup tests.
func jobSpec(profile string) jobs.Spec {
	return jobs.Spec{
		Profile: profile, DestinationName: "Share",
		DestinationSnapshot: `{"version":1,"name":"Share","type":"path","path":"/mnt/scans/{date}/{name}"}`,
		PageCount:           1, CreatedAt: time.Now(),
	}
}

// walkToUploading drives a job through processing → ready → uploading.
func walkToUploading(t *testing.T, h *harness, id string) {
	t.Helper()
	for _, st := range []jobs.State{jobs.Processing, jobs.Ready, jobs.Uploading} {
		if _, err := h.store.SetState(context.Background(), id, st); err != nil {
			t.Fatalf("walk to %s: %v", st, err)
		}
	}
}

var errFlaky = errors.New("flaky: injected store failure")
