package jobs

import (
	"context"
	"testing"
	"time"
)

// finishJob drives a job through to a terminal state at a given finished_at.
func finishJob(t *testing.T, s *Store, j Job, final State, finishedAt time.Time) Job {
	t.Helper()
	atUploading(t, s, j.ID)
	j, err := s.FinishJob(context.Background(), j.ID, final)
	if err != nil {
		t.Fatalf("FinishJob(%s): %v", final, err)
	}
	if finishedAt.IsZero() {
		return j
	}
	// Backdate finished_at for ordering control.
	_, err = s.db.Exec(`UPDATE jobs SET finished_at = ? WHERE id = ?`, formatTime(finishedAt), j.ID)
	if err != nil {
		t.Fatalf("backdate finished_at: %v", err)
	}
	j, err = s.Get(context.Background(), j.ID)
	if err != nil {
		t.Fatalf("Get after backdate: %v", err)
	}
	return j
}

func TestHistoryReturnsFinishedJobs(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	j := newJob(t, s, validSpec(t))
	finishJob(t, s, j, Uploaded, time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC))
	entries, err := s.History(ctx, 10)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	e := entries[0]
	if e.Profile != "Letter" || e.DestinationName != "Paperless" || e.PageCount != 2 {
		t.Errorf("unexpected entry: %+v", e)
	}
	if e.State != Uploaded {
		t.Errorf("state = %q, want uploaded", e.State)
	}
	if !e.FinishedAt.Equal(time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("finished_at = %v, want 2026-05-01T10:00:00Z", e.FinishedAt)
	}
}

func TestHistoryDefaultLimitIsHistoryKeep(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	j := newJob(t, s, validSpec(t))
	finishJob(t, s, j, Failed, time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC))
	entries, err := s.History(ctx, 0) // default
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("len(entries) = %d, want 1", len(entries))
	}
}

func TestHistoryOrdersNewestFirst(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	earlier := newJob(t, s, validSpec(t))
	finishJob(t, s, earlier, Uploaded, time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC))
	later := newJob(t, s, validSpec(t))
	finishJob(t, s, later, Discarded, time.Date(2026, 5, 1, 11, 0, 0, 0, time.UTC))
	entries, err := s.History(ctx, 10)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2", len(entries))
	}
	if !entries[0].FinishedAt.After(entries[1].FinishedAt) {
		t.Errorf("history is not newest-first: %v then %v", entries[0].FinishedAt, entries[1].FinishedAt)
	}
}

func TestPruneHistory(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	// 105 finished jobs.
	for i := 0; i < HistoryKeep+5; i++ {
		j := newJob(t, s, validSpec(t))
		j.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		finishJob(t, s, j, Uploaded, base.Add(time.Duration(i)*time.Minute))
	}
	deleted, err := s.PruneHistory(ctx)
	if err != nil {
		t.Fatalf("PruneHistory: %v", err)
	}
	if deleted != 5 {
		t.Errorf("deleted = %d, want 5", deleted)
	}
	entries, err := s.History(ctx, 0)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != HistoryKeep {
		t.Errorf("len(history) = %d, want %d", len(entries), HistoryKeep)
	}
}

// Unfinished-but-captured jobs must NOT be pruned or listed as history.
func TestHistoryExcludesUnfinishedJobs(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	newJob(t, s, validSpec(t))
	entries, err := s.History(ctx, 10)
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("len(entries) = %d, want 0", len(entries))
	}
}
