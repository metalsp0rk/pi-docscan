package config

import (
	"strings"
	"testing"
)

// KnownFields(true) must reject unknown keys at every nesting level, naming
// the offending key — top level, profile item, destination item, and
// per-section scalar blocks.
func TestStrictDecodeRejectsUnknownKeys(t *testing.T) {
	base := `display:
  width: 800
  height: 480
pipeline:
  ocr: auto
  ocr_language: eng
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
destinations:
  - name: Share
    type: path
    path: /mnt/scans/{date}-{name}
spool:
  dir: /var/spool/docscan
state:
  db: /var/lib/docscan/state.db
`
	cases := []struct {
		name      string
		mutate    func(src string) string
		wantField string
	}{
		{"top level", func(s string) string { return s + "frobnicator: true\n" }, "frobnicator"},
		{"profile item", func(s string) string {
			return strings.Replace(s, "    resolution: 300\n", "    resolution: 300\n    blorp: nope\n", 1)
		}, "blorp"},
		{"destination item", func(s string) string {
			return strings.Replace(s, "    type: path\n", "    type: path\n    eleventy: 11\n", 1)
		}, "eleventy"},
		{"pipeline block", func(s string) string {
			return strings.Replace(s, "  ocr_language: eng\n", "  ocr_language: eng\n  sharpon: false\n", 1)
		}, "sharpon"},
		{"spool block", func(s string) string {
			return strings.Replace(s, "  dir: /var/spool/docscan\n", "  dir: /var/spool/docscan\n  retained: 24h\n", 1)
		}, "retained"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.mutate(base)
			_, err := Load(writeConfig(t, src))
			if err == nil {
				t.Fatalf("expected error for unknown key in %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.wantField) {
				t.Errorf("error %q should name the offending key %q", err, tc.wantField)
			}
		})
	}
}
