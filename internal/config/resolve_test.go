package config

import "testing"

func TestResolvePath(t *testing.T) {
	t.Run("flag wins", func(t *testing.T) {
		t.Setenv("DOCSCAN_CONFIG", "/env/path.yaml")
		if got := ResolvePath("/flag/path.yaml"); got != "/flag/path.yaml" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("env when flag empty", func(t *testing.T) {
		t.Setenv("DOCSCAN_CONFIG", "/env/path.yaml")
		if got := ResolvePath(""); got != "/env/path.yaml" {
			t.Errorf("got %q", got)
		}
	})
	t.Run("default when both empty", func(t *testing.T) {
		t.Setenv("DOCSCAN_CONFIG", "")
		if got := ResolvePath(""); got != DefaultPath {
			t.Errorf("got %q", got)
		}
	})
}
