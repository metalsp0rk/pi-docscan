package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/config"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
)

// --once tests: the capturer fixtures are pure, and one end-to-end run
// drives the real controller, spool, pipeline, and path destination —
// the integration hook proving itself.

func TestBuildFixturePNG(t *testing.T) {
	b, err := buildFixturePNG()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("fixture must be a real PNG: %v", err)
	}
	if cfg.Width != 2550 || cfg.Height != 3300 {
		t.Errorf("fixture size = %vx%v, want letter at 300dpi", cfg.Width, cfg.Height)
	}
}

func TestFixtureCapturePageBytes(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b.png", "a.png", "c.jpg", "notes.txt", "IMG.jpeg"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("img:"+n), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub.PNG"), 0o700); err != nil {
		t.Fatal(err)
	}
	c := &fixtureCapture{imagesDir: dir}
	pages, err := c.pageBytes()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"img:IMG.jpeg", "img:a.png", "img:b.png", "img:c.jpg"}
	if len(pages) != len(want) {
		t.Fatalf("pages = %d, want %d (sorted, images only, dirs skipped)", len(pages), len(want))
	}
	for i, p := range pages {
		if string(p) != want[i] {
			t.Errorf("page %d = %q, want %q", i, p, want[i])
		}
	}

	// No directory: one generated page (the fixture scanner).
	pages2, err := (&fixtureCapture{}).pageBytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(pages2) != 1 || len(pages2[0]) < 1000 {
		t.Fatalf("fixture mode produced %d page(s)", len(pages2))
	}

	// Empty directory is an honest error, not an empty job.
	if _, err := (&fixtureCapture{imagesDir: t.TempDir()}).pageBytes(); err == nil {
		t.Fatal("empty images dir must error")
	}
}

// --- end-to-end -------------------------------------------------------------

func writeSmallPNGs(t *testing.T, dir string, n int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		img := image.NewGray(image.Rect(0, 0, 200, 260)) // blank gray page
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, fmt.Sprintf("p%d.png", i+1))
		if err := os.WriteFile(name, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func onceSetup(t *testing.T, yamlBody string, imagesDir string) (*app.Controller, *jobs.Store) {
	t.Helper()
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := jobs.Open(cfg.State.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	logf := func(string, string) {}
	ctrl, err := app.New(cfg, app.Deps{
		Store:        store,
		CaptureFor:   onceCaptureFactory(imagesDir, logf),
		Processor:    &pipelineProcessor{cfg: cfg, logf: logf},
		Deliverer:    &deliverer{logf: logf},
		OCRAvailable: func() bool { return false },
		Now:          time.Now,
		Log:          logf,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctrl.SetScanner(app.ScannerInfo{Available: true, Name: "fixture"})
	return ctrl, store
}

func cfgYAML(dir, destBlock string) string {
	return fmt.Sprintf(`
scanner:
  device: auto
pipeline:
  deskew: false
  sharpen: false
  ocr: "off"
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 200
destinations:
%s
spool:
  dir: %s/spool
ui:
  default_profile: Letter
state:
  db: %s/state.db
`, destBlock, dir, dir)
}

func TestRunOnceSendsToPathDestination(t *testing.T) {
	dir := t.TempDir()
	share := filepath.Join(dir, "share")
	if err := os.MkdirAll(share, 0o700); err != nil {
		t.Fatal(err)
	}
	images := filepath.Join(dir, "images")
	writeSmallPNGs(t, images, 2)

	ctrl, store := onceSetup(t, cfgYAML(dir, fmt.Sprintf(`  - name: Share
    type: path
    path: %s/{date}/{name}
    require_mount: false
`, share)), images)

	code := runOnce(context.Background(), ctrl, store, onceOptions{
		Dest: "Share",
		Logf: func(string, string) {},
	})
	if code != exitSent {
		t.Fatalf("exit code = %d, want %d (sent)", code, exitSent)
	}

	var pdfs []string
	err := filepath.WalkDir(share, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".pdf" {
			pdfs = append(pdfs, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pdfs) != 1 {
		t.Fatalf("delivered PDFs = %v, want exactly one", pdfs)
	}
	b, err := os.ReadFile(pdfs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Errorf("delivered file %s is not a PDF", pdfs[0])
	}
}

// The -once-timeout flag must actually move the bound. A 1ms budget
// cannot outlive capture on ANY machine, so the run must not deliver
// or queue. WHICH error channel trips first (db open? capture? send?)
// is machine-timing-dependent — the deterministic contract is
// "nothing got delivered", asserted via the exit code set AND the
// absence of any sent/queued log line. (Without the flag, runOnce
// hardcodes 10m — the only bound an emulated pipeline can
// legitimately outrun; the QEMU ladder passes a big one.)
func TestRunOnceTimeoutOverridePreventsDelivery(t *testing.T) {
	dir := t.TempDir()
	share := filepath.Join(dir, "share")
	if err := os.MkdirAll(share, 0o700); err != nil {
		t.Fatal(err)
	}
	images := filepath.Join(dir, "images")
	writeSmallPNGs(t, images, 1)

	ctrl, store := onceSetup(t, cfgYAML(dir, fmt.Sprintf(`  - name: Share
    type: path
    path: %s/{date}/{name}
    require_mount: false
`, share)), images)

	var logs []string
	code := runOnce(context.Background(), ctrl, store, onceOptions{
		Dest:    "Share",
		Timeout: time.Millisecond,
		Logf:    func(_, msg string) { logs = append(logs, msg) },
	})
	if code == 0 /* sent */ || code == exitQueued {
		t.Fatalf("1ms budget delivered/queued a job (exit %d)", code)
	}
	for _, m := range logs {
		if strings.Contains(m, "sent: job") || strings.Contains(m, "queued: job") {
			t.Fatalf("1ms budget completed a send: %s", m)
		}
	}
	var delivered int
	err := filepath.WalkDir(share, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(p) == ".pdf" {
			delivered++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if delivered != 0 {
		t.Fatalf("1ms budget delivered %d PDF(s)", delivered)
	}
}

func TestRunOnceQueuesWhenHostUnreachable(t *testing.T) {
	// A configured token gets us past the terminal "not configured" gate
	// so the DNS failure (retryable) is what decides the outcome.
	t.Setenv("DOCSCAN_PAPERLESS_TOKEN", "placeholder-not-a-secret")
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	writeSmallPNGs(t, images, 1)
	body := cfgYAML(dir, `  - name: Nowhere
    type: paperless
    base_url: https://docscan-does-not-exist.invalid
`)
	ctrl, store := onceSetup(t, body, images)
	code := runOnce(context.Background(), ctrl, store, onceOptions{
		Dest: "Nowhere",
		Logf: func(string, string) {},
	})
	if code != exitQueued {
		t.Fatalf("exit code = %d, want %d (queued)", code, exitQueued)
	}
	rows, err := store.QueuedJobs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("queue rows = %d, want 1", len(rows))
	}
}
