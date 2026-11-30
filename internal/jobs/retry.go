package jobs

import (
	"context"
	"fmt"
	"time"
)

// backoffTable is the retry delay before attempt n (1-based): 30s, 2m, 10m.
// Attempts beyond the table keep the 30m cadence forever (spec § Jobs and spool);
// the queue mark stays until the person discards or it sends.
var backoffTable = []time.Duration{
	30 * time.Second,
	2 * time.Minute,
	10 * time.Minute,
}

// backoffCap is the delay for attempts past the table.
const backoffCap = 30 * time.Minute

// Backoff returns the delay before the given retry attempt. attempt 1 is the
// first retry: 30s. attempt 2: 2m. attempt 3: 10m. attempt 4 and beyond: 30m.
// Attempts below 1 are treated as the first retry.
func Backoff(attempts int) time.Duration {
	if attempts < 1 {
		return backoffTable[0]
	}
	if attempts > len(backoffTable) {
		return backoffCap
	}
	return backoffTable[attempts-1]
}

// MarkRetry moves a job to queued after a retryable failure, recording the new
// attempt count and the next attempt time. It is valid from uploading (first
// failure) and from queued (re-attempt after the previous failure). Attempts
// are capped at maxStoredAttempts so the stored count cannot grow past the
// overflow bucket.
func (s *Store) MarkRetry(ctx context.Context, id string, now time.Time) (Job, error) {
	ctx = contextOf(ctx)
	j, err := s.Get(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if j.State != Uploading && j.State != Queued {
		return Job{}, fmt.Errorf("%w: cannot retry from %s", ErrInvalidTransition, j.State)
	}
	attempts := j.Attempts + 1
	if attempts > maxStoredAttempts {
		attempts = maxStoredAttempts
	}
	now = now.UTC().Truncate(time.Second)
	nextAt := now.Add(Backoff(attempts))
	_, err = s.db.ExecContext(ctx, `UPDATE jobs SET state = ?, attempts = ?, next_attempt_at = ?, updated_at = ? WHERE id = ?`,
		string(Queued), attempts, formatTime(nextAt), formatTime(now), id)
	if err != nil {
		return Job{}, fmt.Errorf("jobs: mark retry: %w", err)
	}
	return s.Get(ctx, id)
}

// DueJobs returns queued jobs whose next_attempt_at is at or before now,
// earliest first. This is the queue mark plus the retry driver.
func (s *Store) DueJobs(ctx context.Context, now time.Time) ([]Job, error) {
	ctx = contextOf(ctx)
	rows, err := s.db.QueryContext(ctx, `SELECT `+columnList+` FROM jobs
		WHERE state = ? AND next_attempt_at IS NOT NULL AND next_attempt_at <= ?
		ORDER BY next_attempt_at ASC, created_at ASC`, string(Queued), formatTime(now))
	if err != nil {
		return nil, fmt.Errorf("jobs: due jobs: %w", err)
	}
	return scanJobs(rows)
}
