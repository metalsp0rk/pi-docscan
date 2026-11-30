package scan

import (
	"fmt"
	"strings"
)

// InfoLogger receives one line of info about the matched discovery options,
// so a new scanner can be diagnosed without a code change (spec § Scanner).
// A nil logger silently skips the message.
type InfoLogger func(msg string)

// SelectDevice chooses the device scanimage should use. `"auto"` or empty
// means: the only device if there is one, otherwise the first. A nonempty
// requested name picks that device (case-insensitive trim); an unknown
// requested name is an error naming the available devices. Zero devices is
// an error.
func SelectDevice(devices []Device, requested string) (Device, error) {
	if len(devices) == 0 {
		return Device{}, fmt.Errorf("no scanners found")
	}
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested == "" || requested == "auto" {
		return devices[0], nil
	}
	for _, d := range devices {
		if strings.ToLower(strings.TrimSpace(d.Name)) == requested {
			return d, nil
		}
	}
	var names []string
	for _, d := range devices {
		names = append(names, d.Name)
	}
	return Device{}, fmt.Errorf("scanner %q not found (available: %s)", requested, strings.Join(names, ", "))
}

// Probing is the discovery seam. The concrete implementation in exec.go
// shells out to real scanimage; tests substitute fakes.
type Probing interface {
	// LookPath reports whether scanimage is on PATH.
	LookPath() error
	// ListDevices returns the devices scanimage -L reports.
	ListDevices() ([]Device, error)
	// Capabilities returns the parsed capability set for device.
	Capabilities(device string) (*Capabilities, error)
}

// Discover runs the full discovery path: look up the device by name, parse
// its capabilities, and log the matched feeder/duplex/page-size option
// names at info level.
func Discover(p Probing, requestedDevice string, logger InfoLogger) (*Capabilities, error) {
	if err := p.LookPath(); err != nil {
		return nil, fmt.Errorf("scanimage not found: %w", err)
	}
	devices, err := p.ListDevices()
	if err != nil {
		return nil, fmt.Errorf("list devices: %w", err)
	}
	dev, err := SelectDevice(devices, requestedDevice)
	if err != nil {
		return nil, err
	}
	caps, err := p.Capabilities(dev.Name)
	if err != nil {
		return nil, fmt.Errorf("capabilities for %s: %w", dev.Name, err)
	}
	if logger != nil {
		logger(fmt.Sprintf(
			"scanner %s: feeder=%s duplex=%s page-size-option=%s",
			dev.Name,
			firstOrNone(caps.FeederSource),
			firstOrNone(caps.DuplexSource),
			firstOrNone(caps.PageSizeOption),
		))
	}
	return caps, nil
}

func firstOrNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
