package dest

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"
	"syscall"
	"testing"
	"time"
)

// --- fakes: the whole point of the sftpClient seam is that these tests
// never open a socket or run a server.

type fakeOp struct {
	kind string
	path string
}

// fakeFile records write and close into the owning client's op log so the
// order assertions cover the full MkdirAll→Create→write→Close→Rename chain.
type fakeFile struct {
	cl       *fakeClient
	path     string
	data     []byte
	failWith error
}

func (f *fakeFile) Write(p []byte) (int, error) {
	if f.cl != nil {
		f.cl.record("write", f.path)
	}
	if f.failWith != nil {
		return 0, f.failWith
	}
	f.data = append(f.data, p...)
	return len(p), nil
}

func (f *fakeFile) Close() error {
	if f.cl != nil {
		f.cl.record("close", f.path)
	}
	return nil
}

func (f *fakeFile) contents() string { return string(f.data) }

type fakeClient struct {
	ops        []fakeOp
	createPath string
	renames    [][2]string
	removes    []string
	remote     *fakeFile

	mkdirErr  error
	createErr error
	renameErr error
	removeErr error

	createFile *fakeFile // file handed back by Create; defaults to one that works
}

func (f *fakeClient) record(kind, p string) {
	f.ops = append(f.ops, fakeOp{kind: kind, path: p})
}

func (f *fakeClient) opsString() string {
	parts := make([]string, len(f.ops))
	for i, op := range f.ops {
		parts[i] = op.kind
	}
	return strings.Join(parts, ",")
}

func (f *fakeClient) MkdirAll(p string) error {
	f.record("mkdirall", p)
	return f.mkdirErr
}

func (f *fakeClient) Create(p string) (sftpWriteFile, error) {
	f.record("create", p)
	f.createPath = p
	if f.createErr != nil {
		return nil, f.createErr
	}
	if f.createFile == nil {
		f.createFile = &fakeFile{}
	}
	f.createFile.cl = f
	f.createFile.path = p
	f.remote = f.createFile
	return f.createFile, nil
}

func (f *fakeClient) Rename(oldPath, newPath string) error {
	f.record("rename", oldPath+" -> "+newPath)
	f.renames = append(f.renames, [2]string{oldPath, newPath})
	return f.renameErr
}

func (f *fakeClient) Remove(p string) error {
	f.record("remove", p)
	f.removes = append(f.removes, p)
	return f.removeErr
}

func (f *fakeClient) Close() error {
	f.record("close", "")
	return nil
}

// stubNetError implements net.Error with Timeout() == true, the shape the
// stdlib returns for "i/o timeout" without needing a real deadline.
type stubNetError struct{}

func (stubNetError) Error() string   { return "i/o timeout" }
func (stubNetError) Timeout() bool   { return true }
func (stubNetError) Temporary() bool { return true }

// terminalReason fails the test unless err is a dest terminal error and
// returns its operator-facing sentence.
func terminalReason(t *testing.T, err error) string {
	t.Helper()
	if IsQueue(err) {
		t.Fatalf("error must be terminal, got a queue verdict: %v", err)
	}
	var te *terminalError
	if !errors.As(err, &te) {
		t.Fatalf("error must be a dest terminal error, got %#v", err)
	}
	return te.Reason
}

// writeLocalPDF writes a fake PDF to a temp dir and returns its path. The
// bytes are irrelevant to uploadVia; content assertions compare against
// this string.
const pdfBody = "%PDF-1.4 fake scanned document\n"

func writeLocalPDF(t *testing.T) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "document.pdf")
	if err != nil {
		t.Fatalf("write local pdf: %v", err)
	}
	if _, err := f.WriteString(pdfBody); err != nil {
		t.Fatalf("write local pdf: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close local pdf: %v", err)
	}
	return f.Name()
}

const (
	testDir      = "/incoming/2026-12-01"
	testFinal    = "/incoming/2026-12-01/scan.pdf"
	testTempName = ".scan.pdf.tmp-ab12cd34"
)

// --- uploadVia: order, contents, cleanup

