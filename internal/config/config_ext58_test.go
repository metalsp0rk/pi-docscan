package config

import (
	"fmt"
	"testing"
)

// Additions for issue #58: optional profile ids (UUID, stable keys) and
// scanner.services (Device tab "Service restart").

func TestProfileIDAndScannerServicesLoad(t *testing.T) {
	yaml := `
scanner:
  device: auto
  services: [saned, avahi-daemon]
profiles:
  - name: Copy
    id: 11111111-2222-3333-4444-555555555555
    page_size: letter
    mode: gray
    resolution: 300
  - name: Draft
    page_size: a4
    mode: gray
    resolution: 200
destinations:
  - name: Share
    type: path
    path: /mnt/scans/{name}
`
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profiles[0].ID != "11111111-2222-3333-4444-555555555555" {
		t.Errorf("explicit id lost: %q", cfg.Profiles[0].ID)
	}
	if cfg.Profiles[1].ID != "" {
		t.Errorf("absent id must stay empty for the app to assign: %q", cfg.Profiles[1].ID)
	}
	if len(cfg.Scanner.Services) != 2 || cfg.Scanner.Services[0] != "saned" {
		t.Errorf("services = %v", cfg.Scanner.Services)
	}
}

func TestRejectsBadProfileIDAndServiceNames(t *testing.T) {
	base := "profiles:\n  - name: Copy\n    %s\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{name}\n"
	expectRejection(t, writeConfig(t, fmt.Sprintf(base, "id: not-a-uuid")), []string{"id"})
	expectRejection(t, writeConfig(t,
		"scanner:\n  services: [\"evil;rm\"]\n"+fmt.Sprintf(base, "id: 11111111-2222-3333-4444-555555555555")), []string{"services"})
}

func TestIsUnitNameAndIsUUID(t *testing.T) {
	for _, ok := range []string{"saned", "avahi-daemon", "net@eth0", "a.b:c_1"} {
		if !isUnitName(ok) {
			t.Errorf("isUnitName(%q) = false", ok)
		}
	}
	long := make([]byte, 129)
	for i := range long {
		long[i] = 'a'
	}
	for _, bad := range []string{"", "a b", "evil;rm", "a/b", string(long)} {
		if isUnitName(bad) {
			t.Errorf("isUnitName(%q) = true", bad)
		}
	}
	if !isUUID("AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE") {
		t.Error("uppercase UUIDs are canonical")
	}
	for _, bad := range []string{"", "nope", "11111111-2222-3333-4444-55555555555", "11111111x2222-3333-4444-555555555555", "11111111-2222-3333-4444-55555555555g"} {
		if isUUID(bad) {
			t.Errorf("isUUID(%q) = true", bad)
		}
	}
}

func TestRejectsEmptyServiceEntry(t *testing.T) {
	yaml := "scanner:\n  services: [\"\"]\nprofiles:\n  - name: Copy\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{name}\n"
	expectRejection(t, writeConfig(t, yaml), []string{"services"})
}
