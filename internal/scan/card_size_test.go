package scan

import (
	"strings"
	"testing"
)

// TestCardSize: business card is a real geometry (issue #52 — the panel
// chip list needs it end to end).
func TestCardSize(t *testing.T) {
	caps := *capsFlatbedOnly()
	c := &Capture{Runner: &fakeRunner{caps: &caps}, SpoolDir: t.TempDir()}
	g, err := c.ResolveGeometry(ScanRequest{PageSize: "card"}, &caps)
	if err != nil {
		t.Fatal(err)
	}
	if g.WidthMm != 85.6 || g.HeightMm != 54.0 {
		t.Errorf("card geometry = %v × %v mm, want 85.6 × 54", g.WidthMm, g.HeightMm)
	}
	if got := sizeName("card"); got != "Business card" {
		t.Errorf("sizeName(card) = %q, want Business card", got)
	}
}

// TestIDSizeNeverExisted: the Settings short list used to offer "id",
// which resolved nowhere. It must stay an unknown size, not a silent
// fallback to some geometry.
func TestIDSizeNeverExisted(t *testing.T) {
	caps := *capsFlatbedOnly()
	c := &Capture{Runner: &fakeRunner{caps: &caps}, SpoolDir: t.TempDir()}
	_, err := c.ResolveGeometry(ScanRequest{PageSize: "id"}, &caps)
	if err == nil || !strings.Contains(err.Error(), "unknown page size") {
		t.Fatalf("err = %v, want an unknown-page-size error", err)
	}
}
