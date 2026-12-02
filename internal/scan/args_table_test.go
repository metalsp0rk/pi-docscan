package scan

// Unit tests for the argument builder (issue #18): source selection, the
// page-size option versus geometry decision, the reported-unit conversion
// (scaleMM/reportedUnit), and the exact geometry flag vector.

import (
	"errors"
	"reflect"
	"testing"
)

func capsArgsFixture() *Capabilities {
	return &Capabilities{
		Device:         "ARGTEST",
		Sources:        []string{"Flatbed", "ADF"},
		Modes:          []string{"Gray", "Color"},
		Resolutions:    []int{75, 150, 300},
		Unit:           "mm",
		Feeder:         true,
		FeederSource:   "ADF",
		PageSizeValues: []string{"letter", "a4"},
		BedWidth:       215.9,
		BedHeight:      279.4,
		BedUnit:        "mm",
	}
}

func TestFlatbedSource(t *testing.T) {
	tests := []struct {
		name    string
		sources []string
		want    string
	}{
		{"flatbed wins over later", []string{"Flatbed", "ADF"}, "Flatbed"},
		{"flatbed wins when second", []string{"ADF", "Flatbed"}, "Flatbed"},
		{"default skipped for real flatbed", []string{"Default", "Glass"}, "Glass"},
		{"transparency counts as flatbed", []string{"ADF", "Transparency Unit"}, "Transparency Unit"},
		{"default only falls back to first", []string{"Default"}, "Default"},
		{"all-feeder falls back to first", []string{"ADF", "Sheetfeeder Top"}, "ADF"},
		{"blank names skipped", []string{"", "  ", "Default", "Glass"}, "Glass"},
		{"nothing known", nil, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			caps := &Capabilities{Sources: tc.sources}
			if got := flatbedSource(caps); got != tc.want {
				t.Errorf("flatbedSource(%v) = %q, want %q", tc.sources, got, tc.want)
			}
		})
	}
}

func TestSourceFor(t *testing.T) {
	duplex := capsDuplex()
	duplexNoName := capsDuplex()
	duplexNoName.DuplexSource = ""
	feeder := capsFeederBothSides()
	flatbed := capsFlatbedOnly()
	feederOnly := &Capabilities{Feeder: true, FeederSource: "Feeder9"}
	blank := &Capabilities{}

	tests := []struct {
		name string
		req  ScanRequest
		caps *Capabilities
		want string
	}{
		{"both sides prefers hardware duplex", ScanRequest{Side: BothSides}, duplex, "ADF Duplex"},
		{"both sides falls back to feeder without duplex name", ScanRequest{Side: BothSides}, duplexNoName, "ADF"},
		{"both sides without duplex uses feeder", ScanRequest{Side: BothSides}, feeder, "ADF"},
		{"both sides flatbed-only device", ScanRequest{Side: BothSides}, flatbed, "Default"},
		{"whole stack one side rides feeder", ScanRequest{Side: OneSide, Pages: WholeStack}, feeder, "ADF"},
		{"single page prefers flatbed", ScanRequest{Side: OneSide, Pages: ThisPage}, feeder, "Flatbed"},
		{"stack without feeder stays flatbed", ScanRequest{Side: OneSide, Pages: WholeStack}, flatbed, "Default"},
		{"feeder-only device falls through to feeder", ScanRequest{Side: BothSides}, feederOnly, "Feeder9"},
		{"nothing known means backend default", ScanRequest{Side: BothSides}, blank, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sourceFor(tc.req, tc.caps)
			if err != nil {
				t.Fatalf("sourceFor(%+v) error: %v", tc.req, err)
			}
			if got != tc.want {
				t.Errorf("sourceFor(%+v) = %q, want %q", tc.req, got, tc.want)
			}
		})
	}
}

