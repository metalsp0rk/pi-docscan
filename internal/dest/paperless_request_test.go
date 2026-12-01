package dest

// Wire-level request-construction tests for the paperless destination
// (issue #18, spec § Code shape → Tests: "Assert the multipart field names,
// the Token header, the version header, and the trailing slash"). These
// parse the raw multipart body from the wire (not Go's re-serialization via
// ParseMultipartForm) so part order, per-part headers, exact field names,
// and Content-Length are pinned.

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// rawPart is one part of a captured multipart body.
type rawPart struct {
	Name     string // form field name
	FileName string // filename for file parts ("" for plain fields)
	FileCT   string // per-part Content-Type
	Body     string // exact bytes on the wire
}

type rawCall struct {
	Method        string
	Path          string
	Query         string
	Header        http.Header
	ContentLength int64
	Body          string
	Parts         []rawPart // wire order, POST multipart only
}

// rawRecorder captures every request byte-for-byte and answers via respond.
type rawRecorder struct {
	respond func(w http.ResponseWriter, call rawCall)

	mu    sync.Mutex
	calls []rawCall
}

func (rr *rawRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "read body", http.StatusInternalServerError)
		return
	}
	call := rawCall{
		Method:        r.Method,
		Path:          r.URL.Path,
		Query:         r.URL.RawQuery,
		Header:        r.Header.Clone(),
		ContentLength: r.ContentLength,
		Body:          string(raw),
	}
	if mt, params, perr := mime.ParseMediaType(r.Header.Get("Content-Type")); perr == nil && mt == "multipart/form-data" {
		mr := multipart.NewReader(bytes.NewReader(raw), params["boundary"])
		for {
			p, perr := mr.NextPart()
			if perr != nil {
				break
			}
			body, _ := io.ReadAll(p)
			call.Parts = append(call.Parts, rawPart{
				Name:     p.FormName(),
				FileName: p.FileName(),
				FileCT:   p.Header.Get("Content-Type"),
				Body:     string(body),
			})
			_ = p.Close()
		}
	}
	rr.mu.Lock()
	rr.calls = append(rr.calls, call)
	rr.mu.Unlock()
	if rr.respond != nil {
		rr.respond(w, call)
		return
	}
	w.WriteHeader(http.StatusInternalServerError)
}

func (rr *rawRecorder) all() []rawCall {
	rr.mu.Lock()
	defer rr.mu.Unlock()
	return append([]rawCall(nil), rr.calls...)
}

// gotNameList renders part names for failure messages.
func gotNameList(parts []rawPart) []string {
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = p.Name
	}
	return out
}

