package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound is returned when a job id matches no row.
var ErrNotFound = errors.New("jobs: job not found")

// ErrInvalidTransition is returned when a state change is not allowed by the
// spec's state machine.
var ErrInvalidTransition = errors.New("jobs: invalid state transition")

// Spec carries what a Scan press knows about a job. The destination snapshot
// is copied onto the job at scan time so a later config edit cannot redirect
// it (issue #12 semantics); it is opaque to this package.
type Spec struct {
	Profile             string
	DestinationName     string
	DestinationSnapshot string
	PageCount           int
	CreatedAt           time.Time
}

func (s Spec) validate() error {
	if s.Profile == "" {
		return errors.New("jobs: spec.Profile is required")
	}
	if s.DestinationSnapshot == "" {
		return errors.New("jobs: spec.DestinationSnapshot is required")
	}
	if s.PageCount < 0 {
		return errors.New("jobs: spec.PageCount must be >= 0")
	}
	return nil
}

// Job is one scan. History rows are this same row after it finishes.
type Job struct {
	ID                  string
	State               State
	Profile             string
	DestinationName     string
	DestinationSnapshot string
	PageCount           int
	Attempts            int
	PaperlessTaskID     string
	NextAttemptAt       *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
	FinishedAt          *time.Time
}

const columnList = `id, state, profile, destination_name, destination_snapshot, page_count,
	attempts, paperless_task_id, next_attempt_at, created_at, updated_at, finished_at`

// scanJob reads one row. Times are stored as RFC3339 UTC strings so lexicographic
// SQL comparison is chronological comparison.
func scanJob(sc interface{ Scan(...any) error }) (Job, error) {
	var (
		j                Job
		created, updated string
		finished, next   sql.NullString
		paperlessTaskID  sql.NullString
	)
	err := sc.Scan(
		&j.ID, &j.State, &j.Profile, &j.DestinationName, &j.DestinationSnapshot, &j.PageCount,
		&j.Attempts, &paperlessTaskID, &next, &created, &updated, &finished,
	)
	if err != nil {
		return Job{}, err
	}
	j.CreatedAt, err = time.Parse(time.RFC3339, created)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: parse created_at: %w", err)
	}
	j.UpdatedAt, err = time.Parse(time.RFC3339, updated)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: parse updated_at: %w", err)
	}
	j.PaperlessTaskID = paperlessTaskID.String
	if next.Valid && next.String != "" {
		t, err := time.Parse(time.RFC3339, next.String)
		if err != nil {
			return Job{}, fmt.Errorf("jobs: parse next_attempt_at: %w", err)
		}
		j.NextAttemptAt = &t
	}
	if finished.Valid && finished.String != "" {
		t, err := time.Parse(time.RFC3339, finished.String)
		if err != nil {
			return Job{}, fmt.Errorf("jobs: parse finished_at: %w", err)
		}
		j.FinishedAt = &t
	}
	return j, nil
}

func scanJobs(rows interface {
	Next() bool
	Scan(...any) error
	Close() error
	Err() error
}) ([]Job, error) {
	var out []Job
	defer rows.Close()
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Get loads a job by id. It returns ErrNotFound when no row matches.
func (s *Store) Get(ctx context.Context, id string) (Job, error) {
	row := s.db.QueryRowContext(contextOf(ctx), `SELECT `+columnList+` FROM jobs WHERE id = ?`, id)
	j, err := scanJob(row)
	if err == nil {
		return j, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return Job{}, fmt.Errorf("jobs: get %s: %w", id, err)
}

// CreateJob inserts a new job in state captured and returns it.
func (s *Store) CreateJob(ctx context.Context, spec Spec) (Job, error) {
	if err := spec.validate(); err != nil {
		return Job{}, err
	}
	now := spec.CreatedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC().Truncate(time.Second)
	created := formatTime(now)
	j := Job{
		ID:                  uuid.NewString(),
		State:               Captured,
		Profile:             spec.Profile,
		DestinationName:     spec.DestinationName,
		DestinationSnapshot: spec.DestinationSnapshot,
		PageCount:           spec.PageCount,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	_, err := s.db.ExecContext(contextOf(ctx), `INSERT INTO jobs
		(id, state, profile, destination_name, destination_snapshot, page_count,
		 attempts, paperless_task_id, next_attempt_at, created_at, updated_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, NULL, NULL, ?, ?, NULL)`,
		j.ID, string(j.State), j.Profile, j.DestinationName, j.DestinationSnapshot, j.PageCount,
		created, created)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: create job: %w", err)
	}
	return j, nil
}

// SetState persists a transition through the spec's state machine. The write
// happens before the caller advances (the store is the pre-transition write).
func (s *Store) SetState(ctx context.Context, id string, state State) (Job, error) {
	ctx = contextOf(ctx)
	j, err := s.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if !CanTransition(j.State, state) {
		return Job{}, fmt.Errorf("%w: %s → %s", ErrInvalidTransition, j.State, state)
	}
	now := time.Now().UTC()
	finished := j.FinishedAt
	if IsTerminal(state) && state != j.State {
		t := now
		finished = &t
	}
	next := j.NextAttemptAt
	if state != Queued {
		next = nil
	}
	_, err = s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, updated_at = ?, next_attempt_at = ?, finished_at = ? WHERE id = ?`,
		string(state), formatTime(now), formatTimePtr(next), formatTimePtr(finished), id)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: set state %s: %w", state, err)
	}
	return s.Get(ctx, id)
}

// SetPaperlessTaskID stores the paperless task id so a later retry resumes
// polling instead of re-uploading.
func (s *Store) SetPaperlessTaskID(ctx context.Context, id, taskID string) error {
	res, err := s.db.ExecContext(contextOf(ctx), `UPDATE jobs SET paperless_task_id = ?, updated_at = ? WHERE id = ?`,
		sql.NullString{String: taskID, Valid: taskID != ""}, formatTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("jobs: set paperless task id: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("jobs: set paperless task id: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return nil
}

// SetPageCount records the accepted page count after capture. The count is
// unknown when the job row is created (the person may cancel mid-scan), so
// it is written once capture finishes.
func (s *Store) SetPageCount(ctx context.Context, id string, pages int) error {
	if pages < 0 {
		return fmt.Errorf("jobs: page count must be >= 0, got %d", pages)
	}
	res, err := s.db.ExecContext(contextOf(ctx), `UPDATE jobs SET page_count = ?, updated_at = ? WHERE id = ?`,
		pages, formatTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("jobs: set page count: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("jobs: set page count: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return nil
}

// PaperlessTaskID returns the stored task id, or "" when there is none.
func (s *Store) PaperlessTaskID(ctx context.Context, id string) (string, error) {
	j, err := s.Get(ctx, id)
	if err != nil {
		return "", err
	}
	return j.PaperlessTaskID, nil
}

// FinishJob sets the final state (uploaded, failed, or discarded) and records
// finished_at. The jobs row itself is the history row (spec § Jobs and spool).
func (s *Store) FinishJob(ctx context.Context, id string, finalState State) (Job, error) {
	if finalState != Uploaded && finalState != Failed && finalState != Discarded {
		return Job{}, fmt.Errorf("jobs: final state must be uploaded, failed, or discarded, got %q", finalState)
	}
	return s.SetState(ctx, id, finalState)
}

func formatTimePtr(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return formatTime(*t)
}
