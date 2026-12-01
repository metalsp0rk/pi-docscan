package dest

import (
	"errors"
	"fmt"
)

// QueueError marks a retryable delivery failure: the job returns to the
// queue with the jobs.Backoff delay (spec § Jobs and spool: "queued replaces
// uploading when the destination cannot be reached and the error is
// retryable"). Any other error returned by a Send function is terminal: the
// job fails and the panel shows Reason — one sentence, no stack traces, no
// URLs with tokens, no response bodies (spec § Display).
type QueueError struct {
	Reason string // operator-facing sentence, e.g. "Saved on this device. It will send when it can."
	Err    error  // underlying cause for the log, never the panel
}

func (e *QueueError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("dest: queued: %s", e.Reason)
	}
	return fmt.Sprintf("dest: queued: %s: %v", e.Reason, e.Err)
}

func (e *QueueError) Unwrap() error { return e.Err }

// terminalError is a delivery failure a retry will not fix (spec: "failed
// is terminal for errors that a retry will not fix"). The worker surfaces
// Reason on the Sent screen until the person taps Ready.
type terminalError struct {
	Reason string
	Err    error
}

func (e *terminalError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("dest: %s", e.Reason)
	}
	return fmt.Sprintf("dest: %s: %v", e.Reason, e.Err)
}

func (e *terminalError) Unwrap() error { return e.Err }

// newTerminal builds a terminal delivery failure with an operator sentence
// and a wrapped cause for logs.
func newTerminal(reason string, err error) error {
	return &terminalError{Reason: reason, Err: err}
}

// NewTerminalError is the exported constructor for a terminal delivery
// failure: ReasonFor surfaces the operator sentence, IsQueue reports false.
// Delivery adapters above the Send functions (for example a wiring check
// inside the deliverer) use it so their own failures carry a sentence too.
// The cause is for logs only; never pass secret material through it.
func NewTerminalError(reason string, err error) error { return newTerminal(reason, err) }

// IsQueue reports whether err means "queue the job for retry" rather than
// "fail it" (spec § Jobs and spool). Everything that is not a QueueError —
// including plain internal errors — is treated as terminal by the worker,
// so Send implementations must wrap every retryable condition explicitly.
// When unsure whether a failure is transient, do not mark it queued: a
// duplicate document is worse than a job that waits for the person
// (spec § Destinations → paperless).
func IsQueue(err error) bool {
	var q *QueueError
	return errors.As(err, &q)
}

// ReasonFor returns the one-sentence, operator-facing text for a delivery
// error, terminal or queued. It is what the panel shows; the wrapped cause
// stays in the log.
func ReasonFor(err error) string {
	var q *QueueError
	if errors.As(err, &q) {
		return q.Reason
	}
	var t *terminalError
	if errors.As(err, &t) {
		return t.Reason
	}
	if err == nil {
		return "sent"
	}
	return "The document could not be sent."
}
