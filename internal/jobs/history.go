package jobs

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Recovery lists the results of RecoverStartup. Orphans are left in place for
// the controller to decide (issue #13); ResumePolling jobs keep the uploading
// state so the caller can resume polling.
type Recovery struct {
	ReQueued      []Job
	ResumePolling []Job
	Orphans       []Job
}

func (s *Store) selectJobs(ctx context.Context, states ...State) ([]Job, error) {
	if len(states) == 0 {
		return nil, nil
	}
	placeholders := make([]string, len(states))
	args := make([]interface{}, len(states))
	for i, st := range states {
		placeholders[i] = "?"
		args[i] = string(st)
	}
	rows, err := s.db.QueryContext(contextOf(ctx), `SELECT `+columnList+` FROM jobs WHERE state IN (`+strings.Join(placeholders, ",")+`) ORDER BY created_at ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("jobs: select jobs: %w", err)
	}
	return scanJobs(rows)
}

// RecoverStartup applies the spec's startup recovery (spec § Jobs and spool):
//   - uploading jobs without a stored paperless task id go back to queued
//     (next_attempt_at = now), and are returned in ReQueued;
//   - uploading jobs WITH a stored task id are returned in ResumePolling so the
//     caller can resume polling; their state stays uploading;
//   - captured/processing/ready orphaned jobs are left as-is and returned in
//     Orphans so the controller can decide what to do with them.
func (s *Store) RecoverStartup(ctx context.Context, now time.Time) (Recovery, error) {
	ctx = contextOf(ctx)
	now = now.UTC().Truncate(time.Second)
	uploading, err := s.selectJobs(ctx, Uploading)
	if err != nil {
		return Recovery{}, err
	}
	var rec Recovery
	for _, j := range uploading {
		if j.PaperlessTaskID == "" {
			if err := s.requeueUploading(ctx, j.ID, now); err != nil {
				return Recovery{}, err
			}
			u, err := s.Get(ctx, j.ID)
			if err != nil {
				return Recovery{}, err
			}
			rec.ReQueued = append(rec.ReQueued, u)
			continue
		}
		rec.ResumePolling = append(rec.ResumePolling, j)
	}
	orphans, err := s.selectJobs(ctx, Captured, Processing, Ready)
	if err != nil {
		return Recovery{}, err
	}
	rec.Orphans = orphans
	return rec, nil
}

func (s *Store) requeueUploading(ctx context.Context, id string, now time.Time) error {
	_, err := s.db.ExecContext(contextOf(ctx), `UPDATE jobs SET state = ?, next_attempt_at = ?, updated_at = ? WHERE id = ?`,
		string(Queued), formatTime(now), formatTime(now), id)
	if err != nil {
		return fmt.Errorf("jobs: recover %s: %w", id, err)
	}
	return nil
}

// HistoryEntry is one finished job's metadata (spec § Jobs and spool): time,
// profile, destination name, page count, final state. Not the PDF, not the token.
type HistoryEntry struct {
	FinishedAt      time.Time
	Profile         string
	DestinationName string
	PageCount       int
	State           State
}

// History returns the most recent finished jobs' metadata, newest first,
// limited to the caller's limit (default HistoryKeep). retention cleanup is
// done by PruneHistory / spool.CleanupSucceeded.
func (s *Store) History(ctx context.Context, limit int) ([]HistoryEntry, error) {
	ctx = contextOf(ctx)
	if limit < 1 {
		limit = HistoryKeep
	}
	rows, err := s.db.QueryContext(ctx, `SELECT finished_at, profile, destination_name, page_count, state FROM jobs
		WHERE finished_at IS NOT NULL ORDER BY finished_at DESC, created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("jobs: history: %w", err)
	}
	defer rows.Close()
	var out []HistoryEntry
	for rows.Next() {
		var e HistoryEntry
		var finished string
		var state string
		if err := rows.Scan(&finished, &e.Profile, &e.DestinationName, &e.PageCount, &state); err != nil {
			return nil, fmt.Errorf("jobs: history row: %w", err)
		}
		t, err := time.Parse(time.RFC3339, finished)
		if err != nil {
			return nil, fmt.Errorf("jobs: history finished_at: %w", err)
		}
		e.FinishedAt = t
		e.State = State(state)
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneHistory deletes finished jobs beyond the newest HistoryKeep rows,
// returning the number of rows deleted. It only affects history; the spool
// files are cleaned separately by spool.CleanupSucceeded.
func (s *Store) PruneHistory(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(contextOf(ctx), `DELETE FROM jobs WHERE finished_at IS NOT NULL AND id NOT IN (
		SELECT id FROM jobs WHERE finished_at IS NOT NULL
		ORDER BY finished_at DESC, created_at DESC LIMIT ?)`, HistoryKeep)
	if err != nil {
		return 0, fmt.Errorf("jobs: prune history: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("jobs: prune history row count: %w", err)
	}
	return n, nil
}

// QueueCount is the number of queued jobs (the Ready-screen mark).
func (s *Store) QueueCount(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(contextOf(ctx), `SELECT COUNT(*) FROM jobs WHERE state = ?`, string(Queued)).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("jobs: queue count: %w", err)
	}
	return count, nil
}

// QueuedJobs lists every queued job, oldest first, regardless of backoff:
// the queue list the person reads (spec § The panel → Ready: tap the queue
// count to retry or discard). Delivery decisions use DueJobs, not this.
func (s *Store) QueuedJobs(ctx context.Context) ([]Job, error) {
	rows, err := s.db.QueryContext(contextOf(ctx), `SELECT `+columnList+` FROM jobs
		WHERE state = ? ORDER BY created_at ASC`, string(Queued))
	if err != nil {
		return nil, fmt.Errorf("jobs: queued jobs: %w", err)
	}
	return scanJobs(rows)
}
