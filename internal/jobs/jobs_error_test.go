package jobs

// Error-path and boundary tests for issue #18 (spec § Tests: helpers ≥80%,
// and the queue's backoff math is the "retry-versus-fail" bar measured from
// the store side). All stores are real modernc SQLite databases under
// t.TempDir(); deliberate corruption happens through the package-private
// s.db handle.

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// --- Open: broken databases and failed migrations -------------------------

func TestOpenRejectsFilesThatAreNotDatabases(t *testing.T) {
	t.Run("garbage content", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "state.db")
		if err := os.WriteFile(path, []byte("these are not sqlite bytes, just an ordinary text file"), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(path)
		if err == nil {
			s.Close()
			t.Fatal("Open must reject a file that is not a SQLite database")
		}
		if !strings.Contains(err.Error(), "jobs:") {
			t.Errorf("err = %v, want the jobs: wrapped pragma error", err)
		}
	})
	t.Run("directory as database", func(t *testing.T) {
		if s, err := Open(t.TempDir()); err == nil {
			s.Close()
			t.Fatal("Open must reject a directory path")
		}
	})
	t.Run("unwritable location", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root; permission bits do not apply")
		}
		parent := t.TempDir()
		if err := os.Chmod(parent, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(parent, 0o700) })
		if s, err := Open(filepath.Join(parent, "state.db")); err == nil {
			s.Close()
			t.Fatal("Open must fail where the state directory cannot be written")
		}
	})
}

func TestOpenRejectsForeignSchema(t *testing.T) {
	// user_version still 0 on a database that already owns a jobs table
	// (e.g. a file reused from another tool): the migration must fail
	// loudly instead of papering over a schema it does not understand.
	path := filepath.Join(t.TempDir(), "state.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`CREATE TABLE jobs (id TEXT PRIMARY KEY, state TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err == nil {
		s.Close()
		t.Fatal("Open must fail when migration 1 hits a foreign jobs table")
	}
	if !strings.Contains(err.Error(), "migration") {
		t.Errorf("err = %v, want a migration error", err)
	}
}

func TestOpenKeepsHigherUserVersionUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	// A database stamped past the migration table opens without touching
	// the version (the loop never runs).
	s2, err := Open(path)
	if err != nil {
		t.Fatalf("re-open at user_version 99: %v", err)
	}
	defer s2.Close()
	var v int
	if err := s2.db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != 99 {
		t.Errorf("user_version = %d, want 99", v)
	}
}

func TestClosedStoreRejectsEveryOperation(t *testing.T) {
	// Coverage of every ExecContext/QueryContext error wrap: after Close
	// there is no connection, so every method must return an error rather
	// than a half-read row.
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	ops := []struct {
		name string
		run  func() error
	}{
		{"CreateJob", func() error { _, err := s.CreateJob(ctx, validSpec(t)); return err }},
		{"Get", func() error { _, err := s.Get(ctx, j.ID); return err }},
		{"SetState", func() error { _, err := s.SetState(ctx, j.ID, Processing); return err }},
		{"SetPageCount", func() error { return s.SetPageCount(ctx, j.ID, 3) }},
		{"FinishJob", func() error { _, err := s.FinishJob(ctx, j.ID, Uploaded); return err }},
		{"SetPaperlessTaskID", func() error { return s.SetPaperlessTaskID(ctx, j.ID, "t") }},
		{"PaperlessTaskID", func() error { _, err := s.PaperlessTaskID(ctx, j.ID); return err }},
		{"MarkRetry", func() error { _, err := s.MarkRetry(ctx, j.ID, now); return err }},
		{"DueJobs", func() error { _, err := s.DueJobs(ctx, now); return err }},
		{"QueuedJobs", func() error { _, err := s.QueuedJobs(ctx); return err }},
		{"QueueCount", func() error { _, err := s.QueueCount(ctx); return err }},
		{"RecoverStartup", func() error { _, err := s.RecoverStartup(ctx, now); return err }},
		{"History", func() error { _, err := s.History(ctx, 5); return err }},
		{"PruneHistory", func() error { _, err := s.PruneHistory(ctx); return err }},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			if err := op.run(); err == nil {
				t.Errorf("%s on a closed store must fail", op.name)
			}
		})
	}
}

// --- row reading: corrupt and empty timestamps --------------------------------

