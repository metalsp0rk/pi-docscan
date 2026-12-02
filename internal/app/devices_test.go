package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// waitDevicesIdle waits for an async enumeration to settle.
func waitDevicesIdle(t *testing.T, c *Controller) {
	t.Helper()
	for i := 0; i < 500; i++ {
		if !c.DevicesBusy() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("device enumeration never settled")
}

// The Device tab layer (issue #58): status words, device list, and the
// three maintenance actions — all behind Deps callbacks.

func TestScannerStateStatusLine(t *testing.T) {
	for st, want := range map[ScannerState]string{
		ScannerReady:    "Ready",
		ScannerNotReady: "Not ready",
		ScannerError:    "Error",
		ScannerUnknown:  "Unknown",
	} {
		if got := st.StatusLine(); got != want {
			t.Errorf("StatusLine(%d) = %q, want %q", st, got, want)
		}
	}
}

func TestDeviceOptionsMarksCurrentAndConfigured(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	c.deps.DiscoverDevices = func(context.Context) []DeviceInfo {
		return []DeviceInfo{{Name: "epson:net"}, {Name: "hp:usb"}}
	}
	c.SetScanner(ScannerInfo{Available: true, Name: "hp:usb", State: ScannerReady})
	c.RequestDeviceRefresh(context.Background())
	waitDevicesIdle(t, c)

	opts := c.DeviceOptions()
	if len(opts) != 2 {
		t.Fatalf("opts = %+v", opts)
	}
	if opts[0].Current || opts[0].Configured {
		t.Errorf("epson:net wrongly flagged: %+v", opts[0])
	}
	if !opts[1].Current {
		t.Errorf("hp:usb must be current: %+v", opts[1])
	}
	if opts[1].Label == "" {
		t.Error("empty labels must fall back to the name")
	}
}

// The tab must never wait on hardware (owner report: Device tab
// sluggish): refresh returns at once, the list is honestly empty while
// the probe runs, concurrent requests collapse to one probe, and the
// cache repopulates on completion.
func TestRequestDeviceRefreshIsAsyncAndEmptiesList(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	release := make(chan struct{})
	var calls int32
	c.deps.DiscoverDevices = func(context.Context) []DeviceInfo {
		atomic.AddInt32(&calls, 1)
		<-release
		return []DeviceInfo{{Name: "epson:net"}}
	}

	c.RequestDeviceRefresh(context.Background())
	if !c.DevicesBusy() {
		t.Fatal("refresh must mark busy synchronously")
	}
	if got := c.DeviceOptions(); len(got) != 0 {
		t.Fatalf("list must be emptied while probing: %+v", got)
	}
	c.RequestDeviceRefresh(context.Background()) // must be ignored mid-probe
	if !c.DevicesBusy() {
		t.Fatal("second request must not cancel the running probe")
	}

	close(release)
	waitDevicesIdle(t, c)
	if got := c.DeviceOptions(); len(got) != 1 || got[0].Name != "epson:net" {
		t.Fatalf("cache must repopulate: %+v", got)
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Fatalf("concurrent refresh must not double-probe: calls=%d", n)
	}
}

func TestDeviceOptionsNeverCallsDepsDirectly(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	var calls int32
	c.deps.DiscoverDevices = func(context.Context) []DeviceInfo {
		atomic.AddInt32(&calls, 1)
		return nil
	}
	for i := 0; i < 50; i++ {
		c.DeviceOptions() // what layout does every frame
	}
	if n := atomic.LoadInt32(&calls); n != 0 {
		t.Fatalf("DeviceOptions shelled out %d times: layout must read the cache only", n)
	}
}

func TestDeviceOptionsFallsBackToConfiguredDevice(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	c.cfg.Scanner.Device = "epson:net"
	opts := c.DeviceOptions()
	if len(opts) != 1 || opts[0].Name != "epson:net" || !opts[0].Configured {
		t.Fatalf("fallback = %+v", opts)
	}
	c.cfg.Scanner.Device = "auto"
	if got := c.DeviceOptions(); len(got) != 0 {
		t.Fatalf("auto with no discovery must list nothing, got %+v", got)
	}
}

func TestSelectDeviceAppliesAndReprobes(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	var wired string
	c.deps.SelectDeviceFn = func(_ context.Context, name string) error { wired = name; return nil }
	c.deps.Discover = func(context.Context) ScannerInfo {
		return ScannerInfo{Available: true, Name: wired, State: ScannerReady}
	}
	if err := c.SelectDevice(context.Background(), "hp:usb"); err != nil {
		t.Fatal(err)
	}
	if wired != "hp:usb" || c.DeviceConfigured() != "hp:usb" {
		t.Fatalf("wired=%q configured=%q", wired, c.DeviceConfigured())
	}
	if c.ScannerStatusLine() != "Ready" {
		t.Errorf("status after select: %q", c.ScannerStatusLine())
	}
	if err := c.SelectDevice(context.Background(), ""); err == nil {
		t.Error("empty device names refused")
	}
}

func TestRetryScannerNeedsDiscovery(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	if err := c.RetryScanner(context.Background()); err == nil {
		t.Fatal("unwired discovery must error, not fake success")
	}
	c.deps.Discover = func(context.Context) ScannerInfo {
		return ScannerInfo{Available: true, Name: "epson:net", State: ScannerReady}
	}
	if err := c.RetryScanner(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.ScannerStatusLine() != "Ready" {
		t.Errorf("status: %q", c.ScannerStatusLine())
	}
}

func TestRestartScannerServices(t *testing.T) {
	ctx := context.Background()
	c := newViewController(t, twoProfilesYAML)

	if _, err := c.RestartScannerServices(ctx); err == nil {
		t.Fatal("no configured services must be an honest error")
	}
	c.cfg.Scanner.Services = []string{"saned"}
	if _, err := c.RestartScannerServices(ctx); err == nil {
		t.Fatal("unwired restart must be an honest error")
	}
	var got []string
	c.deps.RestartServices = func(_ context.Context, services []string) []ServiceOutcome {
		got = append(got, services...)
		return []ServiceOutcome{{Service: services[0], OK: true, Detail: "Restarted."}}
	}
	out, err := c.RestartScannerServices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "saned" {
		t.Fatalf("services passed = %v", got)
	}
	if len(out) != 1 || !out[0].OK {
		t.Fatalf("outcomes = %+v", out)
	}
}
