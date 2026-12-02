package dest

// Task-status interpretation tests (issue #18, spec § Code shape → Tests:
// "paperless request construction, task-status interpretation ... Fixtures
// checked into testdata/"). The fixtures under testdata/ are realistic
// paperless-ngx v10 task objects (including fields Poll ignores, like
// failed_states and task_date) and drive pollOnce/Poll/Post end to end.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func paperlessFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

// fixturePoll answers POST post_document with the bare task UUID fixture and
// every poll with the given fixture body.
func fixturePoll(t *testing.T, fixture string) func(http.ResponseWriter, *http.Request, recordedRequest) {
	body := paperlessFixture(t, fixture)
	return func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		w.Header().Set("Content-Type", "application/json")
		if rec.Path == "/api/documents/post_document/" {
			_, _ = w.Write(paperlessFixture(t, "post_task_id.json"))
			return
		}
		_, _ = w.Write(body)
	}
}

// TestPaperlessPollOnceFixtures drives one pollOnce per task-status fixture
// and pins the continue/done/terminal/queue verdict.
func TestPaperlessPollOnceFixtures(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		// exactly one expectation set:
		wantContinue bool   // pollAgain, nil error (keep polling)
		wantDone     bool   // confirmed upload
		wantQueue    bool   // retry later
		wantReason   string // required terminal sentence
	}{
		{name: "pending keeps polling", fixture: "task_pending.json", wantContinue: true},
		{name: "started keeps polling", fixture: "task_started.json", wantContinue: true},
		{name: "unknown status keeps polling", fixture: "task_unknown_status.json", wantContinue: true},
		{name: "empty result set keeps polling", fixture: "tasks_empty.json", wantContinue: true},
		{name: "count without rows keeps polling", fixture: "tasks_count_mismatch.json", wantContinue: true},
		{name: "success confirms the upload", fixture: "task_success.json", wantDone: true},
		{
			name: "success without document stops consume", fixture: "task_stopped_consume.json",
			wantReason: sentenceStoppedConsume,
		},
		{
			name: "duplicate is terminal", fixture: "task_failure_duplicate.json",
			wantReason: sentencePaperlessDup,
		},
		{
			name: "transient failure queues", fixture: "task_failure_transient.json",
			wantQueue: true, wantReason: sentenceQueued,
		},
		{
			name: "hard failure is terminal", fixture: "task_failure_hard.json",
			wantReason: sentencePaperlessRefused,
		},
		{
			name: "revoked is terminal", fixture: "task_revoked.json",
			wantReason: sentencePaperlessRefused,
		},
		{
			name: "malformed body is terminal", fixture: "task_malformed.json",
			wantReason: sentenceUnexpectedReply,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _ := newPaperlessTest(t, fixturePoll(t, tc.fixture))
			done, err := d.pollOnce(context.Background(), "550e8400-e29b-41d4-a716-446655440000")
			switch {
			case tc.wantDone:
				if err != nil || !done {
					t.Fatalf("want done=true err=nil, got done=%v err=%v", done, err)
				}
			case tc.wantContinue:
				if err != nil || done {
					t.Fatalf("want keep-polling (done=false err=nil), got done=%v err=%v", done, err)
				}
			case tc.wantQueue:
				if err == nil || !IsQueue(err) {
					t.Fatalf("want queue verdict, got done=%v err=%v", done, err)
				}
				if got := ReasonFor(err); got != tc.wantReason {
					t.Errorf("ReasonFor = %q, want %q", got, tc.wantReason)
				}
				// The server's multi-line message must reach the log as one
				// bounded line (sanitizeLog).
				if strings.Contains(err.Error(), "\n") {
					t.Errorf("sanitized log line must stay on one line: %q", err.Error())
				}
			default: // terminal
				if err == nil || done {
					t.Fatalf("want terminal error, got done=%v err=%v", done, err)
				}
				if IsQueue(err) {
					t.Fatalf("verdict must be terminal, got queue: %v", err)
				}
				if got := ReasonFor(err); !strings.Contains(got, tc.wantReason) {
					t.Errorf("ReasonFor = %q, want substring %q", got, tc.wantReason)
				}
			}
		})
	}
}

