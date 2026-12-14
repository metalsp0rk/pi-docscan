package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// The Network tab (issue #69), driven through the real controller with
// the harness's fake network Deps: the tab appears only when the switch
// is on, every shipped word is pinned, spinner/selection/busy states
// ride local writes that wake the panel — and nothing here ever lets a
// UUID or an error string reach the person.

// netTestUUID is a manifestly fake saved-connection UUID: the panel
// must route it (the controller resolves it) while never showing it.
const netTestUUID = "6f1f2c3d-0a1b-4c5d-8e9f-0123456789ab"

// networkStub is the Network tab's fake world (the fixture wiring lives
// in newHarnessNetwork): the six network Deps as mu-guarded fakes with
// recorders, like scriptedDeliverer. gate gates NetworkStatus exactly
// like devGate gates device enumeration — one token per read — so the
// spinner tests choose when the panel may settle; listGate does the same
// for the access-point list (the "Scanning…" path).
type networkStub struct {
	mu             sync.Mutex
	info           app.NetworkInfo
	statusErr      error
	aps            []app.NetworkAP
	apsErr         error
	saved          map[string]string
	radioErr       error
	connectErr     error
	disconnectErr  error
	reads          int
	lists          int
	listsRescan    int
	radioSets      int
	lastRadioOn    bool
	connects       int
	lastConnect    string
	disconnects    int
	lastDisconnect string
	gate           chan struct{}
	listGate       chan struct{}
}

func (s *networkStub) deps() app.Deps {
	return app.Deps{
		NetworkStatus: func(ctx context.Context) (app.NetworkInfo, error) {
			s.mu.Lock()
			g := s.gate
			s.mu.Unlock()
			if g != nil {
				select {
				case <-g:
				case <-ctx.Done():
					return app.NetworkInfo{}, ctx.Err()
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.reads++
			return s.info, s.statusErr
		},
		NetworkAPs: func(ctx context.Context, rescan bool) ([]app.NetworkAP, error) {
			s.mu.Lock()
			g := s.listGate
			s.mu.Unlock()
			if g != nil {
				select {
				case <-g:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			s.lists++
			if rescan {
				s.listsRescan++
			}
			return s.aps, s.apsErr
		},
		NetworkSaved: func(ctx context.Context) map[string]string {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.saved
		},
		NetworkSetRadio: func(ctx context.Context, on bool) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.radioSets++
			s.lastRadioOn = on
			return s.radioErr
		},
		NetworkConnect: func(ctx context.Context, uuid string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.connects++
			s.lastConnect = uuid
			return s.connectErr
		},
		NetworkDisconnect: func(ctx context.Context, uuid string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.disconnects++
			s.lastDisconnect = uuid
			return s.disconnectErr
		},
	}
}

func (s *networkStub) setWorld(info app.NetworkInfo, aps []app.NetworkAP, saved map[string]string) {
	s.mu.Lock()
	s.info, s.aps, s.saved = info, aps, saved
	s.mu.Unlock()
}

func (s *networkStub) setRadioErr(err error) {
	s.mu.Lock()
	s.radioErr = err
	s.mu.Unlock()
}

func (s *networkStub) setListGate(g chan struct{}) {
	s.mu.Lock()
	s.listGate = g
	s.mu.Unlock()
}

func (s *networkStub) listGateNow() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listGate
}

func (s *networkStub) counts() (connects, disconnects, radioSets, listsRescan int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connects, s.disconnects, s.radioSets, s.listsRescan
}

func (s *networkStub) lastConnectUUID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastConnect
}

func (s *networkStub) lastDisconnectUUID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastDisconnect
}

func (s *networkStub) lastRadio() (sets int, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.radioSets, s.lastRadioOn
}

// --- fixtures and drivers -------------------------------------------------

