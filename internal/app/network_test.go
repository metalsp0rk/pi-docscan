package app

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The Network tab layer (issue #69): plain data, a cache layout may read
// every frame, and synchronous actions — all driven through Deps closures
// the way devices_test.go drives the Device tab.

// networkOnYAML switches the Network tab on for a views controller.
const networkOnYAML = "network:\n  control: true\n  sudo: true\n"

// cafeUUID is the saved "Café" connection's identifier in every fixture.
const cafeUUID = "11111111-2222-3333-4444-555555555555"

// armNetworkNotify installs a wake hook that pings the returned channel
// on every controller notification, so a test can wait for an async read
// to settle without sleeping.
func armNetworkNotify(c *Controller) <-chan struct{} {
	wakes := make(chan struct{}, 16)
	c.SetNotify(func() {
		select {
		case wakes <- struct{}{}:
		default:
		}
	})
	return wakes
}

// waitNetwork settles an async network read. The controller's own wake
// calls are the clock; the deadline exists only so a controller that
// never finishes fails the test instead of hanging it.
func waitNetwork(t *testing.T, c *Controller, wakes <-chan struct{}) {
	t.Helper()
	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	for c.NetworkBusy() {
		select {
		case <-wakes:
		case <-deadline.C:
			t.Fatal("network read never settled")
		}
	}
}

// networkFixture is the dep set the tests hand the controller: a composed
// status, a RAW access-point list (its Saved fields are deliberately junk
// — the controller owns them), and the saved-connection UUIDs.
type networkFixture struct {
	info    NetworkInfo
	infoErr error
	aps     []NetworkAP
	apsErr  error
	uuids   map[string]string

	statusRuns int32
	listRuns   int32
	rescanYes  int32
	rescanNo   int32
	release    chan struct{} // when non-nil, every read blocks until closed
}

// wire installs the fixture as c's network dependencies.
func (f *networkFixture) wire(c *Controller) {
	c.deps.NetworkStatus = func(context.Context) (NetworkInfo, error) {
		atomic.AddInt32(&f.statusRuns, 1)
		f.block()
		return f.info, f.infoErr
	}
	c.deps.NetworkAPs = func(_ context.Context, rescan bool) ([]NetworkAP, error) {
		atomic.AddInt32(&f.listRuns, 1)
		if rescan {
			atomic.AddInt32(&f.rescanYes, 1)
		} else {
			atomic.AddInt32(&f.rescanNo, 1)
		}
		f.block()
		return f.aps, f.apsErr
	}
	c.deps.NetworkSaved = func(context.Context) map[string]string {
		f.block()
		return f.uuids
	}
}

func (f *networkFixture) block() {
	if f.release != nil {
		<-f.release
	}
}

// newNetworkController builds a controller with the Network tab on. The
// network deps stay unwired; each test installs what it needs.
func newNetworkController(t *testing.T) *Controller {
	t.Helper()
	return newViewController(t, networkOnYAML+twoProfilesYAML)
}

// loadNetwork runs one refresh over this status, list, and saved table,
// so an action test has a real cache to resolve names against.
func loadNetwork(t *testing.T, c *Controller, info NetworkInfo, aps []NetworkAP, uuids map[string]string) {
	t.Helper()
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: info, aps: aps, uuids: uuids}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)
}

// joinedAPs is the list fixture the join tests share: one access point a
// saved connection answers, one nothing saves, and one hidden row that
// must never look joinable.
func joinedAPs() []NetworkAP {
	return []NetworkAP{
		{SSID: "Café", BSSID: "aa:bb:cc:00:00:01", Signal: 74, Security: []string{"WPA2"},
			Saved: true, SavedUUID: "junk the controller must replace"},
		{SSID: "Elsewhere", BSSID: "aa:bb:cc:00:00:02", Signal: -1},
		{SSID: "", BSSID: "aa:bb:cc:00:00:03", Signal: 40, Saved: true, SavedUUID: "junk"},
	}
}

// cafeInfo is a healthy wireless reading with "Café" attached.
func cafeInfo() NetworkInfo {
	return NetworkInfo{
		Available: true, NMRunning: true, State: "connected", Connectivity: "full",
		Radio: RadioOn, WirelessDevice: "wlan0", ActiveConnection: "Café",
		Connections: []string{"Café", "Vault"},
	}
}

