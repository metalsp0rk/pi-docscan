package jobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func newJob(t *testing.T, s *Store, spec Spec) Job {
	t.Helper()
	j, err := s.CreateJob(context.Background(), spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	return j
}

func validSpec(t *testing.T) Spec {
	t.Helper()
	return Spec{
		Profile:             "Letter",
		DestinationName:     "Paperless",
		DestinationSnapshot: `{"name":"Paperless","type":"paperless","base_url":"https://paperless.example"}`,
		PageCount:           2,
		CreatedAt:           time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
}

func TestOpenCreatesSchema(t *testing.T) {
	s := newStore(t)
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("user_version = %d, want %d", version, len(migrations))
	}
	// WAL mode was applied.
	var mode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
		t.Fatalf("journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want wal", mode)
	}
}

func TestOpenIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.db")
	s1, err := Open(path)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}
	s1.Close()
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}
	s2.Close()
}

func TestCreateJob(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	if _, err := uuid.Parse(j.ID); err != nil {
		t.Errorf("job id %q is not a UUID: %v", j.ID, err)
	}
	if j.State != Captured {
		t.Errorf("state = %q, want captured", j.State)
	}
	if j.Profile != "Letter" || j.DestinationName != "Paperless" || j.PageCount != 2 {
		t.Errorf("unexpected job: %+v", j)
	}
	if j.CreatedAt.IsZero() || j.UpdatedAt.IsZero() {
		t.Errorf("timestamps must be set: %+v", j)
	}
}

func TestCreateJobValidation(t *testing.T) {
	s := newStore(t)
	cases := []struct {
		name string
		mut  func(Spec) Spec
	}{
		{"missing profile", func(s Spec) Spec { s.Profile = ""; return s }},
		{"missing destination snapshot", func(s Spec) Spec { s.DestinationSnapshot = ""; return s }},
		{"negative page count", func(s Spec) Spec { s.PageCount = -1; return s }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := validSpec(t)
			spec = tc.mut(spec)
			if _, err := s.CreateJob(context.Background(), spec); err == nil {
				t.Error("expected error, got nil")
			}
		})
	}
}

func TestGetNotFound(t *testing.T) {
	s := newStore(t)
	_, err := s.Get(context.Background(), uuid.NewString())
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestSetState(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	for _, state := range []State{Processing, Ready, Uploading, Uploaded} {
		var err error
		j, err = s.SetState(ctx, j.ID, state)
		if err != nil {
			t.Fatalf("SetState(%s): %v", state, err)
		}
		if j.State != state {
			t.Errorf("state = %q, want %q", j.State, state)
		}
	}
	if j.FinishedAt == nil {
		t.Errorf("finished_at must be set on terminal transition")
	}
}

func TestSetStateRejectsInvalid(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	for _, tc := range []struct {
		to  State
		why string
	}{
		{Ready, "captured must go through processing"},
		{Uploaded, "captured cannot jump to uploaded"},
		{Queued, "captured cannot jump to queued"},
	} {
		if _, err := s.SetState(ctx, j.ID, tc.to); err == nil {
			t.Errorf("SetState(%s): expected error (%s)", tc.to, tc.why)
		} else if !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("SetState(%s): err = %v, want ErrInvalidTransition", tc.to, err)
		}
	}
	// State must be unchanged after rejection.
	got, _ := s.Get(ctx, j.ID)
	if got.State != Captured {
		t.Errorf("state = %q after rejection, want captured", got.State)
	}
}

