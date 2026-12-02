package jobs

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestProfileRecordRoundTrip(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	now := time.Now()

	if err := s.PutProfile(ctx, ProfileRecord{ID: "p1", Source: PanelSource, State: ProfilePresent, Doc: `{"Name":"x"}`, Name: "x", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.PutProfile(ctx, ProfileRecord{ID: "p2", Source: "yaml:Copy", State: ProfileDeleted, Name: "Copy", CreatedAt: now.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	recs, err := s.ProfileRecords(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].ID != "p1" || recs[1].State != ProfileDeleted {
		t.Fatalf("records = %+v", recs)
	}
	if !recs[0].CreatedAt.Equal(now.UTC().Truncate(time.Second)) {
		t.Errorf("created_at round trip: %v", recs[0].CreatedAt)
	}

	// Replace (Update) keeps one row.
	if err := s.PutProfile(ctx, ProfileRecord{ID: "p1", Source: PanelSource, State: ProfilePresent, Doc: `{"Name":"x2"}`, Name: "x2", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.ProfileRecords(ctx)
	if len(recs) != 2 || recs[0].Name != "x2" {
		t.Fatalf("after replace: %+v", recs)
	}

	// Hard delete removes only its row; the tombstone survives by design.
	if err := s.DeleteProfileRecord(ctx, "p1"); err != nil {
		t.Fatal(err)
	}
	recs, _ = s.ProfileRecords(ctx)
	if len(recs) != 1 || recs[0].ID != "p2" {
		t.Fatalf("after delete: %+v", recs)
	}
	if err := s.DeleteProfileRecord(ctx, "p1"); err == nil {
		t.Error("deleting a missing record must report not found")
	}
}

func TestProfileRecordValidation(t *testing.T) {
	s := openStore(t)
	ctx := context.Background()
	if err := s.PutProfile(ctx, ProfileRecord{ID: "x", Source: PanelSource}); err == nil {
		t.Error("state is required")
	}
	if err := s.PutProfile(ctx, ProfileRecord{ID: "x", Source: PanelSource, State: "banana"}); err == nil {
		t.Error("unknown state must be refused")
	}
}

// The profiles table arrives with migration 2: a database written before
// it must come back with the table after Open.
func TestProfilesMigrationFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0][0]); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`PRAGMA user_version=1`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.PutProfile(context.Background(), ProfileRecord{ID: "a", Source: PanelSource, State: ProfilePresent}); err != nil {
		t.Fatalf("profile table missing after migration: %v", err)
	}
}
