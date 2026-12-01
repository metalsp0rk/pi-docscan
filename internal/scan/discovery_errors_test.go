package scan

// Discovery error-path tests (issue #18): each stage of Discover wraps its
// own failure, the selected device name is what gets asked for capabilities,
// and the info log renders matched option names (or "none").

import (
	"errors"
	"strings"
	"testing"
)

type failingProbe struct {
	lookErr   error
	listErr   error
	capsErr   error
	devices   []Device
	caps      *Capabilities
	capsAsked string
}

func (p *failingProbe) LookPath() error { return p.lookErr }

func (p *failingProbe) ListDevices() ([]Device, error) {
	if p.listErr != nil {
		return nil, p.listErr
	}
	return p.devices, nil
}

func (p *failingProbe) Capabilities(device string) (*Capabilities, error) {
	p.capsAsked = device
	if p.capsErr != nil {
		return nil, p.capsErr
	}
	c := *p.caps
	c.Device = device
	return &c, nil
}

func TestDiscoverStageFailures(t *testing.T) {
	t.Run("list devices failure is wrapped", func(t *testing.T) {
		p := &failingProbe{devices: []Device{{Name: "EPSON"}}, caps: &Capabilities{},
			listErr: errors.New("usb busy")}
		_, err := Discover(p, "auto", nil)
		if err == nil || !strings.Contains(err.Error(), "list devices") || !strings.Contains(err.Error(), "usb busy") {
			t.Fatalf("err = %v, want a wrapped list-devices failure", err)
		}
	})
	t.Run("capabilities failure names the device", func(t *testing.T) {
		p := &failingProbe{
			devices: []Device{{Name: "EPSON"}, {Name: "CANON"}},
			caps:    &Capabilities{},
			capsErr: errors.New("device hung"),
		}
		_, err := Discover(p, "canon", nil)
		if err == nil || !strings.Contains(err.Error(), "capabilities for CANON") {
			t.Fatalf("err = %v, want it to name the device", err)
		}
		if !strings.Contains(err.Error(), "device hung") {
			t.Fatalf("err = %v, want the wrapped cause", err)
		}
	})
	t.Run("selection happens before capabilities", func(t *testing.T) {
		p := &failingProbe{
			devices: []Device{{Name: "EPSON"}, {Name: "CANON"}},
			caps:    &Capabilities{},
		}
		if _, err := Discover(p, "CANON", nil); err != nil {
			t.Fatalf("Discover: %v", err)
		}
		if p.capsAsked != "CANON" {
			t.Errorf("Capabilities asked for %q, want the selected name CANON", p.capsAsked)
		}
	})
}

func TestDiscoverLogsNoneForUnmatchedOptions(t *testing.T) {
	p := &failingProbe{
		devices: []Device{{Name: "PLAIN"}},
		caps:    &Capabilities{}, // no feeder, no duplex, no page-size option
	}
	var logged []string
	if _, err := Discover(p, "auto", func(msg string) { logged = append(logged, msg) }); err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(logged) != 1 {
		t.Fatalf("log lines = %v, want one", logged)
	}
	for _, want := range []string{"PLAIN", "feeder=none", "duplex=none", "page-size-option=none"} {
		if !strings.Contains(logged[0], want) {
			t.Errorf("log %q should contain %q", logged[0], want)
		}
	}
}

func TestDiscoverWithoutLoggerSucceeds(t *testing.T) {
	p := &failingProbe{
		devices: []Device{{Name: "EPSON"}},
		caps:    &Capabilities{Feeder: true, FeederSource: "ADF"},
	}
	caps, err := Discover(p, "", nil) // nil logger must not be dereferenced
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if caps.Device != "EPSON" || !caps.Feeder {
		t.Errorf("caps = %+v, want EPSON with the feeder", caps)
	}
}
