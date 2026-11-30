package spool

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRoot(t *testing.T) {
	got := Root("/spool", "abc")
	if got != filepath.Join("/spool", "abc") {
		t.Errorf("Root = %q", got)
	}
	// Traversal attempts are stripped, so the job directory can never escape
	// the spool root.
	got = Root("/spool", "../evil")
	if got != filepath.Join("/spool", "evil") {
		t.Errorf("Root = %q, want %q", got, filepath.Join("/spool", "evil"))
	}
	// A bare traversal attempt resolves to the spool root itself.
	if got := Root("/spool", ".."); !strings.HasPrefix(got, "/spool") {
		t.Errorf("Root(..) = %q, must stay under the spool root", got)
	}
	for _, bad := range []string{"..", "../../etc", "..\\etc", "../.."} {
		got := Root("/spool", bad)
		if !strings.HasPrefix(got, "/spool") {
			t.Errorf("Root(%q) = %q, must stay under the spool root", bad, got)
		}
	}
}

func TestWritePage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	if err := WritePage(dir, 1, []byte("png bytes 1")); err != nil {
		t.Fatalf("WritePage: %v", err)
	}
	if err := WritePage(dir, 7, []byte("png bytes 7")); err != nil {
		t.Fatalf("WritePage: %v", err)
	}
	page1, err := os.ReadFile(filepath.Join(dir, "pages", "001.png"))
	if err != nil {
		t.Fatalf("read page 1: %v", err)
	}
	if string(page1) != "png bytes 1" {
		t.Errorf("page1 = %q", page1)
	}
	info, err := os.Stat(filepath.Join(dir, "pages"))
	if err != nil {
		t.Fatalf("stat pages dir: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("pages dir mode = %o, want 700", info.Mode().Perm())
	}
	// No stray temp files.
	entries, err := os.ReadDir(filepath.Join(dir, "pages"))
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("stray temp file: %s", e.Name())
		}
	}
}

func TestWritePageValidation(t *testing.T) {
	dir := t.TempDir()
	if err := WritePage(dir, 0, []byte("x")); err == nil {
		t.Error("WritePage(0) should fail")
	}
	if err := WritePage(dir, -1, []byte("x")); err == nil {
		t.Error("WritePage(-1) should fail")
	}
}

func TestListPagesSorted(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	for _, n := range []int{3, 1, 2, 10} {
		if err := WritePage(dir, n, []byte(fmt.Sprintf("page %d", n))); err != nil {
			t.Fatalf("WritePage(%d): %v", n, err)
		}
	}
	pages, err := ListPages(dir)
	if err != nil {
		t.Fatalf("ListPages: %v", err)
	}
	if len(pages) != 4 {
		t.Fatalf("len(pages) = %d, want 4", len(pages))
	}
	for i, want := range []int{1, 2, 3, 10} {
		if !strings.HasSuffix(pages[i], fmt.Sprintf("%03d.png", want)) {
			t.Errorf("pages[%d] = %s, want .../%03d.png", i, pages[i], want)
		}
	}
}

func TestListPagesRejectsUnreadableNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	pagesDir := filepath.Join(dir, "pages")
	if err := os.MkdirAll(pagesDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pagesDir, "abc.png"), []byte("bad"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := ListPages(dir); err == nil {
		t.Error("expected error for unreadable page name")
	}
}

func TestWritePDF(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	content := []byte("%PDF-1.5 fake content for test")
	if err := WritePDF(dir, bytes.NewReader(content)); err != nil {
		t.Fatalf("WritePDF: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "document.pdf"))
	if err != nil {
		t.Fatalf("read pdf: %v", err)
	}
	if !bytes.Equal(data, content) {
		t.Errorf("document.pdf = %q", data)
	}
}

type testMeta struct {
	Profile string `json:"profile"`
	Pages   int    `json:"pages"`
}

func TestMetaRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	original := testMeta{Profile: "Letter", Pages: 3}
	if err := WriteMeta(dir, original); err != nil {
		t.Fatalf("WriteMeta: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "meta.json")); err != nil {
		t.Fatalf("meta.json missing: %v", err)
	}
	var out testMeta
	if err := ReadMeta(dir, &out); err != nil {
		t.Fatalf("ReadMeta: %v", err)
	}
	if out != original {
		t.Errorf("meta round trip = %+v, want %+v", out, original)
	}
}

func TestReadMetaMissing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	if err := ReadMeta(dir, &testMeta{}); err == nil {
		t.Error("expected error for missing meta.json")
	}
}

func TestRemove(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	if err := WritePage(dir, 1, []byte("x")); err != nil {
		t.Fatalf("WritePage: %v", err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir still exists after Remove")
	}
	// Removing a missing dir is not an error.
	if err := Remove(dir); err != nil {
		t.Errorf("Remove of missing dir: %v", err)
	}
}

func TestCleanupSucceeded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "job-1")
	if err := WritePage(dir, 1, []byte("x")); err != nil {
		t.Fatalf("WritePage: %v", err)
	}
	retain := 24 * time.Hour

	// Fresh job: kept.
	if err := CleanupSucceeded(dir, time.Now(), retain); err != nil {
		t.Fatalf("CleanupSucceeded (fresh): %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("fresh job dir removed: %v", err)
	}

	// Finished longer ago than retain: removed.
	old := time.Now().Add(-48 * time.Hour)
	if err := CleanupSucceeded(dir, old, retain); err != nil {
		t.Fatalf("CleanupSucceeded (old): %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("old job dir still exists")
	}
}
