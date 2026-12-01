package scan

// Parser decision tests for `scanimage -L` / `scanimage -A` output
// (issue #18, spec § Code shape → Tests: "scanimage -A parsing 90%+,
// fixtures checked into testdata/"). Realistic option listings — int
// options with value/min/max/steps suffixes, bools, quoted list values with
// spaces, buttons, groups, negated options, and multi-device output — plus
// the parser's documented tolerance decisions.

import (
	"reflect"
	"testing"
)

func TestParseDevicesMultiDevice(t *testing.T) {
	got, err := ParseDevices(readFixture(t, "scanimage_list_multi.txt"))
	if err != nil {
		t.Fatalf("ParseDevices: %v", err)
	}
	want := []Device{
		{Name: "epson2:libusb:001:003"},
		{Name: "CANON MF645C"},
		{Name: "HP Officejet Pro"},
		{Name: "EPSON"},
		{Name: "SPACED   NAME"},
	}
	if len(got) != len(want) {
		t.Fatalf("devices = %v, want %v", got, want)
	}
	for i := range want {
		if got[i].Name != want[i].Name {
			t.Errorf("device %d = %q, want %q", i, got[i].Name, want[i].Name)
		}
	}
}

func TestParseDevicesInlineTable(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want []string
	}{
		{
			"standard backtick-single-quote pair",
			"device `epson:interpreter' is a scanner\n",
			[]string{"epson:interpreter"},
		},
		{
			"unterminated backtick is skipped",
			"device `broken quoting is no device\n",
			nil,
		},
		{
			"quoted name without the word device is skipped",
			"'EPSON' is a scanner\n",
			nil,
		},
		{
			"double-quoted backend name",
			"device \"HP DeskJet 2700\" is a printer\n",
			[]string{"HP DeskJet 2700"},
		},
		{
			"duplicate lines deduped",
			"device `X' is a scanner\ndevice `X' is a scanner\n",
			[]string{"X"},
		},
		{
			"noise never aborts the parse",
			"scanimage: no devices found\n\n   \ntotal junk\n",
			nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDevices(tc.raw)
			if err != nil {
				t.Fatalf("ParseDevices: %v", err)
			}
			var names []string
			for _, d := range got {
				names = append(names, d.Name)
			}
			if !reflect.DeepEqual(names, tc.want) {
				t.Errorf("names = %v, want %v", names, tc.want)
			}
		})
	}
}

func TestParseCapabilitiesRealisticListing(t *testing.T) {
	got, err := ParseCapabilities(readFixture(t, "scanimage_adf_realistic.txt"))
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	// The "Available options for the `...' device:" header is prose, not a
	// `Device:` line: the parser must not invent a device name from it.
	if got.Device != "" {
		t.Errorf("Device = %q, want empty (header is not a Device: line)", got.Device)
	}
	if want := []string{"Flatbed", "Feeder", "ADF Duplex", "Transparency Unit"}; !reflect.DeepEqual(got.Sources, want) {
		t.Errorf("Sources = %v, want %v (quoted values keep inner spaces)", got.Sources, want)
	}
	// The "(75..1200 in steps of 75)" suffix is unquoted prose: only the
	// quoted numeric values become resolutions.
	if want := []int{75, 150, 300, 600, 1200}; !reflect.DeepEqual(got.Resolutions, want) {
		t.Errorf("Resolutions = %v, want %v", got.Resolutions, want)
	}
	if want := []string{"Lineart", "Gray", "Color"}; !reflect.DeepEqual(got.Modes, want) {
		t.Errorf("Modes = %v, want %v", got.Modes, want)
	}
	if !got.Feeder {
		t.Error("Feeder = false, want true (Feeder/ADF sources)")
	}
	if got.FeederSource != "Feeder" {
		t.Errorf("FeederSource = %q, want first feeder-ish source %q", got.FeederSource, "Feeder")
	}
	if !got.Duplex {
		t.Error("Duplex = false, want true (ADF Duplex)")
	}
	if got.DuplexSource != "ADF Duplex" {
		t.Errorf("DuplexSource = %q, want %q", got.DuplexSource, "ADF Duplex")
	}
	if got.PageSizeOption != "Page size" {
		t.Errorf("PageSizeOption = %q, want %q (case-insensitive match)", got.PageSizeOption, "Page size")
	}
	if want := []string{"A4", "Letter", "Legal Landscape", "Photo 4x6"}; !reflect.DeepEqual(got.PageSizeValues, want) {
		t.Errorf("PageSizeValues = %v, want %v", got.PageSizeValues, want)
	}
	if got.Unit != "mm" || got.BedUnit != "mm" {
		t.Errorf("Unit/BedUnit = %q/%q, want mm/mm", got.Unit, got.BedUnit)
	}
	if got.BedWidth != 215.9 || got.BedHeight != 297 {
		t.Errorf("bed = %gx%g, want 215.9x297", got.BedWidth, got.BedHeight)
	}
	if got.OriginX != 0 || got.OriginY != 0 {
		t.Errorf("origin = %g,%g want 0,0", got.OriginX, got.OriginY)
	}
}

