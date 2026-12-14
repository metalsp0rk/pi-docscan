//go:build linux

package ui

import (
	"testing"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// Pixel proofs for the Networks-card layout (owner walk of the running
// panel, 2026-12-13): the AP rows must read as SEPARATE cells — surface
// faces with real bg seams between them — the Connect CTA must live in
// the toolbar ABOVE the list (a tall column may never bury it), the
// detail columns must be pinned (the ok-green mark lands in the
// rightmost column band, not trailing the name), and the section
// header's Back cell keeps its pinned width whatever the title is.
//
// Like the shell geometry tests: real headless GPU, real render path,
// assertions on WHERE colors land. These fail without the claims.

var rgbOkNet = [3]int{0x9e, 0xce, 0x6a} // T.ok: the "connected" mark

// TestNetworkListGeometrySeparatesRows: drive the Network section to an
// idle world with three APs and a selected row, scroll the Networks
// card into view, and read the frame.
func TestNetworkListGeometrySeparatesRows(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarnessNetwork(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	n := openNetwork(t, h)

	info := app.NetworkInfo{
		Available: true, NMRunning: true, Radio: app.RadioOn,
		State: "connected", Connectivity: "full",
		WirelessDevice: "wlan0", ActiveConnection: "Office",
		Connections: []string{"Office", "Vault"},
	}
	aps := []app.NetworkAP{
		{SSID: "Office", BSSID: "aa:bb:cc:00:00:01", Signal: 80, Security: []string{"WPA2"}, Active: true, InUse: true, Saved: true},
		{SSID: "Vault", BSSID: "aa:bb:cc:00:00:02", Signal: 66, Security: []string{"WPA2", "WPA3"}, Saved: true},
		{SSID: "Cafe", BSSID: "aa:bb:cc:00:00:03", Signal: 40},
	}
	seedNet(t, h, info, aps, map[string]string{"Office": netTestUUID, "Vault": "7f1f2c3d-0a1b-4c5d-8e9f-0123456789ab"})

	// Select a saved row: Connect becomes the enabled primary CTA.
	n.clickFor("Office").Click()
	h.render()
	h.render()

	// The three cards overflow 480dp: scroll to the bottom of the
	// section (clampScroll settles the overshoot) so the Networks
	// card is fully inside the viewport, then paint one frame.
	h.st.settings.scrollY = 100000
	h.render()

	s := shellScreenshot(t, h, gl)

	// Classify scanlines as bg (a wide bg band across the card column)
	// or not, then take face runs as maximal non-bg stretches. Row
	// faces survive their own text glyphs (glyphs sit ON the face and
	// do not raise the bg count); seams, the header band and the card
	// title band read as bg.
	type band struct{ top, bottom int }
	var runs []band
	in, top := false, 0
	for y := 40; y < py-4; y++ {
		on := s.countNear(40, y, 760, y+1, rgbPanelBg2, 6) <= 500
		if on && !in {
			in, top = true, y
		} else if !on && in {
			in = false
			runs = append(runs, band{top, y - 1})
		}
	}
	if in {
		runs = append(runs, band{top, py - 5})
	}
	// Row faces are the touch-height runs (card padding bands are
	// shorter than the floor). If rows ever fuse into one slab again,
	// this count collapses and the claim fails — which is the point.
	var rows []band
	for _, r := range runs {
		if r.bottom-r.top+1 >= 58 {
			rows = append(rows, r)
		}
	}
	if len(rows) != len(aps) {
		t.Fatalf("touch-height surface bands = %d %v, want %d row faces reading as separate cells (surface on bg seams)", len(rows), rows, len(aps))
	}
	for i := 1; i < len(rows); i++ {
		if seam := rows[i].top - rows[i-1].bottom - 1; seam < 2 || seam > 8 {
			t.Errorf("seam %d = %dpx, want a visible 2–8px separator (chipPad rule)", i, seam)
		}
	}

	// --- the Connect CTA is ABOVE every row ---------------------------
	// Its primary face is a wide solid run; the selected name and the
	// saved marks are primary TEXT (glyph strokes never form wide
	// runs), and this frame has scrolled the radio card away — the
	// only primary pixels above the rows may be the CTA.
	cta := false
	for y := 40; y < rows[0].top; y++ {
		if s.longestRun(y, rgbPrimary, 40, 60, 8) > 60 {
			cta = true
			break
		}
	}
	if !cta {
		t.Errorf("no primary CTA face above the first row: Connect is not in the toolbar over the list")
	}
	for y := rows[0].top; y <= rows[len(rows)-1].bottom; y++ {
		if w := s.longestRun(y, rgbPrimary, 40, 39, 8); w > 39 {
			t.Fatalf("primary run %dpx wide at y=%d INSIDE the row bands: an action button sits below/between the list", w, y)
		}
	}

	// --- the state column is pinned ------------------------------------
	// The ok-green "connected" mark must land in the rightmost column
	// band (≈[660..776] of the card column), not trailing the name.
	minX, maxX, npx := -1, -1, 0
	for y := rows[0].top; y <= rows[len(rows)-1].bottom; y++ {
		for x := 40; x < 776; x++ {
			if s.isNear(x, y, rgbOkNet, 10) {
				if minX < 0 || x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				npx++
			}
		}
	}
	if npx < 30 {
		t.Fatalf("the connected row shows no ok-green mark (px=%d)", npx)
	}
	if minX < 600 || maxX > 776 {
		t.Errorf("mark pixels span x [%d..%d], want pinned to the rightmost column (≈[660..770])", minX, maxX)
	}
}

// TestSettingsBackCellKeepsPinnedWidth: Back occupies an exact
// netBackW-wide cell in the section header on any page — measured as
// the surface run on the button's centerline.
func TestSettingsBackCellKeepsPinnedWidth(t *testing.T) {
	gl := glWindow(t)
	defer gl.Release()
	h := newHarnessNetwork(t)
	h.waitFor("Ready", func(s app.Snapshot) bool { return s.Screen == app.ScreenReady })
	openSettings(t, h)
	h.st.settings.page = tabNetwork // a long-ish title page
	h.render()
	h.render()

	s := shellScreenshot(t, h, gl)

	best := 0
	for y := 20; y < 70; y++ {
		if w := s.longestRun(y, rgbSurface, 520, 300, 8); w > best {
			best = w
		}
	}
	if best < 146 || best > 158 {
		t.Errorf("Back cell surface run = %dpx, want the pinned %dpx (±rounding)", best, int(netBackW))
	}
}
