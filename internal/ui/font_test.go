package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// realFont copies the repository's shipped font into dir under its real
// name, so loader tests exercise the actual bytes (and prove the file is
// committed and sane).
func realFont(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "fonts", FontFileName))
	if err != nil {
		t.Fatalf("read repo font: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, FontFileName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLoadPanelFontFindsFirstDir(t *testing.T) {
	first := realFont(t, t.TempDir())
	second := realFont(t, t.TempDir())
	data, path, err := LoadPanelFont(first, second)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != first {
		t.Fatalf("loaded from %q, want the first dir %q", path, first)
	}
	if err := ValidatePanelFont(data); err != nil {
		t.Fatalf("shipped font invalid: %v", err)
	}
	if len(data) < 100_000 {
		t.Fatalf("shipped font suspiciously small: %d bytes", len(data))
	}
}

func TestLoadPanelFontMissingNamesEveryPath(t *testing.T) {
	empty := t.TempDir()
	_, _, err := LoadPanelFont(empty)
	if err == nil {
		t.Fatal("missing font must be an error")
	}
	msg := err.Error()
	for _, want := range []string{FontFileName, filepath.Join(empty, FontFileName), SystemFontsDir} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error must name %q:\n%s", want, msg)
		}
	}
	// And it must say how to fix it, not just fail.
	if !strings.Contains(msg, "install it to") {
		t.Fatalf("error must be actionable:\n%s", msg)
	}
}

func TestLoadPanelFontGarbageIsFatalNotSkipped(t *testing.T) {
	dir := t.TempDir()
	garbage := strings.Repeat("<!doctype html> not a font. ", 200)
	if err := os.WriteFile(filepath.Join(dir, FontFileName), []byte(garbage), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := LoadPanelFont(dir)
	if err == nil {
		t.Fatal("a corrupt font under the right name must not be skipped silently")
	}
	if !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("err = %v, want unreadable naming the candidate", err)
	}
}

func TestValidatePanelFont(t *testing.T) {
	tests := []struct {
		name    string
		data    []byte
		wantErr bool
	}{
		{"empty", nil, true},
		{"tiny sfnt", []byte("\x00\x01\x00\x00" + strings.Repeat("\x00", 1024)), false},
		{"otto header", append([]byte("OTTO"), make([]byte, 2048)...), false},
		{"oversized text", []byte(strings.Repeat("The quick brown fox. ", 200)), true},
		{"truncated real font below bound", make([]byte, 512), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidatePanelFont(tc.data)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidatePanelFont err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestShippedFontIsValidSfnt(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "fonts", FontFileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePanelFont(data); err != nil {
		t.Fatalf("repo fonts/%s invalid: %v", FontFileName, err)
	}
	license, err := os.ReadFile(filepath.Join("..", "..", "fonts", "LICENSE-DejaVu.txt"))
	if err != nil {
		t.Fatal(err)
	}
	// The DejaVu copyfont bundles the Bitstream Vera notice; it must ship
	// with the font (the license requires it).
	if !strings.Contains(string(license), "Bitstream") {
		t.Fatal("the DejaVu/Bitstream license text must ship with the font")
	}
}