// newRawRecorderTest wires a PaperlessDelivery with every metadata field set
// to a raw-recording server.
func newRawRecorderTest(t *testing.T, respond func(http.ResponseWriter, rawCall)) (*PaperlessDelivery, *rawRecorder, string) {
	t.Helper()
	t.Setenv(PaperlessTokenEnv, "wire-token")
	rr := &rawRecorder{respond: respond}
	srv := httptest.NewServer(rr)
	t.Cleanup(srv.Close)
	tmpl, err := ParseTemplate(TemplateTitle, "{date} {profile}")
	if err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(t.TempDir(), "document.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.4 test bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	corr, dtype, storage := 3, 2, 7
	asn := uint32(15)
	fields := `{"7":"v","8":null}`
	d := &PaperlessDelivery{
		BaseURL:             srv.URL,
		Template:            tmpl,
		Ctx:                 testContext("Letter"),
		Tags:                []int{4, 9},
		Correspondent:       &corr,
		DocumentType:        &dtype,
		StoragePath:         &storage,
		ArchiveSerialNumber: &asn,
		CustomFields:        &fields,
		PollInterval:        10 * time.Millisecond,
		PollTimeout:         2 * time.Second,
	}
	return d, rr, pdf
}

// TestPaperlessMultipartWireExactness pins the complete multipart body: the
// exact field-name list in wire order, per-part content types, the file
// bytes, Content-Length, and the two mandatory headers on both requests.
func TestPaperlessMultipartWireExactness(t *testing.T) {
	d, rr, pdf := newRawRecorderTest(t, func(w http.ResponseWriter, call rawCall) {
		if call.Method == http.MethodPost {
			_, _ = w.Write(paperlessFixture(t, "post_task_id.json"))
			return
		}
		_, _ = w.Write(paperlessFixture(t, "task_success.json"))
	})
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatalf("SendPaperless: %v", err)
	}
	calls := rr.all()
	if len(calls) != 2 {
		t.Fatalf("calls = %d, want exactly post + one poll: %+v", len(calls), calls)
	}
	post, poll := calls[0], calls[1]

	// Endpoints.
	if post.Method != http.MethodPost || post.Path != "/api/documents/post_document/" {
		t.Errorf("post endpoint = %s %s", post.Method, post.Path)
	}

	// Mandatory headers on every request (spec: literally "Token", never
	// Bearer; Accept pins API version 10).
	for _, call := range calls {
		if got := call.Header.Get("Authorization"); got != "Token wire-token" {
			t.Errorf("%s: Authorization = %q, want %q", call.Method, got, "Token wire-token")
		}
		if got := call.Header.Get("Accept"); got != apiAccept {
			t.Errorf("%s: Accept = %q, want %q", call.Method, got, apiAccept)
		}
	}

	// Body content type and size.
	mt, params, err := mime.ParseMediaType(post.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" || params["boundary"] == "" {
		t.Fatalf("post Content-Type = %q (err %v), want multipart/form-data with boundary", post.Header.Get("Content-Type"), err)
	}
	if post.ContentLength <= 0 || post.ContentLength != int64(len(post.Body)) {
		t.Errorf("Content-Length = %d, body len = %d (must match)", post.ContentLength, len(post.Body))
	}

	// Exact field-name list in code order: writeMetaParts then the file.
	wantNames := []string{
		"title", "created", "correspondent", "document_type", "storage_path",
		"tags", "tags", "archive_serial_number", "custom_fields", "document",
	}
	if len(post.Parts) != len(wantNames) {
		t.Fatalf("part count = %d (%v), want %d — body did not parse as multipart",
			len(post.Parts), gotNameList(post.Parts), len(wantNames))
	}
	gotNames := make([]string, len(post.Parts))
	for i, p := range post.Parts {
		gotNames[i] = p.Name
	}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Errorf("field names in order = %v,\n want %v", gotNames, wantNames)
	}

	// Values as they crossed the wire.
	byName := map[string][]string{}
	for _, p := range post.Parts {
		byName[p.Name] = append(byName[p.Name], p.Body)
	}
	check := func(name, want string) {
		t.Helper()
		v := byName[name]
		if len(v) != 1 || v[0] != want {
			t.Errorf("part %s = %v, want exactly [%q]", name, v, want)
		}
	}
	check("title", "2026-12-01 Letter")
	// paperless keeps the date and drops the time: the context carries
	// 09:07:05 and only the date may reach the wire.
	check("created", "2026-12-01")
	check("correspondent", "3")
	check("document_type", "2")
	check("storage_path", "7")
	check("archive_serial_number", "15")
	check("custom_fields", `{"7":"v","8":null}`)
	if tags := byName["tags"]; !reflect.DeepEqual(tags, []string{"4", "9"}) {
		t.Errorf("tags = %v, want two repeated parts [4 9]", tags)
	}
	if _, bad := byName["from_webui"]; bad {
		t.Error("from_webui must never be sent")
	}

	// The document part is last, named document, typed as PDF, with the
	// exact bytes.
	last := post.Parts[len(post.Parts)-1]
	if last.Name != "document" {
		t.Fatalf("last part name = %q, want document", last.Name)
	}
	if want := "2026-12-01-090705-Letter-550e8400.pdf"; last.FileName != want {
		t.Errorf("file filename = %q, want %q", last.FileName, want)
	}
	if last.FileCT != "application/pdf" {
		t.Errorf("file part Content-Type = %q, want application/pdf", last.FileCT)
	}
	if last.Body != "%PDF-1.4 test bytes" {
		t.Errorf("file bytes = %q, want the exact spool contents", last.Body)
	}

	// Poll: GET, exact path, task id in the query, both mandatory headers
	// (checked above).
	if poll.Method != http.MethodGet || poll.Path != "/api/tasks/" {
		t.Errorf("poll endpoint = %s %s", poll.Method, poll.Path)
	}
	if want := "task_id=550e8400-e29b-41d4-a716-446655440000"; poll.Query != want {
		t.Errorf("poll query = %q, want %q", poll.Query, want)
	}
}

