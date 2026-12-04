package config

import (
	"testing"
)

// Issue #69: the optional `network:` section. Omitted means both knobs
// false — zero behavior change for every existing install — and the only
// legal content is those two keys, each a real bool.

func TestNetworkSectionDefaults(t *testing.T) {
	tests := []struct {
		name string
		yaml string
	}{
		{"section omitted", baseYML},
		{"section empty", "network:\n" + baseYML},
		{"explicit falses", "network:\n  control: false\n  sudo: false\n" + baseYML},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := expectLoadOK(t, writeConfig(t, tc.yaml))
			if cfg.Network != (Network{}) {
				t.Errorf("Network = %+v, want Control=false Sudo=false", cfg.Network)
			}
		})
	}
}

func TestNetworkSectionParses(t *testing.T) {
	tests := []struct {
		name    string
		yaml    string
		wantNet Network
	}{
		{"control only", "network:\n  control: true\n", Network{Control: true}},
		{"sudo only", "network:\n  sudo: true\n", Network{Sudo: true}},
		{"appliance sample", "network:\n  control: true\n  sudo: true\n",
			Network{Control: true, Sudo: true}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := expectLoadOK(t, writeConfig(t, tc.yaml+baseYML))
			if cfg.Network != tc.wantNet {
				t.Errorf("Network = %+v, want %+v", cfg.Network, tc.wantNet)
			}
		})
	}
}

func TestNetworkSectionRejects(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string // the decoder words that must reach the operator
	}{
		{"unknown key", "network:\n  control: true\n  proxy: http://proxy\n", "proxy"},
		{"control not a bool", "network:\n  control: sometimes\n", "cannot unmarshal"},
		{"sudo not a bool", "network:\n  sudo: 3\n", "cannot unmarshal"},
		{"section not a mapping", "network: please\n", "cannot unmarshal"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			expectRejection(t, writeConfig(t, tc.yaml+baseYML), []string{tc.want})
		})
	}
}
