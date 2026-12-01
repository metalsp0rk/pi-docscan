package scan

import (
	"context"
	"errors"

	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Small real-world helpers that only hid behind the exec seam (issue #18).

func TestFilesIn(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.png", "b.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	got := filesIn(dir)
	// Glob lists directories too; the watchdog diff treats every entry as
	// a name, which is sound because it only ever compares before/after.
	if !got["a.png"] || !got["b.png"] {
		t.Errorf("filesIn = %v, want a.png and b.png present", got)
	}
	if empty := filesIn(filepath.Join(dir, "nope")); len(empty) != 0 {
		t.Errorf("missing dir must yield an empty set, got %v", empty)
	}
}

func TestSizeName(t *testing.T) {
	cases := map[string]string{
		"auto":     "Auto",
		"":         "Auto",
		"receipt":  "Receipt",
		"letter":   "Letter",
		"a4":       "A4",
		"jiso_b5":  "Jiso_b5",
		"unknown!": "Unknown!",
	}
	for in, want := range cases {
		if got := sizeName(in); got != want {
			t.Errorf("sizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestExecAdaptersReportMissingScanimage exercises the exec.go /
// runner_exec.go plumbing in the ONE honest way a unit test can without
// hardware: no scanimage installed (the CI runners' state). The "real
// scanimage" cases belong to the manual checklist, not these bars.
// TestWatchdogRunsRealProcesses exercises watchdogRun end to end with sh
// (issue #18): success, failure, silence-timeout, cancellation, and the
// dir-watch progress path — the parts of the capture plumbing that are
// honest to test as real subprocesses.
func TestWatchdogRunsRealProcesses(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()

	run := func(script string, timeout time.Duration, onProgress func()) error {
		c := exec.Command("sh", "-c", script)
		c.Dir = dir
		return watchdogRun(context.Background(), c, dir, timeout, onProgress)
	}

	t.Run("success with output milestone", func(t *testing.T) {
		var hits int
		if err := run("echo page-bytes", time.Second, func() { hits++ }); err != nil {
			t.Fatal(err)
		}
		if hits == 0 {
			t.Error("stdout bytes must fire onProgress")
		}
	})

	t.Run("failure wraps ErrScanFailed", func(t *testing.T) {
		err := run("exit 3", time.Second, nil)
		if !errors.Is(err, ErrScanFailed) {
			t.Fatalf("err = %v, want ErrScanFailed", err)
		}
	})

	t.Run("silence times out with SIGTERM", func(t *testing.T) {
		start := time.Now()
		err := run("sleep 5", 100*time.Millisecond, nil)
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("err = %v, want ErrTimeout", err)
		}
		if d := time.Since(start); d > 2*time.Second {
			t.Fatalf("terminating a silent sleep took %v", d)
		}
	})

	t.Run("context cancel stops the process", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		c := exec.Command("sh", "-c", "sleep 5")
		c.Dir = dir
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		err := watchdogRun(ctx, c, dir, 10*time.Second, nil)
		cancel()
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v, want ErrCancelled", err)
		}
	})

	t.Run("a new file resets the silence timer", func(t *testing.T) {
		// Silence would exceed the timeout, but a file appears first:
		// the dir watcher must count it as progress and let the process
		// finish. (Also proves filesIn/watchDir for real.)
		script := "sleep 0.2; touch progress.png; sleep 0.1"
		if err := run(script, 300*time.Millisecond, nil); err != nil {
			t.Fatalf("dir progress must reset the timer: %v", err)
		}
	})

	t.Run("bad command fails to start", func(t *testing.T) {
		c := exec.Command("/definitely/not/here")
		c.Dir = dir
		if err := watchdogRun(context.Background(), c, dir, time.Second, nil); err == nil {
			t.Fatal("start failure must be an error")
		}
	})
}

func TestExecAdaptersReportMissingScanimage(t *testing.T) {
	if _, err := exec.LookPath("scanimage"); err == nil {
		t.Skip("scanimage is installed here; negative path not reachable")
	}
	var p Exec
	if err := p.LookPath(); err == nil {
		t.Fatal("LookPath must fail without scanimage")
	}
	if _, err := p.ListDevices(); err == nil {
		t.Fatal("ListDevices must fail without scanimage")
	}
	if _, err := p.Capabilities("anyone"); err == nil {
		t.Fatal("Capabilities must fail without scanimage")
	}
	var r ExecRunner
	if err := r.LookPath(); err == nil {
		t.Fatal("runner LookPath must fail without scanimage")
	}
	if _, err := r.ListDevices(); err == nil {
		t.Fatal("runner ListDevices must fail without scanimage")
	}
	if _, err := r.Capabilities("anyone"); err == nil {
		t.Fatal("runner Capabilities must fail without scanimage")
	}
	tmp := t.TempDir()
	err := r.RunScan(context.Background(), []string{"--version"}, tmp, time.Minute, nil)
	if err == nil {
		t.Fatal("RunScan must fail without scanimage")
	}
}
