package scan

import (
	"strings"
	"testing"
)

// Issue #75: a profile-pinned source wins when the device offers it —
// matched case-insensitively, replayed in the device's own spelling —
// and is an honest error when it does not. A pin that silently fell
// back would scan the wrong glass.

func pinCaps() *Capabilities {
	return &Capabilities{
		Device:  "epson:net",
		Sources: []string{"Flatbed", "ADF", "ADF Duplex"},
	}
}

func TestSourcePinWinsCaseInsensitivelyInDeviceSpelling(t *testing.T) {
	got, err := sourceFor(ScanRequest{Source: " adf ", Side: OneSide, Pages: ThisPage}, pinCaps())
	if err != nil {
		t.Fatal(err)
	}
	if got != "ADF" {
		t.Fatalf("got %q, want the device spelling %q", got, "ADF")
	}
	// Even where the intent matrix would say otherwise: a OneSide +
	// ThisPage default would be the Flatbed; the pin beats it.
}

func TestSourcePinUnknownIsAnError(t *testing.T) {
	_, err := sourceFor(ScanRequest{Source: "Transparency"}, pinCaps())
	if err == nil {
		t.Fatal("a pin the device does not offer must error")
	}
	want := `has no source "Transparency"`
	if got := err.Error(); !strings.Contains(got, want) {
		t.Fatalf("err = %q, must contain %q", got, want)
	}
}

func TestNoPinKeepsTheMatrix(t *testing.T) {
	got, err := sourceFor(ScanRequest{Side: BothSides}, pinCaps()) // no feeder/duplex flags
	if err != nil {
		t.Fatal(err)
	}
	if got != "Flatbed" { // flatbedSource: first non-feeder name
		t.Fatalf("got %q, want the matrix answer %q", got, "Flatbed")
	}
}
