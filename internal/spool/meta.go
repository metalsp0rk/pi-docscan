package spool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// writeFileAtomic writes data to tmp (0600) and renames it into place.
// Callers pass a tmp path in the same directory as the target.
func writeFileAtomic(tmp string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("spool: open temp file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("spool: write temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("spool: fsync temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("spool: close temp file: %w", err)
	}
	return nil
}

// WriteMeta writes meta.json atomically (temp file, fsync, rename). The caller
// passes whatever struct it wants — spool does not own jobs' meta shape — and
// meta.json is a convenience copy; SQLite stays the source of truth.
func WriteMeta(dir string, meta any) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("spool: create job dir: %w", err)
	}
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("spool: marshal meta: %w", err)
	}
	target := filepath.Join(dir, "meta.json")
	tmp := target + ".tmp"
	if err := writeFileAtomic(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("spool: rename meta: %w", err)
	}
	return nil
}

// ReadMeta reads meta.json and unmarshals it into out (a pointer to the
// struct the caller wants). The error names the file when it is missing.
func ReadMeta(dir string, out any) error {
	data, err := os.ReadFile(filepath.Join(dir, "meta.json"))
	if err != nil {
		return fmt.Errorf("spool: read meta: %w", err)
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("spool: unmarshal meta: %w", err)
	}
	return nil
}
