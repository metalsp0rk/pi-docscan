package network

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Error is the taxonomy every Client method returns. The panel shows
// Sentence — one fixed string per code (contracts § Error taxonomy) —
// and support asks for Code; the wrapped Err (exec failure, sanitized
// stderr, parse complaint) is log-only and never shown verbatim
// (spec § Errors the person sees).
type Error struct {
	// Code is the stable machine-readable identifier, for example
	// "nm_not_running".
	Code string

	// Sentence is the fixed panel text bound to Code.
	Sentence string

	// Op names the client operation that failed ("status",
	// "connect", ...), for the log line.
	Op string

	// Err is the underlying failure, if any.
	Err error
}

// Error renders the log line: op, code, sentence, and a sanitized
// rendering of the wrapped error. Raw stderr is folded to one capped
// line here (sanitizeErr), so a 5 KB nmcli stack of complaints cannot
// flood the log ring (spec § Logging).
func (e *Error) Error() string {
	var b strings.Builder
	b.WriteString("network")
	if e.Op != "" {
		b.WriteString(": " + e.Op)
	}
	b.WriteString(" [" + e.Code + "] " + e.Sentence)
	if e.Err != nil {
		b.WriteString(": " + sanitizeErr(e.Err.Error()))
	}
	return b.String()
}

// Unwrap exposes the underlying failure for errors.Is/errors.As.
func (e *Error) Unwrap() error { return e.Err }

// The stable codes and their fixed sentences, one row per entry of the
// contracts taxonomy table. The sentences ship to the panel; do not
// reword them casually.
const (
	codeUnavailable  = "nm_unavailable"
	codeNotRunning   = "nm_not_running"
	codeDenied       = "nm_denied"
	codeNeedsSecrets = "nm_needs_secrets"
	codeFailed       = "nm_failed"

	sentenceUnavailable  = "Network control is not installed."
	sentenceNotRunning   = "The network service is not running."
	sentenceDenied       = "Network control is not allowed from the panel."
	sentenceNeedsSecrets = "That network needs a password. Set it over SSH."
	sentenceFailed       = "Network control failed. See the log."
)

// Operation names ride in Error.Op so one log line says which panel
// action hit trouble. opConnect gates the needs-secrets rule: only a
// connection activation can lack a PSK.
const (
	opStatus      = "status"
	opRadio       = "radio"
	opSetRadio    = "set_radio"
	opDevices     = "devices"
	opConnections = "connections"
	opListAPs     = "wifi_list"
	opConnect     = "connect"
	opDisconnect  = "disconnect"
)

// maxStderrRunes bounds the sanitized detail line, matching the cap
// sanitizeLog uses in internal/dest (own copy here on purpose: this
// package must not grow a dependency on destination code).
const maxStderrRunes = 200

// exitCoder matches *exec.ExitError in production and the test fakes:
// any error that reports an exit code participates in the mapping.
type exitCoder interface {
	ExitCode() int
}

// classifyExit is the pure heart of the taxonomy: given only the
// operation, the exit code, and stderr, it returns the code+sentence
// pair. Order encodes precedence: NM's own exit-4 and "is not running"
// beat sudo phrasing, sudo/NM refusal beats the secrets hint, and only
// a connect failure mentioning secrets asks for a password.
func classifyExit(op string, exitCode int, stderr string) (code, sentence string) {
	low := strings.ToLower(stderr)
	switch {
	case exitCode == 4:
		return codeNotRunning, sentenceNotRunning
	case strings.Contains(low, "is not running"):
		return codeNotRunning, sentenceNotRunning
	case strings.Contains(low, "password is required"),
		strings.Contains(low, "not allowed"),
		strings.Contains(low, "not authorized"):
		return codeDenied, sentenceDenied
	case op == opConnect && strings.Contains(low, "secret"):
		return codeNeedsSecrets, sentenceNeedsSecrets
	default:
		return codeFailed, sentenceFailed
	}
}

// classifyRun maps a Run outcome to the taxonomy. Missing binaries
// (exec.ErrNotFound from exec.CommandContext) are the install problem;
// an exit code goes through classifyExit; everything else — including
// a context deadline from a wedged nmcli — is the generic failure,
// with the original error preserved for errors.Is.
func classifyRun(op string, runErr error, stderr string) *Error {
	switch {
	case runErr == nil:
		return nil
	case errors.Is(runErr, exec.ErrNotFound):
		return &Error{Code: codeUnavailable, Sentence: sentenceUnavailable, Op: op, Err: runErr}
	}
	var ec exitCoder
	if errors.As(runErr, &ec) {
		code, sentence := classifyExit(op, ec.ExitCode(), stderr)
		return &Error{
			Code:     code,
			Sentence: sentence,
			Op:       op,
			Err:      fmt.Errorf("%w: stderr: %s", runErr, strings.TrimSpace(stderr)),
		}
	}
	return &Error{Code: codeFailed, Sentence: sentenceFailed, Op: op, Err: runErr}
}

// sanitizeErr folds a multi-line raw message into one log line capped
// at maxStderrRunes. The cap counts RUNES: byte-slicing at a bound can
// split a multi-byte rune and emit invalid UTF-8 into the log (the bug
// open issue #47 records in sanitizeLog — not repeated here).
func sanitizeErr(msg string) string {
	msg = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(msg)
	msg = strings.TrimSpace(msg)
	if r := []rune(msg); len(r) > maxStderrRunes {
		return string(r[:maxStderrRunes]) + "…"
	}
	return msg
}

// IsUnavailable reports err as nm_unavailable: nmcli or sudo is not
// installed. Panel: disable the tab, show the sentence.
func IsUnavailable(err error) bool { return hasCode(err, codeUnavailable) }

// IsNotRunning reports err as nm_not_running: NetworkManager itself is
// down.
func IsNotRunning(err error) bool { return hasCode(err, codeNotRunning) }

// IsDenied reports err as nm_denied: sudo refused the command — the
// sudoers contract is missing or too narrow.
func IsDenied(err error) bool { return hasCode(err, codeDenied) }

// IsNeedsSecrets reports err as nm_needs_secrets: the connection has
// no stored PSK; the panel cannot ask for one (spec: set it over SSH).
func IsNeedsSecrets(err error) bool { return hasCode(err, codeNeedsSecrets) }

// IsFailed reports err as the generic nm_failed bucket.
func IsFailed(err error) bool { return hasCode(err, codeFailed) }

// hasCode looks through wrapping for an *Error carrying code.
func hasCode(err error, code string) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}
