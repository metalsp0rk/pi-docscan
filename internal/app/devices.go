package app

import (
	"context"
	"errors"
	"fmt"
)

// The Device tab (issue #58): the connected scanner with an honest status,
// the device list, and three maintenance actions (Retry, Re-scan, Service
// restart). Hardware specifics stay behind Deps callbacks so the app layer
// stays cgo- and shell-free.

// DeviceInfo is one scanner the Device tab can show.
type DeviceInfo struct {
	Name       string // scanimage device string ("epson:net:192.168.1.5")
	Label      string // friendlier line when known (Make/Model), else Name
	Current    bool   // the connected/selected device
	Configured bool   // named in scanner.device (wins when both listed)
}

// ServiceOutcome reports one service restart attempt.
type ServiceOutcome struct {
	Service string
	OK      bool
	Detail  string
}

// DeviceConfigured is the current scanner.device selection ("auto" or a
// device name) for the Device tab's highlight.
func (c *Controller) DeviceConfigured() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Scanner.Device
}

// ScannerStatusLine is the Device tab headline: the connected scanner's
// name (or "None") is Snapshot.Scanner; this is the status word beside it.
func (c *Controller) ScannerStatusLine() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.scanner.State.StatusLine()
}

// DeviceOptions lists devices: the discovered set with the current and
// configured devices marked. Without a DiscoverDevices dependency the
// configured device is listed alone (still selectable for a retry).
func (c *Controller) DeviceOptions() []DeviceInfo {
	c.mu.Lock()
	configured := c.cfg.Scanner.Device
	current := c.scanner.Name
	deps := c.deps.DiscoverDevices
	ctx := context.Background()
	c.mu.Unlock()

	var list []DeviceInfo
	if deps != nil {
		list = deps(ctx)
	}
	if len(list) == 0 && configured != "" && configured != "auto" {
		list = []DeviceInfo{{Name: configured}}
	}
	out := make([]DeviceInfo, 0, len(list)+1)
	for _, d := range list {
		if d.Label == "" {
			d.Label = d.Name
		}
		d.Current = d.Name == current
		d.Configured = d.Name == configured
		out = append(out, d)
	}
	return out
}

// SelectDevice chooses the scanner device ("auto" re-enables discovery).
// It re-probes right away so the tab reflects the answer immediately.
func (c *Controller) SelectDevice(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("app: device name must not be empty")
	}
	c.mu.Lock()
	c.cfg.Scanner.Device = name
	probe := c.deps.Discover
	c.mu.Unlock()
	if c.deps.SelectDeviceFn != nil {
		if err := c.deps.SelectDeviceFn(ctx, name); err != nil {
			return fmt.Errorf("app: select device: %w", err)
		}
	}
	if probe != nil {
		c.SetScanner(probe(ctx))
	}
	c.notify()
	return nil
}

// RetryScanner re-probes the CURRENT selection (Device tab "Retry").
func (c *Controller) RetryScanner(ctx context.Context) error {
	c.mu.Lock()
	probe := c.deps.Discover
	c.mu.Unlock()
	if probe == nil {
		return errors.New("app: scanner discovery is not wired")
	}
	c.SetScanner(probe(ctx))
	return nil
}

// Re-scan is RescanScanner (settings.go) — discovery re-enumerates and the
// auto rule picks again; DeviceOptions() refreshes the list itself.

// RestartScannerServices restarts the configured scanner services (Device
// tab "Service restart", spec § Appliance): the services that answer
// scanimage, e.g. saned. Refuses silently-good fiction: no configured
// services or unwired dependency is an error, not a fake success.
func (c *Controller) RestartScannerServices(ctx context.Context) ([]ServiceOutcome, error) {
	c.mu.Lock()
	services := append([]string(nil), c.cfg.Scanner.Services...)
	fn := c.deps.RestartServices
	c.mu.Unlock()
	if len(services) == 0 {
		return nil, errors.New("app: no scanner.services are configured")
	}
	if fn == nil {
		return nil, errors.New("app: service restart is not wired")
	}
	return fn(ctx, services), nil
}
