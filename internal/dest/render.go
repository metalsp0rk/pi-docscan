package dest

import (
	"fmt"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// dateLayout and timeLayout are the wire formats from spec § Destinations:
// {date} is YYYY-MM-DD local, {time} is HHMMSS.
const (
	dateLayout = "2006-01-02"
	timeLayout = "150405"

	// maxProfileBytes bounds the sanitized profile so a pathological
	// profile name cannot push the generated filename past filesystem
	// limits. Truncation happens on a rune boundary.
	maxProfileBytes = 64
)

// Context carries the per-job values a template can reference. When is the
// scan time in local time; the formats above render it as-is.
type Context struct {
	When    time.Time
	Profile string // raw profile name from config
	JobID   string // job UUID
}

// SanitizeProfile maps a profile name to a single, always-safe path segment:
// letters and digits are kept; spaces, underscores, and hyphens become a
// single hyphen; every other rune becomes a hyphen and hyphens collapse;
// leading and trailing hyphens are trimmed; the result is truncated to
// maxProfileBytes on a rune boundary. An empty or punctuation-only name
// becomes "profile". The result is never "", "." or ".." and never contains
// a path separator.
func SanitizeProfile(name string) string {
	var b strings.Builder
	for _, r := range name {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			// Everything else (space, '-', '_', '/', '.', control,
			// emoji, ...) becomes a hyphen so adjacent kept runes do
			// not silently fuse into one word.
			b.WriteByte('-')
		}
	}
	s := b.String()
	for strings.Contains(s, "--") {
		s = strings.ReplaceAll(s, "--", "-")
	}
	s = strings.Trim(s, "-")
	for len(s) > maxProfileBytes {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	s = strings.Trim(s, "-")
	if s == "" || s == "." || s == ".." {
		return "profile"
	}
	return s
}

// jobToken returns the {job} value: the first 8 hex characters of the job
// id, lowercase, ignoring the UUID's dashes. An id without 8 hex characters
// is a caller error; templates must not paper over a corrupt job id.
func jobToken(jobID string) (string, error) {
	var hex strings.Builder
	for _, r := range jobID {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			hex.WriteRune(unicode.ToLower(r))
			if hex.Len() == 8 {
				return hex.String(), nil
			}
		}
	}
	return "", fmt.Errorf("dest: job id %q has fewer than 8 hex characters", jobID)
}

// Filename renders the fixed generated filename
// `{date}-{time}-{profile}-{job}.pdf` (spec § Destinations: {name} in a path
// template is the generated filename).
func Filename(ctx Context) (string, error) {
	token, err := jobToken(ctx.JobID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s-%s-%s.pdf",
		ctx.When.Format(dateLayout), ctx.When.Format(timeLayout),
		SanitizeProfile(ctx.Profile), token), nil
}

// render substitutes placeholders in t. Values are safe by construction:
// dates and times are digits and separators, {profile} is sanitized to a
// single segment, {job} is hex, and {name} is assembled only from those.
// Unknown placeholders cannot appear because ParseTemplate rejected them.
func render(t Template, ctx Context) (string, error) {
	var b strings.Builder
	s := t.raw
	for len(s) > 0 {
		i := strings.IndexByte(s, '{')
		if i < 0 {
			b.WriteString(s)
			break
		}
		b.WriteString(s[:i])
		s = s[i+1:]
		end := strings.IndexByte(s, '}')
		if end < 0 {
			// Unbalanced: ParseTemplate rejects this, so it cannot
			// happen for a validated template. Fail closed anyway.
			return "", fmt.Errorf("dest: unbalanced '{' in %s template", t.kind)
		}
		name := s[:end]
		s = s[end+1:]
		v, err := value(name, ctx)
		if err != nil {
			return "", err
		}
		b.WriteString(v)
	}
	return b.String(), nil
}

func value(name string, ctx Context) (string, error) {
	switch name {
	case "date":
		return ctx.When.Format(dateLayout), nil
	case "time":
		return ctx.When.Format(timeLayout), nil
	case "profile":
		return SanitizeProfile(ctx.Profile), nil
	case "job":
		return jobToken(ctx.JobID)
	case "name":
		return Filename(ctx)
	default:
		return "", fmt.Errorf("dest: unknown placeholder %q", name)
	}
}

// RenderTitle renders a paperless title template. Titles are not paths, so
// only placeholder validity and the job-id format are checked.
func RenderTitle(t Template, ctx Context) (string, error) {
	if t.kind != TemplateTitle {
		return "", fmt.Errorf("dest: RenderTitle called on %s template", t.kind)
	}
	return render(t, ctx)
}

// ResolvePath renders a file/SFTP path template and returns the final path.
// It refuses, rather than cleans, anything the containment rules cannot
// guarantee: the rendered path must already equal its own Clean form, must
// not contain a "." or ".." or empty segment, and must stay under the
// template's static root — the leading directory segments before the first
// placeholder (spec § Destinations: the resolved path stays under the
// destination root). Substituted values cannot introduce separators or dots
// (see render), so these checks are the second, independent line of defense.
func ResolvePath(t Template, ctx Context) (string, error) {
	if t.kind != TemplatePath {
		return "", fmt.Errorf("dest: ResolvePath called on %s template", t.kind)
	}
	rendered, err := render(t, ctx)
	if err != nil {
		return "", err
	}
	if rendered == "" {
		return "", fmt.Errorf("dest: path template renders to an empty path")
	}
	if strings.ContainsRune(rendered, 0) {
		return "", fmt.Errorf("dest: path template renders to a path containing NUL")
	}
	if cleaned := path.Clean(rendered); cleaned != rendered {
		return "", fmt.Errorf("dest: path %q is not in clean form", rendered)
	}
	for _, segment := range strings.Split(strings.Trim(rendered, "/"), "/") {
		if segment == ".." || segment == "." || segment == "" {
			return "", fmt.Errorf("dest: path %q contains a forbidden segment", rendered)
		}
	}
	root := staticRoot(t.raw)
	if root != "" && root != "/" && !strings.HasPrefix(rendered, root+"/") {
		return "", fmt.Errorf("dest: path %q escapes the destination root %q", rendered, root)
	}
	return rendered, nil
}

// staticRoot returns the leading, placeholder-free directory of a path
// template: "/mnt/scans/{date}/{name}" → "/mnt/scans"; "{date}/{name}" → ""
// (no static root). It stops at the first segment containing a brace;
// template validation already guarantees no ".." and no inner absolute
// segment.
func staticRoot(raw string) string {
	abs := strings.HasPrefix(raw, "/")
	segments := strings.Split(strings.Trim(raw, "/"), "/")
	var kept []string
	for _, segment := range segments {
		if strings.ContainsAny(segment, "{}") {
			break
		}
		kept = append(kept, segment)
	}
	if len(kept) == 0 {
		return ""
	}
	if abs {
		return "/" + strings.Join(kept, "/")
	}
	return strings.Join(kept, "/")
}