func TestUploadViaWritesTempThenRenames(t *testing.T) {
	local := writeLocalPDF(t)
	cl := &fakeClient{}
	if err := uploadVia(cl, testDir, testFinal, local, testTempName); err != nil {
		t.Fatalf("uploadVia = %v, want success", err)
	}
	if got, want := cl.opsString(), "mkdirall,create,write,close,rename"; got != want {
		t.Fatalf("op order = %q, want %q", got, want)
	}
	// MkdirAll targets the resolved directory, never the final file.
	if cl.ops[0].path != testDir {
		t.Fatalf("MkdirAll targeted %q, want %q", cl.ops[0].path, testDir)
	}
	// The only file ever Created is the temp: the final name appears in no
	// Create, only in the rename.
	if want := path.Join(testDir, testTempName); cl.createPath != want {
		t.Fatalf("Create targeted %q, want temp %q", cl.createPath, want)
	}
	if got := cl.remote.contents(); got != pdfBody {
		t.Fatalf("temp contents = %q, want the local bytes", got)
	}
	if len(cl.renames) != 1 || cl.renames[0][0] != path.Join(testDir, testTempName) || cl.renames[0][1] != testFinal {
		t.Fatalf("renames = %v, want exactly temp -> final", cl.renames)
	}
	if len(cl.removes) != 0 {
		t.Fatalf("success must not Remove anything, ops: %s", cl.opsString())
	}
}

func TestUploadViaMkdirFailureCreatesNothing(t *testing.T) {
	cl := &fakeClient{mkdirErr: errors.New("sftp: permission denied")}
	err := uploadVia(cl, testDir, testFinal, writeLocalPDF(t), testTempName)
	terminalReason(t, err) // permission denied is not in the retry list: fail closed
	if got, want := cl.opsString(), "mkdirall"; got != want {
		t.Fatalf("ops = %q, want %q", got, want)
	}
}

func TestUploadViaCreateFailureRemovesNothing(t *testing.T) {
	cl := &fakeClient{createErr: errors.New("sftp: permission denied")}
	err := uploadVia(cl, testDir, testFinal, writeLocalPDF(t), testTempName)
	terminalReason(t, err)
	if got, want := cl.opsString(), "mkdirall,create"; got != want {
		t.Fatalf("ops = %q, want %q", got, want)
	}
	if len(cl.removes) != 0 {
		t.Fatalf("Remove must not run when Create never made a temp: %v", cl.removes)
	}
}

func TestUploadViaWriteFailureRemovesTempAndSkipsRename(t *testing.T) {
	cl := &fakeClient{createFile: &fakeFile{failWith: io.ErrClosedPipe}}
	err := uploadVia(cl, testDir, testFinal, writeLocalPDF(t), testTempName)
	terminalReason(t, err)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("classification must unwrap to the write cause: %v", err)
	}
	if got, want := cl.opsString(), "mkdirall,create,write,close,remove"; got != want {
		t.Fatalf("ops = %q, want %q", got, want)
	}
	if len(cl.renames) != 0 {
		t.Fatalf("a failed write must never rename: %v", cl.renames)
	}
	if want := path.Join(testDir, testTempName); len(cl.removes) != 1 || cl.removes[0] != want {
		t.Fatalf("removes = %v, want exactly the temp %q", cl.removes, want)
	}
}

func TestUploadViaLocalReadFailureStillRemovesTemp(t *testing.T) {
	cl := &fakeClient{}
	err := uploadVia(cl, testDir, testFinal, "/no/such/document.pdf", testTempName)
	reason := terminalReason(t, err) // the spool copy is gone: terminal, not queued
	if !strings.Contains(reason, "spooled") {
		t.Fatalf("reason = %q, want the spool sentence", reason)
	}
	if got, want := cl.opsString(), "mkdirall,create,close,remove"; got != want {
		t.Fatalf("ops = %q, want %q", got, want)
	}
	if len(cl.renames) != 0 {
		t.Fatalf("renames must be empty: %v", cl.renames)
	}
}

func TestUploadViaRenameFailureRemovesTemp(t *testing.T) {
	renameErr := errors.New("sftp: failure")
	cl := &fakeClient{renameErr: renameErr}
	err := uploadVia(cl, testDir, testFinal, writeLocalPDF(t), testTempName)
	terminalReason(t, err)
	if !errors.Is(err, renameErr) {
		t.Fatalf("must unwrap to the rename cause: %v", err)
	}
	if got, want := cl.opsString(), "mkdirall,create,write,close,rename,remove"; got != want {
		t.Fatalf("ops = %q, want %q", got, want)
	}
}

