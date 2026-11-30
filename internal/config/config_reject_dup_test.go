package config

import "testing"

func TestRejectsDuplicateDestinationNames(t *testing.T) {
	yaml := "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{date}\n  - name: Share\n    type: path\n    path: /mnt/scans/{name}\n"
	expectRejection(t, writeConfig(t, yaml), []string{"duplicate"})
}

func TestRejectsEmptyDestinations(t *testing.T) {
	yaml := "profiles:\n  - name: Letter\n    page_size: letter\n    mode: gray\n    resolution: 300\ndestinations: []\n"
	expectRejection(t, writeConfig(t, yaml), []string{"destinations"})
}

func TestRejectsEmptyProfiles(t *testing.T) {
	yaml := "profiles: []\ndestinations:\n  - name: Share\n    type: path\n    path: /mnt/scans/{date}\n"
	expectRejection(t, writeConfig(t, yaml), []string{"profiles"})
}

func TestRejectsFullyInvalidYAML(t *testing.T) {
	path := writeConfig(t, "not: [yaml: content\n")
	expectLoadFails(t, path)
}
