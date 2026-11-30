package config

import (
	"strings"
	"testing"
)

func TestRejectsUnknownKeys(t *testing.T) {
	cases := map[string]string{
		"top level bogus":       "bogus: 1\n" + baseYML,
		"profile bogus":         "profiles:\n  - name: Letter\n    bogus: 1\n    page_size: letter\n    mode: gray\n    resolution: 300\n" + "destinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{date}\n",
		"pipeline bogus":        "pipeline:\n  unknown_key: true\n" + baseYML,
		"destination bogus key": "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n  - name: Share\n    type: path\n    bogus: 1\n    path: /mnt/scans/{date}\n",
	}
	for name, yaml := range cases {
		t.Run(name, func(t *testing.T) {
			ce := expectLoadFails(t, writeConfig(t, yaml))
			if !strings.Contains(ce.Message, "bogus") && !strings.Contains(ce.Message, "unknown_key") {
				t.Errorf("error should name the unknown key; got %q", ce.Message)
			}
		})
	}
}

func TestRejectsSections(t *testing.T) {
	withDisplayAndState := func(display string, scanner string, pipeline string, spool string, ui string, state string) string {
		out := display + scanner + pipeline + spool + ui + state
		return out + baseYML
	}
	cases := []struct {
		name string
		yaml string
		want []string
	}{
		{"display width zero", withDisplayAndState("display:\n  width: 0\n", "", "", "", "", ""), []string{"display.width"}},
		{"display height negative", withDisplayAndState("display:\n  height: -1\n", "", "", "", "", ""), []string{"display.height"}},
		{"scanner device empty", withDisplayAndState("", "scanner:\n  device: \"\"\n", "", "", "", ""), []string{"scanner.device"}},
		{"scanner timeout not parseable", withDisplayAndState("", "scanner:\n  timeout: later\n", "", "", "", ""), []string{"scanner.timeout"}},
		{"scanner timeout zero", withDisplayAndState("", "scanner:\n  timeout: 0s\n", "", "", "", ""), []string{"scanner.timeout"}},
		{"pipeline ocr invalid", withDisplayAndState("", "", "pipeline:\n  ocr: sometimes\n", "", "", ""), []string{"pipeline.ocr"}},
		{"pipeline language empty", withDisplayAndState("", "", "pipeline:\n  ocr_language: \"\"\n", "", "", ""), []string{"pipeline.ocr_language"}},
		{"pipeline language with space", withDisplayAndState("", "", "pipeline:\n  ocr_language: eng lang\n", "", "", ""), []string{"pipeline.ocr_language"}},
		{"spool dir empty", withDisplayAndState("", "", "", "spool:\n  dir: \"\"\n", "", ""), []string{"spool.dir"}},
		{"spool retain bad duration", withDisplayAndState("", "", "", "spool:\n  retain_after_success: soon\n", "", ""), []string{"spool.retain_after_success"}},
		{"spool retain negative", withDisplayAndState("", "", "", "spool:\n  retain_after_success: -1h\n", "", ""), []string{"spool.retain_after_success"}},
		{"ui return_home_after bad", withDisplayAndState("", "", "", "", "ui:\n  return_home_after: later\n", ""), []string{"ui.return_home_after"}},
		{"ui return_home_after zero", withDisplayAndState("", "", "", "", "ui:\n  return_home_after: 0s\n", ""), []string{"ui.return_home_after"}},
		{"ui default profile unknown", withDisplayAndState("", "", "", "", "ui:\n  default_profile: Missing\n", ""), []string{"ui.default_profile"}},
		{"ui default destination unknown", withDisplayAndState("", "", "", "", "ui:\n  default_destination: Missing\n", ""), []string{"ui.default_destination"}},
		{"state db empty", withDisplayAndState("", "", "", "", "", "state:\n  db: \"\"\n"), []string{"state.db"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			expectRejection(t, writeConfig(t, tt.yaml), tt.want)
		})
	}
}