// TestPaperlessPollOnceStatusCodes pins the verdict per HTTP status on the
// tasks endpoint (5xx queues, auth is terminal with the permission hint, 406
// names our own version bug, anything else fails closed).
func TestPaperlessPollOnceStatusCodes(t *testing.T) {
	tests := []struct {
		status     int
		wantQueue  bool
		wantReason string
	}{
		{http.StatusUnauthorized, false, sentencePaperlessAuth},
		{http.StatusForbidden, false, sentencePaperlessAuth},
		{http.StatusNotAcceptable, false, sentenceUnexpectedReply},
		{http.StatusInternalServerError, true, sentenceQueued},
		{http.StatusServiceUnavailable, true, sentenceQueued},
		{http.StatusNotFound, false, sentenceUnexpectedReply},
		{http.StatusTeapot, false, sentenceUnexpectedReply},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			d, _, _ := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte("Insufficient permissions"))
			})
			done, err := d.pollOnce(context.Background(), "task-x")
			if err == nil || done {
				t.Fatalf("want error, got done=%v err=%v", done, err)
			}
			if IsQueue(err) != tc.wantQueue {
				t.Fatalf("IsQueue = %v, want %v (%v)", IsQueue(err), tc.wantQueue, err)
			}
			if got := ReasonFor(err); !strings.Contains(got, tc.wantReason) {
				t.Fatalf("ReasonFor = %q, want substring %q", got, tc.wantReason)
			}
			if tc.status == http.StatusForbidden && !strings.Contains(err.Error(), "view_paperlesstask") {
				t.Errorf("log must hint the missing permission, got %q", err.Error())
			}
			if tc.status == http.StatusNotAcceptable && !strings.Contains(err.Error(), "version") {
				t.Errorf("406 log must name the version bug, got %q", err.Error())
			}
		})
	}
}

// TestPaperlessPollOnceTransportGoneQueues: a poll that cannot reach the
// host queues (the task exists; a later attempt keeps polling).
func TestPaperlessPollOnceTransportGoneQueues(t *testing.T) {
	srv := httptest.NewServer(&fakePaperless{handler: okTask(1)})
	url := srv.URL
	srv.Close()
	tmpl, err := ParseTemplate(TemplateTitle, "{date} {profile}")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(PaperlessTokenEnv, "tok")
	d := PaperlessDelivery{BaseURL: url, Template: tmpl, Ctx: testContext("Letter")}
	done, err := d.pollOnce(context.Background(), "task-x")
	if err == nil || done {
		t.Fatalf("want queue error, got done=%v err=%v", done, err)
	}
	if !IsQueue(err) {
		t.Fatalf("unreachable host must queue: %v", err)
	}
	if got := ReasonFor(err); got != sentenceQueued {
		t.Errorf("ReasonFor = %q, want %q", got, sentenceQueued)
	}
}

// TestPaperlessPendingThenSuccessFixtures: the happy path through the real
// wire format — two pending fixture replies, then the success fixture.
func TestPaperlessPendingThenSuccessFixtures(t *testing.T) {
	pending := paperlessFixture(t, "task_pending.json")
	success := paperlessFixture(t, "task_success.json")
	var polls int
	var mu sync.Mutex
	d, fake, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		w.Header().Set("Content-Type", "application/json")
		if rec.Path == "/api/documents/post_document/" {
			_, _ = w.Write(paperlessFixture(t, "post_task_id.json"))
			return
		}
		mu.Lock()
		polls++
		n := polls
		mu.Unlock()
		if n < 3 {
			_, _ = w.Write(pending)
			return
		}
		_, _ = w.Write(success)
	})
	taskID, err := SendPaperless(context.Background(), *d, pdf, "")
	if err != nil {
		t.Fatalf("want eventual success: %v", err)
	}
	if want := "550e8400-e29b-41d4-a716-446655440000"; taskID != want {
		t.Errorf("taskID = %q, want %q", taskID, want)
	}
	if n := fake.count(http.MethodGet, "/api/tasks/"); n < 3 {
		t.Errorf("poll count = %d, want >= 3 (pending polls happened before success)", n)
	}
	if n := fake.count(http.MethodPost, "/api/documents/post_document/"); n != 1 {
		t.Errorf("post count = %d, want exactly 1", n)
	}
}

