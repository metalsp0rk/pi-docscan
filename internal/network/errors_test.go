package network

// Error-taxonomy tests (issue #69 contracts § Error taxonomy). The
// mapping is a pure function of (op, exitCode, stderr), so the whole
// table is pinned here without a process, without sudo, and without
// ever constructing an *exec.ExitError.

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// runnerError stands in for *exec.ExitError without a real process:
// classifyRun looks for any error reporting ExitCode() int.
type runnerError struct{ code int }

func (e runnerError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

func (e runnerError) ExitCode() int { return e.code }

func TestTaxonomySentencesAreTheContractText(t *testing.T) {
	// The panel shows these strings verbatim; rewording one is a panel
	// copy change and must pass through this test.
	want := map[string]string{
		codeUnavailable:  "Network control is not installed.",
		codeNotRunning:   "The network service is not running.",
		codeDenied:       "Network control is not allowed from the panel.",
		codeNeedsSecrets: "That network needs a password. Set it over SSH.",
		codeFailed:       "Network control failed. See the log.",
	}
	got := map[string]string{
		codeUnavailable:  sentenceUnavailable,
		codeNotRunning:   sentenceNotRunning,
		codeDenied:       sentenceDenied,
		codeNeedsSecrets: sentenceNeedsSecrets,
		codeFailed:       sentenceFailed,
	}
	if !reflect.DeepEqual(want, got) {
		t.Errorf("taxonomy drifted from the contracts:\nwant %v\ngot  %v", want, got)
	}
}

func TestClassifyExitTable(t *testing.T) {
	tests := []struct {
		name         string
		op           string
		code         int
		stderr       string
		wantCode     string
		wantSentence string
	}{
		{"nmcli exit 4 is NM down", opStatus, 4, "whatever", codeNotRunning, sentenceNotRunning},
		{"stderr says it too", opStatus, 1, "Error: NetworkManager is not running.", codeNotRunning, sentenceNotRunning},
		{"exit 4 outranks a secrets hint", opConnect, 4, "no valid secret", codeNotRunning, sentenceNotRunning},
		{"sudo refuses to prompt", opStatus, 1, "sudo: a password is required", codeDenied, sentenceDenied},
		{"sudoers rule missing", opListAPs, 1, "docscan is not allowed to run /usr/bin/nmcli", codeDenied, sentenceDenied},
		{"NM authorization refusal", opSetRadio, 1, "Error: Not authorized to perform operation", codeDenied, sentenceDenied},
		{"denial outranks secrets on connect", opConnect, 1, "not authorized: no secret stored", codeDenied, sentenceDenied},
		{"connect needs a password", opConnect, 1, "Error: Secrets were required, but not provided.", codeNeedsSecrets, sentenceNeedsSecrets},
		{"no-valid-secret phrasing", opConnect, 1, "no valid secret", codeNeedsSecrets, sentenceNeedsSecrets},
		{"secrets hint outside connect is noise", opDisconnect, 1, "Secrets were required, but not provided.", codeFailed, sentenceFailed},
		{"plain connect failure", opConnect, 1, "Error: activation failed: device not ready", codeFailed, sentenceFailed},
		{"anything else is the generic bucket", opDevices, 1, "total chaos", codeFailed, sentenceFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, sentence := classifyExit(tc.op, tc.code, tc.stderr)
			if code != tc.wantCode || sentence != tc.wantSentence {
				t.Errorf("classifyExit(%q, %d) = (%s, %q), want (%s, %q)", tc.op, tc.code, code, sentence, tc.wantCode, tc.wantSentence)
			}
		})
	}
}

func TestClassifyRun(t *testing.T) {
	t.Run("nil error is nil", func(t *testing.T) {
		if e := classifyRun(opStatus, nil, "stderr noise on success is ignored"); e != nil {
			t.Errorf("classifyRun(nil) = %v, want nil", e)
		}
	})

	t.Run("missing binary is nm_unavailable", func(t *testing.T) {
		// The exact wrapping shape exec.CommandContext produces when
		// the binary lookup fails: *exec.Error around exec.ErrNotFound.
		_, lookErr := exec.LookPath("definitely-not-installed-xyzzy")
		if lookErr == nil {
			t.Skip("impossible: a binary named this does not exist")
		}
		if !errors.Is(lookErr, exec.ErrNotFound) {
			t.Fatalf("test premise wrong: %v is not an ErrNotFound", lookErr)
		}
		e := classifyRun(opStatus, lookErr, "")
		if !IsUnavailable(e) {
			t.Fatalf("want nm_unavailable, got %v", e)
		}
		if e.Op != opStatus {
			t.Errorf("Op = %q, want %q", e.Op, opStatus)
		}
	})

	t.Run("wrapped ErrNotFound is still unavailable", func(t *testing.T) {
		wrapped := fmt.Errorf("network: starting nmcli: %w", exec.ErrNotFound)
		if e := classifyRun(opRadio, wrapped, ""); !IsUnavailable(e) {
			t.Fatalf("want nm_unavailable through wrapping, got %v", e)
		}
	})

	t.Run("exit codes route through classifyExit", func(t *testing.T) {
		inner := fmt.Errorf("Process exited: %w", runnerError{code: 4})
		e := classifyRun(opStatus, inner, "Error: NetworkManager is not running.")
		if !IsNotRunning(e) {
			t.Fatalf("want nm_not_running, got %v", e)
		}
		if !strings.Contains(e.Err.Error(), "is not running") {
			t.Errorf("stderr must ride along for the log: %v", e.Err)
		}
	})

	t.Run("connect secret failure", func(t *testing.T) {
		e := classifyRun(opConnect, runnerError{code: 1}, "Secrets were required, but not provided.")
		if !IsNeedsSecrets(e) {
			t.Fatalf("want nm_needs_secrets, got %v", e)
		}
	})

	t.Run("deadline is nm_failed with the deadline wrapped", func(t *testing.T) {
		// The shape runProduction returns when the watchdog fires.
		dl := fmt.Errorf("%w: signal: killed", context.DeadlineExceeded)
		e := classifyRun(opListAPs, dl, "")
		if !IsFailed(e) {
			t.Fatalf("want nm_failed, got %v", e)
		}
		if !errors.Is(e, context.DeadlineExceeded) {
			t.Error("the deadline must stay findable through the taxonomy wrapper")
		}
	})

	t.Run("plain errors are nm_failed", func(t *testing.T) {
		e := classifyRun(opDevices, errors.New("socket closed"), "")
		if !IsFailed(e) {
			t.Fatalf("want nm_failed, got %v", e)
		}
		if !errors.Is(e, e.Err) {
			t.Error("Error.Err must be reachable through Unwrap")
		}
	})
}

