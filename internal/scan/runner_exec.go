package scan

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// ExecRunner is the production Runner: it shells out to the real scanimage
// and applies the progress watchdog. It mirrors the discovery seam in
// exec.go (no globals, no mutable state).
type ExecRunner struct{}

func (ExecRunner) LookPath() error {
	_, err := exec.LookPath("scanimage")
	return err
}

func (ExecRunner) ListDevices() ([]Device, error) {
	out, err := runScanimage("-L")
	if err != nil {
		return nil, fmt.Errorf("scanimage -L: %w", err)
	}
	return ParseDevices(out)
}

func (ExecRunner) Capabilities(device string) (*Capabilities, error) {
	out, err := runScanimage("-A", "-d", device)
	if err != nil {
		return nil, fmt.Errorf("scanimage -A %s: %w", device, err)
	}
	return ParseCapabilities(out)
}

func (ExecRunner) RunScan(ctx context.Context, cmd []string, dir string, timeout time.Duration, onProgress func()) error {
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}
	c := exec.Command("scanimage", cmd...)
	c.Dir = dir
	return watchdogRun(ctx, c, dir, timeout, onProgress)
}

// watchdogRun starts c (which must already have Dir set), drains its stdout
// and stderr, and watches for progress signals: byte output, or a new file
// appearing in dir. If no progress arrives within timeout (or ctx is
// cancelled), the process is terminated: SIGTERM, signGrace, then SIGKILL.
// A SIGTERM'ed process that ignores it is force-killed after the grace.
func watchdogRun(ctx context.Context, c *exec.Cmd, dir string, timeout time.Duration, onProgress func()) error {
	if timeout <= 0 {
		timeout = defaultRunTimeout
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return fmt.Errorf("scan: stdout pipe: %w", err)
	}
	stderr, err := c.StderrPipe()
	if err != nil {
		return fmt.Errorf("scan: stderr pipe: %w", err)
	}
	if err := c.Start(); err != nil {
		return fmt.Errorf("scan: start: %w", err)
	}
	defer func() { _ = c.Process.Kill() }() // never leave a stray process

	progress := make(chan struct{}, 16)
	milestone := func() {
		select {
		case progress <- struct{}{}:
		default:
		}
		if onProgress != nil {
			onProgress()
		}
	}

	go drainPipe(stdout, milestone)
	go drainPipe(stderr, milestone)
	if dir != "" {
		done := make(chan struct{})
		go watchDir(done, dir, progress)
		defer close(done)
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- c.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-progress:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(timeout)
		case <-timer.C:
			return terminate(c, waitCh, ErrTimeout)
		case <-ctx.Done():
			return terminate(c, waitCh, ErrCancelled)
		case err := <-waitCh:
			if err != nil {
				return fmt.Errorf("%w: %v", ErrScanFailed, err)
			}
			return nil
		}
	}
}

// terminate sends SIGTERM, waits signGrace for a graceful exit, then
// SIGKILLs. The process has been started exactly once; c.Wait is called by
// the waitCh goroutine only.
func terminate(c *exec.Cmd, waitCh <-chan error, reason error) error {
	_ = c.Process.Signal(syscall.SIGTERM)
	select {
	case <-waitCh:
		return fmt.Errorf("%w: process stopped after SIGTERM", reason)
	case <-time.After(signGrace):
	}
	_ = c.Process.Kill()
	<-waitCh
	return fmt.Errorf("%w", reason)
}

// drainPipe drains a pipe to discard, reporting progress on bytes received.
func drainPipe(r io.Reader, milestone func()) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			milestone()
		}
		if err != nil {
			return
		}
	}
}

// watchDir reports progress when a new file appears in dir. It exits when
// done is closed, so no goroutine leaks past the watchdog.
func watchDir(done <-chan struct{}, dir string, progress chan<- struct{}) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	prev := filesIn(dir)
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			cur := filesIn(dir)
			for name := range cur {
				if _, seen := prev[name]; !seen {
					select {
					case progress <- struct{}{}:
					default:
					}
					break
				}
			}
			prev = cur
		}
	}
}

// filesIn returns the set of file names in dir (empty on error).
func filesIn(dir string) map[string]bool {
	entries, err := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || len(entries) == 0 {
		return map[string]bool{}
	}
	set := make(map[string]bool, len(entries))
	for _, e := range entries {
		set[filepath.Base(e)] = true
	}
	return set
}