// TestPaperlessImmediateFailureWithFailedStates: a task that failed right
// away (fixture carries failed_states) is terminal and the task id still
// comes back for the job record.
func TestPaperlessImmediateFailureWithFailedStates(t *testing.T) {
	d, _, pdf := newPaperlessTest(t, fixturePoll(t, "task_failure_hard.json"))
	taskID, err := SendPaperless(context.Background(), *d, pdf, "")
	if err == nil {
		t.Fatal("want terminal failure")
	}
	if IsQueue(err) {
		t.Fatalf("hard consume failure must not queue: %v", err)
	}
	if want := "550e8400-e29b-41d4-a716-446655440000"; taskID != want {
		t.Errorf("task id must be returned alongside the failure, got %q", taskID)
	}
	if got := ReasonFor(err); got != sentencePaperlessRefused {
		t.Errorf("ReasonFor = %q, want %q", got, sentencePaperlessRefused)
	}
}

// TestPaperlessPollDefaultsFinishFirstPoll: zero-valued PollInterval and
// PollTimeout select the documented defaults; an immediately successful
// task must not wait on the default interval.
func TestPaperlessPollDefaultsFinishFirstPoll(t *testing.T) {
	d, fake, _ := newPaperlessTest(t, fixturePoll(t, "task_success.json"))
	d.PollInterval = 0
	d.PollTimeout = 0
	start := time.Now()
	if err := d.Poll(context.Background(), "550e8400-e29b-41d4-a716-446655440000"); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("first-poll success took %s (default interval must not gate the first poll)", elapsed)
	}
	if n := fake.count(http.MethodGet, "/api/tasks/"); n != 1 {
		t.Errorf("poll count = %d, want exactly 1", n)
	}
}

