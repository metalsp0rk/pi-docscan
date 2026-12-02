package config

import (
	"strings"
	"testing"
)

// Issue #75: profiles may pin a scan source; "auto"/empty means the
// intent matrix decides. The value itself is device vocabulary, so
// config only trims and stores — capture checks it against the device.
func TestProfileSourceParses(t *testing.T) {
	yaml := strings.Replace(validConfigYAML, "page_size: letter", "page_size: letter\n    source: \"Transparency\"", 1)
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, p := range cfg.Profiles {
		if p.PageSize == "letter" {
			found = true
			if p.Source == nil || *p.Source != "Transparency" {
				t.Fatalf("source not parsed: %+v", p.Source)
			}
		}
	}
	if !found {
		t.Fatal("letter profile not found")
	}
}

func TestProfileSourceAutoMeansUnset(t *testing.T) {
	for _, v := range []string{"auto", "AUTO", "", "   "} {
		yaml := strings.Replace(validConfigYAML, "page_size: letter", "page_size: letter\n    source: \""+v+"\"", 1)
		cfg, err := Load(writeConfig(t, yaml))
		if err != nil {
			t.Fatalf("source %q: %v", v, err)
		}
		for _, p := range cfg.Profiles {
			if p.PageSize == "letter" && p.Source != nil {
				t.Fatalf("source %q must resolve to unset", v)
			}
		}
	}
}
