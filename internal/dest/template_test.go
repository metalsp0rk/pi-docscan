package dest

import (
	"strings"
	"testing"
)

func TestParseTemplate(t *testing.T) {
	tests := []struct {
		name     string
		kind     TemplateKind
		template string
		wantErr  bool
		errPart  string // substring expected in the error, when wantErr
		wantUsed []string
	}{
		{"title: date only", TemplateTitle, "{date}", false, "", []string{"date"}},
		{"title: profile only", TemplateTitle, "{profile}", false, "", []string{"profile"}},
		{"title: date plus profile", TemplateTitle, "{date} {profile}", false, "", []string{"date", "profile"}},
		{"title: full sample", TemplateTitle, "{date} {profile}", false, "", []string{"date", "profile"}},
		{"path: default filename", TemplatePath, "{date}-{time}-{profile}-{job}.pdf", false, "", []string{"date", "time", "profile", "job"}},
		{"path: keep name", TemplatePath, "{date}/{name}", false, "", []string{"date", "name"}},
		{"path: sftp sample", TemplatePath, "/incoming/{date}/{name}", false, "", []string{"date", "name"}},
		{"path: absolute sample", TemplatePath, "/mnt/scans/{date}/{name}", false, "", []string{"date", "name"}},
		{"path: only job", TemplatePath, "{job}", false, "", []string{"job"}},
		{"path: all placeholders", TemplatePath, "{date}_{time}_{profile}_{job}_{name}", false, "", []string{"date", "time", "profile", "job", "name"}},
		{"path: literal text with placeholders", TemplatePath, "/in/{date}/{name}.pdf", false, "", []string{"date", "name"}},
		{"path: duplicate placeholder is fine", TemplatePath, "{date}-{date}", false, "", []string{"date"}},
		{"unknown kind", TemplateKind("bogus"), "{date}", true, "unknown template kind", nil},
		{"empty title", TemplateTitle, "", true, "empty", nil},
		{"empty path", TemplatePath, "", true, "empty", nil},
		{"NUL byte", TemplatePath, "{date}\x00{name}", true, "NUL", nil},
		{"unbalanced brace", TemplateTitle, "{date", true, "unbalanced", nil},
		{"title: time not allowed", TemplateTitle, "{time}", true, "unknown placeholder", nil},
		{"title: name not allowed", TemplateTitle, "{name}", true, "unknown placeholder", nil},
		{"title: job not allowed", TemplateTitle, "{job}", true, "unknown placeholder", nil},
		{"path: unknown placeholder", TemplatePath, "{foo}", true, "unknown placeholder", nil},
		{"path: misspelled placeholder", TemplatePath, "{date} {prfile}", true, "unknown placeholder", nil},
		{"path: empty placeholder", TemplatePath, "{}", true, "unknown placeholder", nil},
		{"path: unknown kind placeholder", TemplateTitle, "{date} {time}", true, "unknown placeholder", nil},
		{"path: dot dot root", TemplatePath, "..", true, "..", nil},
		{"path: dot dot middle", TemplatePath, "{date}/../{name}", true, "..", nil},
		{"path: dot dot tail", TemplatePath, "{date}/{name}/..", true, "..", nil},
		{"path: dot dot absolute", TemplatePath, "/mnt/scans/{date}/../{name}", true, "..", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmpl, err := ParseTemplate(tt.kind, tt.template)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseTemplate(%q) = %+v, want error", tt.template, tmpl)
				}
				if tt.errPart != "" && !strings.Contains(err.Error(), tt.errPart) {
					t.Fatalf("ParseTemplate(%q) error = %q, want substring %q", tt.template, err.Error(), tt.errPart)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseTemplate(%q) error = %v", tt.template, err)
			}
			if tmpl.Raw() != tt.template {
				t.Fatalf("Raw() = %q, want %q", tmpl.Raw(), tt.template)
			}
			if tmpl.Kind() != tt.kind {
				t.Fatalf("Kind() = %q, want %q", tmpl.Kind(), tt.kind)
			}
			got := tmpl.Placeholders()
			if len(got) != len(tt.wantUsed) {
				t.Fatalf("Placeholders() = %v, want %v", got, tt.wantUsed)
			}
			for i := range got {
				if got[i] != tt.wantUsed[i] {
					t.Fatalf("Placeholders() = %v, want %v", got, tt.wantUsed)
				}
			}
		})
	}
}

func TestValidateTemplate(t *testing.T) {
	if err := ValidateTemplate(TemplatePath, "{date}-{time}-{profile}-{job}.pdf"); err != nil {
		t.Fatalf("ValidateTemplate valid = %v", err)
	}
	if err := ValidateTemplate(TemplateTitle, "{time}"); err == nil {
		t.Fatal("ValidateTemplate invalid = nil, want error")
	}
}

func TestPlaceholders(t *testing.T) {
	tests := []struct {
		kind TemplateKind
		want []string
	}{
		{TemplateTitle, []string{"date", "profile"}},
		{TemplatePath, []string{"date", "time", "profile", "job", "name"}},
		{"bogus", nil},
	}
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			got := Placeholders(tt.kind)
			if len(got) != len(tt.want) {
				t.Fatalf("Placeholders(%q) = %v, want %v", tt.kind, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("Placeholders(%q) = %v, want %v", tt.kind, got, tt.want)
				}
			}
		})
	}
}