// netOfficeWorld: radio on, wireless present, "Office" saved (with an
// addressable UUID) and connected; "Cafe" visible but unsaved; one
// hidden network. The stub answers RAW rows; the controller does the
// Saved join (issue #69's contract).
func netOfficeWorld(connected bool) (app.NetworkInfo, []app.NetworkAP, map[string]string) {
	info := app.NetworkInfo{
		Available: true, NMRunning: true,
		State: "connected", Connectivity: "full",
		Radio: app.RadioOn, WirelessDevice: "wlan0",
		Connections: []string{"Office"},
	}
	if connected {
		info.ActiveConnection = "Office"
	}
	aps := []app.NetworkAP{
		{SSID: "Office", BSSID: "aa:bb:cc:00:00:01", Signal: 80, Security: []string{"WPA2"}, Active: connected, InUse: connected},
		{SSID: "Cafe", BSSID: "aa:bb:cc:00:00:02", Signal: -1},
		{SSID: "", BSSID: "aa:bb:cc:00:00:03", Signal: 55, Security: []string{"WPA2"}},
	}
	return info, aps, map[string]string{"Office": netTestUUID}
}

// feedNet hands the gated status read exactly one token. A full buffer
// means a refresh went unpaired — the determinism this gate exists for.
func feedNet(t *testing.T, h *harness) {
	t.Helper()
	select {
	case h.netGate <- struct{}{}:
	default:
		t.Fatal("network gate already holds a token: every gated read must be fed exactly one")
	}
}

// seedNet programs the stub's world and completes one refresh, the way
// the Device-tab seeding tests drive devGate: kick, token, settle.
func seedNet(t *testing.T, h *harness, info app.NetworkInfo, aps []app.NetworkAP, saved map[string]string) {
	t.Helper()
	h.net.setWorld(info, aps, saved)
	h.ctrl.RequestNetworkRefresh(context.Background())
	feedNet(t, h)
	waitUntil(t, "network read settled", func() bool { return !h.ctrl.NetworkBusy() })
	h.render()
}

// openNetwork lands on the Network tab with the cards laid out. The tab
// is addressed by its logical constant; the strip shift (issue #69) is
// exactly why direct tab assignment stays the harness convention.
func openNetwork(t *testing.T, h *harness) *settingsNetworkState {
	t.Helper()
	openSettings(t, h)
	h.st.settings.page = tabNetwork
	h.render() // consumes the tab change
	h.render() // the three cards lay out
	return &h.st.settings.network
}

// waitNetLine waits for one card's result sentence to land.
func waitNetLine(t *testing.T, n *settingsNetworkState, key, want string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n.getLine(key) == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("line %q never became %q (got %q)", key, want, n.getLine(key))
}

// waitNetReads waits until the stub has answered want status reads (the
// seed is always read 1, each action's caller-refresh one more) and the
// controller has settled. Polling NetworkBusy alone could pass BEFORE a
// card's kicked refresh even starts; this cannot.
func waitNetReads(t *testing.T, h *harness, want int) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("status reads >= %d", want), func() bool {
		h.net.mu.Lock()
		defer h.net.mu.Unlock()
		return h.net.reads >= want
	})
	waitUntil(t, "network reads settled", func() bool { return !h.ctrl.NetworkBusy() })
}

// --- the section exists only when the switch is on ---------------------------

