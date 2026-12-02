package app

import (
	"context"
	"testing"
)

// Issue #68: the Capture tab's dropdowns are populated from the device
// capabilities stored in the device object — the panel's single window
// onto the hardware. Unknown capabilities fall back to the config short
// lists, honestly flagged.

// seedCaps puts capabilities on the named device and connects it, the
// way the real startup flow does (probe names the scanner, the async
// enumeration carries the caps).
func seedCaps(t *testing.T, c *Controller, name string, caps *DeviceCaps) {
	t.Helper()
	c.deps.DiscoverDevices = func(context.Context) []DeviceInfo {
		return []DeviceInfo{{Name: name, Caps: caps}}
	}
	c.SetScanner(ScannerInfo{Available: true, Name: name, State: ScannerReady})
	c.RequestDeviceRefresh(context.Background())
	waitDevicesIdle(t, c)
}

func TestProfileFieldOptionsFallbackWithoutCaps(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	c.SetScanner(ScannerInfo{Available: true, Name: "ghost"}) // no cache entry
	ch := c.ProfileFieldOptions()
	if ch.SizesFromDevice || ch.ModesFromDevice || ch.ResolutionsFromDevice {
		t.Fatalf("unknown device must not claim device-sourced options: %+v", ch)
	}
	if len(ch.Sizes) != len(ProfilePageSizes) || len(ch.Modes) != len(ProfileModes) || len(ch.Resolutions) != len(ProfileResolutions) {
		t.Fatalf("fallback must be the short lists: %+v", ch)
	}
}

func TestProfileFieldOptionsComeFromDeviceCaps(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	seedCaps(t, c, "cap:dev", &DeviceCaps{
		Modes:       []string{"gray", "color", "lineart", "weird"}, // panel drops "weird"
		Resolutions: []int{100, 300, 1200},
		PageSizes:   []string{"a4", "letter", "b5"}, // b5: no panel geometry, dropped
	})
	ch := c.ProfileFieldOptions()
	if !ch.SizesFromDevice || !ch.ModesFromDevice || !ch.ResolutionsFromDevice {
		t.Fatalf("known caps must flag device sourcing: %+v", ch)
	}
	// Order stays the PANEL's (design standards), values the device's.
	if len(ch.Sizes) != 2 || ch.Sizes[0] != "letter" || ch.Sizes[1] != "a4" {
		t.Fatalf("sizes = %v, want panel order [letter a4]", ch.Sizes)
	}
	if len(ch.Modes) != 3 || ch.Modes[0] != "color" {
		t.Fatalf("modes = %v, want [color gray lineart]", ch.Modes)
	}
	// Resolutions are the device's verbatim — no silent short-list veto.
	if len(ch.Resolutions) != 3 || ch.Resolutions[2] != 1200 {
		t.Fatalf("resolutions = %v, want the device's [100 300 1200]", ch.Resolutions)
	}
}

func TestProfileFieldOptionsKeepTheProfilesOwnValue(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	// The active profile (Copy) runs 300 dpi; the device offers 100
	// and 1200 only. The current setting must ride along — an existing
	// value is never silently orphaned.
	seedCaps(t, c, "cap:dev", &DeviceCaps{Resolutions: []int{100, 1200}})
	ch := c.ProfileFieldOptions()
	if !containsInt(ch.Resolutions, 300) {
		t.Fatalf("the profile's own 300 dpi must stay offered: %v", ch.Resolutions)
	}
	if ch.Resolutions[0] != 100 || ch.Resolutions[1] != 300 {
		t.Fatalf("kept values must stay sorted: %v", ch.Resolutions)
	}
}

func TestSetProfileSizeAcceptsDeviceValues(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	seedCaps(t, c, "cap:dev", &DeviceCaps{Resolutions: []int{100, 1200}, Modes: []string{"color", "gray"}})

	// 1200 is not on the short list but IS on the device: accepted.
	if err := c.SetProfileSize("Copy", "letter", "color", 1200); err != nil {
		t.Fatalf("device-offered resolution must pass: %v", err)
	}
	// 400: on no list at all — refused, and the profile is untouched.
	if err := c.SetProfileSize("Copy", "letter", "color", 400); err == nil {
		t.Fatal("a value the device does not offer must be refused")
	}
	var d ProfileDetail
	for _, pd := range c.ProfileDetails() {
		if pd.Name == "Copy" {
			d = pd
		}
	}
	if d.Resolution != 1200 {
		t.Fatalf("refused write must not land: resolution = %d", d.Resolution)
	}
	// Same size question with caps: a 600-only device refuses letter-size
	// values it cannot do... sizes stay panel-known regardless.
	if err := c.SetProfileSize("Copy", "b5", "color", 1200); err == nil {
		t.Fatal("sizes without panel geometry must stay refused")
	}
}

func TestSetProfileSizeWithoutCapsKeepsShortList(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	if err := c.SetProfileSize("Copy", "letter", "color", 1200); err == nil {
		t.Fatal("without caps the short list must still gate resolution")
	}
	if err := c.SetProfileSize("Copy", "letter", "color", 600); err != nil {
		t.Fatalf("short-list values must pass without caps: %v", err)
	}
}