func TestUploadViaRemoveFailureDoesNotMaskOriginal(t *testing.T) {
	writeErr := io.ErrClosedPipe
	cl := &fakeClient{
		createFile: &fakeFile{failWith: writeErr},
		removeErr:  errors.New("remove failed"),
	}
	err := uploadVia(cl, testDir, testFinal, writeLocalPDF(t), testTempName)
	if !errors.Is(err, writeErr) {
		t.Fatalf("original write cause must survive: %v", err)
	}
	if errors.Is(err, cl.removeErr) {
		t.Fatalf("cleanup error must not replace the real cause: %v", err)
	}
}

// --- path containment and dial address

func TestResolveKeepsHostileProfileUnderIncoming(t *testing.T) {
	tmpl, err := ParseTemplate(TemplatePath, "/incoming/{date}/{name}")
	if err != nil {
		t.Fatalf("ParseTemplate: %v", err)
	}
	ctx := Context{
		When:    time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC),
		Profile: "../../etc", // hostile: must sanitize into one safe segment
		JobID:   "11111111-2222-3333-4444-555555555555",
	}
	got, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	want := "/incoming/2026-12-01/2026-12-01-093000-etc-11111111.pdf"
	if got != want {
		t.Fatalf("ResolvePath = %q, want %q", got, want)
	}
	if !strings.HasPrefix(got, "/incoming/") {
		t.Fatalf("resolved path %q escaped the destination root", got)
	}
}

func TestAddrFor(t *testing.T) {
	tests := []struct {
		name string
		d    SFTPDelivery
		want string
	}{
		{"default port fills in", SFTPDelivery{Host: "files.example"}, "files.example:22"},
		{"config port passes through", SFTPDelivery{Host: "files.example", Port: 2244}, "files.example:2244"},
		{"ipv6 brackets", SFTPDelivery{Host: "::1", Port: 2222}, "[::1]:2222"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := addrFor(tc.d); got != tc.want {
				t.Fatalf("addrFor = %q, want %q", got, tc.want)
			}
		})
	}
}

// --- secret resolution: errors name the VARIABLE, never a value

func TestResolvePasswordFromNamedEnv(t *testing.T) {
	t.Setenv("DOCSCAN_SFTP_TEST_PW", "hunter2-not-a-real-secret")
	got, err := resolvePassword(SFTPDelivery{PasswordEnv: "DOCSCAN_SFTP_TEST_PW"})
	if err != nil {
		t.Fatalf("resolvePassword: %v", err)
	}
	if got != "hunter2-not-a-real-secret" {
		t.Fatalf("resolvePassword read the wrong value")
	}
}

func TestResolvePasswordMissingNamesVariable(t *testing.T) {
	// Empty and unset must behave the same: terminal, naming the variable.
	t.Setenv("DOCSCAN_SFTP_TEST_PW", "")
	_, err := resolvePassword(SFTPDelivery{PasswordEnv: "DOCSCAN_SFTP_TEST_PW"})
	reason := terminalReason(t, err)
	if !strings.Contains(reason, "DOCSCAN_SFTP_TEST_PW") {
		t.Fatalf("reason %q must name the variable the operator has to set", reason)
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatal("no secret value may appear in an error")
	}
}

func TestResolvePasswordFallsBackToDocumentedDefault(t *testing.T) {
	// An empty PasswordEnv (hand-built delivery) must name the documented
	// default variable, not "" (spec § Destinations → sftp).
	t.Setenv(defaultSFTPPasswordEnv, "")
	_, err := resolvePassword(SFTPDelivery{})
	reason := terminalReason(t, err)
	if !strings.Contains(reason, defaultSFTPPasswordEnv) {
		t.Fatalf("reason %q must name %s", reason, defaultSFTPPasswordEnv)
	}
}