func TestOptionHas(t *testing.T) {
	caps := &Capabilities{PageSizeValues: []string{"Letter", " A4 "}}
	tests := []struct {
		name string
		want bool
	}{
		{"letter", true},
		{"a4", true},
		{"photo", false},
		{"", false},
	}
	for _, tc := range tests {
		if got := optionHas(caps, tc.name); got != tc.want {
			t.Errorf("optionHas(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestScaleMM(t *testing.T) {
	tests := []struct {
		mm   float64
		unit string
		want float64
	}{
		{80, "mm", 80},
		{80, "cm", 8},
		{254, "in", 10},
		{25.4, "inch", 1},
		{50.8, "inches", 2},
		// unknown unit: millimeters pass through
		{30.5, "px", 30.5},
		{0, "cm", 0},
		{-10, "cm", -1},
		{297, "in", 297.0 / 25.4},
	}
	for _, tc := range tests {
		if got := scaleMM(tc.mm, tc.unit); got != tc.want {
			t.Errorf("scaleMM(%v, %q) = %v, want %v", tc.mm, tc.unit, got, tc.want)
		}
	}
}

func TestReportedUnit(t *testing.T) {
	tests := []struct {
		name       string
		unit       string
		bedUnit    string
		wantReport string // reportedUnit result
	}{
		{"reported unit wins", "mm", "cm", "mm"},
		{"bed unit fallback", "", "in", "in"},
		{"reported unit lowercased and trimmed", " IN ", "", "in"},
		{"bed unit lowercased", " ", " px ", "px"},
		{"nothing known", "", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			caps := &Capabilities{Unit: tc.unit, BedUnit: tc.bedUnit}
			if got := reportedUnit(caps); got != tc.wantReport {
				t.Errorf("reportedUnit = %q, want %q", got, tc.wantReport)
			}
		})
	}
}

func TestGeometryArgsExactVector(t *testing.T) {
	tests := []struct {
		name string
		geom Geometry
		caps *Capabilities
		want []string
	}{
		{
			name: "millimeters pass through, origin untouched",
			geom: Geometry{WidthMm: 216, HeightMm: 297},
			caps: &Capabilities{Unit: "mm", OriginX: 0.5, OriginY: 0},
			want: []string{"-l", "0.5", "-t", "0", "-x", "216", "-y", "297"},
		},
		{
			name: "inches scale width and height only",
			geom: Geometry{WidthMm: 254, HeightMm: 127},
			caps: &Capabilities{Unit: "in", OriginX: -0.5, OriginY: 1.25},
			want: []string{"-l", "-0.5", "-t", "1.25", "-x", "10", "-y", "5"},
		},
		{
			name: "centimeters via bed-unit fallback",
			geom: Geometry{WidthMm: 216, HeightMm: 297},
			caps: &Capabilities{BedUnit: "cm"},
			want: []string{"-l", "0", "-t", "0", "-x", "21.6", "-y", "29.7"},
		},
		{
			name: "upper-case reported unit still scales",
			geom: Geometry{WidthMm: 25.4, HeightMm: 50.8},
			caps: &Capabilities{Unit: "INCH"},
			want: []string{"-l", "0", "-t", "0", "-x", "1", "-y", "2"},
		},
		{
			name: "unknown unit hands millimeters to the backend",
			geom: Geometry{WidthMm: 216, HeightMm: 297},
			caps: &Capabilities{Unit: "px"},
			want: []string{"-l", "0", "-t", "0", "-x", "216", "-y", "297"},
		},
		{
			name: "no unit at all defaults to millimeters",
			geom: Geometry{WidthMm: 80, HeightMm: 279.4},
			caps: &Capabilities{},
			want: []string{"-l", "0", "-t", "0", "-x", "80", "-y", "279.4"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := geometryArgs(tc.geom, tc.caps)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("geometryArgs = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBuildArgsExactVectors(t *testing.T) {
	c := &Capture{}

	duplex := capsArgsFixture()
	duplex.Duplex = true
	duplex.DuplexSource = "ADF Duplex"
	duplex.Sources = []string{"Flatbed", "ADF", "ADF Duplex"}

	photoCaps := capsArgsFixture()
	photoCaps.PageSizeValues = []string{"photo", "letter"}

	receiptCaps := capsArgsFixture()
	receiptCaps.PageSizeValues = []string{"receipt", "letter"}

	autoCaps := capsArgsFixture()
	autoCaps.PageSizeValues = []string{"auto"}

	noSource := capsArgsFixture()
	noSource.Sources = nil
	noSource.Feeder = false
	noSource.FeederSource = ""

	feederOnly := capsArgsFixture()
	feederOnly.Sources = []string{"ADF"}

	tieCaps := capsArgsFixture()
	tieCaps.Resolutions = []int{75, 150, 300, 600}

	tests := []struct {
		name    string
		req     ScanRequest
		caps    *Capabilities
		geom    Geometry
		want    []string
		wantErr bool
	}{
		{
			name: "letter rides the discovered option",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "letter", Mode: "gray", Resolution: 300},
			caps: capsArgsFixture(),
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "--page-size=letter"},
		},
		{
			name: "size name is case and padding normalized",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: " LETTER ", Mode: "gray", Resolution: 300},
			caps: capsArgsFixture(),
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "--page-size=letter"},
		},
		{
			name: "both sides rides the duplex source",
			req:  ScanRequest{Side: BothSides, Pages: WholeStack, PageSize: "letter", Mode: "gray", Resolution: 300},
			caps: duplex,
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=ADF Duplex", "--page-size=letter"},
		},
		{
			name: "unknown size falls to geometry flags",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "tabloid", Mode: "gray", Resolution: 300},
			caps: capsArgsFixture(),
			geom: Geometry{100, 150},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "-l", "0", "-t", "0", "-x", "100", "-y", "150"},
		},
		{
			name: "receipt never rides the option even when offered",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "receipt", Mode: "gray", Resolution: 300},
			caps: receiptCaps,
			geom: Geometry{80, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "-l", "0", "-t", "0", "-x", "80", "-y", "279.4"},
		},
		{
			name: "plain photo rides the offered option",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "photo", Mode: "gray", Resolution: 300},
			caps: photoCaps,
			geom: Geometry{152.4, 101.6},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "--page-size=photo"},
		},
		{
			name: "photo with custom dimensions uses geometry",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "photo", WidthMm: 100, HeightMm: 70, Mode: "gray", Resolution: 300},
			caps: photoCaps,
			geom: Geometry{100, 70},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "-l", "0", "-t", "0", "-x", "100", "-y", "70"},
		},
		{
			name: "empty size means auto and rides the option",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, Mode: "gray", Resolution: 300},
			caps: autoCaps,
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=Flatbed", "--page-size=auto"},
		},
		{
			name: "no known source omits --source entirely",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "letter", Mode: "gray", Resolution: 300},
			caps: noSource,
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--page-size=letter"},
		},
		{
			name: "feeder-only device uses its only source",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "letter", Mode: "gray", Resolution: 300},
			caps: feederOnly,
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Gray", "--resolution=300", "--format=png", "--source=ADF", "--page-size=letter"},
		},
		{
			name: "resolution tie favors the higher value",
			req:  ScanRequest{Side: OneSide, Pages: ThisPage, PageSize: "letter", Mode: "color", Resolution: 450},
			caps: tieCaps,
			geom: Geometry{215.9, 279.4},
			want: []string{"--mode=Color", "--resolution=600", "--format=png", "--source=Flatbed", "--page-size=letter"},
		},
		{
			name:    "nil capabilities is a closed-for-size error",
			req:     ScanRequest{PageSize: "letter"},
			caps:    nil,
			geom:    Geometry{215.9, 279.4},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.BuildArgs(tc.req, tc.caps, tc.geom)
			if tc.wantErr {
				if err == nil || !errors.Is(err, ErrClosedForSize) {
					t.Fatalf("want ErrClosedForSize, got %v (args %v)", err, got)
				}
				if got != nil {
					t.Errorf("args must be nil on error, got %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("BuildArgs: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("args = %v,\n want %v", got, tc.want)
			}
		})
	}
}