func TestParseCapabilitiesNegatedOptions(t *testing.T) {
	got, err := ParseCapabilities(readFixture(t, "scanimage_negated.txt"))
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if got.Device != "FLATBEDONLY" {
		t.Errorf("Device = %q, want FLATBEDONLY", got.Device)
	}
	if got.Feeder {
		t.Errorf("Feeder = true, want false: every feeder option is 'off'/'0'")
	}
	if got.Duplex {
		t.Errorf("Duplex = true, want false: duplex options are 'no'/'false'")
	}
	if got.FeederSource != "" || got.DuplexSource != "" {
		t.Errorf("matched sources = %q/%q, want empty", got.FeederSource, got.DuplexSource)
	}
	if want := []int{300, 600}; !reflect.DeepEqual(got.Resolutions, want) {
		t.Errorf("Resolutions = %v, want %v", got.Resolutions, want)
	}
}

func TestParseCapabilitiesInches(t *testing.T) {
	got, err := ParseCapabilities(readFixture(t, "scanimage_inches.txt"))
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if got.Unit != "in" || got.BedUnit != "in" {
		t.Errorf("Unit/BedUnit = %q/%q, want in/in", got.Unit, got.BedUnit)
	}
	if got.BedWidth != 8.5 || got.BedHeight != 11 {
		t.Errorf("bed = %gx%g, want 8.5x11", got.BedWidth, got.BedHeight)
	}
	if !got.Feeder || got.FeederSource != "ADF" {
		t.Errorf("feeder = %v/%q, want true/ADF", got.Feeder, got.FeederSource)
	}
	if got.Duplex {
		t.Error("Duplex = true, want false (no duplex evidence)")
	}
	if got.PageSizeOption != "Page Size" {
		t.Errorf("PageSizeOption = %q, want %q", got.PageSizeOption, "Page Size")
	}
	if want := []string{"Letter", "A4", "Photo 4x6"}; !reflect.DeepEqual(got.PageSizeValues, want) {
		t.Errorf("PageSizeValues = %v, want %v", got.PageSizeValues, want)
	}
}

func TestParseGeometryVariants(t *testing.T) {
	tests := []struct {
		name               string
		line               string
		wantUnit           string
		wantBedW, wantBedH float64
		wantBedUnit        string
		wantOriginX        float64
	}{
		{
			name:     "standard low-then-high millimeters",
			line:     "Geometry: low 0.000x0.000mm high 215.900x279.400mm",
			wantUnit: "mm", wantBedW: 215.9, wantBedH: 279.4, wantBedUnit: "mm",
		},
		{
			// Known tolerance gap (reported as a finding): the high-pair
			// parse is anchored at end-of-line, so a backend that prints
			// "high ... low ..." yields no bed — only the origin parses.
			name:     "high before low parses the origin only",
			line:     "Geometry: high 420.0x297.0mm low 0x0mm",
			wantUnit: "mm", wantBedW: 0, wantBedH: 0, wantBedUnit: "",
		},
		{
			name:     "high without low: origin stays zero",
			line:     "Geometry: high 100x200mm",
			wantUnit: "mm", wantBedW: 100, wantBedH: 200, wantBedUnit: "mm",
		},
		{
			name:     "low without high: no bed",
			line:     "Geometry: low 0x0mm",
			wantUnit: "mm", wantBedW: 0, wantBedH: 0, wantBedUnit: "",
		},
		{
			name:     "junk after the high pair kills only the bed",
			line:     "Geometry: low 0x0mm high 215.9x279.4mm trailing junk",
			wantUnit: "mm", wantBedW: 0, wantBedH: 0, wantBedUnit: "",
		},
		{
			name:     "mixed units: bed unit is the high pair's, origin passes raw",
			line:     "Geometry: low 10x20mm high 21.0x29.7cm",
			wantUnit: "cm", wantBedW: 21, wantBedH: 29.7, wantBedUnit: "cm",
			wantOriginX: 10,
		},
		{
			name:     "unparsable pairs change nothing",
			line:     "Geometry: low axbmm high cxdm",
			wantUnit: "", wantBedUnit: "",
		},
		{
			name:     "no low/high words: untouched",
			line:     "Geometry: 215x297mm on the glass",
			wantUnit: "", wantBedUnit: "",
		},
		{
			name:     "upper-case keyword",
			line:     "GEOMETRY: low 0x0mm high 200x300mm",
			wantUnit: "mm", wantBedW: 200, wantBedH: 300, wantBedUnit: "mm",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &Capabilities{}
			c.parseGeometry(tc.line)
			if c.Unit != tc.wantUnit {
				t.Errorf("Unit = %q, want %q", c.Unit, tc.wantUnit)
			}
			if c.BedWidth != tc.wantBedW || c.BedHeight != tc.wantBedH {
				t.Errorf("bed = %gx%g, want %gx%g", c.BedWidth, c.BedHeight, tc.wantBedW, tc.wantBedH)
			}
			if c.BedUnit != tc.wantBedUnit {
				t.Errorf("BedUnit = %q, want %q", c.BedUnit, tc.wantBedUnit)
			}
			if c.OriginX != tc.wantOriginX {
				t.Errorf("OriginX = %g, want %g", c.OriginX, tc.wantOriginX)
			}
		})
	}
}