// actionRecorder captures what the synchronous actions passed down. Every
// action runs on the caller's goroutine, so recording needs no lock.
type actionRecorder struct {
	radio        []bool
	connected    []string
	disconnects  []string
	disconnected int
}

func (a *actionRecorder) wire(c *Controller, err error) {
	c.deps.NetworkSetRadio = func(_ context.Context, on bool) error {
		a.radio = append(a.radio, on)
		return err
	}
	c.deps.NetworkConnect = func(_ context.Context, uuid string) error {
		a.connected = append(a.connected, uuid)
		return err
	}
	c.deps.NetworkDisconnect = func(_ context.Context, uuid string) error {
		a.disconnects = append(a.disconnects, uuid)
		a.disconnected++
		return err
	}
}

func TestNetworkEnabledFollowsConfig(t *testing.T) {
	off := newViewController(t, twoProfilesYAML)
	on := newNetworkController(t)

	if off.Enabled() {
		t.Error("Enabled = true with network.control unset; the tab must stay off")
	}
	if !on.Enabled() {
		t.Error("Enabled = false with network.control: true")
	}
}

// Nothing wired, nothing claimed: every entry point stays safe.
func TestNetworkUnwiredIsNilSafe(t *testing.T) {
	c := newNetworkController(t)
	ctx := context.Background()

	c.RequestNetworkRefresh(ctx)
	c.RequestWifiScan(ctx)

	if c.NetworkBusy() {
		t.Fatal("unwired reads must not mark the tab busy")
	}
	if snap := c.NetworkSnapshot(); snap.Failed || snap.Code != "" || len(snap.APs) != 0 {
		t.Fatalf("an empty cache must read empty: %+v", snap)
	}
	actions := map[string]error{
		"SetWifiRadio":   c.SetWifiRadio(ctx, true),
		"ConnectNetwork": c.ConnectNetwork(ctx, "Café"),
		"Disconnect":     c.DisconnectNetwork(ctx),
	}
	for name, err := range actions {
		if !errors.Is(err, errNetworkNotWired) {
			t.Errorf("%s: err = %v, want the not-wired refusal", name, err)
		}
	}
}

// A disabled switch outranks every other answer, wired or not.
func TestNetworkActionsRefuseWhenDisabled(t *testing.T) {
	c := newViewController(t, twoProfilesYAML)
	rec := &actionRecorder{}
	rec.wire(c, nil)
	ctx := context.Background()

	errs := map[string]error{
		"SetWifiRadio":   c.SetWifiRadio(ctx, false),
		"ConnectNetwork": c.ConnectNetwork(ctx, "Café"),
		"Disconnect":     c.DisconnectNetwork(ctx),
	}
	for name, err := range errs {
		if !errors.Is(err, errNetworkDisabled) {
			t.Errorf("%s: err = %v, want the disabled refusal", name, err)
		}
	}
	if len(rec.radio) != 0 || len(rec.connected) != 0 || rec.disconnected != 0 {
		t.Errorf("a disabled tab still acted: %+v", rec)
	}
}

func TestRequestNetworkRefreshIsAsyncAndCollapses(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{
		info:    NetworkInfo{Available: true, NMRunning: true, Radio: RadioOn, WirelessDevice: "wlan0"},
		release: make(chan struct{}),
	}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	if !c.NetworkBusy() {
		t.Fatal("a refresh must mark the tab busy synchronously")
	}
	c.RequestNetworkRefresh(context.Background()) // ignored mid-read
	if !c.NetworkBusy() {
		t.Fatal("a second request must not cancel the running read")
	}

	close(f.release)
	waitNetwork(t, c, wakes)

	if got := atomic.LoadInt32(&f.statusRuns); got != 1 {
		t.Fatalf("status calls = %d, want 1: concurrent refreshes collapse to one", got)
	}
	if snap := c.NetworkSnapshot(); snap.Failed || snap.Code != "" {
		t.Errorf("a clean read carries no failure: %+v", snap)
	}
}