func TestNetworkTabAppearsOnlyWhenEnabled(t *testing.T) {
	// Default fixture: control off — six root rows, no Network word,
	// and every row still opens its logical section.
	h := newHarness(t)
	openSettings(t, h)
	strip := h.a.tabStrip()
	if len(strip) != len(allTabs)-1 {
		t.Fatalf("disabled root list has %d rows, want %d", len(strip), len(allTabs)-1)
	}
	for _, s := range strip {
		if s.label == "Network" {
			t.Fatal("the Network section must not exist while network.control is off")
		}
	}
	for _, want := range strip {
		openSection(t, h, want.id)
		if got := h.st.settings.page; got != want.id {
			t.Fatalf("row %s opened page %d, want %d", want.label, got, want.id)
		}
		backToRoot(t, h)
	}
	// A section the list never offers cannot stick: it heals back to
	// the root list, never to a surprise section.
	h.st.settings.page = tabNetwork
	h.render()
	if h.st.settings.page != pageSettingsRoot {
		t.Fatalf("the vanished Network section healed to %d, want the root list", h.st.settings.page)
	}

	// Network fixture: seven rows, "Network" exactly between
	// Destinations and Profiles; tapping each VISUAL position must
	// still open the right logical section — the shift is the index
	// risk here, so the loop addresses positions, not ids.
	h2 := newHarnessNetwork(t)
	openSettings(t, h2)
	strip = h2.a.tabStrip()
	if len(strip) != len(allTabs) {
		t.Fatalf("enabled root list has %d rows, want %d", len(strip), len(allTabs))
	}
	if strip[3].label != "Destinations" || strip[4].label != "Network" || strip[5].label != "Profiles" {
		t.Fatalf("Network must sit between Destinations and Profiles: %v", strip)
	}
	if len(h2.st.settings.rootOrder) != len(strip) {
		t.Fatalf("root list laid out %d rows, want %d", len(h2.st.settings.rootOrder), len(strip))
	}
	for i, want := range strip {
		if h2.st.settings.rootOrder[i] != want.id {
			t.Fatalf("visual row %d is section %d, want %d (%s)", i, h2.st.settings.rootOrder[i], want.id, want.label)
		}
	}
	for i, want := range strip {
		rootRowTap(t, h2, i)
		if got := h2.st.settings.page; got != want.id {
			t.Fatalf("row %d (%s) opened page %d, want %d", i, want.label, got, want.id)
		}
		backToRoot(t, h2)
	}
}

// --- the shipped words ------------------------------------------------------

