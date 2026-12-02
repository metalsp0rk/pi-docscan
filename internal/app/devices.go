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

// devicesCache is the Device tab's in-memory list, fed asynchronously
// by the scan subsystem behind Deps.DiscoverDevices. Layout code must
// never shell out: it reads ONLY this cache. Enumeration runs on
// request (app startup and the Device tab's Re-scan); while it runs the
// list is empty and the busy flag lets the UI show a spinner instead of
// frozen frames (scanimage -L can take seconds on a sick USB device).
type devicesCache struct {
	raw  []DeviceInfo
	busy bool
}

// RequestDeviceRefresh starts an asynchronous device enumeration and
// returns immediately. Concurrent requests are ignored: one probe at a
// time, one spinner to watch. Safe from any goroutine, including
// layout. A controller without DiscoverDevices wired does nothing.
func (c *Controller) RequestDeviceRefresh(ctx context.Context) {
	c.mu.Lock()
	if c.devices.busy || c.deps.DiscoverDevices == nil {
		c.mu.Unlock()
		return
	}
	c.devices.busy = true
	c.devices.raw = nil // "empty the device list": the spinner says why
	deps := c.deps.DiscoverDevices
	c.mu.Unlock()
	c.notify()

	go func() {
		list := deps(ctx)
		c.mu.Lock()
		c.devices.raw = list
		c.devices.busy = false
		c.mu.Unlock()
		c.notify()
	}()
}

// DevicesBusy reports an enumeration in flight. The panel wakes frames
// while it is true so the spinner turns (see App.spin).
func (c *Controller) DevicesBusy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.devices.busy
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
// DeviceOptions reads the cache and marks it with LIVE controller
// state (a selection changed since the last probe shows immediately).
// It never shells out or blocks: layout calls it every frame.
func (c *Controller) DeviceOptions() []DeviceInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	list := c.devices.raw
	configured := c.cfg.Scanner.Device
	current := c.scanner.Name
	// A configured device the probe cannot list still belongs on the
	// tab; mid-probe the list is honestly empty (the spinner explains).
	if !c.devices.busy && len(list) == 0 && configured != "" && configured != "auto" {
		list = []DeviceInfo{{Name: configured}}
	}
	out := make([]DeviceInfo, 0, len(list)+1)
	for _, d := range list {
		d := d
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