// The join the list depends on: saved by connection NAME == SSID with the
// UUID the wiring supplied, and the dependency's own Saved fields
// replaced rather than trusted.
func TestRequestNetworkRefreshJoinsSavedConnections(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(), aps: joinedAPs(),
		uuids: map[string]string{"Café": cafeUUID}}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if len(snap.APs) != 3 {
		t.Fatalf("APs = %+v, want the whole list", snap.APs)
	}
	// One row per network, strongest signal first: the hidden row at
	// 40 outranks "Elsewhere" with an unknown (-1) reading.
	tests := []struct {
		ssid      string
		wantSaved bool
		wantUUID  string
	}{
		{"Café", true, cafeUUID},
		{"", false, ""}, // a hidden row answers no saved name
		{"Elsewhere", false, ""},
	}
	for i, tc := range tests {
		ap := snap.APs[i]
		if ap.SSID != tc.ssid {
			t.Fatalf("AP %d = %q, want %q", i, ap.SSID, tc.ssid)
		}
		if ap.Saved != tc.wantSaved || ap.SavedUUID != tc.wantUUID {
			t.Errorf("AP %d %q: Saved=%v SavedUUID=%q, want Saved=%v SavedUUID=%q",
				i, ap.SSID, ap.Saved, ap.SavedUUID, tc.wantSaved, tc.wantUUID)
		}
	}
	if got := atomic.LoadInt32(&f.rescanNo); got != 1 {
		t.Errorf("rescan=false calls = %d, want 1: a refresh serves NM's cached list", got)
	}
	if got := atomic.LoadInt32(&f.rescanYes); got != 0 {
		t.Errorf("rescan=true calls = %d, want 0", got)
	}
	if snap.Info.WirelessDevice != "wlan0" || !snap.Info.NMRunning {
		t.Errorf("composed info lost: %+v", snap.Info)
	}
}

// A status failure keeps the partial reading the probe managed, records
// the code, and does not go on asking a tool that just refused.
func TestRequestNetworkRefreshKeepsPartialInfo(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{
		info:    NetworkInfo{Available: true, NMRunning: false, Radio: RadioUnknown},
		infoErr: ErrNetworkNotRunning,
		aps:     joinedAPs(),
	}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if !snap.Failed || snap.Code != NetworkCodeNotRunning {
		t.Errorf("Failed=%v Code=%q, want the not-running code", snap.Failed, snap.Code)
	}
	if !snap.Info.Available || snap.Info.NMRunning {
		t.Errorf("the partial reading must survive: %+v", snap.Info)
	}
	if len(snap.APs) != 0 {
		t.Errorf("APs = %+v, want none after the status gate refused", snap.APs)
	}
	if got := atomic.LoadInt32(&f.listRuns); got != 0 {
		t.Errorf("list calls = %d, want 0 behind a failed status", got)
	}
	if c.NetworkBusy() {
		t.Error("a failed read must clear the busy flag")
	}
}

func TestRequestNetworkRefreshRecordsListFailure(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(), apsErr: ErrNetworkDenied}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if !snap.Failed || snap.Code != NetworkCodeDenied {
		t.Errorf("Failed=%v Code=%q, want the denied code", snap.Failed, snap.Code)
	}
	if snap.Info.ActiveConnection != "Café" {
		t.Errorf("the good half of the read must stand: %+v", snap.Info)
	}
	if len(snap.APs) != 0 {
		t.Errorf("APs = %+v, want none when the list failed", snap.APs)
	}
}

// A failure no one classified still lands in the generic bucket: the panel
// has a sentence for every code, never for "unknown".
func TestRequestNetworkRefreshUnclassifiedFailureIsGeneric(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(), apsErr: errors.New("nmcli said something new")}
	f.wire(c)

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)

	if code := c.NetworkSnapshot().Code; code != NetworkCodeFailed {
		t.Errorf("Code = %q, want %q", code, NetworkCodeFailed)
	}
}

// The tab's "Re-scan" forces the radio, replaces only the list, and keeps
// the info half.
func TestRequestWifiScanForcesRescanAndKeepsInfo(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(),
		aps:   []NetworkAP{{SSID: "Café", Signal: 80}, {SSID: "Newhotspot", Signal: 60}},
		uuids: map[string]string{"Café": cafeUUID}}
	f.wire(c)

	c.RequestWifiScan(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if got := atomic.LoadInt32(&f.rescanYes); got != 1 {
		t.Errorf("rescan=true calls = %d, want 1", got)
	}
	if got := atomic.LoadInt32(&f.statusRuns); got != 0 {
		t.Errorf("status calls = %d, want 0: a rescan reads the list only", got)
	}
	if len(snap.APs) != 2 || snap.APs[0].SavedUUID != cafeUUID || snap.APs[1].Saved {
		t.Errorf("scanned list = %+v", snap.APs)
	}
	if snap.Info.ActiveConnection != "Café" || snap.Failed {
		t.Errorf("info half must stand: %+v failed=%v", snap.Info, snap.Failed)
	}
}

