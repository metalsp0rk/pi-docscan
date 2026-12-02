package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// --once is the headless integration hook (spec § Code shape → Tests):
// one job through the real controller, spool, pipeline, and destination —
// no window, no scanner hardware. The exit code is the assertion.

// Exit codes (documented in -help and the README).
const (
	exitSent      = 0 // delivered; job uploaded
	exitUsage     = 1 // selection or startup problem
	exitFailed    = 2 // job failed terminally (or capture died)
	exitQueued    = 3 // deliverable failed retryably; the job is queued on disk
	exitInterrupt = 4 // SIGTERM/Ctrl-C mid-run
)

// onceTimeout bounds the whole headless run by default: a wedged job
// must exit with a code, not hang forever. --once-timeout overrides it
// (emulated pipelines legitimately outrun a real-hardware bound).
const onceTimeout = 10 * time.Minute

type onceOptions struct {
	Profile string
	Dest    string
	Timeout time.Duration // 0 = onceTimeout
	Logf    func(level, msg string)
}

// onceCaptureFactory returns the fixture capturer: pages copied from an
// image directory in name order, or one generated page when no directory
// is given (the spec's "fixture scanner").
func onceCaptureFactory(imagesDir string, logf func(level, msg string)) func(spoolDir, jobID string) app.Capturer {
	return func(spoolDir, jobID string) app.Capturer {
		return &fixtureCapture{root: spool.Root(spoolDir, jobID), imagesDir: imagesDir, logf: logf}
	}
}

type fixtureCapture struct {
	root      string
	imagesDir string
	logf      func(level, msg string)
}

func (c *fixtureCapture) Scan(ctx context.Context, req scan.ScanRequest, prompt scan.PromptHandler) (*scan.Result, error) {
	pages, err := c.pageBytes()
	if err != nil {
		return nil, err
	}
	res := &scan.Result{}
	for i, b := range pages {
		if err := spool.WritePage(c.root, i+1, b); err != nil {
			return nil, err
		}
		res.Pages = append(res.Pages, filepath.Join(c.root, "pages", fmt.Sprintf("%03d.png", i+1)))
	}
	c.logf("info", fmt.Sprintf("--once: captured %d fixture page(s)", len(res.Pages)))
	return res, nil
}

// pageBytes returns one byte slice per page, in reading (name) order.
// With no images directory it synthesizes a blank letter page at 300 dpi:
// a real raster, so deskew and PDF assembly do their real work.
func (c *fixtureCapture) pageBytes() ([][]byte, error) {
	if c.imagesDir == "" {
		b, err := buildFixturePNG()
		if err != nil {
			return nil, fmt.Errorf("--once: fixture page: %w", err)
		}
		return [][]byte{b}, nil
	}
	entries, err := os.ReadDir(c.imagesDir)
	if err != nil {
		return nil, fmt.Errorf("--once: images: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".png", ".jpg", ".jpeg":
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return nil, fmt.Errorf("--once: no png/jpg images in %s", c.imagesDir)
	}
	out := make([][]byte, 0, len(names))
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(c.imagesDir, n))
		if err != nil {
			return nil, fmt.Errorf("--once: read %s: %w", n, err)
		}
		out = append(out, b)
	}
	return out, nil
}

func buildFixturePNG() ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, 2550, 3300))
	white := color.RGBA{R: 0xff, A: 0xff}
	for y := 0; y < 3300; y++ {
		for x := 0; x < 2550; x++ {
			img.Set(x, y, white)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// runOnce drives the controller exactly like a person would: choose, Scan,
// Send — then maps the stored job state onto an exit code.
func runOnce(ctx context.Context, ctrl *app.Controller, store *jobs.Store, o onceOptions) int {
	d := onceTimeout
	if o.Timeout > 0 {
		d = o.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()

	if o.Profile != "" {
		if err := ctrl.SelectProfile(o.Profile); err != nil {
			fmt.Fprintln(os.Stderr, "docscan --once: profile:", err)
			return exitUsage
		}
	}
	if o.Dest != "" {
		if err := ctrl.SelectDestination(o.Dest); err != nil {
			fmt.Fprintln(os.Stderr, "docscan --once: destination:", err)
			return exitUsage
		}
	}
	if err := ctrl.PressScan(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "docscan --once: scan:", err)
		return exitUsage
	}

	// Capture runs in the controller's goroutine: watch for Check (good)
	// or a fall-back to Ready carrying the one-line reason (capture died).
	jobID := ""
	s := waitFor(ctx, ctrl, func(s app.Snapshot) bool {
		return s.Screen == app.ScreenCheck || s.Screen == app.ScreenReady
	})
	if s.Screen != app.ScreenCheck {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "docscan --once: interrupted during capture")
			return exitInterrupt
		}
		line := s.ErrLine
		if line == "" {
			line = "capture did not reach Check"
		}
		fmt.Fprintln(os.Stderr, "docscan --once: scan failed:", line)
		return exitFailed
	}
	jobID = ctrl.ActiveJobID()

	if err := ctrl.Send(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "docscan --once: send:", err)
		return exitUsage
	}
	s = waitFor(ctx, ctrl, func(s app.Snapshot) bool {
		return s.Screen == app.ScreenSent || (s.Screen == app.ScreenReady && s.ErrLine != "")
	})
	if s.Screen != app.ScreenSent {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "docscan --once: interrupted during send")
			return exitInterrupt
		}
		fmt.Fprintln(os.Stderr, "docscan --once: send failed:", s.ErrLine)
		return exitFailed
	}

	j, err := store.Get(ctx, jobID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "docscan --once: state:", err)
		return exitFailed
	}
	switch j.State {
	case jobs.Uploaded:
		fmt.Printf("sent: job %s, %d page(s)\n", shortID(jobID), j.PageCount)
		return exitSent
	case jobs.Queued:
		fmt.Printf("queued: job %s stays on this device (retry backoff armed)\n", shortID(jobID))
		return exitQueued
	default:
		fmt.Printf("failed: job %s ended %s\n", shortID(jobID), j.State)
		return exitFailed
	}
}

func waitFor(ctx context.Context, ctrl *app.Controller, cond func(app.Snapshot) bool) app.Snapshot {
	for {
		s := ctrl.Snapshot()
		if cond(s) {
			return s
		}
		if ctx.Err() != nil {
			return ctrl.Snapshot()
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