func TestScannerCapabilitiesReadsCacheWithCopyIsolation(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	seedCaps(t, c, "cap:dev", &DeviceCaps{
		Modes:       []string{"gray"},
		Resolutions: []int{300},
	})
	caps, ok := c.ScannerCapabilities()
	if !ok || caps == nil || len(caps.Resolutions) != 1 {
		t.Fatalf("connected device caps must read back: %+v ok=%v", caps, ok)
	}
	// The caller must not be able to corrupt the cache through the read.
	caps.Resolutions[0] = 9999
	caps.Modes = append(caps.Modes, "injected")
	again, _ := c.ScannerCapabilities()
	if again.Resolutions[0] != 300 || len(again.Modes) != 1 {
		t.Fatalf("cache mutated through a read copy: %+v", again)
	}
}

// Mixed knowledge: the honest note is per-field, and each field falls
// back independently.
func TestProfileFieldOptionsMixedSources(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	seedCaps(t, c, "cap:dev", &DeviceCaps{Resolutions: []int{75, 300, 600}}) // no sizes/modes
	ch := c.ProfileFieldOptions()
	if !ch.ResolutionsFromDevice {
		t.Fatal("known resolutions must flag device sourcing")
	}
	if ch.SizesFromDevice || ch.ModesFromDevice {
		t.Fatal("unknown fields must stay on the short lists")
	}
	if len(ch.Sizes) != len(ProfilePageSizes) {
		t.Fatalf("sizes = %v, want the full short list", ch.Sizes)
	}
	if len(ch.Resolutions) != 3 || ch.Resolutions[0] != 75 {
		t.Fatalf("resolutions = %v, want the device's verbatim", ch.Resolutions)
	}
}

// --- per-profile source (issue #75) ---

func TestSetProfileSourcePinsDeviceSpelling(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	seedCaps(t, c, "cap:dev", &DeviceCaps{Sources: []string{"Flatbed", "ADF"}})

	if err := c.SetProfileSource("Copy", " adf "); err != nil {
		t.Fatalf("case/space-tolerant match must pass: %v", err)
	}
	var d ProfileDetail
	for _, pd := range c.ProfileDetails() {
		if pd.Name == "Copy" {
			d = pd
		}
	}
	if d.Source != "ADF" {
		t.Fatalf("pin must store the DEVICE spelling: %q", d.Source)
	}
	if err := c.SetProfileSource("Copy", "Transparency"); err == nil {
		t.Fatal("a source the device does not report must be refused")
	}
	if err := c.SetProfileSource("Copy", "auto"); err != nil {
		t.Fatalf("auto must clear: %v", err)
	}
	if got := c.ProfileDetails(); got[0].Source == "ADF" {
		for _, pd := range got {
			if pd.Name == "Copy" && pd.Source != "" {
				t.Fatalf("auto must clear the pin, got %q", pd.Source)
			}
		}
	}
}

func TestSetProfileSourceNeedsReportedSources(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	c.SetScanner(ScannerInfo{Available: true, Name: "ghost"}) // no caps in cache
	if err := c.SetProfileSource("Copy", "Flatbed"); err == nil {
		t.Fatal("unknown sources must refuse a pin, not allow 'anything goes'")
	}
}

func TestProfileFieldOptionsSources(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	if ch := c.ProfileFieldOptions(); ch.SourcesFromDevice || len(ch.Sources) > 0 {
		t.Fatal("no caps means no source vocabulary offered")
	}
	seedCaps(t, c, "cap:dev", &DeviceCaps{Sources: []string{"Flatbed", "ADF"}})
	ch := c.ProfileFieldOptions()
	if !ch.SourcesFromDevice || len(ch.Sources) != 2 || ch.Sources[0] != "Flatbed" {
		t.Fatalf("device sources must be offered verbatim: %+v", ch)
	}
}

// Issue #59: the on-screen keyboard's door.
func TestNewProfileNamedTrimsAndRejects(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	id, err := c.NewProfileNamed(t.Context(), "  My   Fax  ")
	if err != nil {
		t.Fatal(err)
	}
	if id == "" {
		t.Fatal("no id")
	}
	var found bool
	for _, label := range c.Snapshot().Profiles {
		if label == "My Fax" {
			found = true
		}
	}
	if !found {
		t.Fatalf("trimmed name must be the label: %v", c.Snapshot().Profiles)
	}
	if _, err := c.NewProfileNamed(t.Context(), "   "); err == nil {
		t.Fatal("empty name must be refused")
	}
	if _, err := c.NewProfileNamed(t.Context(), "x­x­x­xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"); err == nil {
		t.Fatal("over-long name must be refused")
	}
}

// Issue #60: pipeline knobs on the controller — honest defaults, the
// offered set only, live config mutation the next job reads.
func TestPipelineKnobSetters(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	r, s := c.PipelineParams()
	if r != 10 || s != "default" {
		t.Fatalf("defaults = %v/%q, want 10/default", r, s)
	}
	if err := c.SetDeskewRange(7); err == nil {
		t.Fatal("a range off the offered set must be refused")
	}
	if err := c.SetSharpenStrength("turbo"); err == nil {
		t.Fatal("a strength off the offered set must be refused")
	}
	if err := c.SetDeskewRange(2); err != nil {
		t.Fatal(err)
	}
	if err := c.SetSharpenStrength("gentle"); err != nil {
		t.Fatal(err)
	}
	r, s = c.PipelineParams()
	if r != 2 || s != "gentle" {
		t.Fatalf("after set: %v/%q, want 2/gentle", r, s)
	}
}
