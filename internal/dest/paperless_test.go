package dest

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
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Parts  map[string][]string // multipart values by field
	Files  map[string]string   // field → filename
}

type fakePaperless struct {
	mu       sync.Mutex
	requests []recordedRequest
	handler  func(w http.ResponseWriter, r *http.Request, rec recordedRequest)
}

func (f *fakePaperless) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := recordedRequest{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Header: r.Header.Clone()}
	if r.Method == http.MethodPost {
		if err := r.ParseMultipartForm(1 << 20); err == nil && r.MultipartForm != nil {
			rec.Parts = r.MultipartForm.Value
			rec.Files = map[string]string{}
			for name, files := range r.MultipartForm.File {
				if len(files) > 0 {
					rec.Files[name] = files[0].Filename
				}
			}
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, rec)
	f.mu.Unlock()
	f.handler(w, r, rec)
}

func (f *fakePaperless) count(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r.Method == method && r.Path == path {
			n++
		}
	}
	return n
}

func newPaperlessTest(t *testing.T, handler func(http.ResponseWriter, *http.Request, recordedRequest)) (*PaperlessDelivery, *fakePaperless, string) {
	t.Helper()
	t.Setenv(PaperlessTokenEnv, "test-token-never-log")
	fake := &fakePaperless{handler: handler}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	tmpl, err := ParseTemplate(TemplateTitle, "{date} {profile}")
	if err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(t.TempDir(), "document.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4 test bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &PaperlessDelivery{
		BaseURL:      srv.URL,
		Template:     tmpl,
		Ctx:          testContext("Letter"),
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  2 * time.Second,
	}
	return d, fake, pdf
}

func postOK(w http.ResponseWriter) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, `"550e8400-e29b-41d4-a716-446655440000"`)
}

func okTask(documentID int) func(http.ResponseWriter, *http.Request, recordedRequest) {
	return func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		body, _ := json.Marshal(map[string]any{"count": 1, "results": []map[string]any{{
			"status":      "success",
			"result_data": map[string]any{"document_id": documentID},
		}}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}
}

func TestPaperlessHeaders(t *testing.T) {
	d, fake, pdf := newPaperlessTest(t, okTask(7))
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.requests) < 2 {
		t.Fatalf("want post + poll, got %d requests", len(fake.requests))
	}
	for _, r := range fake.requests {
		if got := r.Header.Get("Accept"); got != "application/json; version=10" {
			t.Errorf("%s %s: Accept = %q", r.Method, r.Path, got)
		}
		if got := r.Header.Get("Authorization"); got != "Token test-token-never-log" {
			t.Errorf("%s %s: Authorization = %q (must be literal Token scheme)", r.Method, r.Path, got)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-CSRFToken") != "" {
			t.Errorf("%s %s: sent cookie/CSRF headers", r.Method, r.Path)
		}
		if r.Path == "/api/token/" {
			t.Error("called POST /api/token/ — forbidden")
		}
	}
}

func TestPaperlessMultipartShape(t *testing.T) {
	corr, dtype := 3, 2
	fields := `{"7":"v"}`
	asn := uint32(15)
	d, fake, pdf := newPaperlessTest(t, okTask(7))
	d.Tags = []int{4, 9}
	d.Correspondent = &corr
	d.DocumentType = &dtype
	d.ArchiveSerialNumber = &asn
	d.CustomFields = &fields
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var post *recordedRequest
	for i := range fake.requests {
		if fake.requests[i].Path == "/api/documents/post_document/" {
			post = &fake.requests[i]
		}
	}
	if post == nil {
		t.Fatal("no post_document request")
	}
	if post.Files["document"] == "" {
		t.Fatal("missing file part named document")
	}
	if want := "2026-12-01-090705-Letter-550e8400.pdf"; post.Files["document"] != want {
		t.Errorf("file part filename = %q, want %q", post.Files["document"], want)
	}
	v := post.Parts
	if got := v["title"]; len(got) != 1 || got[0] != "2026-12-01 Letter" {
		t.Errorf("title = %v", v["title"])
	}
	if got := v["created"]; len(got) != 1 || got[0] != "2026-12-01" {
		t.Errorf("created = %v (want local YYYY-MM-DD)", v["created"])
	}
	if got := v["tags"]; len(got) != 2 || got[0] != "4" || got[1] != "9" {
		t.Errorf("tags must be repeated per id, got %v", v["tags"])
	}
	if got := v["correspondent"]; len(got) != 1 || got[0] != "3" {
		t.Errorf("correspondent = %v", v["correspondent"])
	}
	if got := v["document_type"]; len(got) != 1 || got[0] != "2" {
		t.Errorf("document_type = %v", v["document_type"])
	}
	if got := v["archive_serial_number"]; len(got) != 1 || got[0] != "15" {
		t.Errorf("asn = %v", v["archive_serial_number"])
	}
	if got := v["custom_fields"]; len(got) != 1 || got[0] != `{"7":"v"}` {
		t.Errorf("custom_fields = %v (want one JSON part)", v["custom_fields"])
	}
	if _, bad := v["from_webui"]; bad {
		t.Error("from_webui must never be sent")
	}
	if _, bad := v["storage_path"]; bad {
		t.Errorf("unset storage_path must be omitted, got %v", v["storage_path"])
	}
}

