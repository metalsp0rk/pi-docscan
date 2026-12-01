package dest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fixedWhen and testJob make every resolved path and temp name in these
// tests deterministic: {date} is 2026-01-02, the {job} token is 0a1b2c3d.
var fixedWhen = time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)

const (
	testJob   = "0a1b2c3d-4e5f-6a7b-8c9d-0e1f2a3b4c5d"
	testToken = "0a1b2c3d"
)

func pathTemplate(t *testing.T, raw string) Template {
	t.Helper()
	tmpl, err := ParseTemplate(TemplatePath, filepath.ToSlash(raw))
	if err != nil {
		t.Fatalf("ParseTemplate(%q): %v", raw, err)
	}
	return tmpl
}

func testCtx(job string) Context {
	return Context{When: fixedWhen, Profile: "invoices", JobID: job}
}

// writeSourcePDF puts a stand-in spool PDF in a scratch dir and returns its
// local path.
func writeSourcePDF(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "document.pdf")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write source pdf: %v", err)
	}
	return p
}

// noTempsLeft fails the test unless root contains exactly the wanted
// (non-hidden) entries and no dot-prefixed staging files.
func noTempsLeft(t *testing.T, root string, wantNonHidden ...string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	var nonHidden []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			t.Errorf("leftover staging file %q in %s", e.Name(), root)
			continue
		}
		nonHidden = append(nonHidden, e.Name())
	}
	if len(nonHidden) != len(wantNonHidden) {
		t.Fatalf("dir entries = %v, want %v", nonHidden, wantNonHidden)
	}
	for i, name := range wantNonHidden {
		if nonHidden[i] != name {
			t.Fatalf("dir entries = %v, want %v", nonHidden, wantNonHidden)
		}
	}
}

func TestSendPathWritesFileAndCleansUpTemps(t *testing.T) {
	root := t.TempDir()
	const content = "%PDF-1.4 fake scanned document\n"
	src := writeSourcePDF(t, content)
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{name}")
	ctx := testCtx(testJob)
	final, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src); err != nil {
		t.Fatalf("SendPath: %v", err)
	}
	got, err := os.ReadFile(final)
	if err != nil || string(got) != content {
		t.Fatalf("delivered file = %q (err %v), want %q", got, err, content)
	}
	noTempsLeft(t, root, path.Base(final))
}

func TestSendPathCreatesDatedDirectories(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF dated")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{date}/{name}")
	ctx := testCtx(testJob)
	final, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src); err != nil {
		t.Fatalf("SendPath: %v", err)
	}
	if path.Base(path.Dir(final)) != "2026-01-02" {
		t.Fatalf("resolved %q does not sit in the dated folder", final)
	}
	if fi, err := os.Stat(filepath.FromSlash(path.Dir(final))); err != nil || !fi.IsDir() {
		t.Fatalf("dated folder was not created: %v", err)
	}
	if _, err := os.Stat(filepath.FromSlash(final)); err != nil {
		t.Fatalf("delivered file missing: %v", err)
	}
}

func TestSendPathReplacesExistingTarget(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF new version")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{name}")
	ctx := testCtx(testJob)
	final, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if err := os.WriteFile(filepath.FromSlash(final), []byte("%PDF old version"), 0o644); err != nil {
		t.Fatalf("seed target: %v", err)
	}
	if err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src); err != nil {
		t.Fatalf("SendPath: %v", err)
	}
	got, err := os.ReadFile(filepath.FromSlash(final))
	if err != nil || string(got) != "%PDF new version" {
		t.Fatalf("target = %q (err %v), want replaced content", got, err)
	}
	noTempsLeft(t, root, path.Base(final))
}

func TestSendPathPermissionDeniedIsTerminal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; file modes would not deny the write")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "locked-share")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Chmod, not the Mkdir mode: Mkdir's mode is masked by the umask.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) }) // let t.TempDir clean up
	src := writeSourcePDF(t, "%PDF denied")
	tmpl := pathTemplate(t, filepath.ToSlash(dir)+"/{name}")
	ctx := testCtx(testJob)

	err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src)
	if err == nil {
		t.Fatal("write into a 0500 dir must fail")
	}
	if IsQueue(err) {
		t.Fatalf("EACCES must be terminal, not queued: %v", err)
	}
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("cause = %v, want EACCES", err)
	}
	if got := ReasonFor(err); got != "Not allowed to write to that share." {
		t.Fatalf("ReasonFor = %q", got)
	}
	noTempsLeft(t, dir)
}

