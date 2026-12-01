package dest

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// scanWhen is a fixed local time: 2026-12-01 09:07:05 in a -05:00 zone.
// Rendering must use the wall clock of the provided zone as-is.
var scanWhen = time.Date(2026, 12, 1, 9, 7, 5, 0, time.FixedZone("scan", -5*3600))

func testContext(profile string) Context {
	return Context{When: scanWhen, Profile: profile, JobID: "550e8400-e29b-41d4-a716-446655440000"}
}

func TestSanitizeProfile(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain", "Letter", "Letter"},
		{"spaces to hyphens", "Receipt Long Receipt", "Receipt-Long-Receipt"},
		{"underscores and hyphens fold", "a_b-c", "a-b-c"},
		{"collapse runs", "  many   spaces  ", "many-spaces"},
		{"slashes dropped", "a/b/c", "a-b-c"},
		{"dotdot neutralized", "../..", "profile"},
		{"dot neutralized", ".", "profile"},
		{"empty", "", "profile"},
		{"punctuation only", "!?@#$%", "profile"},
		{"leading dot segment", "..hidden", "hidden"},
		{"unicode letters kept", "Café Naïve 中", "Café-Naïve-中"},
		{"emoji dropped", "😀 Scan", "Scan"},
		{"digits kept", "Scan9000", "Scan9000"},
		{"mixed dangerous", `2026/../etc"passwd"`, "2026-etc-passwd"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := SanitizeProfile(tc.in)
			if got != tc.want {
				t.Fatalf("SanitizeProfile(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if got == "" || got == "." || got == ".." {
				t.Fatalf("SanitizeProfile(%q) = %q: must never be empty or a dot segment", tc.in, got)
			}
			if strings.Contains(got, "/") || strings.Contains(got, `\`) {
				t.Fatalf("SanitizeProfile(%q) = %q: contains a separator", tc.in, got)
			}
		})
	}
}

func TestSanitizeProfileTruncatesToBound(t *testing.T) {
	long := strings.Repeat("é", 200) // multi-byte runes
	got := SanitizeProfile(long)
	if len(got) > maxProfileBytes {
		t.Fatalf("len = %d bytes, want <= %d", len(got), maxProfileBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("truncation split a rune: %q", got)
	}
	// Mixed-width names must also stay valid and bounded.
	mixed := strings.Repeat("aé 😀", 100)
	got = SanitizeProfile(mixed)
	if len(got) > maxProfileBytes || !utf8.ValidString(got) {
		t.Fatalf("mixed truncation: len=%d valid=%v %q", len(got), utf8.ValidString(got), got)
	}
}

func TestJobToken(t *testing.T) {
	tests := []struct {
		name, in, want string
		wantErr        bool
	}{
		{"canonical uuid", "550e8400-e29b-41d4-a716-446655440000", "550e8400", false},
		{"uppercase lowercased", "550E8400E29B41D4A716446655440000", "550e8400", false},
		{"dashes ignored", "5-5-0-e-8-4-0-0-e", "550e8400", false},
		{"too short", "abc12", "", true},
		{"not hex", "zzzzzzzzzzzz", "", true},
		{"empty", "", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := jobToken(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("jobToken(%q) = %q, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("jobToken(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("jobToken(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestFilename(t *testing.T) {
	ctx := testContext("Letter")
	got, err := Filename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := "2026-12-01-090705-Letter-550e8400.pdf"
	if got != want {
		t.Fatalf("Filename = %q, want %q", got, want)
	}
	if _, err := Filename(Context{When: scanWhen, Profile: "x", JobID: "nope"}); err == nil {
		t.Fatal("want error for job id without 8 hex chars")
	}
}

func TestRenderTitle(t *testing.T) {
	ctx := testContext("Receipt")
	tests := []struct {
		name, tmpl, want string
	}{
		{"default", "{date} {profile}", "2026-12-01 Receipt"},
		{"profile only", "{profile}", "Receipt"},
		{"literal plus date", "Scan {date} done", "Scan 2026-12-01 done"},
		{"profile sanitized", "{profile}", "Receipt"},
		{"repeated placeholder", "{profile}/{profile}", "Receipt/Receipt"},
		{"no placeholders", "fixed title", "fixed title"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmpl, err := ParseTemplate(TemplateTitle, tc.tmpl)
			if err != nil {
				t.Fatalf("ParseTemplate(%q): %v", tc.tmpl, err)
			}
			got, err := RenderTitle(tmpl, ctx)
			if err != nil {
				t.Fatalf("RenderTitle(%q): %v", tc.tmpl, err)
			}
			if got != tc.want {
				t.Fatalf("RenderTitle(%q) = %q, want %q", tc.tmpl, got, tc.want)
			}
		})
	}

	// A malicious profile cannot inject a second segment or a dot segment
	// into a title either.
	tmpl, _ := ParseTemplate(TemplateTitle, "{date} {profile}")
	got, err := RenderTitle(tmpl, testContext("../../etc"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "2026-12-01 etc"; got != want {
		t.Fatalf("escape attempted: got %q, want %q", got, want)
	}
}

func TestRenderTitleRejectsPathKind(t *testing.T) {
	tmpl, err := ParseTemplate(TemplatePath, "/a/{name}")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RenderTitle(tmpl, testContext("Letter")); err == nil {
		t.Fatal("want kind mismatch error")
	}
}

func TestResolvePath(t *testing.T) {
	ctx := testContext("Letter")
	filename := "2026-12-01-090705-Letter-550e8400.pdf"
	tests := []struct {
		name, tmpl, want string
	}{
		{"spec path sample", "/mnt/scans/{date}/{name}", "/mnt/scans/2026-12-01/" + filename},
		{"spec sftp sample", "/incoming/{date}/{name}", "/incoming/2026-12-01/" + filename},
		{"explicit components", "/{date}/{time}-{profile}-{job}.pdf", "/2026-12-01/090705-Letter-550e8400.pdf"},
		{"relative template", "{date}/{name}", "2026-12-01/" + filename},
		{"filename only", "{name}", filename},
		{"no name placeholder", "/incoming/{date}", "/incoming/2026-12-01"},
		{"deep static root kept", "/a/b/{profile}/{name}", "/a/b/Letter/" + filename},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmpl, err := ParseTemplate(TemplatePath, tc.tmpl)
			if err != nil {
				t.Fatalf("ParseTemplate(%q): %v", tc.tmpl, err)
			}
			got, err := ResolvePath(tmpl, ctx)
			if err != nil {
				t.Fatalf("ResolvePath(%q): %v", tc.tmpl, err)
			}
			if got != tc.want {
				t.Fatalf("ResolvePath(%q) = %q, want %q", tc.tmpl, got, tc.want)
			}
		})
	}
}

func TestResolvePathContainment(t *testing.T) {
	// No profile, however hostile, can escape the static root: the
	// rendered path must keep the static prefix and stay clean.
	hostile := []string{
		"../../etc/passwd", "/etc", "..", ".", "a/../../../b",
		"..\\..\\windows", "percent%2e%2e", "\x00", " ",
		strings.Repeat("../", 50) + "escape",
	}
	tmpl, err := ParseTemplate(TemplatePath, "/mnt/scans/{date}/{profile}/{name}")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range hostile {
		got, err := ResolvePath(tmpl, testContext(p))
		if err != nil {
			t.Fatalf("profile %q: unexpected error %v", p, err)
		}
		if !strings.HasPrefix(got, "/mnt/scans/2026-12-01/") {
			t.Fatalf("profile %q escaped: %q", p, got)
		}
		if strings.Contains(got, "..") {
			t.Fatalf("profile %q left a dot segment: %q", p, got)
		}
	}
}

func TestResolvePathRejections(t *testing.T) {
	tests := []struct {
		name string
		tmpl string // must pass ParseTemplate; rejection happens at resolve
	}{
		{"empty rendered segment", "/a//{name}"}, // renders "a" dir with empty segment
		{"trailing slash", "/a/{date}/"},         // renders "/a/2026-12-01/"
		{"unclean dot segment", "/a/./{name}"},   // "/a/./x.pdf" != Clean
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tmpl, err := ParseTemplate(TemplatePath, tc.tmpl)
			if err != nil {
				t.Fatalf("ParseTemplate(%q) unexpectedly rejected: %v", tc.tmpl, err)
			}
			if got, err := ResolvePath(tmpl, testContext("Letter")); err == nil {
				t.Fatalf("ResolvePath(%q) = %q, want rejection", tc.tmpl, got)
			}
		})
	}
}

func TestResolvePathRejectsTitleKind(t *testing.T) {
	tmpl, _ := ParseTemplate(TemplateTitle, "{date} {profile}")
	if _, err := ResolvePath(tmpl, testContext("Letter")); err == nil {
		t.Fatal("want kind mismatch error")
	}
}

func TestStaticRoot(t *testing.T) {
	tests := []struct{ tmpl, want string }{
		{"/mnt/scans/{date}/{name}", "/mnt/scans"},
		{"/incoming/{date}/{name}", "/incoming"},
		{"{date}/{name}", ""},
		{"{name}", ""},
		{"/a/b/c.pdf", "/a/b/c.pdf"},
		{"sub/{name}", "sub"},
	}
	for _, tc := range tests {
		if got := staticRoot(tc.tmpl); got != tc.want {
			t.Errorf("staticRoot(%q) = %q, want %q", tc.tmpl, got, tc.want)
		}
	}
}