func TestPaperlessOptionalPartsOmitted(t *testing.T) {
	d, fake, pdf := newPaperlessTest(t, okTask(7))
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	v := fake.requests[0].Parts
	for _, key := range []string{"tags", "correspondent", "document_type", "storage_path", "archive_serial_number", "custom_fields", "from_webui"} {
		if _, bad := v[key]; bad {
			t.Errorf("unset %s sent", key)
		}
	}
}

func TestPaperlessStatusTable(t *testing.T) {
	tests := []struct {
		status  int
		body    string
		wantQ   bool
		wantSub string
	}{
		{http.StatusBadRequest, `{"document":["bad"]}`, false, sentencePaperlessRefused},
		{http.StatusUnauthorized, `{"detail":"Invalid token."}`, false, sentencePaperlessAuth},
		{http.StatusForbidden, "Insufficient permissions", false, sentencePaperlessAuth},
		{http.StatusNotAcceptable, "", false, sentencePaperlessRefused},
		{http.StatusUnsupportedMediaType, "", false, sentencePaperlessRefused},
		{http.StatusRequestEntityTooLarge, "<html>too big</html>", false, sentenceRefusedFile},
		{http.StatusTooManyRequests, "", false, sentencePaperlessRefused},
		{http.StatusBadGateway, "", true, sentenceQueued},
		{http.StatusInternalServerError, "", true, sentenceQueued},
		{http.StatusTeapot, "", false, sentencePaperlessRefused},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := SendPaperless(context.Background(), *d, pdf, "")
			if err == nil {
				t.Fatal("want error")
			}
			if IsQueue(err) != tc.wantQ {
				t.Fatalf("IsQueue = %v, want %v (err %v)", IsQueue(err), tc.wantQ, err)
			}
			if got := ReasonFor(err); !strings.Contains(got, tc.wantSub) {
				t.Fatalf("ReasonFor = %q, want substring %q", got, tc.wantSub)
			}
			// The panel never sees response bodies.
			if strings.Contains(err.Error(), "<html>") {
				t.Fatal("response body leaked into error")
			}
		})
	}
}

func TestPaperlessSuccessBodyMustBeStringUUID(t *testing.T) {
	for _, body := range []string{`{"task_id":"x"}`, `""`, `123`, `not json`} {
		d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
			if rec.Path == "/api/documents/post_document/" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(body))
				return
			}
			t.Error("polled after a malformed post body")
		})
		taskID, err := SendPaperless(context.Background(), *d, pdf, "")
		if err == nil || taskID != "" {
			t.Fatalf("body %q: taskID=%q err=%v, want terminal error", body, taskID, err)
		}
		if IsQueue(err) {
			t.Fatalf("body %q: malformed reply must be terminal", body)
		}
	}
}

func TestPaperlessIdempotencyKnownTask(t *testing.T) {
	d, fake, pdf := newPaperlessTest(t, okTask(42))
	taskID, err := SendPaperless(context.Background(), *d, pdf, "existing-task-uuid")
	if err != nil {
		t.Fatal(err)
	}
	if taskID != "existing-task-uuid" {
		t.Fatalf("taskID = %q", taskID)
	}
	if n := fake.count(http.MethodPost, "/api/documents/post_document/"); n != 0 {
		t.Fatalf("retried job POSTED again (%d posts) — duplicate risk", n)
	}
	if n := fake.count(http.MethodGet, "/api/tasks/"); n == 0 {
		t.Fatal("did not poll")
	}
	if !strings.Contains(fake.requests[0].Query, "task_id=existing-task-uuid") {
		t.Fatalf("poll query = %q", fake.requests[0].Query)
	}
}