func TestRequestWifiScanFailureCodesTheList(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	wakes := armNetworkNotify(c)
	f := &networkFixture{apsErr: ErrNetworkNeedsSecrets}
	f.wire(c)

	c.RequestWifiScan(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()

	if !snap.Failed || snap.Code != NetworkCodeNeedsSecrets {
		t.Errorf("Failed=%v Code=%q, want the scan's own code", snap.Failed, snap.Code)
	}
	if len(snap.APs) != 0 {
		t.Errorf("APs = %+v, want the failed list dropped", snap.APs)
	}
	if snap.Info.WirelessDevice != "wlan0" {
		t.Errorf("info must survive a list failure: %+v", snap.Info)
	}
}

// Layout reads every frame: the snapshot must never reach a dependency.
func TestNetworkSnapshotNeverTouchesDeps(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	f := &networkFixture{info: cafeInfo(), aps: joinedAPs()}
	f.wire(c)

	for i := 0; i < 50; i++ {
		_ = c.NetworkSnapshot()
		_ = c.NetworkBusy()
	}

	if got := atomic.LoadInt32(&f.statusRuns) + atomic.LoadInt32(&f.listRuns); got != 0 {
		t.Fatalf("snapshot read ran %d dependency calls: layout must read the cache only", got)
	}
}

// Working software is not a failure: no wireless adapter is its own
// honest code.
func TestNetworkSnapshotNoWirelessCode(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, NetworkInfo{Available: true, NMRunning: true, Radio: RadioUnknown}, nil, nil)

	if code := c.NetworkSnapshot().Code; code != NetworkCodeNoWireless {
		t.Fatalf("Code = %q, want %q", code, NetworkCodeNoWireless)
	}
	if c.NetworkSnapshot().Failed {
		t.Error("a box with no Wi-Fi is a state, not a failed read")
	}

	c2 := newNetworkController(t)
	loadNetwork(t, c2, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})

	if code := c2.NetworkSnapshot().Code; code != "" {
		t.Errorf("Code = %q with a wireless device present, want empty", code)
	}
}

// Nothing before the first refresh counts as a known network.
func TestNetworkSnapshotStaysQuietBeforeFirstRead(t *testing.T) {
	c := newNetworkController(t)

	if snap := c.NetworkSnapshot(); snap.Code != "" || snap.Failed {
		t.Errorf("an untouched cache must carry no verdict: %+v", snap)
	}
}

// The caller owns what it renders; mutating a snapshot must not reach the
// cache.
func TestNetworkSnapshotCopiesTheCache(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})

	snap := c.NetworkSnapshot()
	snap.APs[0].Security[0] = "OPEN"
	snap.APs = append(snap.APs, NetworkAP{SSID: "Ghost"})
	snap.Info.Connections[0] = "Rewritten"

	again := c.NetworkSnapshot()
	if again.APs[0].Security[0] != "WPA2" {
		t.Errorf("cached security list mutated: %v", again.APs[0].Security)
	}
	if len(again.APs) != 3 {
		t.Errorf("cache grew to %d rows", len(again.APs))
	}
	if again.Info.Connections[0] != "Café" {
		t.Errorf("cached connections mutated: %v", again.Info.Connections)
	}
}

func TestSetWifiRadioPassesThrough(t *testing.T) {
	c := newNetworkController(t)
	rec := &actionRecorder{}
	rec.wire(c, nil)

	for _, on := range []bool{true, false} {
		if err := c.SetWifiRadio(context.Background(), on); err != nil {
			t.Fatalf("SetWifiRadio(%v): %v", on, err)
		}
	}

	if len(rec.radio) != 2 || !rec.radio[0] || rec.radio[1] {
		t.Fatalf("radio calls = %v, want [true false]", rec.radio)
	}
}

