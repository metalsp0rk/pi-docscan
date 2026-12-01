package spool

// Fault-injection tests for issue #18 (spec § Jobs and spool: writes are
// atomic; a crash can lose at most the in-flight page). Every fault is
// something a real disk can do to us — permission bits gone wrong, a
// directory in a file's place, corrupted side files — created entirely
// under t.TempDir(). Tests that rely on permission bits skip under root.

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func requireNonRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("running as root; permission bits do not apply")
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

// mustMkdir / mustWrite keep the fault fixtures terse.
func mustMkdir(t *testing.T, dir string, perm os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, perm); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, path string, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("temp file left behind after failed write: %s", e.Name())
		}
	}
}

// --- Root --------------------------------------------------------------------

func TestRootPathShapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("backslash input is only meaningful on POSIX separators")
	}
	cases := []struct {
		id   string
		want string
	}{
		{"abc", "/spool/abc"},
		{"id/append-2", "/spool/id/append-2"},
		{`a\b`, "/spool/a/b"},
		{"", "/spool"},
		{".", "/spool"},
		{"id/..", "/spool/id"},
		{"./id//x", "/spool/id/x"},
	}
	for _, tc := range cases {
		if got := Root("/spool", tc.id); got != filepath.FromSlash(tc.want) {
			t.Errorf("Root(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

// --- parsePageNumber / ListPages ------------------------------------------------

func TestParsePageNumber(t *testing.T) {
	if n, err := parsePageNumber("007"); err != nil || n != 7 {
		t.Errorf(`parsePageNumber("007") = %d, %v`, n, err)
	}
	if n, err := parsePageNumber("12"); err != nil || n != 12 {
		t.Errorf(`parsePageNumber("12") = %d, %v`, n, err)
	}
	if _, err := parsePageNumber(""); err == nil {
		t.Error("empty page number must fail")
	}
	if _, err := parsePageNumber("1x"); err == nil {
		t.Error("non-digit page number must fail")
	}
}

func TestListPagesSkipsTmpAndNonImages(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job")
	pages := filepath.Join(dir, "pages")
	mustMkdir(t, pages, 0o700)
	for _, name := range []string{"001.png", "002.png", "009.png.tmp", "notes.txt", "IMG_0001.JPG"} {
		mustWrite(t, filepath.Join(pages, name), "x")
	}
	got, err := ListPages(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("pages = %v, want the two .png pages only", got)
	}
}

func TestListPagesRejectsJunkPngNames(t *testing.T) {
	// A silently mis-numbered page corrupts the assembled PDF; junk names
	// must stop the list, not shift it.
	for _, junk := range []string{"abc.png", ".png", "0x1.png"} {
		t.Run(junk, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "job")
			pages := filepath.Join(dir, "pages")
			mustMkdir(t, pages, 0o700)
			mustWrite(t, filepath.Join(pages, "001.png"), "ok")
			mustWrite(t, filepath.Join(pages, junk), "junk")
			if _, err := ListPages(dir); err == nil {
				t.Errorf("ListPages must reject %q", junk)
			}
		})
	}
}

func TestListPagesMissingOrBlockedPagesDir(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		if _, err := ListPages(filepath.Join(t.TempDir(), "nope")); err == nil {
			t.Fatal("ListPages without a pages dir must error")
		}
	})
	t.Run("pages is a regular file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		mustWrite(t, filepath.Join(dir, "pages"), "not a directory")
		if _, err := ListPages(dir); err == nil {
			t.Fatal("ListPages must fail when pages/ is a file")
		}
	})
}

// --- WritePage faults ---------------------------------------------------------------

func TestWritePageFaults(t *testing.T) {
	t.Run("pages path is a regular file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		mustWrite(t, filepath.Join(dir, "pages"), "in the way")
		err := WritePage(dir, 1, []byte("png"))
		if err == nil || !strings.Contains(err.Error(), "create pages dir") {
			t.Fatalf("err = %v, want the create-pages-dir wrap", err)
		}
	})
	t.Run("unwritable pages dir", func(t *testing.T) {
		requireNonRoot(t)
		dir := filepath.Join(t.TempDir(), "job")
		pages := filepath.Join(dir, "pages")
		mustMkdir(t, pages, 0o700)
		if err := os.Chmod(pages, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(pages, 0o700)
		err := WritePage(dir, 1, []byte("png"))
		if err == nil || !strings.Contains(err.Error(), "open temp file") {
			t.Fatalf("err = %v, want the atomic-write open failure", err)
		}
	})
	t.Run("target is a non-empty dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		pages := filepath.Join(dir, "pages")
		mustMkdir(t, filepath.Join(pages, "001.png", "inner"), 0o700)
		err := WritePage(dir, 1, []byte("png"))
		if err == nil || !strings.Contains(err.Error(), "rename page 1") {
			t.Fatalf("err = %v, want the rename wrap", err)
		}
		assertNoTempFiles(t, pages)
	})
	t.Run("overwrite replaces bytes", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		if err := WritePage(dir, 1, []byte("first")); err != nil {
			t.Fatal(err)
		}
		if err := WritePage(dir, 1, []byte("second")); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "pages", "001.png"))
		if err != nil {
			t.Fatal(err)
		}
		if string(b) != "second" {
			t.Fatalf("page = %q, want second", b)
		}
	})
}

// --- WritePDF faults ------------------------------------------------------------------