func TestStateMachineTable(t *testing.T) {
	type tc struct {
		from, to State
		allowed  bool
	}
	cases := []tc{
		{Captured, Processing, true},
		{Captured, Ready, false},
		{Captured, Uploading, false},
		// A non-retryable error fails a job from any non-terminal state
		// (spec § How a scan runs; spool_full proves pre-upload failures
		// exist).
		{Captured, Failed, true},
		{Captured, Queued, false},
		{Captured, Discarded, true},
		{Captured, Captured, true},
		{Processing, Ready, true},
		{Processing, Processing, true},
		{Processing, Failed, true},
		{Processing, Uploading, false},
		{Processing, Discarded, true},
		{Ready, Uploading, true},
		{Ready, Failed, true},
		{Ready, Discarded, true},
		{Uploading, Uploaded, true},
		{Uploading, Queued, true},
		{Uploading, Failed, true},
		{Uploading, Discarded, true},
		{Uploading, Ready, false},
		{Queued, Uploading, true},
		{Queued, Failed, true},
		{Queued, Discarded, true},
		{Queued, Uploaded, false},
		{Uploaded, Discarded, false},
		{Failed, Discarded, false},
		{Discarded, Captured, false},
		{Discarded, Discarded, true},
		{Uploaded, Uploaded, true},
		{State("bogus"), Captured, false},
		{Captured, State("bogus"), false},
	}
	for _, c := range cases {
		name := fmt.Sprintf("%s->%s", c.from, c.to)
		t.Run(name, func(t *testing.T) {
			if got := CanTransition(c.from, c.to); got != c.allowed {
				t.Errorf("CanTransition(%s, %s) = %v, want %v", c.from, c.to, got, c.allowed)
			}
		})
	}
}

func TestSetPaperlessTaskID(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	if err := s.SetPaperlessTaskID(ctx, j.ID, "paperless-task-123"); err != nil {
		t.Fatalf("SetPaperlessTaskID: %v", err)
	}
	id, err := s.PaperlessTaskID(ctx, j.ID)
	if err != nil {
		t.Fatalf("PaperlessTaskID: %v", err)
	}
	if id != "paperless-task-123" {
		t.Errorf("task id = %q, want paperless-task-123", id)
	}
	// Unknown job.
	if err := s.SetPaperlessTaskID(ctx, uuid.NewString(), "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestFinishJob(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	for _, state := range []State{Processing, Ready, Uploading} {
		if _, err := s.SetState(ctx, j.ID, state); err != nil {
			t.Fatalf("SetState(%s): %v", state, err)
		}
	}
	j, err := s.FinishJob(ctx, j.ID, Uploaded)
	if err != nil {
		t.Fatalf("FinishJob: %v", err)
	}
	if j.State != Uploaded {
		t.Errorf("state = %q, want uploaded", j.State)
	}
	if j.FinishedAt == nil {
		t.Errorf("finished_at must be set")
	}
	// Bad final states are rejected.
	for _, bad := range []State{Captured, Processing, Ready, Uploading, Queued} {
		if _, err := s.FinishJob(ctx, j.ID, bad); err == nil {
			t.Errorf("FinishJob(%s): expected error", bad)
		}
	}
}

func TestFinishJobInvalidTransition(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	// captured → uploaded is not a legal transition.
	if _, err := s.FinishJob(context.Background(), j.ID, Uploaded); err == nil {
		t.Error("expected error for captured → uploaded")
	} else if !errors.Is(err, ErrInvalidTransition) {
		t.Errorf("err = %v, want ErrInvalidTransition", err)
	}
}

func TestIsTerminalAndIsValid(t *testing.T) {
	for _, s := range []State{Uploaded, Failed, Discarded} {
		if !IsTerminal(s) {
			t.Errorf("IsTerminal(%s) = false, want true", s)
		}
	}
	for _, s := range []State{Captured, Processing, Ready, Uploading, Queued} {
		if IsTerminal(s) {
			t.Errorf("IsTerminal(%s) = true, want false", s)
		}
	}
	for _, s := range allStates {
		if !IsValid(s) {
			t.Errorf("IsValid(%s) = false, want true", s)
		}
	}
	if IsValid(State("bogus")) {
		t.Errorf("IsValid(bogus) = true, want false")
	}
}
