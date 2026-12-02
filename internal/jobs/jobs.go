package jobs

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // cgo-free driver; internal/jobs must build with CGO_ENABLED=0
)

// HistoryKeep is the number of finished jobs kept in the history (spec § Jobs and spool).
const HistoryKeep = 100

// maxStoredAttempts caps the stored retry count. The backoff table has 3
// entries (30s, 2m, 10m); the overflow bucket is the "every 30m" bucket, and
// the count is never allowed to grow past it so it cannot overflow a pathological
// retry loop. See Backoff.
const maxStoredAttempts = 4

// migrations are ordered, versioned statements applied to a fresh database.
// user_version tracks how far the database has progressed.
var migrations = [][]string{
	{
		`CREATE TABLE jobs (
			id TEXT PRIMARY KEY,
			state TEXT NOT NULL CHECK (state IN ('captured','processing','ready','uploading','queued','uploaded','failed','discarded')),
			profile TEXT NOT NULL,
			destination_name TEXT NOT NULL,
			destination_snapshot TEXT NOT NULL,
			page_count INTEGER NOT NULL,
			attempts INTEGER NOT NULL DEFAULT 0,
			paperless_task_id TEXT,
			next_attempt_at TEXT,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			finished_at TEXT
		)`,
		`CREATE INDEX idx_jobs_state ON jobs(state)`,
		`CREATE INDEX idx_jobs_due ON jobs(state, next_attempt_at)`,
	},
	{
		// Panel-managed profiles (issue #58): overlays on the YAML list.
		// doc is opaque JSON owned by the app layer; this package only
		// stores it, mirroring how destination snapshots travel on jobs.
		`CREATE TABLE profiles (
			id TEXT PRIMARY KEY,
			source TEXT NOT NULL,
			state TEXT NOT NULL CHECK (state IN ('present','deleted')),
			doc TEXT NOT NULL DEFAULT '',
			name TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
	},
}

// Store is an open SQLite-backed job queue. It is safe for concurrent use;
// SQLite serializes writes.
type Store struct {
	db *sql.DB
}

// Open opens (creating and migrating if needed) the SQLite database at path.
// Pragmas are applied on every open: WAL for crash-safety, foreign keys for
// referential integrity, FULL synchronous for the appliance (jobs are low-rate).
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("jobs: open: %w", err)
	}
	// SQLite is one writer; the pragmas are per-connection, so the pool is
	// pinned to a single connection (jobs are low-rate).
	db.SetMaxOpenConns(1)
	if err := applyPragmas(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func applyPragmas(db *sql.DB) error {
	// journal_mode=WAL returns a row; a query is required for it to run.
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode=WAL`).Scan(&mode); err != nil {
		return fmt.Errorf("jobs: set journal_mode=WAL: %w", err)
	}
	for _, pragma := range []string{
		`PRAGMA foreign_keys=ON`,
		`PRAGMA synchronous=FULL`,
	} {
		if _, err := db.Exec(pragma); err != nil {
			return fmt.Errorf("jobs: %s: %w", pragma, err)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("jobs: read user_version: %w", err)
	}
	for i := version; i < len(migrations); i++ {
		if err := applyMigration(db, i, migrations[i]); err != nil {
			return err
		}
	}
	return nil
}

func applyMigration(db *sql.DB, index int, statements []string) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("jobs: begin migration %d: %w", index+1, err)
	}
	defer tx.Rollback()
	for _, stmt := range statements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("jobs: migration %d: %w", index+1, err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version=%d`, index+1)); err != nil {
		return fmt.Errorf("jobs: set user_version %d: %w", index+1, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("jobs: commit migration %d: %w", index+1, err)
	}
	return nil
}

// formatTime normalizes a timestamp to UTC, second granularity, RFC 3339.
// All times stored in the jobs table go through this, so lexicographic
// comparison in SQL is chronological comparison.
func formatTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// contextOf returns the context or a background one (keeps callers tidy and is
// a no-op when ctx is non-nil).
func contextOf(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