func TestWritePDFFaults(t *testing.T) {
	t.Run("job dir path is a regular file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "job")
		mustWrite(t, blocker, "in the way")
		err := WritePDF(blocker, strings.NewReader("%PDF"))
		if err == nil || !strings.Contains(err.Error(), "create job dir") {
			t.Fatalf("err = %v, want the create-job-dir wrap", err)
		}
	})
	t.Run("read failure aborts and cleans the temp", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		err := WritePDF(dir, errReader{})
		if err == nil || !strings.Contains(err.Error(), "write pdf") {
			t.Fatalf("err = %v, want the write-pdf wrap", err)
		}
		assertNoTempFiles(t, dir)
		if _, statErr := os.Stat(filepath.Join(dir, "document.pdf")); !os.IsNotExist(statErr) {
			t.Fatal("a failed stream must not leave a document.pdf behind")
		}
	})
	t.Run("document.pdf is a non-empty dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, filepath.Join(dir, "document.pdf", "inner"), 0o700)
		err := WritePDF(dir, strings.NewReader("%PDF"))
		if err == nil || !strings.Contains(err.Error(), "rename pdf") {
			t.Fatalf("err = %v, want the rename wrap", err)
		}
		assertNoTempFiles(t, dir)
	})
	t.Run("unwritable job dir", func(t *testing.T) {
		requireNonRoot(t)
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o700)
		err := WritePDF(dir, strings.NewReader("%PDF"))
		if err == nil || !strings.Contains(err.Error(), "open temp pdf") {
			t.Fatalf("err = %v, want the temp-pdf open failure", err)
		}
	})
	t.Run("creates missing nested parents", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "a", "b", "job")
		if err := WritePDF(dir, strings.NewReader("%PDF-1.7")); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "document.pdf")); err != nil {
			t.Fatal(err)
		}
	})
}

// --- meta.json faults -------------------------------------------------------------------

func TestWriteMetaFaults(t *testing.T) {
	t.Run("unmarshalable meta", func(t *testing.T) {
		err := WriteMeta(filepath.Join(t.TempDir(), "job"), make(chan int))
		if err == nil || !strings.Contains(err.Error(), "marshal meta") {
			t.Fatalf("err = %v, want the marshal wrap", err)
		}
	})
	t.Run("meta.json is a non-empty dir", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, filepath.Join(dir, "meta.json", "inner"), 0o700)
		err := WriteMeta(dir, testMeta{Profile: "Letter"})
		if err == nil || !strings.Contains(err.Error(), "rename meta") {
			t.Fatalf("err = %v, want the rename wrap", err)
		}
		assertNoTempFiles(t, dir)
	})
	t.Run("job dir path is a regular file", func(t *testing.T) {
		blocker := filepath.Join(t.TempDir(), "job")
		mustWrite(t, blocker, "in the way")
		err := WriteMeta(blocker, testMeta{})
		if err == nil || !strings.Contains(err.Error(), "create job dir") {
			t.Fatalf("err = %v, want the create-job-dir wrap", err)
		}
	})
	t.Run("unwritable job dir", func(t *testing.T) {
		requireNonRoot(t)
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(dir, 0o700)
		err := WriteMeta(dir, testMeta{Profile: "Letter"})
		if err == nil || !strings.Contains(err.Error(), "open temp file") {
			t.Fatalf("err = %v, want the atomic-write open failure", err)
		}
	})
}

func TestReadMetaFaults(t *testing.T) {
	t.Run("garbage json", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		mustWrite(t, filepath.Join(dir, "meta.json"), "{ not json")
		var out testMeta
		if err := ReadMeta(dir, &out); err == nil || !strings.Contains(err.Error(), "unmarshal meta") {
			t.Fatalf("err = %v, want the unmarshal wrap", err)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, dir, 0o700)
		if err := os.WriteFile(filepath.Join(dir, "meta.json"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		var out testMeta
		if err := ReadMeta(dir, &out); err == nil {
			t.Fatal("an empty meta.json is not a document")
		}
	})
	t.Run("meta.json is a directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "job")
		mustMkdir(t, filepath.Join(dir, "meta.json"), 0o700)
		var out testMeta
		if err := ReadMeta(dir, &out); err == nil || !strings.Contains(err.Error(), "read meta") {
			t.Fatalf("err = %v, want the read-meta wrap", err)
		}
	})
}

// --- Remove and CleanupSucceeded -----------------------------------------------------------

func TestRemoveNestedTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job")
	if err := WritePage(dir, 1, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := WritePage(dir, 2, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if err := WritePDF(dir, strings.NewReader("%PDF")); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("tree left behind: %v", err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove must stay idempotent on a nested tree: %v", err)
	}
}

func TestRemoveBlockedByUnwritableParent(t *testing.T) {
	requireNonRoot(t)
	box := filepath.Join(t.TempDir(), "box")
	mustMkdir(t, filepath.Join(box, "inner"), 0o700)
	if err := os.Chmod(box, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(box, 0o700)
	if err := Remove(box); err == nil {
		t.Fatal("Remove must report the unlink failure, not swallow it")
	}
	if err := os.Chmod(box, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Remove(box); err != nil {
		t.Fatal(err)
	}
}

func TestCleanupSucceededMissingDir(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	if err := CleanupSucceeded(missing, time.Now().Add(-48*time.Hour), time.Hour); err != nil {
		t.Fatalf("cleanup of an already-removed dir must be quiet: %v", err)
	}
}
