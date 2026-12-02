package dest

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PaperlessTokenEnv is the environment variable holding the API token
// (spec § Destinations → paperless). The operator creates it in the
// paperless profile UI; it is never in the config file and never logged.
const PaperlessTokenEnv = "DOCSCAN_PAPERLESS_TOKEN"

// apiAccept pins API version 10 on every request (spec § Destinations →
// paperless: design target paperless-ngx 3.5.1, API version 10; any other
// version answers 406).
const apiAccept = "application/json; version=10"

// Operator sentences from spec § Errors the person sees.
const (
	sentencePaperlessRefused  = "Paperless refused this document."
	sentencePaperlessAuth     = "Not allowed to send to Paperless."
	sentencePaperlessDup      = "Already in Paperless."
	sentenceQueued            = "Saved on this device. It will send when it can."
	sentenceStoppedConsume    = "Paperless stopped consuming the file."
	sentenceUnexpectedReply   = "Paperless answered in a way we did not expect."
	sentenceRefusedFile       = "The server refused the file."
	sentenceTokenUnconfigured = "The Paperless token is not set on this device."
	sentenceStillProcessing   = "Paperless is still working on the document."
)

// Defaults for Poll. Zero-valued delivery fields select these.
const (
	defaultPollInterval = 2 * time.Second
	defaultPollTimeout  = 90 * time.Second
)

// PaperlessDelivery is one paperless-ngx upload target (spec § Destinations
// → paperless). Uploads use the HTTP API, never consume-directory drops:
// only the API path carries title, tags, and correspondent. The token is
// read from PaperlessTokenEnv at request time; it is never stored on this
// struct, never logged, and POST /api/token/ is never called (rate-limited
// and fails closed under MFA — the token already exists or the job fails
// with 401).
type PaperlessDelivery struct {
	BaseURL  string // no trailing slash (validated by config)
	Template Template
	Ctx      Context

	Tags                []int
	Correspondent       *int
	DocumentType        *int
	StoragePath         *int
	ArchiveSerialNumber *uint32
	CustomFields        *string // raw JSON text, already validated by config

	// TLSInsecure is for a lab with a private certificate; config logs the
	// startup warning (config.CheckPaperlessTLS). Certificates are verified
	// by default.
	TLSInsecure bool

	// HTTP overrides the default client (tests). TLS policy is applied to
	// the default client only.
	HTTP *http.Client

	// PollInterval/PollTimeout tune Poll; zero selects the defaults.
	PollInterval time.Duration
	PollTimeout  time.Duration
}

func (d PaperlessDelivery) client() *http.Client {
	if d.HTTP != nil {
		return d.HTTP
	}
	transport := &http.Transport{}
	if d.TLSInsecure {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // #nosec G402 -- explicit lab opt-in, warned at startup
	}
	return &http.Client{Transport: transport}
}

// newRequest builds a request carrying the two mandatory headers on every
// call (spec § Destinations → paperless): Accept version pin and
// "Token <token>" — literally Token, not Bearer. No cookie, no CSRF.
func (d PaperlessDelivery) newRequest(ctx context.Context, method, url string, body io.Reader, contentLength int64) (*http.Request, error) {
	token := os.Getenv(PaperlessTokenEnv)
	if token == "" {
		return nil, newTerminal(sentenceTokenUnconfigured, errors.New("environment variable "+PaperlessTokenEnv+" is not set"))
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, newTerminal(sentenceUnexpectedReply, err)
	}
	req.Header.Set("Accept", apiAccept)
	req.Header.Set("Authorization", "Token "+token)
	if body != nil {
		req.ContentLength = contentLength
	}
	return req, nil
}

