package config

import (
	"strings"
	"testing"
)

// Issue #69: the network startup probe is injectable (same stance as
// HasDevice), degraded rather than fatal, and silent — never even asked —
// while the Network tab is switched off.

// fixedProbe answers like a PATH lookup with the tools present or missing.
func fixedProbe(nmcli, sudoOK bool, why string) func(bool) (bool, bool, string) {
	return func(bool) (bool, bool, string) { return nmcli, sudoOK, why }
}

// countingProbe additionally records that the probe was asked, so a test
// can tell "silent" from "asked and ignored".
func countingProbe(nmcli, sudoOK bool, why string, calls *int) func(bool) (bool, bool, string) {
	return func(bool) (bool, bool, string) {
		*calls++
		return nmcli, sudoOK, why
	}
}

func TestCheckNetworkTool(t *testing.T) {
	tests := []struct {
		name         string
		control      bool
		sudo         bool
		probe        func(bool) (bool, bool, string)
		wantSeverity Severity
		wantWhy      string
	}{
		{
			name: "control off stays silent", control: false, sudo: true,
			probe: fixedProbe(false, false, "nmcli"), wantSeverity: SeverityOK,
		},
		{
			name: "probe not wired is skipped", control: true,
			probe: nil, wantSeverity: SeverityOK,
		},
		{
			name: "both tools present", control: true, sudo: true,
			probe: fixedProbe(true, true, ""), wantSeverity: SeverityOK,
		},
		{
			name: "nmcli missing", control: true, sudo: true,
			probe:        fixedProbe(false, false, "nmcli"),
			wantSeverity: SeverityDegraded, wantWhy: "nmcli",
		},
		{
			name: "sudo missing", control: true, sudo: true,
			probe:        fixedProbe(true, false, "sudo"),
			wantSeverity: SeverityDegraded, wantWhy: "sudo",
		},
		{
			name: "refusal without a name blames the usual tool", control: true,
			probe:        fixedProbe(false, false, "  "),
			wantSeverity: SeverityDegraded, wantWhy: "nmcli",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Checks{HasNetworkTool: tc.probe}

			check := c.CheckNetworkTool(tc.control, tc.sudo)

			if check.Name != "network_tools" {
				t.Errorf("Name = %q, want network_tools", check.Name)
			}
			if check.Severity != tc.wantSeverity {
				t.Fatalf("Severity = %v (%s), want %v", check.Severity, check.Message, tc.wantSeverity)
			}
			if check.Severity == SeverityOK {
				if check.Message != "" {
					t.Errorf("a passing check carries no message: %q", check.Message)
				}
				return
			}
			if !strings.Contains(check.Message, tc.wantWhy+" is not installed") {
				t.Errorf("Message = %q, want it to name %q as not installed", check.Message, tc.wantWhy)
			}
			if !strings.Contains(check.Message, SentenceNetworkTabUnavailable) {
				t.Errorf("Message = %q, want it to name what the missing tool costs", check.Message)
			}
		})
	}
}

func TestCheckNetworkToolIsNeverFatalAndNeverAskedWhenOff(t *testing.T) {
	calls := 0
	c := Checks{HasNetworkTool: countingProbe(false, false, "nmcli", &calls)}

	if got := FatalChecks([]Check{c.CheckNetworkTool(true, true)}); len(got) != 0 {
		t.Fatalf("missing network tools must not be fatal: %+v", got)
	}
	if check := c.CheckNetworkTool(false, true); check.Severity != SeverityOK {
		t.Fatalf("control off: Severity = %v, want ok", check.Severity)
	}
	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1: only the enabled check may ask", calls)
	}
}

func TestRunNetworkCheckFollowsControlSwitch(t *testing.T) {
	cfg := &Config{
		Spool:   Spool{Dir: t.TempDir()},
		State:   State{DB: t.TempDir() + "/state.db"},
		Network: Network{Control: true, Sudo: true},
	}
	calls := 0
	c := Checks{HasNetworkTool: countingProbe(false, false, "nmcli", &calls)}

	checks := c.Run(cfg)

	if calls != 1 {
		t.Fatalf("probe calls = %d, want 1 with control on", calls)
	}
	if chk, ok := namedCheck(checks, "network_tools"); !ok || chk.Severity != SeverityDegraded {
		t.Fatalf("Run must report the degraded network tools check: %+v", checks)
	}

	cfg.Network.Control = false
	calls = 0
	for _, chk := range c.Run(cfg) {
		if chk.Name == "network_tools" && chk.Severity != SeverityOK {
			t.Fatalf("control off must not degrade: %+v", chk)
		}
	}
	if calls != 0 {
		t.Fatalf("probe calls = %d, want 0 with control off", calls)
	}
}

// namedCheck returns the first check with the given name.
func namedCheck(checks []Check, name string) (Check, bool) {
	for _, c := range checks {
		if c.Name == name {
			return c, true
		}
	}
	return Check{}, false
}
