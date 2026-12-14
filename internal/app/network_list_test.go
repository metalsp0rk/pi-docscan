package app

import (
	"context"
	"testing"
)

// One SSID with several access points (multi-band, mesh nodes) is what
// `nmcli dev wifi list` reports per BSSID; the person sees networks,
// not radios (owner walk of the running panel, 2026-12-14: "sanctuary"
// four times). These pin the merge: one row per SSID, the strongest
// signal represents it, the connection marks hoist from ALL BSSIDs of
// the network onto the representative, hidden rows stay keyed per MAC,
// and the list orders strongest first with unknowns last.

func TestJoinSavedMergesAccessPointsIntoNetworks(t *testing.T) {
	raw := []NetworkAP{
		{SSID: "sanctuary", BSSID: "aa:01", Signal: 42, Security: []string{"WPA2"}},
		{SSID: "", BSSID: "aa:02", Signal: 90}, // hidden: keyed by MAC
		{SSID: "sanctuary", BSSID: "aa:03", Signal: 77, Security: []string{"WPA2"}, Active: true, InUse: true},
		{SSID: "Vault", BSSID: "aa:04", Signal: -1, Security: []string{"WPA3"}},
		{SSID: "sanctuary", BSSID: "aa:05", Signal: -1},
		{SSID: "Café", BSSID: "aa:06", Signal: 40},
		{SSID: "", BSSID: "aa:02", Signal: 60}, // a duplicate MAC row merges too
	}
	got := joinSaved(map[string]string{"sanctuary": cafeUUID}, raw)

	want := []struct {
		ssid      string
		bssid     string
		signal    int
		active    bool
		inUse     bool
		saved     bool
		uuid      string
		securityN int
	}{
		{"", "aa:02", 90, false, false, false, "", 0},             // hidden rows never join, never merge by name
		{"sanctuary", "aa:03", 77, true, true, true, cafeUUID, 1}, // strongest represents; marks hoist
		{"Café", "aa:06", 40, false, false, false, "", 0},
		{"Vault", "aa:04", -1, false, false, false, "", 1}, // unknown signal sorts last
	}
	if len(got) != len(want) {
		t.Fatalf("rows = %d %+v, want %d", len(got), got, len(want))
	}
	for i, w := range want {
		ap := got[i]
		if ap.SSID != w.ssid || ap.BSSID != w.bssid || ap.Signal != w.signal {
			t.Errorf("row %d = %q/%q/%d, want %q/%q/%d", i, ap.SSID, ap.BSSID, ap.Signal, w.ssid, w.bssid, w.signal)
		}
		if ap.Active != w.active || ap.InUse != w.inUse {
			t.Errorf("row %d %q: Active=%v InUse=%v, want %v/%v (marks hoist from every BSSID)",
				i, ap.SSID, ap.Active, ap.InUse, w.active, w.inUse)
		}
		if ap.Saved != w.saved || ap.SavedUUID != w.uuid {
			t.Errorf("row %d %q: Saved=%v UUID=%q, want %v/%q", i, ap.SSID, ap.Saved, ap.SavedUUID, w.saved, w.uuid)
		}
		if len(ap.Security) != w.securityN {
			t.Errorf("row %d %q: Security = %v, want %d entries (the representative's own)", i, ap.SSID, ap.Security, w.securityN)
		}
	}
}

func TestJoinSavedOrdersStably(t *testing.T) {
	// Ties keep input order; a known -1 never represents over a known
	// reading; the representative is the first strongest, not a later
	// equal one.
	raw := []NetworkAP{
		{SSID: "B", BSSID: "bb:01", Signal: 50},
		{SSID: "A", BSSID: "aa:01", Signal: 50},
		{SSID: "B", BSSID: "bb:02", Signal: 50}, // equal: the first stays the representative
		{SSID: "C", BSSID: "cc:01", Signal: -1},
		{SSID: "A", BSSID: "aa:02", Signal: 50},
	}
	got := joinSaved(nil, raw)
	order := ""
	for _, ap := range got {
		order += ap.SSID + "/" + ap.BSSID + " "
	}
	if want := "B/bb:01 A/aa:01 C/cc:01 "; order != want {
		t.Errorf("order = %q, want %q", order, want)
	}
}

// The merged list is what the panel caches for BOTH reads: a rescan that
// returns the per-BSSID flood lands as one row per network.
func TestRequestWifiScanMergesDuplicateSSIDs(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(), aps: []NetworkAP{
		{SSID: "sanctuary", BSSID: "aa:01", Signal: 30},
		{SSID: "sanctuary", BSSID: "aa:02", Signal: 85, Active: true, InUse: true},
		{SSID: "Café", BSSID: "aa:03", Signal: 60},
	}, uuids: map[string]string{"Café": cafeUUID, "sanctuary": "9e9e9e9e-1111-2222-3333-444444444444"}}
	f.wire(c)

	c.RequestWifiScan(context.Background())
	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if len(snap.APs) != 2 {
		t.Fatalf("rows = %d %+v, want one per network", len(snap.APs), snap.APs)
	}
	san := snap.APs[0]
	if san.SSID != "sanctuary" || san.BSSID != "aa:02" || san.Signal != 85 {
		t.Errorf("representative = %+v, want the strongest (aa:02/85)", san)
	}
	if !san.Active || !san.InUse {
		t.Errorf("merged row lost the connection marks: %+v", san)
	}
	if !san.Saved || san.SavedUUID == "" {
		t.Errorf("merged row lost its saved identity: %+v", san)
	}
}
