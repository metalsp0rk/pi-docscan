package scan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

// TestWatchdogTimeout: a process that produces no progress is killed after
// the timeout and the error is ErrTimeout.
func TestWatchdogTimeout(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	start := time.Now()
	err := watchdogRun(context.Background(), cmd, "", 100*time.Millisecond, nil)
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("error %v should wrap ErrTimeout", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %s, too long for a 100ms timeout + short grace", elapsed)
	}
}

// TestWatchdogCancelledOnContextCancel: cancelling the context stops the
// process and returns ErrCancelled, reaping it.
func TestWatchdogCancelledOnContextCancel(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	err := watchdogRun(ctx, cmd, "", 0, nil)
	if err == nil {
		t.Fatal("expected a cancel error")
	}
	if !errors.Is(err, ErrCancelled) && !errors.Is(err, context.Canceled) {
		t.Errorf("error %v should wrap ErrCancelled", err)
	}
}

// TestWatchdogKillsIgnoringProcess: a process that ignores SIGTERM must be
// force-killed after the grace — and must not be left behind.
func TestWatchdogKillsIgnoringProcess(t *testing.T) {
	if os.Getenv("WATCHDOG_CHILD") == "1" {
		// Child: ignore SIGTERM and sleep, mimicking a scanimage that
		// stopped making progress.
		sig := make(chan os.Signal, 2)
		signal.Notify(sig, syscall.SIGTERM)
		time.Sleep(30 * time.Second)
		return
	}
	origGrace := signGrace
	signGrace = 100 * time.Millisecond
	defer func() { signGrace = origGrace }()
	cmd := exec.Command(os.Args[0], "-test.run=^TestWatchdogKillsIgnoringProcess$")
	cmd.Env = append(os.Environ(), "WATCHDOG_CHILD=1")
	cmd.Stdout = nil
	cmd.Stderr = nil
	start := time.Now()
	err := watchdogRun(context.Background(), cmd, "", 50*time.Millisecond, nil)
	if err == nil {
		t.Fatal("expected an error from the watchdog")
	}
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("error %v should wrap ErrTimeout", err)
	}
	elapsed := time.Since(start)
	if elapsed < 50*time.Millisecond || elapsed > 5*time.Second {
		t.Errorf("elapsed %s should be the timeout + short grace, not an instant", elapsed)
	}
	if cmd.ProcessState == nil {
		t.Error("process should have been reaped by the watchdog")
	}
}