func TestParseGeometryPair(t *testing.T) {
	tests := []struct {
		name         string
		in           string
		wantOK       bool
		wantW, wantH float64
		wantUnit     string
	}{
		{"plain millimeters", "215.900x279.400mm", true, 215.9, 279.4, "mm"},
		{"inches", "8.5x11in", true, 8.5, 11, "in"},
		{"fractional inches", "0.5x0.25in", true, 0.5, 0.25, "in"},
		{"no unit suffix is rejected", "100x100", false, 0, 0, ""},
		{"three numbers are rejected", "10x20x30mm", false, 0, 0, ""},
		{"inner spaces are rejected", "100 x 100 mm", false, 0, 0, ""},
		{"empty is rejected", "", false, 0, 0, ""},
		{"trailing junk is rejected", "216x297mm extra", false, 0, 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, h, unit, ok := parseGeometryPair(tc.in)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (w=%g h=%g unit=%q)", ok, tc.wantOK, w, h, unit)
			}
			if !tc.wantOK {
				return
			}
			if w != tc.wantW || h != tc.wantH || unit != tc.wantUnit {
				t.Errorf("got %g,%g,%q want %g,%g,%q", w, h, unit, tc.wantW, tc.wantH, tc.wantUnit)
			}
		})
	}
}

func TestParseResolutionsEdgeTokens(t *testing.T) {
	// Zero, negative, duplicate, and non-numeric quoted tokens are dropped;
	// the remainder is deduped and sorted ascending; unquoted range prose is
	// ignored.
	caps, err := ParseCapabilities("  Resolution: '300' '0' '-5' 'x' '150' '300'\n")
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if want := []int{150, 300}; !reflect.DeepEqual(caps.Resolutions, want) {
		t.Errorf("Resolutions = %v, want %v", caps.Resolutions, want)
	}
	caps, err = ParseCapabilities("  Resolution: '75' '150' (75..600 in steps of 75)\n")
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if want := []int{75, 150}; !reflect.DeepEqual(caps.Resolutions, want) {
		t.Errorf("Resolutions with range prose = %v, want %v", caps.Resolutions, want)
	}
}

func TestParseOptionFlagsFallback(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		wantFeeder bool
		wantDuplex bool
	}{
		{"bare ADF option proves the feeder", "ADF: 'yes'", true, false},
		{"bare Duplex option proves duplex", "Duplex: 'yes'", false, true},
		{"negated ADF option proves nothing", "ADF: 'no'", false, false},
		{
			// Documented decision: an option whose name says "duplex" with
			// no usable value counts as duplex evidence — an unknown
			// capability is treated conservatively as present so the panel
			// can try it.
			"empty value on a duplex name still counts", "Duplex Unit: ''", false, true,
		},
		{"feeder token in option name", "Automatic Document Feeder: 'yes'", true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			caps, err := ParseCapabilities(tc.line + "\n")
			if err != nil {
				t.Fatalf("ParseCapabilities: %v", err)
			}
			if caps.Feeder != tc.wantFeeder {
				t.Errorf("Feeder = %v, want %v", caps.Feeder, tc.wantFeeder)
			}
			if caps.Duplex != tc.wantDuplex {
				t.Errorf("Duplex = %v, want %v", caps.Duplex, tc.wantDuplex)
			}
		})
	}
}

func TestParseOptionLineRejections(t *testing.T) {
	// Prose, names with quotes/punctuation, leading digits, and colonless
	// lines are skipped without aborting the parse.
	junk := "" +
		"Available options for the `EPSON DS-RX1' device:\n" +
		"a line with no colon at all\n" +
		"1bad: 'x'\n" +
		"opt,comma: 'x'\n" +
		"'quoted name': 'yes'\n" +
		"opt!bang: 'yes'\n" +
		"ADF Duplex: 'yes'\n"
	// The last line IS a valid option — strip it and verify the rest
	// produce a completely empty capability set.
	head := junk[:len(junk)-len("ADF Duplex: 'yes'\n")]
	caps, err := ParseCapabilities(head)
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if caps.Device != "" || caps.Feeder || caps.Duplex {
		t.Errorf("junk produced capabilities %+v, want none", caps)
	}
	if len(caps.Resolutions) != 0 || len(caps.Sources) != 0 || caps.PageSizeOption != "" {
		t.Errorf("junk filled lists: %+v", caps)
	}
	// With the valid line appended, exactly that decision shows up.
	caps, err = ParseCapabilities(junk)
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if !caps.Duplex || caps.DuplexSource != "ADF Duplex" {
		t.Errorf("valid option after junk must still parse: %+v", caps)
	}
}

func TestParseDeviceLineDoubleQuotes(t *testing.T) {
	caps, err := ParseCapabilities("  Device: \"CANON MF645C\" is a flatbed scanner\n")
	if err != nil {
		t.Fatalf("ParseCapabilities: %v", err)
	}
	if caps.Device != "CANON MF645C" {
		t.Errorf("Device = %q, want %q", caps.Device, "CANON MF645C")
	}
}
