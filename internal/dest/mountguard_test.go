package dest

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// Issue #32: writing to an unmounted mountpoint must not silently land the
// PDF on internal storage. mountRoot/mounted are the guard's two halves;
// SendPath ties them together as a queue verdict.

func TestMountRoot(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"/mnt/scans/{date}/{name}", "/mnt/scans"},
		{"/mnt/scans/x/{date}", "/mnt/scans/x"}, // deepest static element guards
		{"/mnt/scans/x-{date}/{name}", "/mnt/scans"},
		{"/mnt/{profile}/{name}", "/mnt"},
		{"/{name}", "/"},
		{"/data/inbox/final.pdf", "/data/inbox"}, // no placeholders at all
		{"{date}/{name}", ""},                    // nothing static to check
		{"inbox/{name}", "inbox"},
	}
	for _, c := range cases {
		if got := mountRoot(pathTemplate(t, c.raw)); got != c.want {
			t.Errorf("mountRoot(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestMountedPlainDirIsNotAMount(t *testing.T) {
	dir := t.TempDir() // a fresh directory is never its own mount
	if rep := mounted(dir); rep.Mounted {
		t.Fatalf("plain temp dir %s reported mounted", dir)
	}
	// A directory that does not exist is "not mounted" with the errno
	// preserved for the log.
	missing := filepath.Join(dir, "gone")
	if rep := mounted(missing); rep.Mounted || !errors.Is(rep.Err, syscall.ENOENT) {
		t.Fatalf("missing dir: %+v, want not-mounted with ENOENT", rep)
	}
}

func TestMountedRealMountpoints(t *testing.T) {
	data, err := os.ReadFile("/proc/self/mounts")
	if err != nil {
		t.Skipf("no /proc/self/mounts: %v", err)
	}
	// The deepest listed mountpoint this user can actually stat (with its
	// parent) must be recognized — that is the kernel state the guard
	// reads.
	best := ""
	statable := func(p string) bool {
		var st syscall.Stat_t
		return syscall.Stat(p, &st) == nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || strings.Contains(f[1], `\`) || !strings.HasPrefix(f[1], "/") || f[1] == "/" {
			continue
		}
		if !statable(f[1]) || !statable(filepath.Dir(f[1])) {
			continue
		}
		if len(f[1]) > len(best) {
			best = f[1]
		}
	}
	if best == "" {
		t.Skip("no usable mountpoint listed")
	}
	if rep := mounted(best); !rep.Mounted {
		t.Fatalf("mounted(%s from /proc/self/mounts) = false, err=%v", best, rep.Err)
	}
	if rep := mounted("/"); !rep.Mounted || rep.Err != nil {
		t.Fatalf("root filesystem must always be mounted: %+v", rep)
	}
}

// TestMountedRealTmpfsMount proves the positive path with an actual
// mount of a different filesystem: mounting tmpfs over an empty dir must
// flip mounted(dir) to true. (A BIND mount would not: it shares the
// superblock, hence st_dev and fsid stay equal — that is the documented
// bind-mount case needing require_mount: false, issue #32.) It needs
// mount(2), so it runs inside `unshare --mount --map-root-user` (user+
// mount namespace, root inside) and skips when the kernel or distro
// policy refuses that. The helper reports through exit codes because the
// mount is not visible from the test's own (outer) namespace.
func TestMountedRealTmpfsMount(t *testing.T) {
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("unshare not available")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	base := t.TempDir()
	tgt := filepath.Join(base, "tgt")
	if err := os.Mkdir(tgt, 0o700); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(base, "mountcheck.go")
	// exit 0: devices differ (guard sees a mount) · 2: mount failed ·
	// 3: mounted but devices agree (guard would miss it)
	code := `package main

import (
	"os"
	"syscall"
)

func main() {
	tgt := os.Args[1]
	if err := syscall.Mount("tmpfs", tgt, "tmpfs", 0, ""); err != nil {
		os.Exit(2)
	}
	var a, b syscall.Stat_t
	if err := syscall.Stat(tgt, &a); err != nil {
		os.Exit(2)
	}
	if err := syscall.Stat(tgt+"/..", &b); err != nil {
		os.Exit(2)
	}
	if a.Dev == b.Dev {
		os.Exit(3)
	}
	os.Exit(0)
}
`
	if err := os.WriteFile(helper, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	// Compile (go run would flatten the helper's exit code into 1), then
	// run the binary inside the fresh mount namespace.
	helperBin := filepath.Join(base, "mountcheck")
	if out, err := exec.Command("go", "build", "-o", helperBin, helper).CombinedOutput(); err != nil {
		t.Skipf("cannot build helper: %v\n%s", err, out)
	}
	cmd := exec.Command("unshare", "--mount", "--map-root-user", "--", helperBin, tgt)
	if out, err := cmd.CombinedOutput(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			switch ee.ExitCode() {
			case 2:
				t.Skip("cannot mount tmpfs here (namespace policy or kernel config)")
			case 3:
				t.Fatal("bind mount did not change st_dev; the guard could not see a real mount")
			}
		}
		t.Skipf("unshare/go run failed: %v\n%s", err, out)
	}
}

func TestSendPathGuardBlocksUnmountedRoot(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF-1.4 x\n")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{date}/{name}")
	err := SendPath(context.Background(), PathDelivery{
		Template:     tmpl,
		Ctx:          testCtx(testJob),
		RequireMount: true,
	}, src)
	var qe *QueueError
	if !errors.As(err, &qe) {
		t.Fatalf("err = %v, want *QueueError", err)
	}
	if !strings.Contains(qe.Reason, "Saved on this device") {
		t.Errorf("reason = %q, want the retry sentence", qe.Reason)
	}
	if _, err := os.Stat(filepath.Join(root, "2026-01-02")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("guard wrote into %s: %v", root, err)
	}
	// The errno rides along for the log (ENODEV: same family the spec
	// names for "no such device").
	if !errors.Is(qe, syscall.ENODEV) {
		t.Errorf("cause = %v, want ENODEV", qe.Err)
	}
}

func TestSendPathGuardOptOutWritesAnyway(t *testing.T) {
	root := t.TempDir()
	src := writeSourcePDF(t, "%PDF-1.4 x\n")
	tmpl := pathTemplate(t, filepath.ToSlash(root)+"/{name}")
	// RequireMount false (explicit opt-out for a bind mount): the old,
	// plain behavior.
	if err := SendPath(context.Background(), PathDelivery{
		Template: tmpl,
		Ctx:      testCtx(testJob),
	}, src); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".pdf") {
		t.Fatalf("dir = %v, want one pdf", entries)
	}
}