// An action's failure keeps its taxonomy: the UI matches the sentinel and
// reads the code, and the wrapped label says which tap failed.
func TestSetWifiRadioKeepsTheTaxonomy(t *testing.T) {
	c := newNetworkController(t)
	rec := &actionRecorder{}
	rec.wire(c, ErrNetworkDenied)

	err := c.SetWifiRadio(context.Background(), false)

	if !errors.Is(err, ErrNetworkDenied) {
		t.Fatalf("err = %v, want it to wrap the denied sentinel", err)
	}
	if code := networkErrorCode(err); code != NetworkCodeDenied {
		t.Errorf("code = %q, want %q", code, NetworkCodeDenied)
	}
	if len(rec.radio) != 1 {
		t.Errorf("radio calls = %v", rec.radio)
	}
}

func TestConnectNetworkPassesTheSavedUUID(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	rec := &actionRecorder{}
	rec.wire(c, nil)

	if err := c.ConnectNetwork(context.Background(), "Café"); err != nil {
		t.Fatal(err)
	}

	if len(rec.connected) != 1 || rec.connected[0] != cafeUUID {
		t.Fatalf("connect calls = %v, want the saved connection's UUID", rec.connected)
	}
}

func TestConnectNetworkRefusals(t *testing.T) {
	tests := []struct {
		name    string
		loaded  bool // seed the cache first; false means "before any refresh"
		info    NetworkInfo
		aps     []NetworkAP
		uuids   map[string]string
		ssid    string
		wantErr error
	}{
		{name: "no name", ssid: "", wantErr: errNetworkNeedsName},
		{name: "nothing loaded yet", ssid: "Café", wantErr: errNetworkNotLoaded},
		{
			name: "unknown network asks for a password", loaded: true,
			info: cafeInfo(), aps: joinedAPs(),
			uuids: map[string]string{"Café": cafeUUID},
			ssid:  "NotAVisibleNetwork", wantErr: ErrNetworkNeedsSecrets,
		},
		{
			name: "unsaved network asks for a password", loaded: true,
			info: cafeInfo(), aps: joinedAPs(),
			uuids: map[string]string{"Café": cafeUUID},
			ssid:  "Elsewhere", wantErr: ErrNetworkNeedsSecrets,
		},
		{
			name: "saved but no UUID to address it", loaded: true,
			info: cafeInfo(), aps: joinedAPs(),
			ssid: "Café", wantErr: errNetworkNoAddress,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newNetworkController(t)
			if tc.loaded {
				loadNetwork(t, c, tc.info, tc.aps, tc.uuids)
			}
			rec := &actionRecorder{}
			rec.wire(c, nil)

			err := c.ConnectNetwork(context.Background(), tc.ssid)

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if len(rec.connected) != 0 {
				t.Errorf("refused connect still reached the dependency: %v", rec.connected)
			}
		})
	}
}

func TestDisconnectNetworkUsesTheActiveUUID(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID, "Vault": ""})
	rec := &actionRecorder{}
	rec.wire(c, nil)

	if err := c.DisconnectNetwork(context.Background()); err != nil {
		t.Fatal(err)
	}

	if rec.disconnected != 1 {
		t.Fatalf("disconnect calls = %d, want 1", rec.disconnected)
	}
	if len(rec.disconnects) != 1 || rec.disconnects[0] != cafeUUID {
		t.Errorf("disconnect uuid = %v, want the active connection's UUID", rec.disconnects)
	}
}

func TestDisconnectNetworkRefusals(t *testing.T) {
	noActive := cafeInfo()
	noActive.ActiveConnection = ""
	notSaved := cafeInfo()
	notSaved.ActiveConnection = "Adhoc"

	tests := []struct {
		name    string
		loaded  bool // seed the cache first; false means "before any refresh"
		info    NetworkInfo
		uuids   map[string]string
		wantErr error
	}{
		{name: "nothing loaded yet", wantErr: errNetworkNotLoaded},
		{name: "nothing attached", loaded: true, info: noActive,
			uuids: map[string]string{"Café": cafeUUID}, wantErr: errNetworkNothingActive},
		{name: "active name nothing saves", loaded: true, info: notSaved,
			uuids: map[string]string{"Café": cafeUUID}, wantErr: errNetworkNothingActive},
		{name: "active connection has no UUID", loaded: true, info: cafeInfo(),
			uuids: map[string]string{"Café": ""}, wantErr: errNetworkNoAddress},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newNetworkController(t)
			if tc.loaded {
				loadNetwork(t, c, tc.info, joinedAPs(), tc.uuids)
			}
			rec := &actionRecorder{}
			rec.wire(c, nil)

			err := c.DisconnectNetwork(context.Background())

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if rec.disconnected != 0 {
				t.Error("a refused disconnect still reached the dependency")
			}
		})
	}
}

