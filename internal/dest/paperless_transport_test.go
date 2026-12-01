package dest

// classifyTransport tests (issue #18): the spec's retry contract at the
// transport layer — timeouts and "the host is gone" errors queue, the
// certificate is configuration trouble (terminal), cancellation propagates
// with its identity, and anything unknown fails closed.

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"syscall"
	"testing"
)

// timeoutNetErr is a synthetic net.Error with a settable Timeout().
type timeoutNetErr struct{ timeout bool }

func (e timeoutNetErr) Error() string {
	if e.timeout {
		return "i/o timeout"
	}
	return "temporary-ish read failure"
}

func (e timeoutNetErr) Timeout() bool { return e.timeout }

// Temporary keeps timeoutNetErr a complete net.Error (the interface still
// lists it, deprecated or not).
func (e timeoutNetErr) Temporary() bool { return e.timeout }

func TestClassifyTransport(t *testing.T) {
	dnsErr := &net.DNSError{
		Err:        "no such host",
		Name:       "paperless.example",
		Server:     "127.0.0.53:53",
		IsNotFound: true,
	}
	tests := []struct {
		name string
		err  error
		// expectations:
		wantNil     bool
		wantQueue   bool
		wantReason  string // required for terminal verdicts
		wantIsError error  // identity that must survive the verdict wrapper
	}{
		{
			name:    "nil passes through",
			err:     nil,
			wantNil: true,
		},
		{
			name:        "context cancelled is a distinct terminal",
			err:         context.Canceled,
			wantReason:  "send cancelled",
			wantIsError: context.Canceled,
		},
		{
			name:        "deadline exceeded is a distinct terminal",
			err:         context.DeadlineExceeded,
			wantReason:  "send cancelled",
			wantIsError: context.DeadlineExceeded,
		},
		{
			name:        "wrapped cancellation keeps its identity",
			err:         fmt.Errorf("http: client Do: %w", context.Canceled),
			wantReason:  "send cancelled",
			wantIsError: context.Canceled,
		},
		{
			name:      "dns name not resolvable queues",
			err:       dnsErr,
			wantQueue: true,
		},
		{
			name: "dns wrapped by net/url queues",
			err: &url.Error{
				Op:  "Post",
				URL: "http://paperless.example/api/documents/post_document/",
				Err: dnsErr,
			},
			wantQueue:   true,
			wantIsError: dnsErr,
		},
		{
			name:        "connection refused queues",
			err:         syscall.ECONNREFUSED,
			wantQueue:   true,
			wantIsError: syscall.ECONNREFUSED,
		},
		{
			name:      "host unreachable queues",
			err:       syscall.EHOSTUNREACH,
			wantQueue: true,
		},
		{
			name:      "network unreachable queues",
			err:       syscall.ENETUNREACH,
			wantQueue: true,
		},
		{
			name:      "network down queues",
			err:       syscall.ENETDOWN,
			wantQueue: true,
		},
		{
			name:        "connection reset queues",
			err:         syscall.ECONNRESET,
			wantQueue:   true,
			wantIsError: syscall.ECONNRESET,
		},
		{
			name:      "syscall timeout queues",
			err:       syscall.ETIMEDOUT,
			wantQueue: true,
		},
		{
			name: "errno wrapped by net/url queues",
			err: &url.Error{
				Op:  "Get",
				URL: "http://paperless.example/api/tasks/?task_id=t",
				Err: fmt.Errorf("dial tcp: %w", syscall.ECONNREFUSED),
			},
			wantQueue:   true,
			wantIsError: syscall.ECONNREFUSED,
		},
		{
			name:        "network timeout queues",
			err:         timeoutNetErr{timeout: true},
			wantQueue:   true,
			wantIsError: timeoutNetErr{timeout: true},
		},
		{
			name: "url-wrapped network timeout queues",
			err: &url.Error{
				Op:  "Post",
				URL: "http://paperless.example/api/documents/post_document/",
				Err: timeoutNetErr{timeout: true},
			},
			wantQueue: true,
		},
		{
			name:      "wrapped timeout net.Error queues",
			err:       fmt.Errorf("read timed out: %w", timeoutNetErr{timeout: true}),
			wantQueue: true,
		},
		{
			name:       "net.Error that is not a timeout fails closed",
			err:        timeoutNetErr{timeout: false},
			wantReason: sentenceUnexpectedReply,
		},
		{
			name:       "unknown certificate authority is terminal",
			err:        &x509.UnknownAuthorityError{},
			wantReason: "The Paperless certificate could not be verified.",
		},
		{
			name:       "expired certificate is terminal",
			err:        &x509.CertificateInvalidError{Reason: x509.Expired},
			wantReason: "The Paperless certificate could not be verified.",
		},
		{
			name:       "hostname mismatch is terminal",
			err:        &x509.HostnameError{Host: "paperless.example"},
			wantReason: "The Paperless certificate could not be verified.",
		},
		{
			name:       "certificate error wrapped by url.Error is terminal",
			err:        &url.Error{Op: "Post", URL: "https://paperless.example/api", Err: &x509.UnknownAuthorityError{}},
			wantReason: "The Paperless certificate could not be verified.",
		},
		{
			name:       "unknown error fails closed",
			err:        errors.New("something we have never seen"),
			wantReason: sentenceUnexpectedReply,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTransport(tc.err)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("classifyTransport(nil) = %v, want nil", got)
				}
				return
			}
			if got == nil {
				t.Fatalf("classifyTransport(%v) = nil, want a verdict", tc.err)
			}
			if IsQueue(got) != tc.wantQueue {
				t.Fatalf("IsQueue = %v, want %v (err %v)", IsQueue(got), tc.wantQueue, got)
			}
			if tc.wantQueue {
				if got := ReasonFor(got); got != sentenceQueued {
					t.Errorf("queued ReasonFor = %q, want %q", got, sentenceQueued)
				}
			} else {
				if got := ReasonFor(got); got != tc.wantReason {
					t.Errorf("ReasonFor = %q, want %q", got, tc.wantReason)
				}
			}
			if tc.wantIsError != nil && !errors.Is(got, tc.wantIsError) {
				t.Errorf("verdict must wrap the cause (%v) for logs, got %v", tc.wantIsError, got)
			}
		})
	}
}

// TestClassifyTransportCertificateBeatsTimeout: an error that
// (pathologically) looks like both a certificate problem and a timeout must
// be terminal — certificates are configuration trouble, never a retry loop.
func TestClassifyTransportCertificateBeatsTimeout(t *testing.T) {
	got := classifyTransport(certWrap{})
	if IsQueue(got) {
		t.Fatalf("certificate trouble must never queue even when it also times out: %v", got)
	}
	if reason := ReasonFor(got); reason != "The Paperless certificate could not be verified." {
		t.Errorf("ReasonFor = %q", reason)
	}
}

// certWrap is both an x509 authority failure (via Unwrap) and a timing-out
// net.Error.
type certWrap struct{}

func (certWrap) Error() string { return "cert handshake timeout" }
func (certWrap) Timeout() bool { return true }
func (certWrap) Unwrap() error { return &x509.UnknownAuthorityError{} }