func TestPaperlessPollDecisionTable(t *testing.T) {
	tests := []struct {
		name       string
		status     string
		resultData string
		wantErr    string // "" = success; otherwise substring of ReasonFor
		wantQueue  bool
	}{
		{"uploaded", "success", `{"document_id": 5}`, "", false},
		{"stopped no doc", "success", `{"reason": "barcode waiting for side two"}`, sentenceStoppedConsume, false},
		{"success bare", "success", `null`, sentenceStoppedConsume, false},
		{"duplicate", "failure", `{"duplicate_of": 12, "error_message": "Not consuming: duplicate"}`, sentencePaperlessDup, false},
		{"transient failure", "failure", `{"error_message": "CacheError: resource temporarily locked"}`, sentenceQueued, true},
		{"hard failure", "failure", `{"error_type":"ConsumeFileError","error_message":"PDF is broken"}`, sentencePaperlessRefused, false},
		{"revoked", "revoked", `null`, sentencePaperlessRefused, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
				if rec.Path == "/api/documents/post_document/" {
					postOK(w)
					return
				}
				writeJSON(w, map[string]any{"count": 1, "results": []map[string]any{{
					"status": tc.status, "result_data": json.RawMessage(tc.resultData),
				}}})
			})
			_, err := SendPaperless(context.Background(), *d, pdf, "")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("want success, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("want error")
			}
			if IsQueue(err) != tc.wantQueue {
				t.Fatalf("IsQueue = %v, want %v (%v)", IsQueue(err), tc.wantQueue, err)
			}
			if got := ReasonFor(err); !strings.Contains(got, tc.wantErr) {
				t.Fatalf("ReasonFor = %q, want substring %q", got, tc.wantErr)
			}
		})
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func TestPaperlessPollPendingThenSuccess(t *testing.T) {
	var calls int
	var mu sync.Mutex
	d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		mu.Lock()
		calls++
		n := calls
		mu.Unlock()
		status, data := "pending", json.RawMessage("null")
		if n >= 3 {
			status, data = "success", json.RawMessage(`{"document_id": 9}`)
		}
		writeJSON(w, map[string]any{"count": 1, "results": []map[string]any{{"status": status, "result_data": data}}})
	})
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatalf("want eventual success: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls < 3 {
		t.Fatalf("poll calls = %d, want >= 3 (pending polls happened)", calls)
	}
}

func TestPaperlessPollEmptyResultsTimesOutToQueue(t *testing.T) {
	d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		writeJSON(w, map[string]any{"count": 0, "results": []any{}})
	})
	d.PollTimeout = 100 * time.Millisecond
	taskID, err := SendPaperless(context.Background(), *d, pdf, "")
	if err == nil {
		t.Fatal("want queue error on poll timeout")
	}
	if !IsQueue(err) {
		t.Fatalf("poll timeout must queue (never re-post): %v", err)
	}
	if taskID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("task id must be returned alongside the queue error, got %q", taskID)
	}
}

func TestPaperlessPollAuthNeedsViewPermission(t *testing.T) {
	d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("Insufficient permissions"))
	})
	taskID, err := SendPaperless(context.Background(), *d, pdf, "")
	if err == nil || IsQueue(err) {
		t.Fatalf("403 on poll must be terminal, taskID=%q err=%v", taskID, err)
	}
	if !strings.Contains(ReasonFor(err), sentencePaperlessAuth) {
		t.Fatalf("ReasonFor = %q", ReasonFor(err))
	}
	if !strings.Contains(err.Error(), "view_paperlesstask") {
		t.Fatal("log hint for the missing permission expected")
	}
}

