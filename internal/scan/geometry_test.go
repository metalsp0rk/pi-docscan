package scan

import (
	"errors"
	"strings"
	"testing"
)

// TestBedRejected: a size larger than the bed rejects Scan with a message
// that names the size and the bed (the profile row explains why).
func TestBedRejected(t *testing.T) {
	caps := &Capabilities{
		Device: "BED", Sources: []string{"Default"}, Modes: []string{"Gray"},
		Resolutions: []int{300}, Unit: "mm", BedWidth: 215.9, BedHeight: 215.9, BedUnit: "mm",
	}
	c := &Capture{Runner: &fakeRunner{caps: caps}, SpoolDir: t.TempDir()}
	_, err := c.ResolveGeometry(ScanRequest{PageSize: "letter"}, caps)
	if err == nil {
		t.Fatal("expected error for letter on a 215.9 x 215.9 mm bed")
	}
	if !errors.Is(err, ErrClosedForSize) {
		t.Errorf("error %v should wrap ErrClosedForSize", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "Letter") || !strings.Contains(msg, "215.9 × 279.4 mm") || !strings.Contains(msg, "215.9 × 215.9 mm") {
		t.Errorf("message %q should name the size and the bed", msg)
	}
}

// TestBedRejectedMissing: a missing bed is an error too.
func TestBedRejectedMissing(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: nil}, SpoolDir: t.TempDir()}
	_, err := c.ResolveGeometry(ScanRequest{PageSize: "letter"}, &Capabilities{Device: "NOBED"})
	if err == nil {
		t.Fatal("expected error for missing bed")
	}
	if !errors.Is(err, ErrClosedForSize) {
		t.Errorf("error %v should wrap ErrClosedForSize", err)
	}
}

// TestPhotoOverride: custom width/height override the photo defaults.
func TestPhotoOverride(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFlatbedOnly()}, SpoolDir: t.TempDir()}
	caps := *capsFlatbedOnly()
	// Both set: custom size.
	g, err := c.ResolveGeometry(ScanRequest{PageSize: "photo", WidthMm: 100, HeightMm: 70}, &caps)
	if err != nil {
		t.Fatalf("ResolveGeometry: %v", err)
	}
	if g.WidthMm != 100 || g.HeightMm != 70 {
		t.Errorf("photo override: got %+v, want 100 x 70", g)
	}
	// Only one set: error.
	_, err = c.ResolveGeometry(ScanRequest{PageSize: "photo", WidthMm: 100}, &caps)
	if err == nil {
		t.Fatal("expected error for partial photo override")
	}
	// Neither set: spec default.
	g, err = c.ResolveGeometry(ScanRequest{PageSize: "photo"}, &caps)
	if err != nil {
		t.Fatalf("ResolveGeometry: %v", err)
	}
	if g.WidthMm != 152.4 || g.HeightMm != 101.6 {
		t.Errorf("photo default: got %+v, want 152.4 x 101.6", g)
	}
	// photo on a too-small bed is rejected.
	small := &Capabilities{Device: "S", Unit: "mm", BedWidth: 100, BedHeight: 60, BedUnit: "mm"}
	_, err = c.ResolveGeometry(ScanRequest{PageSize: "photo", WidthMm: 100, HeightMm: 70}, small)
	if err == nil {
		t.Fatal("expected bed rejection for 100 x 70 on a 100 x 60 bed")
	}
}

// TestAutoAndReceipt: auto = full bed; receipt = 80 mm wide.
func TestAutoAndReceipt(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFlatbedOnly()}, SpoolDir: t.TempDir()}
	caps := *capsFlatbedOnly()
	g, err := c.ResolveGeometry(ScanRequest{PageSize: "auto"}, &caps)
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if g.WidthMm != 215.9 || g.HeightMm != 279.4 {
		t.Errorf("auto: got %+v, want the full bed", g)
	}
	g, err = c.ResolveGeometry(ScanRequest{PageSize: "receipt"}, &caps)
	if err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if g.WidthMm != 80 || g.HeightMm != 279.4 {
		t.Errorf("receipt: got %+v, want 80 x bed", g)
	}
}

// TestClosestOfferedMode: mode selection follows the fidelity ladder.
func TestClosestOfferedMode(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFeederBothSides()}, SpoolDir: t.TempDir()}
	caps := *capsFeederBothSides()
	cases := []struct {
		req  string
		want string
	}{
		{"color", "Color"},
		{"gray", "Gray"},
		{"lineart", "Gray"},
		{"", "Gray"},
	}
	for _, tc := range cases {
		got, _ := c.ResolveParams(ScanRequest{Mode: tc.req}, &caps)
		if !strings.EqualFold(got, tc.want) {
			t.Errorf("mode %q: got %q, want %q", tc.req, got, tc.want)
		}
	}
}

// TestClosestOfferedResolution: nearest offered, ties favor the higher.
func TestClosestOfferedResolution(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFeederBothSides()}, SpoolDir: t.TempDir()}
	caps := *capsFeederBothSides()
	cases := []struct {
		req  int
		want int
	}{
		{200, 150}, // 200 is closer to 150 (50) than to 300 (100)
		{150, 150}, // exact
		{250, 300}, // closer to 300 (50) than 150 (100)
		{300, 300}, // exact
	}
	for _, tc := range cases {
		_, got := c.ResolveParams(ScanRequest{Resolution: tc.req}, &caps)
		if got != tc.want {
			t.Errorf("resolution %d: got %d, want %d", tc.req, got, tc.want)
		}
	}
}