// TestPaperlessBasePathJoin asserts the two endpoints are appended verbatim
// to a base URL that carries a path prefix. base_url must not carry a
// trailing slash — config rejects that at load time (see
// internal/config/config_reject_dest_paperless_test.go "base_url trailing
// slash"), so dest is verified against the joined, double-slash-free form.
func TestPaperlessBasePathJoin(t *testing.T) {
	d, rr, pdf := newRawRecorderTest(t, func(w http.ResponseWriter, call rawCall) {
		if call.Method == http.MethodPost {
			_, _ = w.Write(paperlessFixture(t, "post_task_id.json"))
			return
		}
		_, _ = w.Write(paperlessFixture(t, "task_success.json"))
	})
	srvBase := strings.TrimSuffix(d.BaseURL, "/")
	d.BaseURL = srvBase + "/paperless"
	if _, err := SendPaperless(context.Background(), *d, pdf, ""); err != nil {
		t.Fatalf("SendPaperless: %v", err)
	}
	calls := rr.all()
	if len(calls) < 2 {
		t.Fatalf("want post + poll, got %d calls", len(calls))
	}
	if got := calls[0].Path; got != "/paperless/api/documents/post_document/" {
		t.Errorf("post path = %q, want %q", got, "/paperless/api/documents/post_document/")
	}
	if got := calls[1].Path; got != "/paperless/api/tasks/" {
		t.Errorf("poll path = %q, want %q", got, "/paperless/api/tasks/")
	}
	for _, call := range calls {
		if strings.Contains(call.Path, "//") {
			t.Errorf("path %q contains a doubled slash", call.Path)
		}
	}
}

// TestPaperlessMissingPDFNeverLeavesARequest: the spool is local; a missing
// PDF fails the job without touching the network.
func TestPaperlessMissingPDFNeverLeavesARequest(t *testing.T) {
	d, rr, _ := newRawRecorderTest(t, nil)
	missing := filepath.Join(t.TempDir(), "gone.pdf")
	taskID, err := d.Post(context.Background(), missing)
	if err == nil {
		t.Fatal("want terminal error for missing spool PDF")
	}
	if taskID != "" {
		t.Errorf("taskID = %q, want empty", taskID)
	}
	if IsQueue(err) {
		t.Errorf("missing local file must be terminal, got queue: %v", err)
	}
	if got := ReasonFor(err); got != sentenceRefusedFile {
		t.Errorf("ReasonFor = %q, want %q", got, sentenceRefusedFile)
	}
	// The wrapper names the base name; the OS cause may still carry the
	// full path (log only — the panel sees ReasonFor, asserted above).
	if !strings.Contains(err.Error(), "read gone.pdf:") {
		t.Errorf("log message should name the file, got %q", err.Error())
	}
	if len(rr.all()) != 0 {
		t.Fatal("no request may leave for a missing local PDF")
	}
}

// TestPaperlessMalformedBaseURLFailsLocally: a base URL that cannot even be
// parsed fails closed as terminal, before any connection attempt.
func TestPaperlessMalformedBaseURLFailsLocally(t *testing.T) {
	tmpl, err := ParseTemplate(TemplateTitle, "{date} {profile}")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(PaperlessTokenEnv, "tok")
	d := PaperlessDelivery{
		// A control character is unconditionally invalid in a URL.
		BaseURL:  "http://exa\nmple.invalid",
		Template: tmpl,
		Ctx:      testContext("Letter"),
	}
	pdf := filepath.Join(t.TempDir(), "d.pdf")
	if err := os.WriteFile(pdf, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Post(context.Background(), pdf); err == nil {
		t.Fatal("Post: want error for malformed base URL")
	} else if IsQueue(err) {
		t.Errorf("Post must be terminal, got queue: %v", err)
	} else if got := ReasonFor(err); got != sentenceUnexpectedReply {
		t.Errorf("Post ReasonFor = %q, want %q", got, sentenceUnexpectedReply)
	}
	if _, err := d.pollOnce(context.Background(), "t1"); err == nil {
		t.Fatal("pollOnce: want error for malformed base URL")
	} else if IsQueue(err) {
		t.Errorf("pollOnce must be terminal, got queue: %v", err)
	}
}