func TestPaperlessMissingTokenFailsClosedLocally(t *testing.T) {
	t.Setenv(PaperlessTokenEnv, "")
	fake := &fakePaperless{handler: okTask(1)}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	tmpl, _ := ParseTemplate(TemplateTitle, "{date} {profile}")
	d := PaperlessDelivery{BaseURL: srv.URL, Template: tmpl, Ctx: testContext("Letter")}
	pdf := filepath.Join(t.TempDir(), "d.pdf")
	_ = os.WriteFile(pdf, []byte("x"), 0o600)
	if _, err := d.Post(context.Background(), pdf); err == nil {
		t.Fatal("want terminal error")
	} else if !strings.Contains(ReasonFor(err), "token") {
		t.Fatalf("ReasonFor = %q", ReasonFor(err))
	} else if !strings.Contains(err.Error(), PaperlessTokenEnv) {
		t.Fatal("error must name the environment variable")
	} else if strings.Contains(err.Error(), "test-token") {
		t.Fatal("must not echo token values")
	}
	if len(fake.requests) != 0 {
		t.Fatal("no request may leave without a token")
	}
}

func TestPaperlessUnreachableHostQueues(t *testing.T) {
	srv := httptest.NewServer(&fakePaperless{handler: okTask(1)})
	url := srv.URL
	srv.Close() // nothing is listening: connection refused
	tmpl, _ := ParseTemplate(TemplateTitle, "{date} {profile}")
	t.Setenv(PaperlessTokenEnv, "tok")
	d := PaperlessDelivery{BaseURL: url, Template: tmpl, Ctx: testContext("Letter")}
	pdf := filepath.Join(t.TempDir(), "d.pdf")
	_ = os.WriteFile(pdf, []byte("x"), 0o600)
	_, err := d.Post(context.Background(), pdf)
	if !IsQueue(err) {
		t.Fatalf("connection refused must queue, got %v", err)
	}
	if ReasonFor(err) != sentenceQueued {
		t.Fatalf("ReasonFor = %q", ReasonFor(err))
	}
}

func TestPaperlessContextCancelIsTerminalNotQueue(t *testing.T) {
	d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		writeJSON(w, map[string]any{"count": 1, "results": []map[string]any{{"status": "pending"}}})
	})
	ctx, cancel := context.WithCancel(context.Background())
	d.PollTimeout = time.Minute // the cancel wins the race
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	_, err := SendPaperless(ctx, *d, pdf, "")
	if err == nil {
		t.Fatal("want error after cancel")
	}
	if IsQueue(err) {
		t.Fatal("cancelled send must not classify as queue")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel must be unwrappable: %v", err)
	}
}

func TestPaperlessTLSServerVerifiesByDefault(t *testing.T) {
	tlsSrv := httptest.NewTLSServer(&fakePaperless{handler: okTask(1)})
	defer tlsSrv.Close()
	tmpl, _ := ParseTemplate(TemplateTitle, "{date} {profile}")
	t.Setenv(PaperlessTokenEnv, "tok")
	pdf := filepath.Join(t.TempDir(), "d.pdf")
	_ = os.WriteFile(pdf, []byte("x"), 0o600)

	d := PaperlessDelivery{BaseURL: tlsSrv.URL, Template: tmpl, Ctx: testContext("Letter")}
	if _, err := d.Post(context.Background(), pdf); err == nil {
		t.Fatal("unverified CA must fail by default (TLS verified)")
	} else if IsQueue(err) {
		t.Fatalf("a certificate failure is terminal config trouble, not a queue: %v", err)
	}
	// With the lab opt-in it works (config logs the startup warning).
	d.TLSInsecure = true
	if _, err := d.Post(context.Background(), pdf); err != nil {
		t.Fatalf("tls_insecure lab mode must connect: %v", err)
	}
}

func TestPaperlessSendReturnsTaskIDOnPollFailure(t *testing.T) {
	d, _, pdf := newPaperlessTest(t, func(w http.ResponseWriter, r *http.Request, rec recordedRequest) {
		if rec.Path == "/api/documents/post_document/" {
			postOK(w)
			return
		}
		writeJSON(w, map[string]any{"count": 1, "results": []map[string]any{{
			"status": "failure", "result_data": json.RawMessage(`{"error_message":"broken pdf"}`),
		}}})
	})
	taskID, err := SendPaperless(context.Background(), *d, pdf, "")
	if err == nil {
		t.Fatal("want error")
	}
	if taskID != "550e8400-e29b-41d4-a716-446655440000" {
		t.Fatalf("worker needs the task id even on failure, got %q", taskID)
	}
}