// Post uploads the PDF and returns the consume task UUID. HTTP 200 means
// the task was QUEUED, not that a document exists — callers must Poll.
// The returned task id must be stored on the job before anything else; a
// retry that already has a task id polls and never posts again (spec:
// posting again is how a lost response becomes a duplicate document).
func (d PaperlessDelivery) Post(ctx context.Context, pdfPath string) (string, error) {
	title, err := RenderTitle(d.Template, d.Ctx)
	if err != nil {
		return "", newTerminal(sentenceUnexpectedReply, err)
	}
	name, err := Filename(d.Ctx)
	if err != nil {
		return "", newTerminal(sentenceUnexpectedReply, err)
	}

	data, err := os.ReadFile(pdfPath)
	if err != nil {
		// The spool is local; a missing PDF is a broken job, not a
		// transient destination failure.
		return "", newTerminal(sentenceRefusedFile, fmt.Errorf("read %s: %w", filepath.Base(pdfPath), err))
	}

	body := &bytes.Buffer{}
	mw := multipart.NewWriter(body)
	if err := writeMetaParts(mw, d, title); err != nil {
		return "", newTerminal(sentenceUnexpectedReply, err)
	}
	if err := writeFilePart(mw, name, data); err != nil {
		return "", newTerminal(sentenceUnexpectedReply, err)
	}
	if err := mw.Close(); err != nil {
		return "", newTerminal(sentenceUnexpectedReply, err)
	}

	req, err := d.newRequest(ctx, http.MethodPost, d.BaseURL+"/api/documents/post_document/", body, int64(body.Len()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := d.client().Do(req)
	if err != nil {
		return "", classifyTransport(err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		var taskID string
		if err := json.NewDecoder(resp.Body).Decode(&taskID); err != nil || taskID == "" {
			// Body must be a bare JSON string UUID, not an object.
			return "", newTerminal(sentenceUnexpectedReply, fmt.Errorf("post_document: bad success body: %w", err))
		}
		return taskID, nil
	case resp.StatusCode == http.StatusBadRequest:
		return "", newTerminal(sentencePaperlessRefused, fmt.Errorf("post_document: HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		// 403 may be plain text ("Insufficient permissions"); we log the
		// status only — never a body that could echo something odd.
		return "", newTerminal(sentencePaperlessAuth, fmt.Errorf("post_document: HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusNotAcceptable, resp.StatusCode == http.StatusUnsupportedMediaType:
		// 406/415 mean WE sent the wrong version or a non-multipart body:
		// our bug, never a retry.
		return "", newTerminal(sentencePaperlessRefused, fmt.Errorf("post_document: HTTP %d (client bug: version or content type)", resp.StatusCode))
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		// A reverse proxy in front of paperless imposed a body size
		// limit (spec): fail, do not retry in a loop.
		return "", newTerminal(sentenceRefusedFile, fmt.Errorf("post_document: HTTP %d", resp.StatusCode))
	case resp.StatusCode == http.StatusTooManyRequests:
		// Throttling is documented only for /api/token/, which we never
		// call. Anywhere else is unexpected; when unsure, do not retry.
		return "", newTerminal(sentencePaperlessRefused, fmt.Errorf("post_document: HTTP %d", resp.StatusCode))
	case resp.StatusCode >= 500:
		// 5xx is retryable per the spec table.
		return "", &QueueError{Reason: sentenceQueued, Err: fmt.Errorf("post_document: HTTP %d", resp.StatusCode)}
	default:
		return "", newTerminal(sentencePaperlessRefused, fmt.Errorf("post_document: unexpected HTTP %d", resp.StatusCode))
	}
}

func writeMetaParts(mw *multipart.Writer, d PaperlessDelivery, title string) error {
	if err := mw.WriteField("title", title); err != nil {
		return err
	}
	// paperless keeps the date and drops the time (spec table).
	if err := mw.WriteField("created", d.Ctx.When.Format("2006-01-02")); err != nil {
		return err
	}
	if d.Correspondent != nil {
		if err := mw.WriteField("correspondent", strconv.Itoa(*d.Correspondent)); err != nil {
			return err
		}
	}
	if d.DocumentType != nil {
		if err := mw.WriteField("document_type", strconv.Itoa(*d.DocumentType)); err != nil {
			return err
		}
	}
	if d.StoragePath != nil {
		if err := mw.WriteField("storage_path", strconv.Itoa(*d.StoragePath)); err != nil {
			return err
		}
	}
	// tags: repeated part, one integer id each — not JSON, not CSV.
	for _, tag := range d.Tags {
		if err := mw.WriteField("tags", strconv.Itoa(tag)); err != nil {
			return err
		}
	}
	if d.ArchiveSerialNumber != nil {
		// 0..4294967295 was bounds-checked by config. Uniqueness is
		// paperless's problem later, not a reason to block the scan.
		if err := mw.WriteField("archive_serial_number", strconv.FormatUint(uint64(*d.ArchiveSerialNumber), 10)); err != nil {
			return err
		}
	}
	if d.CustomFields != nil {
		// Exactly one part, JSON text; config validated the shape.
		if err := mw.WriteField("custom_fields", *d.CustomFields); err != nil {
			return err
		}
	}
	return nil
	// from_webui is deliberately never sent (spec: an appliance must omit it).
}

func writeFilePart(mw *multipart.Writer, filename string, data []byte) error {
	part, err := createFormFile(mw, "document", filename)
	if err != nil {
		return err
	}
	_, err = part.Write(data)
	return err
}

// createFormFile is http.Request's helper without the filepath.Base
// surprise: Filename(ctx) is already a single sanitized segment, and the
// wire must carry it exactly.
func createFormFile(w *multipart.Writer, fieldname, filename string) (io.Writer, error) {
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition",
		fmt.Sprintf(`form-data; name=%s; filename=%s`,
			escapeQuotes(fieldname), escapeQuotes(filename)))
	h.Set("Content-Type", "application/pdf")
	return w.CreatePart(h)
}

var quoteEscaper = strings.NewReplacer("\\", "\\\\", `"`, "\\\"")

func escapeQuotes(s string) string { return quoteEscaper.Replace(s) }

// taskView is the slice of the v10 task object Poll reads. v9 uppercase
// statuses never appear because every request pins version 10.
type taskView struct {
	Status     string `json:"status"`
	ResultData *struct {
		DocumentID   *int   `json:"document_id"`
		Reason       string `json:"reason"`
		DuplicateOf  *int   `json:"duplicate_of"`
		ErrorMessage string `json:"error_message"`
	} `json:"result_data"`
}

type tasksResponse struct {
	Count   int        `json:"count"`
	Results []taskView `json:"results"`
}

// Poll waits for the consume task to reach a final state.
//   - success + result_data.document_id  → nil (uploaded).
//   - success + reason only              → terminal: consumption stopped,
//     never auto-retried.
//   - failure + duplicate_of             → terminal "Already in Paperless."
//   - other failure/revoked              → retry ONLY when the message
//     looks transient; when unsure, terminal (a duplicate document is
//     worse than a job that waits for the person).
//   - pending/started until the poll timeout → queued: the task exists and
//     a later attempt keeps polling; it never re-posts.
func (d PaperlessDelivery) Poll(ctx context.Context, taskID string) error {
	interval := d.PollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	timeout := d.PollTimeout
	if timeout <= 0 {
		timeout = defaultPollTimeout
	}
	deadline := time.Now().Add(timeout)
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return newTerminal("send cancelled", ctx.Err())
		case <-timer.C:
		}
		outcome, err := d.pollOnce(ctx, taskID)
		if err != nil {
			return err // already classified terminal/queue
		}
		if outcome {
			return nil
		}
		if time.Now().After(deadline) {
			return &QueueError{Reason: sentenceStillProcessing, Err: fmt.Errorf("task %s not finished within %s", shortTask(taskID), timeout)}
		}
		timer.Reset(interval)
	}
}

func shortTask(taskID string) string {
	if len(taskID) > 8 {
		return taskID[:8]
	}
	return taskID
}

// pollOnce returns done=true when polling must continue (pending/started/
// not-yet-visible) is false and err nil only for a confirmed upload.
func (d PaperlessDelivery) pollOnce(ctx context.Context, taskID string) (bool, error) {
	url := d.BaseURL + "/api/tasks/?task_id=" + taskID
	req, err := d.newRequest(ctx, http.MethodGet, url, nil, 0)
	if err != nil {
		return false, err
	}
	resp, err := d.client().Do(req)
	if err != nil {
		return false, classifyTransport(err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusOK:
		var body tasksResponse
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return false, newTerminal(sentenceUnexpectedReply, fmt.Errorf("tasks: %w", err))
		}
		if body.Count == 0 || len(body.Results) == 0 {
			// A miss is a 200 with count 0; the row appears when the
			// task is published. Keep polling until the deadline.
			return false, nil
		}
		return pollOutcome(body.Results[0])
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return false, newTerminal(sentencePaperlessAuth, fmt.Errorf("tasks: HTTP %d (does the token user have documents.view_paperlesstask?)", resp.StatusCode))
	case resp.StatusCode == http.StatusNotAcceptable:
		return false, newTerminal(sentenceUnexpectedReply, fmt.Errorf("tasks: HTTP 406 (client bug: version)"))
	case resp.StatusCode >= 500:
		return false, &QueueError{Reason: sentenceQueued, Err: fmt.Errorf("tasks: HTTP %d", resp.StatusCode)}
	default:
		return false, newTerminal(sentenceUnexpectedReply, fmt.Errorf("tasks: unexpected HTTP %d", resp.StatusCode))
	}
}

// pollOutcome applies the spec § Destinations → paperless decision table to
// one terminal task row.
func pollOutcome(task taskView) (bool, error) {
	switch strings.ToLower(task.Status) {
	case "success":
		if task.ResultData != nil && task.ResultData.DocumentID != nil && *task.ResultData.DocumentID > 0 {
			return true, nil // uploaded
		}
		// success with only reason (or nothing): the file was NOT
		// consumed. Tell the person; never retry automatically.
		return false, newTerminal(sentenceStoppedConsume, fmt.Errorf("consume stopped without a document"))
	case "failure":
		if task.ResultData != nil && task.ResultData.DuplicateOf != nil {
			return false, newTerminal(sentencePaperlessDup, fmt.Errorf("duplicate of document %d", *task.ResultData.DuplicateOf))
		}
		msg := ""
		if task.ResultData != nil {
			msg = task.ResultData.ErrorMessage
		}
		if looksTransient(msg) {
			return false, &QueueError{Reason: sentenceQueued, Err: fmt.Errorf("consumer failure (transient): %s", sanitizeLog(msg))}
		}
		return false, newTerminal(sentencePaperlessRefused, fmt.Errorf("consumer failure: %s", sanitizeLog(msg)))
	case "revoked":
		// Revocation is deliberate; retrying fights the operator.
		return false, newTerminal(sentencePaperlessRefused, errors.New("task revoked"))
	default:
		return false, nil // pending, started, or unknown shape: keep polling
	}
}

// looksTransient is the deliberately small allow-list for retrying a
// consumer failure. Everything unknown is terminal (spec: when unsure, do
// not retry).
func looksTransient(message string) bool {
	m := strings.ToLower(message)
	for _, hint := range []string{
		"temporarily", "try again", "retry later", "resource busy",
		"file is in use", "lock", "no such file or directory: /tmp",
	} {
		if strings.Contains(m, hint) {
			return true
		}
	}
	return false
}

// sanitizeLog bounds operator-log noise from server messages: one line,
// capped. The full server message never reaches the panel — only the
// fixed sentences do.
func sanitizeLog(msg string) string {
	msg = strings.ReplaceAll(msg, "\n", " ")
	// The cap counts RUNES: byte-slicing at 200 can split a multi-byte
	// rune and emit invalid UTF-8 into the log (issue #47).
	if r := []rune(msg); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return msg
}

// classifyTransport maps client-level failures (spec § Destinations →
// paperless): network timeout, connection reset, and 5xx-equivalent
// unreachability are retryable ⇒ queue; cancellation propagates as a
// distinct terminal for the worker; unknown errors fail closed.
// classifyTransport maps client-level failures to the two verdicts. The
// net/http error tree is full of *url.Error wrappers satisfying net.Error,
// so "looks like a net.Error" is NOT the test — only the conditions the
// spec makes retryable (timeout, connection reset/refused, host/network
// down, unresolvable host — § Startup checks: jobs queue when the
// destination host is unreachable) queue. Certificate problems are
// configuration trouble and terminal; anything unknown fails closed.
func classifyTransport(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return newTerminal("send cancelled", err)
	case isCertificateProblem(err):
		return newTerminal("The Paperless certificate could not be verified.", err)
	case isTimeout(err):
		return &QueueError{Reason: sentenceQueued, Err: err}
	case isNetworkGone(err):
		return &QueueError{Reason: sentenceQueued, Err: err}
	default:
		return newTerminal(sentenceUnexpectedReply, err) // fail closed: not a queue
	}
}

func isTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

func isNetworkGone(err error) bool {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true // name not resolvable now; the host may return
	}
	for _, e := range []syscall.Errno{syscall.ECONNREFUSED, syscall.EHOSTUNREACH,
		syscall.ENETUNREACH, syscall.ECONNRESET, syscall.ETIMEDOUT, syscall.ENETDOWN} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func isCertificateProblem(err error) bool {
	var (
		unknownAuth *x509.UnknownAuthorityError
		invalid     *x509.CertificateInvalidError
		hostname    *x509.HostnameError
	)
	return errors.As(err, &unknownAuth) || errors.As(err, &invalid) || errors.As(err, &hostname)
}

// SendPaperless runs a full delivery honoring the idempotency rule: when
// knownTaskID is non-empty the job already has a consume task — poll it,
// never post again. It returns the task id whenever one exists (even
// alongside a Poll error) so the caller can store it on the job.
//
// A worker that wants the strict "store before anything else" order should
// call Post, store the id with jobs.SetPaperlessTaskID, then call Poll;
// SendPaperless is the retry-path convenience that keeps that property
// (the id is known before Poll starts).
func SendPaperless(ctx context.Context, d PaperlessDelivery, pdfPath, knownTaskID string) (string, error) {
	taskID := knownTaskID
	if taskID == "" {
		var err error
		taskID, err = d.Post(ctx, pdfPath)
		if err != nil {
			return "", err
		}
	}
	if err := d.Poll(ctx, taskID); err != nil {
		return taskID, err
	}
	return taskID, nil
}