// TestSendPathRenameFailureCleansUpTemp forces a failure after the temp file
// exists: the final name is pre-created as a directory, so the rename fails
// (EISDIR) and the staging file must not be left behind.
func TestSendPathRenameFailureCleansUpTemp(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF blocked by dir")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/scan/{name}")
	ctx := testCtx(testJob)
	final, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	if err := os.MkdirAll(filepath.FromSlash(final), 0o755); err != nil {
		t.Fatalf("seed target dir: %v", err)
	}

	err = SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src)
	if err == nil {
		t.Fatal("renaming a file onto a directory must fail")
	}
	if IsQueue(err) {
		t.Fatalf("rename-onto-directory is unspecified and must fail closed as terminal: %v", err)
	}
	// rename(file onto an existing directory) reports EISDIR on strict
	// POSIX filesystems and EEXIST on some (tmpfs/overlayfs vary); the
	// verdict must be terminal either way.
	if !errors.Is(err, syscall.EISDIR) && !errors.Is(err, syscall.EEXIST) {
		t.Fatalf("cause = %v, want EISDIR or EEXIST", err)
	}
	scanDir := filepath.FromSlash(path.Dir(final))
	entries, err := os.ReadDir(scanDir)
	if err != nil {
		t.Fatalf("read scan dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != path.Base(final) || !entries[0].IsDir() {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		t.Fatalf("scan dir = %v, want only the seeded directory", names)
	}
}

// TestSendPathReusesStaleTemp covers retry semantics: the temp name is
// deterministic per job, so a second attempt after an interrupted one must
// clear the stale staging file and succeed.
func TestSendPathReusesStaleTemp(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF retry attempt")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{name}")
	ctx := testCtx(testJob)
	final, err := ResolvePath(tmpl, ctx)
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	temp, err := tempPath(final, testJob)
	if err != nil {
		t.Fatalf("tempPath: %v", err)
	}
	if err := os.WriteFile(filepath.FromSlash(temp), []byte("STALE PARTIAL"), 0o644); err != nil {
		t.Fatalf("seed stale temp: %v", err)
	}

	if err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src); err != nil {
		t.Fatalf("SendPath over stale temp: %v", err)
	}
	got, err := os.ReadFile(filepath.FromSlash(final))
	if err != nil || string(got) != "%PDF retry attempt" {
		t.Fatalf("target = %q (err %v), want fresh content", got, err)
	}
	noTempsLeft(t, root, path.Base(final))
}

func TestSendPathContextCanceledPropagates(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF canceled")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/scan/{name}")
	ctx := testCtx(testJob)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	err := SendPath(canceled, PathDelivery{Template: tmpl, Ctx: ctx}, src)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled propagated", err)
	}
	if IsQueue(err) {
		t.Fatalf("cancellation must never queue: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "scan")); !os.IsNotExist(err) {
		t.Fatalf("canceled send must create nothing; stat = %v", err)
	}
}

// TestSendPathBadJobIDCreatesNothing: {name} needs a hex job token; a corrupt
// job id fails resolution before any IO, terminal and with an empty tree.
func TestSendPathBadJobIDCreatesNothing(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF corrupt id")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/scan/{name}")
	ctx := testCtx("not-a-uuid")

	err := SendPath(context.Background(), PathDelivery{Template: tmpl, Ctx: ctx}, src)
	if err == nil {
		t.Fatal("corrupt job id must fail")
	}
	if IsQueue(err) {
		t.Fatalf("corrupt job id must be terminal: %v", err)
	}
	noTempsLeft(t, root)
}

