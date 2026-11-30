package jobs

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackoff(t *testing.T) {
	cases := []struct {
		attempts int
		want     time.Duration
	}{
		{0, 30 * time.Second}, // attempts < 1 treated as first retry
		{-3, 30 * time.Second},
		{1, 30 * time.Second},
		{2, 2 * time.Minute},
		{3, 10 * time.Minute},
		{4, 30 * time.Minute},
		{5, 30 * time.Minute},
		{100, 30 * time.Minute},
	}
	for _, c := range cases {
		t.Run("attempts", func(t *testing.T) {
			if got := Backoff(c.attempts); got != c.want {
				t.Errorf("Backoff(%d) = %v, want %v", c.attempts, got, c.want)
			}
		})
	}
}

// atUploading moves a fresh job through the machine to uploading.
func atUploading(t *testing.T, s *Store, id string) {
	t.Helper()
	ctx := context.Background()
	for _, state := range []State{Processing, Ready, Uploading} {
		if _, err := s.SetState(ctx, id, state); err != nil {
			t.Fatalf("SetState(%s): %v", state, err)
		}
	}
}

func TestMarkRetryFirstAttempt(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	got, err := s.MarkRetry(context.Background(), j.ID, now)
	if err != nil {
		t.Fatalf("MarkRetry: %v", err)
	}
	if got.State != Queued {
		t.Errorf("state = %q, want queued", got.State)
	}
	if got.Attempts != 1 {
		t.Errorf("attempts = %d, want 1", got.Attempts)
	}
	want := now.Add(30 * time.Second)
	if got.NextAttemptAt == nil || !got.NextAttemptAt.Equal(want) {
		t.Errorf("next_attempt_at = %v, want %v", got.NextAttemptAt, want)
	}
}

func TestMarkRetryProgression(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	now := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()
	var got Job
	for i := 1; i <= 5; i++ {
		var err error
		got, err = s.MarkRetry(ctx, j.ID, now)
		if err != nil {
			t.Fatalf("MarkRetry #%d: %v", i, err)
		}
		if got.Attempts != min(i, maxStoredAttempts) {
			t.Errorf("attempt %d: attempts = %d, want %d", i, got.Attempts, min(i, maxStoredAttempts))
		}
		want := now.Add(Backoff(min(i, maxStoredAttempts)))
		if got.NextAttemptAt == nil || !got.NextAttemptAt.Equal(want) {
			t.Errorf("attempt %d: next_attempt_at = %v, want %v", i, got.NextAttemptAt, want)
		}
	}
}

func TestMarkRetryRejectsNonRetryableStates(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	if _, err := s.MarkRetry(context.Background(), j.ID, time.Now()); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("err = %v, want ErrInvalidTransition (captured cannot be retried)", err)
	}
	// Finalize, then try to retry from terminal.
	ctx := context.Background()
	atUploading(t, s, j.ID)
	if _, err := s.SetState(ctx, j.ID, Uploaded); err != nil {
		t.Fatalf("SetState(uploaded): %v", err)
	}
	if _, err := s.MarkRetry(ctx, j.ID, time.Now()); !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("err = %v, want ErrInvalidTransition (uploaded is terminal)", err)
	}
}

func TestDueJobs(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	// An uploading job retried with delay is queued and initially not due.
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	if _, err := s.MarkRetry(ctx, j.ID, now); err != nil {
		t.Fatalf("MarkRetry: %v", err)
	}
	// Not yet due (delay 30s).
	due, err := s.DueJobs(ctx, now.Add(29*time.Second))
	if err != nil {
		t.Fatalf("DueJobs: %v", err)
	}
	if len(due) != 0 {
		t.Errorf("len(due) = %d, want 0", len(due))
	}
	// Due exactly when the delay has elapsed.
	due, err = s.DueJobs(ctx, now.Add(30*time.Second))
	if err != nil {
		t.Fatalf("DueJobs: %v", err)
	}
	if len(due) != 1 || due[0].ID != j.ID {
		t.Errorf("len(due) = %d, want 1 (%s)", len(due), j.ID)
	}
}

func TestRecoverStartup(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)

	bare := newJob(t, s, validSpec(t)) // uploading, no task id
	atUploading(t, s, bare.ID)

	withTask := newJob(t, s, validSpec(t)) // uploading, task id present
	atUploading(t, s, withTask.ID)
	if err := s.SetPaperlessTaskID(ctx, withTask.ID, "task-abc"); err != nil {
		t.Fatalf("SetPaperlessTaskID: %v", err)
	}

	captured := newJob(t, s, validSpec(t)) // captured orphan
	processing := newJob(t, s, validSpec(t))
	if _, err := s.SetState(ctx, processing.ID, Processing); err != nil {
		t.Fatalf("processing: %v", err)
	}
	ready := newJob(t, s, validSpec(t))
	if _, err := s.SetState(ctx, ready.ID, Processing); err != nil {
		t.Fatalf("processing ready prep: %v", err)
	}
	if _, err := s.SetState(ctx, ready.ID, Ready); err != nil {
		t.Fatalf("ready: %v", err)
	}

	rec, err := s.RecoverStartup(ctx, now)
	if err != nil {
		t.Fatalf("RecoverStartup: %v", err)
	}
	if len(rec.ReQueued) != 1 || rec.ReQueued[0].ID != bare.ID {
		t.Errorf("ReQueued = %+v, want [%s]", rec.ReQueued, bare.ID)
	}
	if len(rec.ResumePolling) != 1 || rec.ResumePolling[0].ID != withTask.ID {
		t.Errorf("ResumePolling = %+v, want [%s]", rec.ResumePolling, withTask.ID)
	}
	if len(rec.Orphans) != 3 {
		t.Errorf("Orphans = %+v, want 3 jobs", rec.Orphans)
	}

	// The bare job is queued now.
	got, _ := s.Get(ctx, bare.ID)
	if got.State != Queued {
		t.Errorf("bare job state = %q, want queued", got.State)
	}
	if got.NextAttemptAt == nil || !got.NextAttemptAt.Equal(now) {
		t.Errorf("bare job next_attempt_at = %v, want %v", got.NextAttemptAt, now)
	}
	// The task-id job stays in uploading.
	got, _ = s.Get(ctx, withTask.ID)
	if got.State != Uploading {
		t.Errorf("task job state = %q, want uploading", got.State)
	}
	// Orphans are unchanged.
	got, _ = s.Get(ctx, ready.ID)
	if got.State != Ready {
		t.Errorf("orphan ready state = %q, want ready", got.State)
	}
	got, _ = s.Get(ctx, captured.ID)
	if got.State != Captured {
		t.Errorf("orphan captured state = %q, want captured", got.State)
	}
}

func TestQueueCount(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	if got, err := s.QueueCount(ctx); err != nil || got != 0 {
		t.Errorf("QueueCount = %d, %v; want 0", got, err)
	}
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	if _, err := s.MarkRetry(ctx, j.ID, time.Now()); err != nil {
		t.Fatalf("MarkRetry: %v", err)
	}
	if got, err := s.QueueCount(ctx); err != nil || got != 1 {
		t.Errorf("QueueCount = %d, %v; want 1", got, err)
	}
}
