package config

import (
	"strings"
	"testing"

	"github.com/metalsp0rk/pi-docscan/internal/process"
)

// Issue #60: pipeline knobs — parsed, validated to the offered set,
// and pinned to the driver's default amount.

func TestPipelineKnobsParse(t *testing.T) {
	yaml := strings.Replace(validConfigYAML, "  deskew: true", "  deskew: true\n  deskew_angle_range: 5\n  sharpen_strength: gentle", 1)
	cfg, err := Load(writeConfig(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Pipeline.DeskewAngleRange != 5 || cfg.Pipeline.SharpenStrength != "gentle" {
		t.Fatalf("knobs not parsed: %+v", cfg.Pipeline)
	}
}

func TestPipelineKnobsRejectUnknown(t *testing.T) {
	for _, bad := range []string{"  deskew_angle_range: 7\n", "  sharpen_strength: turbo\n"} {
		yaml := strings.Replace(validConfigYAML, "  deskew: true", "  deskew: true\n"+bad, 1)
		if _, err := Load(writeConfig(t, yaml)); err == nil {
			t.Fatalf("%q must be refused", bad)
		}
	}
}

func TestPipelineKnobsDefaultWhenAbsent(t *testing.T) {
	cfg, err := Load(writeConfig(t, validConfigYAML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Pipeline.DeskewAngleRange != 0 || cfg.Pipeline.SharpenStrength != "" {
		t.Fatalf("absent knobs must stay zero (the app layer owns defaults): %+v", cfg.Pipeline)
	}
}

// The "default" amount must equal the process default the stage uses
// when nothing is configured — the bridge that keeps YAML "default",
// the panel's "Default", and the algorithm's default one word.
func TestSharpenDefaultBridge(t *testing.T) {
	if SharpenAmounts["default"] != process.SharpenDefaultAmount {
		t.Fatalf("bridge drifted: config %v != process %v", SharpenAmounts["default"], process.SharpenDefaultAmount)
	}
}
