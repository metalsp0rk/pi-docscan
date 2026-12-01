package dest

import (
	"errors"
	"fmt"
	"testing"
)

func TestIsQueue(t *testing.T) {
	q := &QueueError{Reason: "Saved on this device. It will send when it can.", Err: fmt.Errorf("no such device")}
	wrapped := fmt.Errorf("send: %w", q)
	var _ error = q
	if !IsQueue(q) || !IsQueue(wrapped) {
		t.Fatal("QueueError must classify as queue, including when wrapped")
	}
	term := newTerminal("Not allowed to send to Paperless.", errors.New("403"))
	if IsQueue(term) {
		t.Fatal("terminal error must not classify as queue")
	}
	if IsQueue(errors.New("boom")) {
		t.Fatal("unknown errors must be terminal (fail closed)")
	}
	if IsQueue(nil) {
		t.Fatal("nil is not a queue verdict")
	}
}

func TestReasonFor(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"queue", &QueueError{Reason: "Saved on this device. It will send when it can.", Err: errors.New("etimedout")}, "Saved on this device. It will send when it can."},
		{"queue wrapped", fmt.Errorf("outer: %w", &QueueError{Reason: "queued reason"}), "queued reason"},
		{"terminal", newTerminal("Paperless refused this document.", errors.New("400")), "Paperless refused this document."},
		{"plain error", errors.New("os error with details"), "The document could not be sent."},
		{"nil", nil, "sent"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ReasonFor(tc.err); got != tc.want {
				t.Fatalf("ReasonFor = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestErrorStringsKeepCauseForLogs(t *testing.T) {
	cause := errors.New("connect: connection refused")
	q := &QueueError{Reason: "queued", Err: cause}
	if err := (error)(q); !errors.Is(err, cause) {
		t.Fatal("QueueError must unwrap to the cause for logs")
	}
	term := newTerminal("terminal", cause)
	if !errors.Is(term, cause) {
		t.Fatal("terminal error must unwrap to the cause for logs")
	}
	// A nil cause must not panic in Error().
	if (&QueueError{Reason: "r"}).Error() == "" || (newTerminal("r", nil)).Error() == "" {
		t.Fatal("Error() must not be empty")
	}
}