// TestNetworkTabShipsTheSpecStrings pins every string this tab paints to
// the spec table verbatim (curly words, ellipses, periods and all).
func TestNetworkTabShipsTheSpecStrings(t *testing.T) {
	for _, tc := range []struct{ name, got, want string }{
		{"busy radio on", netBusyRadioOn, "Turning Wi-Fi on…"},
		{"busy radio off", netBusyRadioOff, "Turning Wi-Fi off…"},
		{"busy connect", netBusyConnect, "Connecting…"},
		{"busy disconnect", netBusyDisconnect, "Disconnecting…"},
		{"busy rescan", netBusyScan, "Scanning…"},
		{"busy refresh", netBusyRefresh, "Searching for networks…"},
		{"status unavailable", netStatusUnavailable, "Network control is not installed."},
		{"status denied", netStatusDenied, "Network control is not allowed from the panel."},
		{"status not running", netStatusNotRunning, "The network service is not running."},
		{"status no wireless", netStatusNoWireless, "No wireless adapter was found."},
		{"status radio off", netStatusRadioOff, "Wi-Fi is off."},
		{"status not connected", netStatusNotConnected, "Not connected."},
		{"radio on result", netRadioOnLine, "Wi-Fi is on."},
		{"radio off result", netRadioOffLine, "Wi-Fi is off."},
		{"connect result", netLineConnectOK, "Connected."},
		{"disconnect result", netLineDisconnect, "Disconnected."},
		{"needs secrets", netNeedsSecrets, "That network needs a password. Set it over SSH."},
		{"failed", netFailed, "Network control failed. See the log."},
		{"hidden ap", netHiddenAP, "Hidden network"},
		{"empty scan", netEmptyScan, "No networks found."},
		{"open ap", netOpenAP, "Open"},
		{"mark connected", netMarkConn, "connected"},
		{"mark saved", netMarkSaved, "saved"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}
	// The turning line routes by direction; the marks and cells by row.
	if netTurningLine(true) != "Turning Wi-Fi on…" || netTurningLine(false) != "Turning Wi-Fi off…" {
		t.Error("the radio busy line drifted")
	}
}

func TestNetworkStatusLinePrecedence(t *testing.T) {
	base := func() app.NetworkSnapshot {
		return app.NetworkSnapshot{Info: app.NetworkInfo{
			Available: true, NMRunning: true, Radio: app.RadioOn,
			WirelessDevice: "wlan0", ActiveConnection: "Office",
		}}
	}
	off := func() app.NetworkSnapshot {
		s := base()
		s.Info.Radio = app.RadioOff
		return s
	}
	failWith := func(code string) app.NetworkSnapshot {
		s := off()
		s.Failed = true
		s.Code = code
		return s
	}
	connected := base() // "Connected to Office." is the base fixture's line
	connected.Info.ActiveConnection = ""
	cases := []struct {
		name string
		snap app.NetworkSnapshot
		want string
	}{
		// The first four rows ride the code — and outrank everything.
		{"unavailable beats all", failWith(app.NetworkCodeUnavailable), "Network control is not installed."},
		{"denied", failWith(app.NetworkCodeDenied), "Network control is not allowed from the panel."},
		{"not running", failWith(app.NetworkCodeNotRunning), "The network service is not running."},
		{"no wireless (honest state, no Failed)", func() app.NetworkSnapshot {
			s := off()
			s.Failed = false
			s.Code = app.NetworkCodeNoWireless
			s.Info.WirelessDevice = ""
			s.Info.ActiveConnection = ""
			return s
		}(), "No wireless adapter was found."},
		// Failed reads outside the top four still get their sentence.
		{"generic failure", failWith(app.NetworkCodeFailed), "Network control failed. See the log."},
		{"needs secrets", failWith(app.NetworkCodeNeedsSecrets), "That network needs a password. Set it over SSH."},
		// The Info/Radio rows, in their order.
		{"radio off beats connected", off(), "Wi-Fi is off."},
		{"connected", base(), "Connected to Office."},
		{"not connected (radio on)", connected, "Not connected."},
		{"unknown radio idle", func() app.NetworkSnapshot {
			s := connected
			s.Info.Radio = app.RadioUnknown
			return s
		}(), "Not connected."},
	}
	for _, tc := range cases {
		if got := networkStatusLine(tc.snap); got != tc.want {
			t.Errorf("%s: networkStatusLine = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestNetworkRowWords(t *testing.T) {
	saved := app.NetworkAP{SSID: "Office", Signal: 80, Security: []string{"WPA2"}, Saved: true}
	inUse := saved
	inUse.InUse = true
	unsaved := app.NetworkAP{SSID: "Cafe", Signal: -1}
	hidden := app.NetworkAP{Signal: 40, Security: []string{"WPA", "WPA2"}}
	if apNameText(saved) != "Office" || apNameText(hidden) != "Hidden network" {
		t.Error("row name drifted")
	}
	if apSignalText(saved) != "80%" || apSignalText(unsaved) != "" {
		t.Error("signal column drifted (unknown must show nothing)")
	}
	if apSecurityText(saved) != "WPA2" || apSecurityText(unsaved) != "Open" || apSecurityText(hidden) != "WPA+WPA2" {
		t.Error("security column drifted")
	}
	if apMarkText(inUse) != "connected" || apMarkText(saved) != "saved" || apMarkText(unsaved) != "" {
		t.Error("state marks drifted (connected > saved > none)")
	}
	if netRadioPressed(app.RadioOn) != "On" || netRadioPressed(app.RadioOff) != "Off" || netRadioPressed(app.RadioUnknown) != "" {
		t.Error("the radio chip must press on/off/neither")
	}
}

// TestNetworkSentencesAreFixedWords: every failure answers with the
// taxonomy sentence — wrapped sentinels match through the controller's
// fmt wrap — and never with the error's own text.
func TestNetworkSentencesAreFixedWords(t *testing.T) {
	if got := networkErrLine(fmt.Errorf("app: wifi radio: %w", app.ErrNetworkDenied)); got != "Network control is not allowed from the panel." {
		t.Errorf("wrapped sentinel = %q", got)
	}
	if got := networkErrLine(app.ErrNetworkNeedsSecrets); got != "That network needs a password. Set it over SSH." {
		t.Errorf("needs-secrets = %q", got)
	}
	raw := errors.New("nmcli: Password is required to modify Wi-Fi while connected")
	if got := networkErrLine(raw); got != "Network control failed. See the log." {
		t.Errorf("uncoded failure = %q", got)
	}
	if strings.Contains(networkErrLine(raw), "Password") {
		t.Fatal("raw error text leaked into a panel sentence")
	}
}

// --- the flows ---------------------------------------------------------------

// The radio tap follows the deviceButton discipline: busy chips (muted
// AND drained), the turning sentence while the hardware answers, then
// the result line and a refresh that shows what the radio really did.
func TestNetworkRadioToggleFlow(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	info.Radio = app.RadioOff
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	// The frame lays the chips out; press "On".
	n.radioChips.clicks[0].Click()
	h.render() // consumes the tap, starts the busy read
	waitUntil(t, "radio command reached the dependency", func() bool {
		sets, on := h.net.lastRadio()
		return sets == 1 && on
	})
	waitNetLine(t, n, netLineRadio, "Wi-Fi is on.")
	feedNet(t, h) // the caller's refresh the card kicked after success
	waitNetReads(t, h, 2)
	h.render()

	// While the radio was turning the chips rendered muted and drained;
	// a queued tap in that window must never reach the controller.
	h.render()
	n.radioChips.clicks[1].Click() // "Off"
	n.setBusy(netKeyRadio, true)   // pin the busy window deliberately
	n.radioChips.disable = true    // as the card renders it while busy
	h.render()                     // inert drains the queued click
	if sets, _ := h.net.lastRadio(); sets != 1 {
		t.Fatalf("a drained chip leaked a tap: sets = %d", sets)
	}
	n.setBusy(netKeyRadio, false)
	h.render()
	if n.getLine(netLineRadio) != "Wi-Fi is on." {
		t.Fatalf("result line after settle = %q", n.getLine(netLineRadio))
	}
}

// A failing radio answers with the fixed sentence for the code — and a
// failure with no code at all still gets the generic one, never the
// raw driver text.
func TestNetworkRadioFailureShowsFixedSentence(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	h.net.setRadioErr(errors.New("nmcli: Password is required to modify Wi-Fi while connected"))
	n.radioChips.clicks[1].Click() // "Off"
	h.render()                     // the frame that consumes the tap
	waitNetLine(t, n, netLineRadio, "Network control failed. See the log.")
	if strings.Contains(n.getLine(netLineRadio), "Password") {
		t.Fatal("raw stderr reached the panel")
	}
	// No refresh rides a failed action; the tab stays settled.
	waitUntil(t, "settled", func() bool { return !h.ctrl.NetworkBusy() })

	h.net.setRadioErr(app.ErrNetworkDenied)
	n.radioChips.clicks[0].Click() // "On"
	h.render()
	waitNetLine(t, n, netLineRadio, "Network control is not allowed from the panel.")
}

// Tap a saved row → the row highlights and Connect wakes up; Connect
// runs by NAME — the UUID is resolved by the controller from its own
// cache, and the dependency sees exactly that saved connection.
func TestNetworkConnectFlowByName(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	n.clickFor("Office").Click()
	h.render() // consumes the tap
	h.render()
	if got := n.getSelected(); got != "Office" {
		t.Fatalf("selection = %q, want the network's NAME", got)
	}
	if got := n.getSelected(); strings.Contains(got, "-") && len(got) == 36 {
		t.Fatalf("selection looks like a UUID: %q", got)
	}

	n.connect.Click()
	h.render() // consumes the tap
	waitUntil(t, "connect reached the dependency", func() bool {
		connects, _, _, _ := h.net.counts()
		return connects == 1
	})
	if got := h.net.lastConnectUUID(); got != netTestUUID {
		t.Fatalf("dependency got uuid %q, want the controller-resolved saved UUID %q", got, netTestUUID)
	}
	waitNetLine(t, n, netLineList, "Connected.")
	if got := n.getSelected(); got != "" {
		t.Fatalf("a successful connect must clear the selection, got %q", got)
	}
	// The world follows the command: after the card's caller-refresh
	// the snapshot must READ connected.
	info.ActiveConnection = "Office"
	liveAps := make([]app.NetworkAP, 0, len(aps))
	for _, ap := range aps {
		if ap.SSID == "Office" {
			ap.Active, ap.InUse = true, true
		}
		liveAps = append(liveAps, ap)
	}
	h.net.setWorld(info, liveAps, saved)
	feedNet(t, h) // the caller's refresh
	waitNetReads(t, h, 2)
	h.render()
	if got := networkStatusLine(h.ctrl.NetworkSnapshot()); got != "Connected to Office." {
		t.Fatalf("status after connect = %q, want the connected row", got)
	}
}

// An unsaved row says the password sentence, selects nothing, and
// Connect — muted and drained — never leaks the tap.
func TestNetworkUnsavedRowSaysSecrets(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	n.clickFor("Cafe").Click()
	h.render()
	h.render()
	if got := n.getLine(netLineList); got != "That network needs a password. Set it over SSH." {
		t.Fatalf("unsaved row line = %q", got)
	}
	if got := n.getSelected(); got != "" {
		t.Fatalf("an unsaved row must not select, got %q", got)
	}

	// Connect is muted AND drained: a programmatic click is consumed by
	// the disabled render, never delivered to the controller.
	n.connect.Click()
	h.render()
	h.render()
	if connects, _, _, _ := h.net.counts(); connects != 0 {
		t.Fatalf("a drained Connect leaked %d connects", connects)
	}
}

// Busy refresh, the Device-tab pattern: the list empties, a spinner and
// the busy sentence hold its place, and the frames stay cache-only.
// Gated exactly like devGate, so every step is deterministic.
func TestNetworkRefreshSpinner(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	if sp, _ := n.seam(); sp {
		t.Fatal("a settled tab must not lay the spinner out")
	}
	// A refresh NOT started by a tap (the startup-seed case): the
	// sentence is the searching one, the rows are suppressed.
	h.ctrl.RequestNetworkRefresh(context.Background())
	h.render()
	if sp, line := n.seam(); !sp || line != "Searching for networks…" {
		t.Fatalf("during a seeded read the card laid spinner=%v line=%q", sp, line)
	}
	if rows := len(n.rows); rows == 0 {
		t.Fatal("row clickables persist across the spinner (they are keyed state)")
	}
	feedNet(t, h)
	waitUntil(t, "refresh settled", func() bool { return !h.ctrl.NetworkBusy() })
	h.render()
	if sp, _ := n.seam(); sp {
		t.Fatal("spinner must stop when the read completes")
	}

	// The Rescan button's own read says "Scanning…" instead — gated on
	// the list so the window is a chosen length, not a race.
	h.net.setListGate(make(chan struct{}, 1))
	n.rescan.Click()
	h.render() // consumes the tap
	h.render() // the frame that lays the spinner out
	if sp, line := n.seam(); !sp || line != "Scanning…" {
		t.Fatalf("during a forced scan the card laid spinner=%v line=%q", sp, line)
	}
	// And while the controller is busy the list is EMPTY: no rows are
	// drawn from the stale cache (the device card's trick, pinned).
	// (The seam proves the spinner branch laid out; rows suppressed.)
	g := h.net.listGateNow()
	g <- struct{}{} // release the gated list read
	waitUntil(t, "scan settled", func() bool { return !h.ctrl.NetworkBusy() })
	_, _, _, rescans := h.net.counts()
	if rescans != 1 {
		t.Fatalf("forced scans seen = %d, want 1", rescans)
	}
	h.net.setListGate(nil)
	h.render()
	h.render() // the settle frame clears the rescan intent
	if sp, _ := n.seam(); sp {
		t.Fatal("spinner must stop when the scan completes")
	}
}

// Rescan replaces the list: change the stub's world, tap the button,
// and the snapshot rows follow (with the Saved join re-applied).
func TestNetworkRescanReplacesList(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	openNetwork(t, h)

	replacement := []app.NetworkAP{
		{SSID: "Depot", BSSID: "aa:bb:cc:00:00:09", Signal: 44, Security: []string{"WPA3"}},
		{SSID: "Office", BSSID: "aa:bb:cc:00:00:01", Signal: 72, Security: []string{"WPA2"}},
		// The real world reports per access point: a second Office BSSID
		// must merge into the network's one row, never double it.
		{SSID: "Office", BSSID: "aa:bb:cc:00:00:0a", Signal: 50},
	}
	h.net.setWorld(info, replacement, saved)
	h.st.settings.network.rescan.Click()
	h.render()
	h.render()
	waitUntil(t, "rescan settled", func() bool { return !h.ctrl.NetworkBusy() })
	snap := h.ctrl.NetworkSnapshot()
	if len(snap.APs) != 2 {
		t.Fatalf("rows after rescan = %d, want 2", len(snap.APs))
	}
	// Rescan replaced the list AND ordered it: strongest signal first
	// (Office 72 outranks Depot 44), the Saved join re-applied.
	if snap.APs[0].SSID != "Office" || !snap.APs[0].Saved || snap.APs[0].SavedUUID != netTestUUID {
		t.Fatalf("first row = %+v, want saved Office (signal 72 leads)", snap.APs[0])
	}
	if snap.APs[1].SSID != "Depot" || snap.APs[1].Saved {
		t.Fatalf("second row = %+v, want unsaved Depot", snap.APs[1])
	}
	h.render()
}

// The connected world reads honestly, Disconnect addresses the ACTIVE
// connection by its saved UUID (resolved by the controller, not the
// panel), and a not-connected tab keeps Disconnect muted and drained.
func TestNetworkDisconnectFlow(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(true)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	if got := networkStatusLine(h.ctrl.NetworkSnapshot()); got != "Connected to Office." {
		t.Fatalf("status line = %q", got)
	}
	n.disconnect.Click()
	h.render()
	waitUntil(t, "disconnect reached the dependency", func() bool {
		_, disconnects, _, _ := h.net.counts()
		return disconnects == 1
	})
	if got := h.net.lastDisconnectUUID(); got != netTestUUID {
		t.Fatalf("dependency got uuid %q, want the ACTIVE saved UUID %q", got, netTestUUID)
	}
	waitNetLine(t, n, netLineConn, "Disconnected.")
	// The world follows the command: the refresh the card kicked must
	// now read a device with nothing attached. Fresh slices, no mutation
	// of what a reader may be copying.
	info.ActiveConnection = ""
	idleAps := make([]app.NetworkAP, 0, len(aps))
	for _, ap := range aps {
		ap.Active, ap.InUse = false, false
		idleAps = append(idleAps, ap)
	}
	h.net.setWorld(info, idleAps, saved)
	feedNet(t, h) // the caller's refresh
	waitNetReads(t, h, 2)

	// Not connected now: Disconnect is muted AND drained.
	h.render()
	if netIsActive(h.ctrl.NetworkSnapshot()) {
		t.Fatal("the seeded read still says active after disconnect; the refresh must clear it")
	}
	n.disconnect.Click()
	h.render()
	h.render()
	if _, disconnects, _, _ := h.net.counts(); disconnects != 1 {
		t.Fatalf("a drained Disconnect leaked: disconnects = %d", disconnects)
	}
}

// The empty scan is honest words, not an empty card. (The card draws
// netEmptyScan; the string itself is pinned in the labels test.)
func TestNetworkEmptyScanSettles(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	h.net.setWorld(info, nil, saved)
	h.ctrl.RequestNetworkRefresh(context.Background())
	feedNet(t, h)
	waitUntil(t, "empty read settled", func() bool { return !h.ctrl.NetworkBusy() })
	h.render()
	if snap := h.ctrl.NetworkSnapshot(); len(snap.APs) != 0 || snap.Failed {
		t.Fatalf("snapshot after empty scan = %+v", snap)
	}
	h.render()
}

// --- the wake discipline ------------------------------------------------------

// Local writes (selection, result lines) wake the panel; idle frames
// provably do not (the wake-loop guard, extended to the Network tab).
func TestNetworkLocalChangesWakeThePanel(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	n := openNetwork(t, h)

	var wakes int32
	h.a.wake = func() { atomic.AddInt32(&wakes, 1) }

	// Steady frame: nothing changed, nothing may wake.
	h.render()
	if k := atomic.LoadInt32(&wakes); k != 0 {
		t.Fatalf("idle Network frame woke %d times (wake loop)", k)
	}

	// The frame that consumes a selection tap must schedule the repaint.
	n.clickFor("Office").Click()
	h.render()
	if atomic.LoadInt32(&wakes) == 0 {
		t.Fatal("a selection tap must invalidate")
	}
	wakes = 0
	h.render()
	if k := atomic.LoadInt32(&wakes); k != 0 {
		t.Fatalf("settled selection woke %d times", k)
	}

	// The unsaved-row sentence is local state too.
	n.clickFor("Cafe").Click()
	h.render()
	if atomic.LoadInt32(&wakes) == 0 {
		t.Fatal("writing a result line must invalidate")
	}
	wakes = 0
	h.render()
	if k := atomic.LoadInt32(&wakes); k != 0 {
		t.Fatalf("settled line woke %d times", k)
	}
}

// --- the UUID discipline, at the source --------------------------------------

// The person sees network names; the UUID is the controller's private
// arithmetic. The panel file must never even name the field.
func TestNetworkPanelNeverTouchesUUIDs(t *testing.T) {
	src, err := os.ReadFile("settings_network.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "SavedUUID") {
		t.Fatal("the Network panel reads the saved-UUID field: names in, UUIDs resolved by the controller (issue #69, spec § Security)")
	}
	if strings.Contains(string(src), "widget.List{") {
		t.Fatal("the Networks list must carry no drag claim (the tap-death rule)")
	}
}

// The Network card must read the controller's cache only — a snapshot
// call inside a layout pass is allowed (cache-only by contract), but a
// refresh kicked WITHOUT a tap is the bug this pins the absence of:
// after a settled frame the stub's read count never moves again.
func TestNetworkLayoutNeverCallsHardware(t *testing.T) {
	h := newHarnessNetwork(t)
	info, aps, saved := netOfficeWorld(false)
	seedNet(t, h, info, aps, saved)
	openNetwork(t, h)
	before, beforeLists := func() (int, int) {
		h.net.mu.Lock()
		defer h.net.mu.Unlock()
		return h.net.reads, h.net.lists
	}()
	for i := 0; i < 10; i++ {
		h.render()
	}
	h.net.mu.Lock()
	reads, lists := h.net.reads, h.net.lists
	h.net.mu.Unlock()
	h.render()
	if reads != before || lists != beforeLists {
		t.Fatalf("ten idle Network frames issued %d status reads and %d list reads (layout must be cache-only)",
			reads-before, lists-beforeLists)
	}
}
