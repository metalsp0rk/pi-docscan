package spool

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Root returns the job's spool directory: {spool.dir}/{job-id}/. The
// job-id is expected to be a single path segment (the jobs package generates
// UUIDs); separators and traversal segments are dropped so the job directory
// can never redirect writes outside the spool root (spec § Security).
func Root(dir, jobID string) string {
	var segs []string
	for _, seg := range strings.FieldsFunc(jobID, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == "." || seg == ".." {
			continue
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return filepath.Clean(dir)
	}
	return filepath.Join(append([]string{dir}, segs...)...)
}

// WritePage writes a page image to pages/NNN.png (zero-padded 3). The write
// is atomic: the bytes land in a temp file and are renamed into place, so a
// crash can lose at most the in-flight page (spec § Jobs and spool).
func WritePage(dir string, n int, png []byte) error {
	if n < 1 {
		return fmt.Errorf("spool: page number must be >= 1, got %d", n)
	}
	pagesDir := filepath.Join(dir, "pages")
	if err := os.MkdirAll(pagesDir, 0o700); err != nil {
		return fmt.Errorf("spool: create pages dir: %w", err)
	}
	target := filepath.Join(pagesDir, fmt.Sprintf("%03d.png", n))
	tmp := target + ".tmp"
	if err := writeFileAtomic(tmp, png, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("spool: rename page %d: %w", n, err)
	}
	return nil
}

// ListPages returns the sorted (by page number) page paths in dir/pages.
func ListPages(dir string) ([]string, error) {
	pagesDir := filepath.Join(dir, "pages")
	entries, err := os.ReadDir(pagesDir)
	if err != nil {
		return nil, fmt.Errorf("spool: list pages: %w", err)
	}
	type page struct {
		n    int
		path string
	}
	var pages []page
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".tmp") || !strings.HasSuffix(name, ".png") {
			continue
		}
		prefix := strings.TrimSuffix(name, ".png")
		n, err := parsePageNumber(prefix)
		if err != nil {
			return nil, fmt.Errorf("spool: unreadable page name %q: %w", name, err)
		}
		pages = append(pages, page{n, filepath.Join(pagesDir, name)})
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].n < pages[j].n })
	out := make([]string, len(pages))
	for i, p := range pages {
		out[i] = p.path
	}
	return out, nil
}

func parsePageNumber(prefix string) (int, error) {
	if prefix == "" {
		return 0, fmt.Errorf("empty page number")
	}
	n := 0
	for _, c := range prefix {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number: %q", prefix)
		}
		n = n*10 + int(c-'0')
	}
	return n, nil
}

// WritePDF streams r into document.pdf (atomically, with fsync). It is the
// caller's job (capture stage, process assembler) to pass real PDF bytes.
func WritePDF(dir string, r io.Reader) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("spool: create job dir: %w", err)
	}
	target := filepath.Join(dir, "document.pdf")
	tmp := target + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("spool: open temp pdf: %w", err)
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("spool: write pdf: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("spool: fsync pdf: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("spool: close pdf: %w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("spool: rename pdf: %w", err)
	}
	return nil
}

// Remove deletes the job directory (recursively). It returns nil when the
// directory is already gone.
func Remove(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("spool: remove %s: %w", dir, err)
	}
	return nil
}

// CleanupSucceeded removes a job directory whose upload succeeded long ago
// enough ago (now - finishedAt >= retain). The caller passes dirs of uploaded
// jobs; this is a safety double-check, so a caller bug cannot delete a fresh
// send. Failed and queued files are never passed here (spec § Jobs and spool).
func CleanupSucceeded(dir string, finishedAt time.Time, retain time.Duration) error {
	if time.Since(finishedAt) < retain {
		return nil
	}
	return Remove(dir)
}
