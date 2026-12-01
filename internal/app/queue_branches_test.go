package app

// Queue-path decision tests for issue #18 (spec § Tests: "retry-versus-fail
// — 100% of those decisions"). Store-failure branches are injected with the
// flakyStore wrapper; delivery outcomes use the real store so the SQLite
// state transitions themselves are asserted. Seeding via queueJob talks to
// the real store directly, so an op-level flake only ever catches the
// controller's own calls.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
)

// flakyOp wraps the real store so every controller call named op fails with
// errFlaky. Each test keeps one queued job, so per-operation targeting is
// enough to hit exactly one branch.
func flakyOp(op string) func(*Deps, *jobs.Store) {
	return func(d *Deps, st *jobs.Store) {
		d.Store = &flakyStore{Store: st, errOn: func(o, _ string) error {
			if o == op {
				return errFlaky
			}
			return nil
		}}
	}
}

func TestStartRecoversFromStartupRecoveryFailure(t *testing.T) {
	h := newHarnessMut(t, flakyOp("RecoverStartup"))
	err := h.c.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), errFlaky.Error()) {
		t.Fatalf("Start must surface recovery failure, got %v", err)
	}
}

func TestStartSurvivesQueueCountFailure(t *testing.T) {
	h := newHarnessMut(t, flakyOp("QueueCount"))
	if err := h.c.Start(context.Background()); err != nil {
		t.Fatalf("a broken queue count is a warning, not a startup failure: %v", err)
	}
	h.waitForLog("queue count")
	if s := h.c.Snapshot(); s.QueueCount != 0 {
		t.Fatalf("queue count = %d", s.QueueCount)
	}
}

func TestProcessQueueSurvivesDueJobsFailure(t *testing.T) {
	h := newHarnessMut(t, flakyOp("DueJobs"))
	h.c.ProcessQueue(context.Background(), time.Now())
	h.waitForLog("due jobs")
}

func TestQueueViewSurfacesStoreError(t *testing.T) {
	h := newHarnessMut(t, flakyOp("QueuedJobs"))
	if _, err := h.c.Queue(context.Background()); err == nil {
		t.Fatal("Queue must surface the store error")
	}
}

func TestQueuePickupRefusalLeavesJobQueued(t *testing.T) {
	// A job that cannot enter uploading (store refuses SetState) is left
	// untouched and never reaches the deliverer.
	h := newHarnessMut(t, flakyOp("SetState"))
	j := queueJob(t, h)
	h.c.ProcessQueue(context.Background(), time.Now().Add(time.Hour))
	h.waitForLog("queue pickup")
	if ids := h.deliveredIDs(); len(ids) != 0 {
		t.Fatalf("refused pickup must not deliver: %v", ids)
	}
	if got := h.jobState(j.ID); got != jobs.Queued {
		t.Fatalf("state = %s, want queued", got)
	}
}

func TestQueueDeliveryFailuresAreLoggedNotFatal(t *testing.T) {
	t.Run("uploaded finish refused", func(t *testing.T) {
		h := newHarnessMut(t, flakyOp("FinishJob"))
		j := queueJob(t, h)
		if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
			t.Fatal(err)
		}
		h.waitForLog("finish uploaded job")
	})
	t.Run("terminal finish refused", func(t *testing.T) {
		h := newHarnessMut(t, flakyOp("FinishJob"))
		j := queueJob(t, h)
		h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
			return dest.NewTerminalError("Rejected.", errFlaky)
		})
		if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
			t.Fatal(err)
		}
		h.waitForLog("finish failed job")
	})
	t.Run("requeue refused", func(t *testing.T) {
		h := newHarnessMut(t, flakyOp("MarkRetry"))
		j := queueJob(t, h)
		h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
			return &dest.QueueError{Reason: "down", Err: errFlaky}
		})
		if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
			t.Fatal(err)
		}
		h.waitForLog("requeue job")
	})
}

// --- queue list actions against the real store --------------------------------

func TestQueueImmediateRetryWithQueueErrorBumpsBackoff(t *testing.T) {
	h := newHarnessMut(t, nil)
	j := queueJob(t, h) // attempts = 1, due +30s
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return &dest.QueueError{Reason: "no such device", Err: errFlaky}
	})
	if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	h.pollStore("second backoff", func() bool {
		got, err := h.store.Get(context.Background(), j.ID)
		return err == nil && got.State == jobs.Queued && got.Attempts == 2
	})
	if ids := h.deliveredIDs(); len(ids) != 1 || ids[0] != j.ID {
		t.Fatalf("deliveries = %v", ids)
	}
}

func TestQueueImmediateRetryTerminalErrorFailsJob(t *testing.T) {
	h := newHarnessMut(t, nil)
	j := queueJob(t, h)
	h.setDeliver(func(context.Context, jobs.Job, string, func(string)) error {
		return dest.NewTerminalError("The archive refused this document.", errFlaky)
	})
	if err := h.c.RetryJob(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	h.pollStore("terminal state", func() bool {
		return h.jobState(j.ID) == jobs.Failed
	})
}

func TestQueueActionsRefuseUnknownJobs(t *testing.T) {
	h := newHarnessMut(t, nil)
	ctx := context.Background()
	if err := h.c.RetryJob(ctx, "no-such-job"); err == nil || !strings.Contains(err.Error(), jobs.ErrNotFound.Error()) {
		t.Fatalf("RetryJob unknown id = %v, want ErrNotFound", err)
	}
	if err := h.c.DiscardQueueJob(ctx, "no-such-job"); err == nil || !strings.Contains(err.Error(), jobs.ErrNotFound.Error()) {
		t.Fatalf("DiscardQueueJob unknown id = %v, want ErrNotFound", err)
	}
}

func TestNotQueuedErrorNamesJob(t *testing.T) {
	// The queue list offers retry/discard; a job that stopped being queued
	// in the meantime gets the panel a one-line sentence with the short id.
	if got := errNotQueued("0123456789").Error(); got != "app: job 01234567 is not queued" {
		t.Fatalf("Error() = %q", got)
	}
	if got := errNotQueued("abc").Error(); got != "app: job abc is not queued" {
		t.Fatalf("Error() short id = %q", got)
	}
	h := newHarnessMut(t, nil)
	j := queueJob(t, h)
	if err := h.c.DiscardQueueJob(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	err := h.c.RetryJob(context.Background(), j.ID)
	if err == nil || err.Error() != "app: job "+j.ID[:8]+" is not queued" {
		t.Fatalf("retry after discard = %v", err)
	}
}