// TestDefaultModeResolution: no offered values, default 300.
func TestDefaultModeResolution(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFeederBothSides()}, SpoolDir: t.TempDir()}
	caps := &Capabilities{Device: "EMPTY", Unit: "mm", BedWidth: 215.9, BedHeight: 279.4, BedUnit: "mm"}
	mode, res := c.ResolveParams(ScanRequest{}, caps)
	if mode != "gray" {
		t.Errorf("default mode: got %q, want gray", mode)
	}
	if res != 300 {
		t.Errorf("default resolution: got %d, want 300", res)
	}
}

// TestBuildArgsOptionPresentVsAbsent: the page-size option is used when the
// backend offers it, otherwise geometry flags.
func TestBuildArgsOptionPresentVsAbsent(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFeederBothSides()}, SpoolDir: t.TempDir()}
	caps := *capsFeederBothSides()
	args, err := c.BuildArgs(ScanRequest{PageSize: "letter", Mode: "gray", Resolution: 300}, &caps, Geometry{215.9, 279.4})
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	if !contains(args, "--page-size=letter") {
		t.Errorf("args %v should pass --page-size=letter", args)
	}
	if contains(args, "-x") {
		t.Errorf("args %v should not use geometry flags when the option is offered", args)
	}
	// Option absent: geometry flags carry the size.
	caps2 := *capsFeederBothSides()
	caps2.PageSizeValues = []string{}
	caps2.PageSizeOption = ""
	args2, err := c.BuildArgs(ScanRequest{PageSize: "letter", Mode: "gray", Resolution: 300}, &caps2, Geometry{215.9, 279.4})
	if err != nil {
		t.Fatalf("BuildArgs: %v", err)
	}
	if contains(args2, "--page-size=letter") {
		t.Errorf("args %v should not pass --page-size without an offered value", args2)
	}
	if !contains(args2, "-x") || !contains(args2, "-y") {
		t.Errorf("args %v should use geometry flags -x/-y", args2)
	}
}

// TestBuildArgsAutoAndReceiptAndPhoto: auto rides the option, plain receipt
// uses geometry, photo override uses geometry.
func TestBuildArgsAutoAndReceiptAndPhoto(t *testing.T) {
	c := &Capture{Runner: &fakeRunner{caps: capsFeederBothSides()}, SpoolDir: t.TempDir()}
	caps := *capsFeederBothSides()
	// auto: option offered.
	caps.PageSizeValues = []string{"auto"}
	args, err := c.BuildArgs(ScanRequest{PageSize: "auto", Mode: "gray", Resolution: 300}, &caps, Geometry{215.9, 279.4})
	if err != nil {
		t.Fatalf("auto: %v", err)
	}
	if !contains(args, "--page-size=auto") {
		t.Errorf("args %v should pass --page-size=auto", args)
	}
	// auto: no option → geometry (bed).
	caps.PageSizeValues = []string{}
	args, err = c.BuildArgs(ScanRequest{PageSize: "auto", Mode: "gray", Resolution: 300}, &caps, Geometry{215.9, 279.4})
	if err != nil {
		t.Fatalf("auto geometry: %v", err)
	}
	if contains(args, "--page-size=auto") {
		t.Errorf("args %v should not pass --page-size=auto", args)
	}
	if !contains(args, "-x") {
		t.Errorf("args %v should use geometry flags for auto", args)
	}
	// receipt: geometry only.
	args, err = c.BuildArgs(ScanRequest{PageSize: "receipt", Mode: "gray", Resolution: 300}, &caps, Geometry{80, 279.4})
	if err != nil {
		t.Fatalf("receipt: %v", err)
	}
	if !contains(args, "-x") || !contains(args, "-y") {
		t.Errorf("receipt args %v should use geometry flags", args)
	}
	if contains(args, "--page-size=receipt") {
		t.Errorf("receipt args %v should not pass a page-size value", args)
	}
	// photo override: geometry, not the option.
	args, err = c.BuildArgs(ScanRequest{PageSize: "photo", WidthMm: 100, HeightMm: 70, Mode: "gray", Resolution: 300}, &caps, Geometry{100, 70})
	if err != nil {
		t.Fatalf("photo override: %v", err)
	}
	if contains(args, "--page-size=photo") {
		t.Errorf("photo override args %v should use geometry flags", args)
	}
	if !contains(args, "-x") {
		t.Errorf("photo override args %v should use geometry flags", args)
	}
}

// TestIsBlank: white pages are blank, dark pages are not.
func TestIsBlank(t *testing.T) {
	if !IsBlank(blankPNG()) {
		t.Error("blank PNG should report blank")
	}
	if IsBlank(textPNG()) {
		t.Error("text PNG should not report blank")
	}
	if IsBlank([]byte("not-a-png")) {
		t.Error("garbage bytes are not blank")
	}
}