func TestResolvePassphraseNeedsConfigField(t *testing.T) {
	_, err := resolvePassphrase(SFTPDelivery{})
	reason := terminalReason(t, err)
	if !strings.Contains(reason, "passphrase_env") {
		t.Fatalf("reason %q must name the config field to set", reason)
	}
}

func TestResolvePassphraseMissingNamesVariable(t *testing.T) {
	d := SFTPDelivery{PassphraseEnv: "DOCSCAN_TEST_PASSPHRASE_UNSET"} // guaranteed unset
	_, err := resolvePassphrase(d)
	reason := terminalReason(t, err)
	if !strings.Contains(reason, "DOCSCAN_TEST_PASSPHRASE_UNSET") {
		t.Fatalf("reason %q must name the variable", reason)
	}

	t.Setenv("DOCSCAN_TEST_PASSPHRASE_EMPTY", "")
	_, err = resolvePassphrase(SFTPDelivery{PassphraseEnv: "DOCSCAN_TEST_PASSPHRASE_EMPTY"})
	reason = terminalReason(t, err)
	if !strings.Contains(reason, "DOCSCAN_TEST_PASSPHRASE_EMPTY") {
		t.Fatalf("empty must be treated as missing, naming the variable: %q", reason)
	}
}

func TestResolvePassphraseReturnsValue(t *testing.T) {
	t.Setenv("DOCSCAN_TEST_PASSPHRASE", "correct horse battery staple")
	got, err := resolvePassphrase(SFTPDelivery{PassphraseEnv: "DOCSCAN_TEST_PASSPHRASE"})
	if err != nil {
		t.Fatalf("resolvePassphrase: %v", err)
	}
	if got == "" {
		t.Fatal("set passphrase must be returned for the parser")
	}
}

// --- auth selection (real key parsed from an in-memory generated PEM; no
// network). Live encrypted-key parsing is skipped: x/crypto owns that path,
// and resolvePassphrase above owns the only logic here.

func TestAuthMethodsSelectsKeyAndIgnoresPasswordEnv(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	block := &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}
	keyPath := t.TempDir() + "/id_rsa"
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// A key that does not exist anywhere: if password resolution ran at
	// all, this unset variable would make the call fail terminal. Success
	// here proves key auth wins and env resolution never runs.
	auths, err := authMethods(SFTPDelivery{
		KeyPath:     keyPath,
		PasswordEnv: "DOCSCAN_SFTP_TEST_PW_DEFINITELY_UNSET",
	})
	if err != nil {
		t.Fatalf("authMethods with key: %v", err)
	}
	if len(auths) != 1 {
		t.Fatalf("key auth must yield exactly one method, got %d", len(auths))
	}
}

func TestAuthMethodsFallsBackToPassword(t *testing.T) {
	t.Setenv("DOCSCAN_SFTP_TEST_PW", "hunter2-not-a-real-secret")
	auths, err := authMethods(SFTPDelivery{PasswordEnv: "DOCSCAN_SFTP_TEST_PW"})
	if err != nil {
		t.Fatalf("authMethods with password: %v", err)
	}
	if len(auths) != 1 {
		t.Fatalf("password auth must yield exactly one method, got %d", len(auths))
	}

	t.Setenv("DOCSCAN_SFTP_TEST_PW", "")
	if _, err := authMethods(SFTPDelivery{PasswordEnv: "DOCSCAN_SFTP_TEST_PW"}); err == nil {
		t.Fatal("empty password env must be a terminal error, not silent auth")
	} else {
		terminalReason(t, err)
	}
}

// --- classification table: queue vs terminal, fail closed

