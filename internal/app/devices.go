package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// The Device tab (issue #58): the connected scanner with an honest status,
// the device list, and three maintenance actions (Retry, Re-scan, Service
// restart). Hardware specifics stay behind Deps callbacks so the app layer
// stays cgo- and shell-free.

// DeviceInfo is one scanner the Device tab can show.
type DeviceInfo struct {
	Name       string      // scanimage device string ("epson:net:192.168.1.5")
	Label      string      // friendlier line when known (Make/Model), else Name
	Current    bool        // the connected/selected device
	Configured bool        // named in scanner.device (wins when both listed)
	Caps       *DeviceCaps // discovered capability set; nil when unknown
}

// DeviceCaps is the panel's in-memory mirror of one scanner's
// discovered capabilities (issue #68): what the device ACTUALLY offers,
// captured during discovery alongside the name, normalized to the
// panel's own vocabulary (lowercase keys). It is the single
// hardware-abstraction surface the UI reads — the panel never shells
// out or asks the driver directly; the scan subsystem feeds this object
// and every capability-driven control (the Capture tab's dropdowns)
// reads only it.
type DeviceCaps struct {
	Sources     []string // source names as the device spells them ("Flatbed", "ADF")
	Modes       []string // panel keys: "color", "gray", "lineart", … (lowercased)
	Resolutions []int    // dpi, ascending, deduped
	PageSizes   []string // panel size keys where mappable ("a4"), raw lowercase otherwise
	Feeder      bool
	Duplex      bool
}

// scannerCapsLocked answers the capability set for the CURRENT scanner
// by name (must hold c.mu). ok=false means the cache holds nothing for
// it — callers fall back honestly, never guessing.
func (c *Controller) scannerCapsLocked() (*DeviceCaps, bool) {
	if c.scanner.Name == "" {
		return nil, false
	}
	for i := range c.devices.raw {
		d := &c.devices.raw[i]
		if d.Name == c.scanner.Name && d.Caps != nil {
			return d.Caps, true
		}
	}
	return nil, false
}

// ScannerCapabilities is the Device/Capture tabs' read-only view of the
// connected scanner's capabilities. Cache-only: never blocks, never
// shells out — safe from layout.
func (c *Controller) ScannerCapabilities() (*DeviceCaps, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	caps, ok := c.scannerCapsLocked()
	if !ok {
		return nil, false
	}
	cop := *caps
	cop.Sources = append([]string(nil), caps.Sources...)
	cop.Modes = append([]string(nil), caps.Modes...)
	cop.Resolutions = append([]int(nil), caps.Resolutions...)
	cop.PageSizes = append([]string(nil), caps.PageSizes...)
	return &cop, true
}

// CaptureChoices is one render's worth of Capture-tab dropdown options:
// what the device offers where known, the config short lists where not,
// and an honest flag for which source won (the dropdown note says
// "from the scanner" vs "device unknown — from config").
type CaptureChoices struct {
	Sizes                 []string
	Modes                 []string
	Resolutions           []int
	Sources               []string // device source names; empty = auto only
	SizesFromDevice       bool
	ModesFromDevice       bool
	ResolutionsFromDevice bool
	SourcesFromDevice     bool
}

// ProfileFieldOptions computes the Capture tab's dropdown options from
// the connected device's cached capabilities (issue #68): a device that
// cannot feed A4 does not offer A4; a 600-dpi-max device does not offer
// 1200. Intersections keep the panel's order (design standards: the
// product owns ordering). Where a capability is unknown or its
// intersection empty, the config short list stands with the flag false.
// The active profile's own values are always kept in the list (an
// existing setting is never silently orphaned).
func (c *Controller) ProfileFieldOptions() CaptureChoices {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.profileFieldOptionsLocked(c.profile())
}

// profileFieldOptionsLocked computes the choices for one profile (must
// hold c.mu). prof may be nil when nothing resolves.
func (c *Controller) profileFieldOptionsLocked(prof *config.Profile) CaptureChoices {
	ch := CaptureChoices{
		Sizes:       append([]string(nil), ProfilePageSizes...),
		Modes:       append([]string(nil), ProfileModes...),
		Resolutions: append([]int(nil), ProfileResolutions...),
	}
	caps, ok := c.scannerCapsLocked()
	if !ok {
		return ch
	}
	if inter := intersectKeepOrder(ProfilePageSizes, caps.PageSizes); len(inter) > 0 {
		if prof != nil && prof.PageSize != "" && !contains(inter, prof.PageSize) && containsAny(caps.PageSizes, prof.PageSize) {
			inter = append(inter, prof.PageSize)
		}
		ch.Sizes, ch.SizesFromDevice = inter, true
	}
	if inter := intersectKeepOrder(ProfileModes, caps.Modes); len(inter) > 0 {
		if prof != nil && prof.Mode != "" && !contains(inter, prof.Mode) && containsAny(caps.Modes, prof.Mode) {
			inter = append(inter, prof.Mode)
		}
		ch.Modes, ch.ModesFromDevice = inter, true
	}
	if len(caps.Sources) > 0 {
		// Source names are the device's own vocabulary (issue #75);
		// the view prepends the "Auto" choice.
		ch.Sources = append([]string(nil), caps.Sources...)
		ch.SourcesFromDevice = true
	}
	if len(caps.Resolutions) > 0 {
		// Device resolutions are the offer verbatim (ascending): the
		// short list must not silently veto a real 1200 dpi. The
		// profile's own value always rides along.
		res := append([]int(nil), caps.Resolutions...)
		if prof != nil && prof.Resolution > 0 && !containsInt(res, prof.Resolution) {
			res = append(res, prof.Resolution)
			sortInts(res)
		}
		ch.Resolutions, ch.ResolutionsFromDevice = res, true
	}
	return ch
}

// intersectKeepOrder keeps a's order, dropping anything b lacks
// (case-insensitive on b).
func intersectKeepOrder(a, b []string) []string {
	lower := make(map[string]bool, len(b))
	for _, s := range b {
		lower[strings.ToLower(strings.TrimSpace(s))] = true
	}
	var out []string
	for _, s := range a {
		if lower[strings.ToLower(s)] {
			out = append(out, s)
		}
	}
	return out
}

func containsAny(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}

func containsInt(list []int, want int) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func sortInts(xs []int) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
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