// The active name resolves through the saved table, so the UUID never has
// to leave the controller: "Vault" is active here and only it has a UUID.
func TestDisconnectNetworkResolvesTheActiveName(t *testing.T) {
	c := newNetworkController(t)
	info := cafeInfo()
	info.ActiveConnection = "Vault"
	loadNetwork(t, c, info, joinedAPs(), map[string]string{"Café": cafeUUID, "Vault": "22222222-3333-4444-5555-666666666666"})
	rec := &actionRecorder{}
	rec.wire(c, nil)

	if err := c.DisconnectNetwork(context.Background()); err != nil {
		t.Fatalf("DisconnectNetwork: %v", err)
	}

	if rec.disconnected != 1 {
		t.Fatalf("disconnect calls = %d, want 1", rec.disconnected)
	}
	if len(rec.disconnects) != 1 || rec.disconnects[0] != "22222222-3333-4444-5555-666666666666" {
		t.Errorf("disconnect uuid = %v, want Vault's UUID", rec.disconnects)
	}
	if err := c.ConnectNetwork(context.Background(), "Vault"); err != nil {
		t.Errorf("a saved connection with a UUID must be connectable: %v", err)
	}
	if len(rec.connected) != 1 || rec.connected[0] != "22222222-3333-4444-5555-666666666666" {
		t.Errorf("connect calls = %v, want Vault's UUID", rec.connected)
	}
}

// NetworkSaved is optional: a wiring that cannot read the connection table
// still shows what NM has, and every one of those networks says honestly
// "known but not addressable from here" instead of pretending it could
// activate it.
func TestNetworkWithoutSavedDepDegradesHonestly(t *testing.T) {
	c := newNetworkController(t)
	wakes := armNetworkNotify(c)
	f := &networkFixture{info: cafeInfo(), aps: joinedAPs()}
	c.deps.NetworkStatus = func(context.Context) (NetworkInfo, error) { return f.info, nil }
	c.deps.NetworkAPs = func(context.Context, bool) ([]NetworkAP, error) { return f.aps, nil }

	c.RequestNetworkRefresh(context.Background())

	waitNetwork(t, c, wakes)
	snap := c.NetworkSnapshot()
	cafe := snap.APs[0]
	if !cafe.Saved || cafe.SavedUUID != "" {
		t.Errorf("Café: Saved=%v SavedUUID=%q, want saved but not addressable", cafe.Saved, cafe.SavedUUID)
	}

	rec := &actionRecorder{}
	rec.wire(c, nil)

	err := c.ConnectNetwork(context.Background(), "Café")

	if !errors.Is(err, errNetworkNoAddress) {
		t.Errorf("err = %v, want the not-addressable refusal", err)
	}
	if len(rec.connected) != 0 {
		t.Errorf("an unaddressable connection reached the dependency: %v", rec.connected)
	}
}

// A failed action keeps its taxonomy through the label: the UI matches the
// sentinel for the sentence, and the label says which tap the log line
// belongs to.
func TestConnectAndDisconnectFailuresKeepTheTaxonomy(t *testing.T) {
	c := newNetworkController(t)
	loadNetwork(t, c, cafeInfo(), joinedAPs(), map[string]string{"Café": cafeUUID})
	rec := &actionRecorder{}
	rec.wire(c, ErrNetworkNeedsSecrets)

	tests := []struct {
		name string
		call func() error
		want string
	}{
		{"connect", func() error { return c.ConnectNetwork(context.Background(), "Café") }, "network connect"},
		{"disconnect", func() error { return c.DisconnectNetwork(context.Background()) }, "network disconnect"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()

			if !errors.Is(err, ErrNetworkNeedsSecrets) {
				t.Fatalf("err = %v, want it to wrap the needs-secrets sentinel", err)
			}
			if code := networkErrorCode(err); code != NetworkCodeNeedsSecrets {
				t.Errorf("code = %q, want %q", code, NetworkCodeNeedsSecrets)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want it to name the failing tap %q", err, tc.want)
			}
		})
	}
	if len(rec.connected) != 1 || rec.disconnected != 1 {
		t.Errorf("actions did not reach the dependency: %+v", rec)
	}
}