func TestClassifyTransportErrorTable(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		queue bool
	}{
		{"connection refused", fmt.Errorf("dial tcp 10.0.0.8:22: %w", syscall.ECONNREFUSED), true},
		{"connect timeout errno", fmt.Errorf("dial tcp: %w", syscall.ETIMEDOUT), true},
		{"host unreachable", fmt.Errorf("dial tcp: %w", syscall.EHOSTUNREACH), true},
		{"network down", fmt.Errorf("dial tcp: %w", syscall.ENETDOWN), true},
		{"resource busy", fmt.Errorf("dial tcp: %w", syscall.EAGAIN), true},
		{"host down", fmt.Errorf("dial tcp: %w", syscall.EHOSTDOWN), true},
		{"io timeout via net.Error", stubNetError{}, true},
		{"dns failure", &net.DNSError{Err: "no such host", Name: "files.example"}, true},
		{"bare dns string error", errors.New("dial tcp: lookup files.example: no such host"), true},
		{"context deadline", fmt.Errorf("sftp dial: %w", context.DeadlineExceeded), true},
		{"cancelled job is terminal", fmt.Errorf("sftp dial: %w", context.Canceled), false},
		{"host key rejected by callback", fmt.Errorf("ssh: %w", fmt.Errorf("%w: unknown host key", hostKeyRejected)), false},
		{"host key sentinel through handshake wrap", fmt.Errorf("ssh: handshake failed: %w", hostKeyRejected), false},
		{"auth refused message", errors.New("ssh: unable to authenticate, attempted methods [none password], no supported methods remain"), false},
		{"credentials by message", errors.New("ssh: unable to authenticate, attempted methods [none password], no supported methods remain"), false},
		{"reset is not in the retry list", fmt.Errorf("read: %w", syscall.ECONNRESET), false},
		{"unknown fails closed", errors.New("sftp: some brand new failure"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTransportError(tc.err)
			if got == nil {
				t.Fatal("classify must return an error")
			}
			if IsQueue(got) != tc.queue {
				t.Fatalf("IsQueue = %v, want %v (err: %v)", IsQueue(got), tc.queue, got)
			}
			if !errors.Is(got, tc.err) {
				t.Fatalf("classification must unwrap to the cause for logs: %v", got)
			}
			if !strings.Contains(got.Error(), tc.err.Error()) {
				t.Fatalf("classification must keep the cause visible: %q", got.Error())
			}
			if tc.queue {
				var qe *QueueError
				if !errors.As(got, &qe) {
					t.Fatalf("queued verdict must be a *QueueError, got %#v", got)
				}
				if qe.Reason != sftpQueueReason {
					t.Fatalf("queued reason = %q, want the fixed spec sentence", qe.Reason)
				}
			} else {
				terminalReason(t, got)
			}
		})
	}
}

// --- host key callback setup: broken known_hosts is a config error

func TestHostKeyCheckerUnreadableKnownHosts(t *testing.T) {
	cb, err := hostKeyChecker("/definitely/not/here/known_hosts")
	if err == nil {
		t.Fatal("unreadable known_hosts must be an error — never trust-on-first-use")
	}
	if cb != nil {
		t.Fatal("no callback may be handed out when the pins cannot be loaded")
	}
}

func TestSendSFTPUnreadableKnownHostsIsTerminal(t *testing.T) {
	tmpl, err := ParseTemplate(TemplatePath, "/incoming/{date}/{name}")
	if err != nil {
		t.Fatalf("ParseTemplate: %v", err)
	}
	d := SFTPDelivery{
		Template: tmpl,
		Ctx: Context{
			When:    time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC),
			Profile: "Letter",
			JobID:   "11111111-2222-3333-4444-555555555555",
		},
		Host:       "files.invalid",
		Port:       22,
		User:       "scans",
		KnownHosts: "/definitely/not/here/known_hosts",
	}
	// known_hosts is checked before dialing, so this stays deterministic
	// with no network: broken pins are terminal, never a queue, never a
	// dial attempt.
	err = SendSFTP(context.Background(), d, "/no/such/document.pdf")
	reason := terminalReason(t, err)
	if !strings.Contains(reason, "host key") {
		t.Fatalf("reason %q must tell the operator the host key could not be checked", reason)
	}
}

func TestSendSFTPRejectsNonPathTemplate(t *testing.T) {
	title, err := ParseTemplate(TemplateTitle, "{date} {profile}")
	if err != nil {
		t.Fatalf("ParseTemplate: %v", err)
	}
	d := SFTPDelivery{
		Template: title,
		Ctx:      Context{When: time.Now(), Profile: "Letter", JobID: "11111111-2222-3333-4444-555555555555"},
		Host:     "files.invalid",
		User:     "scans",
	}
	err = SendSFTP(context.Background(), d, "/no/such/document.pdf")
	terminalReason(t, err) // the template kind fails before anything else runs
}