func TestErrorRendering(t *testing.T) {
	e := &Error{
		Code:     codeFailed,
		Sentence: sentenceFailed,
		Op:       opStatus,
		Err:      errors.New("nmcli barked\n   then bit"),
	}
	line := e.Error()
	if !strings.Contains(line, codeFailed) || !strings.Contains(line, sentenceFailed) {
		t.Errorf("the log line must carry code and sentence: %s", line)
	}
	if !strings.Contains(line, opStatus) {
		t.Errorf("the log line must name the op: %s", line)
	}
	if strings.Contains(line, "\n") {
		t.Errorf("rendered error must be one line, got %q", line)
	}
	if !strings.Contains(line, "then bit") {
		t.Errorf("wrapped detail must survive folding: %s", line)
	}
	sentinel := errors.New("inner")
	if !errors.Is(&Error{Code: codeFailed, Err: sentinel}, sentinel) {
		t.Error("Unwrap must expose the underlying failure")
	}
}

func TestSentinelHelpers(t *testing.T) {
	codes := []struct {
		name string
		code string
		is   func(error) bool
	}{
		{"unavailable", codeUnavailable, IsUnavailable},
		{"not_running", codeNotRunning, IsNotRunning},
		{"denied", codeDenied, IsDenied},
		{"needs_secrets", codeNeedsSecrets, IsNeedsSecrets},
		{"failed", codeFailed, IsFailed},
	}
	errs := make([]*Error, len(codes))
	for i, c := range codes {
		errs[i] = &Error{Code: c.code, Sentence: "s", Op: "op"}
	}
	for i := range codes {
		for j, check := range codes {
			got := check.is(errs[i])
			if wantErr := i == j; got != wantErr {
				t.Errorf("%s check on code %s: got %v, want %v", check.name, errs[i].Code, got, wantErr)
			}
		}
	}
	for _, check := range codes {
		if check.is(nil) {
			t.Errorf("%s(nil) must be false", check.name)
		}
		if check.is(errors.New("plain")) {
			t.Errorf("%s must not match a foreign error", check.name)
		}
		wrapped := fmt.Errorf("panel: %w", errs[0])
		wantFirst := check.name == codes[0].name
		if check.is(wrapped) != wantFirst {
			t.Errorf("%s must see through fmt%%w wrapping to the code", check.name)
		}
	}
}

func TestSanitizeErr(t *testing.T) {
	t.Run("folds every line-break style and trims", func(t *testing.T) {
		got := sanitizeErr("  first\nsecond\r\nthird\rfour  ")
		if strings.ContainsAny(got, "\n\r") {
			t.Errorf("must be one line: %q", got)
		}
		if got != "first second third four" {
			t.Errorf("sanitizeErr = %q, want %q", got, "first second third four")
		}
	})
	t.Run("short input passes through trimmed", func(t *testing.T) {
		if got := sanitizeErr("  boom\n"); got != "boom" {
			t.Errorf("sanitizeErr = %q, want %q", got, "boom")
		}
	})
	t.Run("cap counts runes not bytes", func(t *testing.T) {
		// The issue #47 shape: a byte-slice cut at the cap splits a
		// multi-byte rune and emits invalid UTF-8 into the log. Here
		// the cap indexes RUNES, so every accented survivor is whole.
		long := strings.Repeat("é", maxStderrRunes+50)
		got := sanitizeErr(long)
		r := []rune(got)
		if len(r) != maxStderrRunes+1 {
			t.Fatalf("rune length = %d, want cap plus ellipsis", len(r))
		}
		if r[maxStderrRunes] != '…' {
			t.Errorf("last rune = %q, want …", r[maxStderrRunes])
		}
		if !utf8.ValidString(got) {
			t.Errorf("truncation split a rune: %q", got)
		}
	})
}
