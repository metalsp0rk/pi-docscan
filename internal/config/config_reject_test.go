package config

import (
	"strings"
	"testing"
)

// expectRejection loads path via Load and asserts the *ConfigError mentions
// every want substring (in a field, message, or top-level message).
func expectRejection(t *testing.T, path string, want []string) {
	t.Helper()
	_, err := Load(path)
	if err == nil {
		t.Fatalf("Load error = nil; want rejection of: %s", strings.Join(want, ", "))
	}
	ce, ok := err.(*ConfigError)
	if !ok {
		t.Fatalf("Load error type = %T (%v); want *ConfigError", err, err)
	}
	if ce.Path != path {
		t.Fatalf("error path = %q, want %q", ce.Path, path)
	}
	blob := ce.Message
	for _, f := range ce.Fields {
		blob += "\n" + f.Field + " " + f.Message
	}
	for _, w := range want {
		if !strings.Contains(blob, w) {
			t.Errorf("error does not name %q; got: %v", w, err)
		}
	}
}

func expectLoadFails(t *testing.T, path string) *ConfigError {
	t.Helper()
	_, err := Load(path)
	if err == nil {
		t.Fatalf("Load error = nil; want error")
	}
	ce, ok := err.(*ConfigError)
	if !ok {
		t.Fatalf("Load error type = %T (%v)", err, err)
	}
	return ce
}

func expectLoadOK(t *testing.T, path string) *Config {
	t.Helper()
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

const baseYML = `
profiles:
  - name: Letter
    page_size: letter
    mode: gray
    resolution: 300
destinations:
  - name: Share
    type: path
    path: /mnt/scans/{date}/{name}
`
