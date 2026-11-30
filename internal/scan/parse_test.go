package scan

import (
	"os"
	"testing"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(data)
}

func TestParseDevices(t *testing.T) {
	t.Run("backticks_single_double_quotes_and_dedupe", func(t *testing.T) {
		got, err := ParseDevices(readFixture(t, "scanimage_list.txt"))
		if err != nil {
			t.Fatalf("ParseDevices: %v", err)
		}
		want := []Device{
			{Name: "EPSON"},
			{Name: "CANON MF9580"},
			{Name: "Canon DeskJET"},
		}
		if len(got) != len(want) {
			t.Fatalf("devices = %v, want %v", got, want)
		}
		for i, d := range want {
			if got[i].Name != d.Name {
				t.Errorf("device %d = %q, want %q", i, got[i].Name, d.Name)
			}
		}
	})

	t.Run("junk_no_panic", func(t *testing.T) {
		got, err := ParseDevices("nothing useful here\ndevice broken line\n")
		if err != nil {
			t.Fatalf("ParseDevices: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("devices = %v, want none", got)
		}
	})
}

func TestParseCapabilities(t *testing.T) {
	t.Run("adf_duplex", func(t *testing.T) {
		got, err := ParseCapabilities(readFixture(t, "scanimage_adf_duplex.txt"))
		if err != nil {
			t.Fatalf("ParseCapabilities: %v", err)
		}
		if got.Device != "EPSON" {
			t.Errorf("Device = %q, want EPSON", got.Device)
		}
		if !got.Feeder {
			t.Error("Feeder = false, want true")
		}
		if got.FeederSource != "FEEDER" {
			t.Errorf("FeederSource = %q, want FEEDER", got.FeederSource)
		}
		if !got.Duplex {
			t.Error("Duplex = false, want true")
		}
		if got.DuplexSource == "" {
			t.Error("DuplexSource empty, want matched name")
		}
		if got.PageSizeOption == "" {
			t.Error("PageSizeOption empty, want matched name")
		}
		if len(got.PageSizeValues) != 6 {
			t.Errorf("PageSizeValues = %v, want 6 entries", got.PageSizeValues)
		}
		if len(got.Resolutions) != 7 {
			t.Errorf("Resolutions = %v, want 7 entries", got.Resolutions)
		}
		if got.Unit != "mm" {
			t.Errorf("Unit = %q, want mm", got.Unit)
		}
		if got.BedWidth != 215.9 || got.BedHeight != 279.4 {
			t.Errorf("bed = %gx%g, want 215.9x279.4", got.BedWidth, got.BedHeight)
		}
		if got.BedUnit != "mm" {
			t.Errorf("BedUnit = %q, want mm", got.BedUnit)
		}
	})

	t.Run("flatbed_no_duplex", func(t *testing.T) {
		got, err := ParseCapabilities(readFixture(t, "scanimage_flatbed_no_duplex.txt"))
		if err != nil {
			t.Fatalf("ParseCapabilities: %v", err)
		}
		if got.Feeder {
			t.Error("Feeder = true, want false (flatbed)")
		}
		if got.Duplex {
			t.Error("Duplex = true, want false (Duplex: 'no')")
		}
		if got.PageSizeOption != "Page Size" {
			t.Errorf("PageSizeOption = %q, want Page Size", got.PageSizeOption)
		}
		if len(got.Resolutions) != 4 {
			t.Errorf("Resolutions = %v, want 4 entries", got.Resolutions)
		}
		if got.BedWidth != 279.4 || got.BedHeight != 215.9 {
			t.Errorf("bed = %gx%g, want 279.4x215.9", got.BedWidth, got.BedHeight)
		}
	})

	t.Run("adf_front_variant", func(t *testing.T) {
		got, err := ParseCapabilities(readFixture(t, "scanimage_adf_front.txt"))
		if err != nil {
			t.Fatalf("ParseCapabilities: %v", err)
		}
		if !got.Feeder {
			t.Error("Feeder = false, want true (ADF Front spelling)")
		}
		// "ADF Source: 'yes'" is an ADF option but is not duplex.
		if got.Duplex {
			t.Error("Duplex = true, want false (ADF Source is not duplex)")
		}
	})

	t.Run("junk_does_not_panic", func(t *testing.T) {
		got, err := ParseCapabilities(readFixture(t, "scanimage_junk.txt"))
		if err != nil {
			t.Fatalf("ParseCapabilities: %v", err)
		}
		if got.Device != "" {
			t.Errorf("Device = %q, want empty (no Device: line)", got.Device)
		}
		if len(got.Resolutions) != 1 || got.Resolutions[0] != 75 {
			t.Errorf("Resolutions = %v, want [75] (bad token skipped)", got.Resolutions)
		}
		if got.Feeder || got.Duplex {
			t.Error("Feeder/Duplex must stay false on garbage")
		}
	})
}
