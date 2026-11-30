package config

import "testing"

func validProfileEntry(entry string) string {
	return "profiles:\n" + entry + "\n" + "destinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{date}\n"
}

var profileCases = []struct {
	name  string
	entry string
	want  []string
}{
	{"missing name", "  - page_size: letter\n    mode: gray\n    resolution: 300", []string{"name"}},
	{"blank name", "  - name: \"\"\n    page_size: letter\n    mode: gray\n    resolution: 300", []string{"name"}},
	{"missing page_size", "  - name: Letter\n    mode: gray\n    resolution: 300", []string{"page_size"}},
	{"bad page_size", "  - name: Letter\n    page_size: tabloid\n    mode: gray\n    resolution: 300", []string{"page_size"}},
	{"missing mode", "  - name: Letter\n    page_size: letter\n    resolution: 300", []string{"mode"}},
	{"bad mode", "  - name: Letter\n    page_size: letter\n    mode: sepia\n    resolution: 300", []string{"mode"}},
	{"missing resolution", "  - name: Letter\n    page_size: letter\n    mode: gray", []string{"resolution"}},
	{"bad resolution", "  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 299", []string{"resolution"}},
	{"bad ocr", "  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\n    ocr: sometimes", []string{"ocr"}},
	{"bad ocr_language", "  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\n    ocr_language: \"\"", []string{"ocr_language"}},
	{"width_mm not photo", "  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\n    width_mm: 100\n    height_mm: 100", []string{"width_mm"}},
	{"width_mm photo only", "  - name: Photo\n    page_size: photo\n    mode: color\n    resolution: 300\n    width_mm: 100", []string{"width_mm"}},
	{"width_mm negative", "  - name: Photo\n    page_size: photo\n    mode: color\n    resolution: 300\n    width_mm: 0\n    height_mm: 100", []string{"width_mm"}},
	{"height_mm negative", "  - name: Photo\n    page_size: photo\n    mode: color\n    resolution: 300\n    width_mm: 100\n    height_mm: 0", []string{"height_mm"}},
	{"duplicate profile", "  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\n  - name: Letter\n    page_size: a4\n    mode: gray\n    resolution: 200", []string{"duplicate"}},
	{"empty profiles", "", []string{"profiles"}},
}

func TestRejectsProfiles(t *testing.T) {
	for _, tt := range profileCases {
		t.Run(tt.name, func(t *testing.T) {
			if tt.entry == "" {
				// empty profiles list — the "entry" is the YAML for profiles alone.
				yaml := "profiles: []\ndestinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{date}\n"
				expectRejection(t, writeConfig(t, yaml), tt.want)
				return
			}
			expectRejection(t, writeConfig(t, validProfileEntry(tt.entry)), tt.want)
		})
	}
}
