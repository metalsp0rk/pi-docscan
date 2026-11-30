package config

import "testing"

func validPaperless(entry string) string {
	return "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\n" +
		"destinations:\n  - name: Paperless\n    type: paperless\n" + entry +
		"\n"
}

var paperlessCases = []struct {
	name  string
	entry string
	want  []string
}{
	{"missing base_url", "", []string{"base_url"}},
	{"base_url trailing slash", "    base_url: https://paperless.example/", []string{"base_url", "trailing slash"}},
	{"base_url scheme not http", "    base_url: ftp://paperless.example", []string{"base_url"}},
	{"base_url missing host", "    base_url: https://", []string{"base_url"}},
	{"base_url with path", "    base_url: https://paperless.example/foo", []string{"base_url"}},
	{"base_url with query", "    base_url: https://paperless.example?x=1", []string{"base_url"}},
	{"base_url with fragment", "    base_url: https://paperless.example#x", []string{"base_url"}},
	{"negative tag", "    base_url: https://paperless.example\n    tags: [4, -2]", []string{"tags"}},
	{"negative correspondent", "    base_url: https://paperless.example\n    correspondent: -1", []string{"correspondent"}},
	{"negative document_type", "    base_url: https://paperless.example\n    document_type: -1", []string{"document_type"}},
	{"negative storage_path", "    base_url: https://paperless.example\n    storage_path: -1", []string{"storage_path"}},
	{"bad title template", "    base_url: https://paperless.example\n    title: \"{bogus}\"", []string{"title"}},
	{"custom_fields not JSON", "    base_url: https://paperless.example\n    custom_fields: \"not json\"", []string{"custom_fields"}},
	{"custom_fields scalar", "    base_url: https://paperless.example\n    custom_fields: \"42\"", []string{"custom_fields"}},
	{"paperless rejects sftp field", "    base_url: https://paperless.example\n    host: files.example", []string{"host"}},
	{"paperless rejects path", "    base_url: https://paperless.example\n    path: /tmp/{date}", []string{"path"}},
}

func TestRejectsPaperless(t *testing.T) {
	for _, tt := range paperlessCases {
		t.Run(tt.name, func(t *testing.T) {
			expectRejection(t, writeConfig(t, validPaperless(tt.entry)), tt.want)
		})
	}
}
