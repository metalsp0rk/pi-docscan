package dest

import (
	"fmt"
	"strings"
)

// TemplateKind identifies which kind of template a string is validated
// against. The allowed placeholders and the shape of the template differ by
// kind, so validation and errors are always per kind.
type TemplateKind string

const (
	// TemplateTitle validates the paperless title template.
	TemplateTitle TemplateKind = "title"
	// TemplatePath validates a file/SFTP path template.
	TemplatePath TemplateKind = "path"
)

func placeholders(kind TemplateKind) []string {
	switch kind {
	case TemplateTitle:
		return []string{"date", "profile"}
	case TemplatePath:
		return []string{"date", "time", "profile", "job", "name"}
	default:
		return nil
	}
}

// Placeholders returns the allowed placeholder names for a template kind, in
// a stable order. It returns nil for an unknown kind. Resolution and
// path-containment enforcement are issue #12; this package only validates.
func Placeholders(kind TemplateKind) []string {
	return append([]string(nil), placeholders(kind)...)
}

// Template is a validated template. It carries no render logic.
type Template struct {
	kind TemplateKind
	raw  string
	used []string // placeholders actually used, in order of first appearance
}

func (t Template) Kind() TemplateKind { return t.kind }

func (t Template) Raw() string { return t.raw }

// Placeholders returns the placeholders actually used in the template, in
// order of first appearance, deduplicated.
func (t Template) Placeholders() []string { return append([]string(nil), t.used...) }

// ParseTemplate parses and validates s for kind, returning the validated
// template. Kinds are strict: an unknown kind is an error. It rejects an
// empty template, a NUL byte, an unknown placeholder, an unbalanced '{', a
// '..' segment, and an absolute segment inside a relative template. The
// returned template carries no render logic; runtime resolution and path
// containment are issue #12.
func ParseTemplate(kind TemplateKind, s string) (Template, error) {
	allowed := placeholders(kind)
	if len(allowed) == 0 {
		return Template{}, fmt.Errorf("dest: unknown template kind %q", kind)
	}
	if s == "" {
		return Template{}, fmt.Errorf("dest: empty %s template", kind)
	}
	if strings.ContainsRune(s, 0) {
		return Template{}, fmt.Errorf("dest: %s template contains a NUL byte", kind)
	}
	used, err := scanPlaceholders(kind, s, allowed)
	if err != nil {
		return Template{}, err
	}
	if err := checkSegments(kind, s); err != nil {
		return Template{}, err
	}
	return Template{kind: kind, raw: s, used: used}, nil
}

// ValidateTemplate returns an error when s is not a valid template for kind.
func ValidateTemplate(kind TemplateKind, s string) error {
	_, err := ParseTemplate(kind, s)
	return err
}

func scanPlaceholders(kind TemplateKind, s string, allowed []string) ([]string, error) {
	allowedSet := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		allowedSet[name] = true
	}
	var used []string
	seen := map[string]bool{}
	i := 0
	for i < len(s) {
		if s[i] != '{' {
			i++
			continue
		}
		end := strings.Index(s[i:], "}")
		if end < 0 {
			return nil, fmt.Errorf("dest: unbalanced '{' in %s template %q", kind, s)
		}
		name := s[i+1 : i+end]
		if !allowedSet[name] {
			return nil, fmt.Errorf("dest: unknown placeholder %q in %s template", "{"+name+"}", kind)
		}
		if !seen[name] {
			seen[name] = true
			used = append(used, name)
		}
		i += end + 1
	}
	return used, nil
}

func checkSegments(kind TemplateKind, s string) error {
	// Split on '/'. Absolute templates (leading '/') are allowed — see
	// docs/specification.md's config samples. What must never happen is a
	// '..' segment, which could escape the destination root after
	// placeholder substitution. A relative template can never contain a
	// second absolute segment: every '/' inside a template is a separator,
	// so no segment can begin with '/'. The HasPrefix check stays so the
	// rule is explicit in one place.
	segments := strings.Split(s, "/")
	for _, segment := range segments {
		if segment == ".." {
			return fmt.Errorf("dest: '..' path segment is not allowed in %s template", kind)
		}
		if strings.HasPrefix(segment, "/") {
			return fmt.Errorf("dest: absolute segment %q is not allowed in a relative %s template", segment, kind)
		}
	}
	return nil
}