// TestPaperlessPollCancelledImmediately: an already-cancelled context is
// terminal (never queued) without touching the network.
func TestPaperlessPollCancelledImmediately(t *testing.T) {
	d, fake, _ := newPaperlessTest(t, fixturePoll(t, "task_pending.json"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := d.Poll(ctx, "task-x")
	if err == nil {
		t.Fatal("want cancel error")
	}
	if IsQueue(err) {
		t.Fatalf("cancelled poll must not queue: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("cancel must be unwrappable: %v", err)
	}
	if got := ReasonFor(err); got != "send cancelled" {
		t.Errorf("ReasonFor = %q, want %q", got, "send cancelled")
	}
	if n := fake.count(http.MethodGet, "/api/tasks/"); n != 0 {
		t.Errorf("poll count = %d, want 0 (cancelled before any request)", n)
	}
}

// TestPaperlessPollTimeoutQueuesWithShortTaskID: pending until the deadline
// queues, and the log names the task only in short form.
func TestPaperlessPollTimeoutQueuesWithShortTaskID(t *testing.T) {
	d, _, _ := newPaperlessTest(t, fixturePoll(t, "task_unknown_status.json"))
	d.PollInterval = 10 * time.Millisecond
	d.PollTimeout = 50 * time.Millisecond
	err := d.Poll(context.Background(), "0123456789abcdef-0000")
	if err == nil || !IsQueue(err) {
		t.Fatalf("poll timeout must queue, got %v", err)
	}
	if got := ReasonFor(err); got != sentenceStillProcessing {
		t.Errorf("ReasonFor = %q, want %q", got, sentenceStillProcessing)
	}
	if msg := err.Error(); !strings.Contains(msg, "01234567") || strings.Contains(msg, "0123456789abcdef-0000") {
		t.Errorf("log should carry the short task id only, got %q", msg)
	}
}

// TestPollOutcomeRows applies the decision table to task rows assembled
// straight from JSON (no HTTP), including the edges the fixtures do not
// cover: zero/negative document ids, a zero-valued duplicate_of, absent
// result_data, and mixed-case statuses.
func TestPollOutcomeRows(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		resultData string
		wantDone   bool
		wantQueue  bool
		wantReason string // terminal sentence (required unless done/queue)
		wantLog    string // required substring of the log error
	}{
		{"success", "SUCCESS", `{"document_id": 5}`, true, false, "", ""},
		{"success mixed case", "Success", `{"document_id": 5}`, true, false, "", ""},
		{"success zero document", "SUCCESS", `{"document_id": 0}`, false, false, sentenceStoppedConsume, ""},
		{"success negative document", "SUCCESS", `{"document_id": -3}`, false, false, sentenceStoppedConsume, ""},
		{"success no result data", "SUCCESS", `null`, false, false, sentenceStoppedConsume, ""},
		{"duplicate zero id still duplicate", "FAILURE", `{"duplicate_of": 0}`, false, false, sentencePaperlessDup, "duplicate of document 0"},
		{"failure no result data", "FAILURE", `null`, false, false, sentencePaperlessRefused, "consumer failure"},
		{"failure uppercase status", "FAILURE", `{"error_message": "no such file or directory: /tmp/consume/x.pdf"}`, false, true, sentenceQueued, "transient"},
		{"revoked mixed case", "ReVoKeD", `null`, false, false, sentencePaperlessRefused, "revoked"},
		{"pending keeps polling", "PENDING", `null`, false, false, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var row taskView
			body := fmt.Sprintf(`{"status": %q, "result_data": %s}`, tc.status, tc.resultData)
			if err := json.Unmarshal([]byte(body), &row); err != nil {
				t.Fatalf("fixture row %q: %v", body, err)
			}
			done, err := pollOutcome(row)
			if tc.wantReason == "" && !tc.wantQueue {
				// success or keep-polling
				if done != tc.wantDone || err != nil {
					t.Fatalf("done=%v err=%v, want done=%v err=nil", done, err, tc.wantDone)
				}
				return
			}
			if done {
				t.Fatalf("done must be false on a verdict, err=%v", err)
			}
			if err == nil {
				t.Fatal("want verdict error")
			}
			if IsQueue(err) != tc.wantQueue {
				t.Fatalf("IsQueue = %v, want %v (%v)", IsQueue(err), tc.wantQueue, err)
			}
			if got := ReasonFor(err); !strings.Contains(got, tc.wantReason) {
				t.Errorf("ReasonFor = %q, want substring %q", got, tc.wantReason)
			}
			if tc.wantLog != "" && !strings.Contains(err.Error(), tc.wantLog) {
				t.Errorf("log %q should contain %q", err.Error(), tc.wantLog)
			}
		})
	}
}

// TestShortTask pins the log redaction of the task id.
func TestShortTask(t *testing.T) {
	tests := []struct{ in, want string }{
		{"550e8400-e29b-41d4-a716-446655440000", "550e8400"},
		{"exactly8", "exactly8"},
		{"short", "short"},
		{"", ""},
		{"123456789", "12345678"},
	}
	for _, tc := range tests {
		if got := shortTask(tc.in); got != tc.want {
			t.Errorf("shortTask(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestSanitizeLog: one line, capped — nothing else.
func TestSanitizeLog(t *testing.T) {
	long := strings.Repeat("x", 201)
	tests := []struct {
		name, in, want string
	}{
		{"empty", "", ""},
		{"single line kept verbatim", "boom", "boom"},
		{"newlines collapse", "a\nb\nc", "a b c"},
		{"exactly at cap untouched", strings.Repeat("y", 200), strings.Repeat("y", 200)},
		{"over cap truncated with ellipsis", long, strings.Repeat("x", 200) + "…"},
		{"rune cap, not byte cap", strings.Repeat("日", 250), strings.Repeat("日", 200) + "…"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := sanitizeLog(tc.in); got != tc.want {
				t.Errorf("sanitizeLog(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// The 200 cap must never split a rune (issue #47): a 3-byte rune
// straddling byte 200 used to emit invalid UTF-8 into the log line.
func TestSanitizeLogKeepsRunesWhole(t *testing.T) {
	straddle := strings.Repeat("日", 67) + strings.Repeat("x", 10) // 211 bytes, 77 runes
	got := sanitizeLog(straddle)
	if got != straddle {
		t.Errorf("under-cap string changed: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Error("output must be valid UTF-8")
	}
}

// TestLooksTransient: the deliberately small allow-list; everything unknown
// fails closed to terminal.
func TestLooksTransient(t *testing.T) {
	tests := []struct {
		msg  string
		want bool
	}{
		{"CacheError: resource temporarily locked", true},
		{"please TRY AGAIN later", true},
		{"retry later", true},
		{"resource busy", true},
		{"file is in use by another task", true},
		{"could not acquire lock", true},
		{"no such file or directory: /tmp/consume/x.pdf", true},
		{"PDF is broken", false},
		{"unsupported mime type", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := looksTransient(tc.msg); got != tc.want {
			t.Errorf("looksTransient(%q) = %v, want %v", tc.msg, got, tc.want)
		}
	}
}
