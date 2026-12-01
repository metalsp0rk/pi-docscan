package config

import (
	"strings"
	"testing"
)

// TestPageSizeCardValidated: "card" (business card, issue #52) passes
// validation; the never-implemented "id" stays rejected, matching the
// scan layer and the Settings short list.
func TestPageSizeCardValidated(t *testing.T) {
	ok := strings.Replace(validConfigYAML, "page_size: letter", "page_size: card", 1)
	if _, err := Load(writeConfig(t, ok)); err != nil {
		t.Errorf("card must validate: %v", err)
	}
	bad := strings.Replace(validConfigYAML, "page_size: letter", "page_size: id", 1)
	_, err := Load(writeConfig(t, bad))
	if err == nil || !strings.Contains(err.Error(), "page_size") {
		t.Fatalf("err = %v, want a page_size rejection", err)
	}
}