func TestTempPathIsDeterministicPerJob(t *testing.T) {
	const final = "/mnt/scans/2026-01-02/doc.pdf"
	a, err := tempPath(final, testJob)
	if err != nil {
		t.Fatalf("tempPath: %v", err)
	}
	b, err := tempPath(final, testJob)
	if err != nil || a != b {
		t.Fatalf("tempPath must be deterministic: %q vs %q (err %v)", a, b, err)
	}
	if path.Dir(a) != "/mnt/scans/2026-01-02" {
		t.Fatalf("temp must live beside the final path: %q", a)
	}
	if base := path.Base(a); !strings.HasPrefix(base, ".") || !strings.Contains(base, testToken) {
		t.Fatalf("temp name %q must be hidden and carry the job token", base)
	}
}

func TestQueueVerdictNilIsSuccess(t *testing.T) {
	if err := queueVerdict(nil); err != nil {
		t.Fatalf("queueVerdict(nil) = %v, want nil", err)
	}
}

func TestQueueVerdictClassification(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		wantQueue    bool
		wantIs       error  // errno the verdict must still expose for logs
		wantReason   string // operator sentence; "" skips the check
		wantIdentity bool   // verdict must be the very error passed in
	}{
		{"ENODEV queues", syscall.ENODEV, true, syscall.ENODEV, queueReason, false},
		{"ENXIO queues", syscall.ENXIO, true, syscall.ENXIO, queueReason, false},
		{"ETIMEDOUT queues", syscall.ETIMEDOUT, true, syscall.ETIMEDOUT, queueReason, false},
		{"EAGAIN queues", syscall.EAGAIN, true, syscall.EAGAIN, queueReason, false},
		{"ESTALE queues", syscall.ESTALE, true, syscall.ESTALE, queueReason, false},
		{"ENETDOWN queues", syscall.ENETDOWN, true, syscall.ENETDOWN, queueReason, false},
		{"ENETUNREACH queues", syscall.ENETUNREACH, true, syscall.ENETUNREACH, queueReason, false},
		{"EHOSTDOWN queues", syscall.EHOSTDOWN, true, syscall.EHOSTDOWN, queueReason, false},
		{"EHOSTUNREACH queues", syscall.EHOSTUNREACH, true, syscall.EHOSTUNREACH, queueReason, false},
		{"EACCES terminal", syscall.EACCES, false, syscall.EACCES, "Not allowed to write to that share.", false},
		{"EPERM terminal", syscall.EPERM, false, syscall.EPERM, "Not allowed to write to that share.", false},
		{"ENOSPC terminal", syscall.ENOSPC, false, syscall.ENOSPC, "The target volume is full.", false},
		{"EIO terminal (fail closed)", syscall.EIO, false, syscall.EIO, "The document could not be sent.", false},
		{"unknown error terminal", errors.New("disk on fire"), false, nil, "The document could not be sent.", false},
		{"wrapped ESTALE queues", fmt.Errorf("rename /mnt/scans/doc.pdf: %w", syscall.ESTALE), true, syscall.ESTALE, queueReason, false},
		{"path error EACCES terminal", &os.PathError{Op: "open", Path: "/mnt/scans/.doc.pdf.tmp-0a1b2c3d", Err: syscall.EACCES}, false, syscall.EACCES, "Not allowed to write to that share.", false},
		{"canceled propagates unwrapped", context.Canceled, false, context.Canceled, "", true},
		{"wrapped canceled not queued", fmt.Errorf("write staging file: %w", context.Canceled), false, context.Canceled, "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			verdict := queueVerdict(tc.err)
			if verdict == nil {
				t.Fatal("queueVerdict must not return nil for a non-nil error")
			}
			if got := IsQueue(verdict); got != tc.wantQueue {
				t.Fatalf("IsQueue = %v, want %v (verdict: %v)", got, tc.wantQueue, verdict)
			}
			if tc.wantIs != nil && !errors.Is(verdict, tc.wantIs) {
				t.Fatalf("verdict %v must still expose %v for the log", verdict, tc.wantIs)
			}
			if tc.wantReason != "" {
				if got := ReasonFor(verdict); got != tc.wantReason {
					t.Fatalf("ReasonFor = %q, want %q", got, tc.wantReason)
				}
			}
			if tc.wantIdentity && verdict != tc.err {
				t.Fatalf("cancellation must be propagated unwrapped, got %v", verdict)
			}
		})
	}
}