func TestGetRejectsCorruptTimestamps(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	for _, column := range []string{"created_at", "updated_at", "next_attempt_at", "finished_at"} {
		t.Run(column, func(t *testing.T) {
			if _, err := s.db.Exec(`UPDATE jobs SET `+column+` = 'not-a-time' WHERE id = ?`, j.ID); err != nil {
				t.Fatalf("corrupt %s: %v", column, err)
			}
			if _, err := s.Get(ctx, j.ID); err == nil || !strings.Contains(err.Error(), "parse "+column) {
				t.Fatalf("Get with corrupt %s = %v, want a parse-%s error", column, err, column)
			}
			if _, err := s.db.Exec(`UPDATE jobs SET `+column+` = ? WHERE id = ?`, formatTime(time.Now().UTC()), j.ID); err != nil {
				t.Fatalf("repair %s: %v", column, err)
			}
		})
	}
	// Empty-string stamps (a partial write shape, not garbage) read back as
	// unset rather than poisoning every read of the row.
	if _, err := s.db.Exec(`UPDATE jobs SET next_attempt_at = '', finished_at = '' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NextAttemptAt != nil || got.FinishedAt != nil {
		t.Fatalf("empty timestamps must read as unset: next=%v finished=%v", got.NextAttemptAt, got.FinishedAt)
	}
}

func TestListPathsRejectCorruptRows(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	if _, err := s.MarkRetry(ctx, j.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE jobs SET next_attempt_at = 'bogus' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	// DueJobs compares next_attempt_at as a STRING in SQL: an
	// unparseable stamp can never satisfy `<= now`, so the driver skips
	// the row forever instead of hammering the database — a corrupt job
	// parks in the queue until a human repairs it (Get still names the
	// parse error). QueuedJobs has no time filter, so it must fail
	// loudly when it scans the same row.
	due, err := s.DueJobs(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("DueJobs must not error on an unsatisfiable row: %v", err)
	}
	if len(due) != 0 {
		t.Fatalf("corrupt next_attempt_at must never be due, got %d rows", len(due))
	}
	if _, err := s.QueuedJobs(ctx); err == nil {
		t.Fatal("QueuedJobs must fail loudly on an unparseable row")
	}
	// History reads finished_at with its own parser.
	if _, err := s.db.Exec(`UPDATE jobs SET state = 'uploading', next_attempt_at = NULL WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetState(ctx, j.ID, Uploaded); err != nil {
		t.Fatal(err) // uploading → uploaded sets finished_at…
	}
	if _, err := s.db.Exec(`UPDATE jobs SET finished_at = 'nope' WHERE id = ?`, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History(ctx, 10); err == nil || !strings.Contains(err.Error(), "finished_at") {
		t.Fatalf("History with corrupt finished_at = %v", err)
	}
	// The orphan selection shares the row reader: a broken created_at must
	// not be silently skipped.
	orphan := newJob(t, s, validSpec(t)) // captured
	if _, err := s.db.Exec(`UPDATE jobs SET created_at = 'bogus' WHERE id = ?`, orphan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoverStartup(ctx, time.Now()); err == nil {
		t.Fatal("RecoverStartup must fail loudly on an unparseable orphan")
	}
	// QueueCount is a count, not a row read: it survives corruption.
	if _, err := s.QueueCount(ctx); err != nil {
		t.Errorf("QueueCount must be immune to row corruption: %v", err)
	}
}

// --- contextOf: nil contexts must never reach database/sql ---------------------

func TestContextOfNeverHandsSqlANil(t *testing.T) {
	if got := contextOf(nil); got == nil || got != context.Background() {
		t.Fatalf("contextOf(nil) = %v, want Background", got)
	}
	c := context.Background()
	if contextOf(c) != c {
		t.Fatal("contextOf must pass a non-nil context through unchanged")
	}
	s := newStore(t)
	j, err := s.CreateJob(nil, validSpec(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(nil, j.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPageCount(nil, j.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetState(nil, j.ID, Processing); err != nil {
		t.Fatal(err)
	}
	atUploading(t, s, j.ID)
	if _, err := s.MarkRetry(nil, j.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPaperlessTaskID(nil, j.ID, "task"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PaperlessTaskID(nil, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DueJobs(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueuedJobs(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.QueueCount(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RecoverStartup(nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.History(nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PruneHistory(nil); err != nil {
		t.Fatal(err)
	}
}

// --- CreateJob time handling -----------------------------------------------------

func TestCreateJobTimeHandling(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	t.Run("zero CreatedAt defaults to now, second-truncated", func(t *testing.T) {
		spec := validSpec(t)
		spec.CreatedAt = time.Time{}
		j := newJob(t, s, spec)
		if j.CreatedAt.IsZero() || j.UpdatedAt.IsZero() {
			t.Fatalf("timestamps must default to now: %+v", j)
		}
		if j.CreatedAt.Nanosecond() != 0 {
			t.Errorf("created_at %v is not truncated to the second", j.CreatedAt)
		}
	})
	t.Run("non-UTC sub-second CreatedAt normalizes to UTC seconds", func(t *testing.T) {
		spec := validSpec(t)
		spec.CreatedAt = time.Date(2026, 1, 2, 3, 4, 5, 600_000_000, time.FixedZone("far", 9*3600))
		j := newJob(t, s, spec)
		if j.CreatedAt.Location() != time.UTC {
			t.Errorf("created_at location = %v, want UTC", j.CreatedAt.Location())
		}
		if j.CreatedAt.Nanosecond() != 0 || j.CreatedAt.Second() != 5 {
			t.Errorf("created_at = %v, want second 5 and no sub-second part", j.CreatedAt)
		}
		got, err := s.Get(ctx, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !got.CreatedAt.Equal(j.CreatedAt) {
			t.Errorf("round-trip drifted: stored %v, read %v", j.CreatedAt, got.CreatedAt)
		}
	})
	t.Run("empty destination name is allowed (panel shows the snapshot)", func(t *testing.T) {
		spec := validSpec(t)
		spec.DestinationName = ""
		j := newJob(t, s, spec)
		if j.DestinationName != "" {
			t.Fatalf("destination name = %q", j.DestinationName)
		}
	})
}

// --- SetPageCount edges -----------------------------------------------------------

func TestSetPageCountEdges(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	if err := s.SetPageCount(ctx, j.ID, -2); err == nil {
		t.Fatal("negative page counts must be refused")
	}
	if err := s.SetPageCount(ctx, "no-such-job", 3); err == nil || !strings.Contains(err.Error(), ErrNotFound.Error()) {
		t.Fatalf("SetPageCount unknown id = %v, want ErrNotFound", err)
	}
	if err := s.SetPageCount(ctx, j.ID, 0); err != nil {
		t.Fatalf("zero pages is legal (mid-scan cancel): %v", err)
	}
	got, err := s.Get(ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.PageCount != 0 {
		t.Fatalf("page count = %d, want 0", got.PageCount)
	}
}

// --- SetState backoff bookkeeping ---------------------------------------------------

func TestSetStatePickupClearsStaleBackoff(t *testing.T) {
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	atUploading(t, s, j.ID)
	queued, err := s.MarkRetry(ctx, j.ID, time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if queued.NextAttemptAt == nil {
		t.Fatal("MarkRetry must stamp a backoff")
	}
	got, err := s.SetState(ctx, j.ID, Uploading) // the queue pickup
	if err != nil {
		t.Fatal(err)
	}
	if got.NextAttemptAt != nil {
		t.Fatalf("pickup left next_attempt_at = %v: a stale due time must not follow the job into uploading", got.NextAttemptAt)
	}
}

func TestSetStateTerminalReassertKeepsFinishedAt(t *testing.T) {
	// Re-asserting the current state is legal (power-loss double write);
	// it must not move finished_at, which is history's sort key.
	s := newStore(t)
	j := newJob(t, s, validSpec(t))
	ctx := context.Background()
	atUploading(t, s, j.ID)
	up, err := s.SetState(ctx, j.ID, Uploaded)
	if err != nil {
		t.Fatal(err)
	}
	again, err := s.SetState(ctx, j.ID, Uploaded)
	if err != nil {
		t.Fatal(err)
	}
	if up.FinishedAt == nil || again.FinishedAt == nil || !again.FinishedAt.Equal(*up.FinishedAt) {
		t.Fatalf("re-asserting uploaded moved finished_at: %v -> %v", up.FinishedAt, again.FinishedAt)
	}
}

// --- DueJobs boundary math ------------------------------------------------------------

func TestDueJobsBoundaryMath(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	// A retry stamped mid-second truncates; the first due check is at the
	// truncated second.
	if _, err := s.MarkRetry(ctx, j.ID, base.Add(400*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	due, err := s.DueJobs(ctx, base.Add(29*time.Second+999*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("due before the backoff second elapsed: %+v", due)
	}
	due, err = s.DueJobs(ctx, base.Add(30*time.Second+800*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 || due[0].ID != j.ID {
		t.Fatalf("due set at the truncated boundary = %+v, want the job", due)
	}
	// The same instant expressed in a non-UTC zone compares equal: stored
	// times are normalized to UTC, so wall-clock skew cannot reschedule.
	zone := time.FixedZone("ahead", 5*3600)
	due, err = s.DueJobs(ctx, time.Date(2026, 3, 1, 17, 0, 30, 0, zone)) // = 12:00:30Z
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("due in +05:00 = %+v, want the job", due)
	}
	due, err = s.DueJobs(ctx, time.Date(2026, 3, 1, 17, 0, 29, 0, zone)) // = 12:00:29Z
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("one second early in +05:00 must not be due: %+v", due)
	}
}

func TestDueJobsStampInOtherZoneLandsOnUtcSecond(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	zone := time.FixedZone("behind", -7*3600)
	stamp := time.Date(2026, 3, 1, 5, 0, 0, 500_000_000, zone) // = 12:00:00.5Z
	j := newJob(t, s, validSpec(t))
	atUploading(t, s, j.ID)
	if _, err := s.MarkRetry(ctx, j.ID, stamp); err != nil {
		t.Fatal(err)
	}
	due, err := s.DueJobs(ctx, time.Date(2026, 3, 1, 12, 0, 29, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 0 {
		t.Fatalf("not yet due: %+v", due)
	}
	due, err = s.DueJobs(ctx, time.Date(2026, 3, 1, 12, 0, 30, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 1 {
		t.Fatalf("due exactly 30s after the truncated stamp: %+v", due)
	}
}

func TestDueJobsOrderingDueThenCreated(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	mk := func(created time.Time) Job {
		spec := validSpec(t)
		spec.CreatedAt = created
		j := newJob(t, s, spec)
		atUploading(t, s, j.ID)
		return j
	}
	mid := mk(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	oldest := mk(time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC))
	pushed := mk(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if _, err := s.MarkRetry(ctx, mid.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkRetry(ctx, oldest.ID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkRetry(ctx, pushed.ID, now); err != nil {
		t.Fatal(err)
	}
	// A second failure pushes `pushed` to the 2m rung: it must sort after
	// the 30s pair no matter how old it is.
	if _, err := s.MarkRetry(ctx, pushed.ID, now); err != nil {
		t.Fatal(err)
	}
	due, err := s.DueJobs(ctx, now.Add(30*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 2 || due[0].ID != oldest.ID || due[1].ID != mid.ID {
		ids := make([]string, len(due))
		for i, d := range due {
			ids[i] = d.ID
		}
		t.Fatalf("30s due order = %v, want [oldest, mid]", ids)
	}
	due, err = s.DueJobs(ctx, now.Add(3*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(due) != 3 || due[2].ID != pushed.ID {
		t.Fatalf("3m due set = %+v, want pushed last", due)
	}
}

func TestQueuedJobsOldestFirst(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	specA := validSpec(t)
	specA.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := newJob(t, s, specA)
	specB := validSpec(t)
	specB.CreatedAt = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	b := newJob(t, s, specB)
	for _, id := range []string{b.ID, a.ID} {
		atUploading(t, s, id)
		if _, err := s.MarkRetry(ctx, id, time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.QueuedJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].ID != a.ID || rows[1].ID != b.ID {
		t.Fatalf("queued rows = %+v, want oldest first", rows)
	}
}

// --- history retention -----------------------------------------------------------------

func TestPruneHistoryNoOpBelowKeep(t *testing.T) {
	s := newStore(t)
	ctx := context.Background()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		j := newJob(t, s, validSpec(t))
		finishJob(t, s, j, Uploaded, base.Add(time.Duration(i)*time.Hour))
	}
	live := newJob(t, s, validSpec(t)) // unfinished: never pruned, never history
	n, err := s.PruneHistory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("deleted = %d, want 0 (nothing beyond the newest %d)", n, HistoryKeep)
	}
	entries, err := s.History(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Errorf("history = %d entries, want 3", len(entries))
	}
	if _, err := s.Get(ctx, live.ID); err != nil {
		t.Errorf("prune must never touch unfinished jobs: %v", err)
	}
}
