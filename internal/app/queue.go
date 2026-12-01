package app

import (
	"context"
	"path/filepath"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/dest"
	"github.com/metalsp0rk/pi-docscan/internal/jobs"
	"github.com/metalsp0rk/pi-docscan/internal/spool"
)

// contextOf is the controller's background context for store work that is
// not tied to a panel action (deferred finishes, queue counts).
func contextOf(*Controller) context.Context { return context.Background() }

// ProcessQueue delivers every job whose backoff has come due (spec § Jobs
// and spool: the queue mark stays until the person discards or it sends).
// It is safe to call on a ticker; a second call while one is running is a
// no-op. Queue deliveries never touch the panel's active job.
func (c *Controller) ProcessQueue(ctx context.Context, now time.Time) {
	c.queueMu.Lock()
	if c.queueRun {
		c.queueMu.Unlock()
		return
	}
	c.queueRun = true
	c.queueMu.Unlock()
	defer func() {
		c.queueMu.Lock()
		c.queueRun = false
		c.queueMu.Unlock()
	}()

	due, err := c.deps.Store.DueJobs(ctx, now)
	if err != nil {
		c.logf("warning", "due jobs: %v", err)
		return
	}
	for _, j := range due {
		c.deliverQueued(ctx, j)
	}
	c.refreshQueue(ctx)
}

// deliverQueued runs one queued job through uploading → uploaded/queued/
// failed. The job row carries the frozen destination snapshot, so a config
// edit since the press cannot redirect it (spec § Destinations).
func (c *Controller) deliverQueued(ctx context.Context, j jobs.Job) {
	if _, err := c.deps.Store.SetState(ctx, j.ID, jobs.Uploading); err != nil {
		c.logf("warning", "queue pickup job %s: %v", short(j.ID), err)
		return
	}
	pdfPath := filepath.Join(spoolRootOf(c.cfg.Spool.Dir, j.ID), "document.pdf")
	setTask := func(taskID string) {
		if err := c.deps.Store.SetPaperlessTaskID(ctx, j.ID, taskID); err != nil {
			c.logf("warning", "store task id job %s: %v", short(j.ID), err)
		}
	}
	err := c.deps.Deliverer.Send(ctx, j, pdfPath, setTask)
	switch {
	case err == nil:
		if _, ferr := c.deps.Store.FinishJob(ctx, j.ID, jobs.Uploaded); ferr != nil {
			c.logf("error", "finish uploaded job %s: %v", short(j.ID), ferr)
		} else {
			c.logf("info", "queued job %s sent", short(j.ID))
		}
	case dest.IsQueue(err):
		if _, merr := c.deps.Store.MarkRetry(ctx, j.ID, c.now()); merr != nil {
			c.logf("warning", "requeue job %s: %v", short(j.ID), merr)
		}
	default:
		c.logf("error", "upload_rejected: queued job %s: %v", short(j.ID), err)
		if _, ferr := c.deps.Store.FinishJob(ctx, j.ID, jobs.Failed); ferr != nil {
			c.logf("error", "finish failed job %s: %v", short(j.ID), ferr)
		}
	}
}

// RetryJob is the queue list's immediate retry: re-enter uploading now
// instead of waiting for the backoff clock.
func (c *Controller) RetryJob(ctx context.Context, id string) error {
	j, err := c.deps.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if j.State != jobs.Queued {
		return errNotQueued(id)
	}
	go func() {
		c.deliverQueued(ctx, j)
		c.refreshQueue(ctx)
	}()
	return nil
}

// DiscardQueueJob removes a queued job by the person's choice (the store
// still refuses discard of terminal rows).
func (c *Controller) DiscardQueueJob(ctx context.Context, id string) error {
	j, err := c.deps.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	if j.State != jobs.Queued {
		return errNotQueued(id)
	}
	if _, err := c.deps.Store.FinishJob(ctx, id, jobs.Discarded); err != nil {
		return err
	}
	c.refreshQueue(ctx)
	return nil
}

func errNotQueued(id string) error {
	return &notQueuedError{id: id}
}

type notQueuedError struct{ id string }

func (e *notQueuedError) Error() string { return "app: job " + short(e.id) + " is not queued" }

func spoolRootOf(spoolDir, jobID string) string { return spool.Root(spoolDir, jobID) }
