package scan

import (
	"errors"
	"strings"
	"testing"
)

func TestSelectDevice(t *testing.T) {
	devs := []Device{{Name: "EPSON"}, {Name: "CANON"}}
	t.Run("auto_single_device", func(t *testing.T) {
		got, err := SelectDevice([]Device{{Name: "EPSON"}}, "auto")
		if err != nil {
			t.Fatalf("SelectDevice: %v", err)
		}
		if got.Name != "EPSON" {
			t.Errorf("got %q", got.Name)
		}
	})
	t.Run("auto_multiple_uses_first", func(t *testing.T) {
		got, err := SelectDevice(devs, "auto")
		if err != nil {
			t.Fatalf("SelectDevice: %v", err)
		}
		if got.Name != "EPSON" {
			t.Errorf("got %q", got.Name)
		}
	})
	t.Run("auto_empty_string_uses_first", func(t *testing.T) {
		got, err := SelectDevice(devs, "")
		if err != nil {
			t.Fatalf("SelectDevice: %v", err)
		}
		if got.Name != "EPSON" {
			t.Errorf("got %q", got.Name)
		}
	})
	t.Run("named_match_case_insensitive", func(t *testing.T) {
		got, err := SelectDevice(devs, "  canon  ")
		if err != nil {
			t.Fatalf("SelectDevice: %v", err)
		}
		if got.Name != "CANON" {
			t.Errorf("got %q", got.Name)
		}
	})
	t.Run("unknown_name_lists_available", func(t *testing.T) {
		_, err := SelectDevice(devs, "nonexistent")
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "EPSON") || !strings.Contains(err.Error(), "CANON") {
			t.Errorf("error %q should list available devices", err)
		}
	})
	t.Run("zero_devices", func(t *testing.T) {
		_, err := SelectDevice(nil, "auto")
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

type fakeProbe struct {
	devices []Device
	caps    *Capabilities
	err     error
	lookErr error
	logged  []string
}

func (p *fakeProbe) LookPath() error { return p.lookErr }
func (p *fakeProbe) ListDevices() ([]Device, error) {
	if p.err != nil {
		return nil, p.err
	}
	return p.devices, nil
}
func (p *fakeProbe) Capabilities(device string) (*Capabilities, error) {
	if p.err != nil {
		return nil, p.err
	}
	c := *p.caps
	c.Device = device
	return &c, nil
}

func TestDiscover(t *testing.T) {
	t.Run("misses_scanimage", func(t *testing.T) {
		p := &fakeProbe{lookErr: errors.New("not found")}
		_, err := Discover(p, "auto", nil)
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "scanimage") {
			t.Errorf("error %q should mention scanimage", err)
		}
	})
	t.Run("happy_path_logs_matched_names", func(t *testing.T) {
		p := &fakeProbe{
			devices: []Device{{Name: "EPSON"}},
			caps: &Capabilities{
				FeederSource:   "ADF",
				DuplexSource:   "ADF Duplex",
				PageSizeOption: "Page Size",
			},
		}
		var logs []string
		caps, err := Discover(p, "auto", func(msg string) { logs = append(logs, msg) })
		if err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if caps.Device != "EPSON" {
			t.Errorf("Device = %q, want EPSON", caps.Device)
		}
		if len(logs) != 1 {
			t.Fatalf("expected 1 log line, got %v", logs)
		}
		for _, want := range []string{"EPSON", "ADF", "ADF Duplex", "Page Size"} {
			if !strings.Contains(logs[0], want) {
				t.Errorf("log %q should mention %q", logs[0], want)
			}
		}
	})
}
