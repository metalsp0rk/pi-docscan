package config

import (
	"fmt"
	"strings"
)

// FieldError describes a single problem found in the config file: one field,
// one message. The file path is carried by ConfigError, not per error, so a
// panel can render "path: field: message" without re-scanning.
type FieldError struct {
	Field   string // dotted path, e.g. "profiles[1].page_size" or "destinations[2].path"
	Message string
}

func (e FieldError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// ConfigError is the single error type returned by Load: file/parse failures
// (Fields empty, Message set) and validation failures (Fields populated).
type ConfigError struct {
	Path    string // file path that was loaded, or empty if not yet known
	Fields  []FieldError
	Message string // set only when the file itself could not be read or parsed
}

func (e *ConfigError) Error() string {
	if len(e.Fields) > 0 {
		lines := make([]string, 0, len(e.Fields))
		for _, f := range e.Fields {
			lines = append(lines, f.Error())
		}
		return strings.Join(lines, "\n")
	}
	if e.Message != "" {
		if e.Path != "" {
			return fmt.Sprintf("%s: %s", e.Path, e.Message)
		}
		return e.Message
	}
	return "invalid configuration"
}

func (e *ConfigError) String() string { return e.Error() }

func (e *ConfigError) Field(i int) FieldError {
	if i < 0 || i >= len(e.Fields) {
		return FieldError{}
	}
	return e.Fields[i]
}

func (e *ConfigError) FieldCount() int { return len(e.Fields) }
