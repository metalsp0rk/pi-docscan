package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/network"
)

// The Network-tab wiring (issue #69). The argv shapes themselves are
// pinned by internal/network's own table; what the adapter is answerable
// for is tested here: the code→sentinel map, the mirror rules, and the
// composed reading — the last through the client's own Run seam, so no
// process is ever started.

const (
	fakeCafeUUID = "11111111-2222-3333-4444-555555555555"
	fakeWired    = "22222222-3333-4444-5555-666666666666"
)

const (
	statusRunning  = "running:connected:full\n"
	radioEnabled   = "enabled\n"
	deviceRows     = "lo:loopback:unavailable:--\nwlan0:wifi:connected:Café\n"
	connectionRows = "Café:" + fakeCafeUUID + ":802-11-wireless:wlan0\nWired:" + fakeWired + ":802-3-ethernet:eth0\n"
	wifiListRows   = "Café:aa\\:bb\\:cc\\:00\\:00\\:01:74:WPA2:yes:yes\nGuest:--:--:--:--:--\n"
)

func TestNetworkSentinelMapsTheTaxonomy(t *testing.T) {
	tests := []struct {
		name string
		code string
		want error
	}{
		{"not installed", app.NetworkCodeUnavailable, app.ErrNetworkUnavailable},
		{"not running", app.NetworkCodeNotRunning, app.ErrNetworkNotRunning},
		{"refused", app.NetworkCodeDenied, app.ErrNetworkDenied},
		{"needs a password", app.NetworkCodeNeedsSecrets, app.ErrNetworkNeedsSecrets},
		{"generic", app.NetworkCodeFailed, app.ErrNetworkFailed},
		{"unknown code stays a failure", "nm_something_new", app.ErrNetworkFailed},
		{"empty code stays a failure", "", app.ErrNetworkFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := networkSentinel(tc.code); !errors.Is(got, tc.want) {
				t.Fatalf("networkSentinel(%q) = %v, want %v", tc.code, got, tc.want)
			}
		})
	}
}

// The controller reads the code back off the sentinel to fill the
// snapshot, so the two taxonomies must round-trip: a mismatch would make
// the panel pick the wrong sentence.
func TestNetworkSentinelRoundTripsToItsCode(t *testing.T) {
	for _, code := range []string{
		app.NetworkCodeUnavailable, app.NetworkCodeNotRunning, app.NetworkCodeDenied,
		app.NetworkCodeNeedsSecrets, app.NetworkCodeFailed,
	} {
		if got := appNetworkCode(networkSentinel(code)); got != code {
			t.Errorf("round trip through the sentinel: code = %q, want %q", got, code)
		}
	}
}

func TestNetworkErrorCodeReadsClientErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"client error", &network.Error{Code: app.NetworkCodeDenied}, app.NetworkCodeDenied},
		{
			name: "wrapped client error",
			err:  fmt.Errorf("wiring: status: %w", &network.Error{Code: app.NetworkCodeNotRunning}),
			want: app.NetworkCodeNotRunning,
		},
		{"foreign error", errors.New("something else entirely"), app.NetworkCodeFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := networkErrorCode(tc.err); got != tc.want {
				t.Errorf("networkErrorCode = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRadioWord(t *testing.T) {
	tests := []struct {
		state network.RadioState
		want  string
	}{
		{network.RadioOn, app.RadioOn},
		{network.RadioOff, app.RadioOff},
		{network.RadioUnknown, app.RadioUnknown},
		{network.RadioState(42), app.RadioUnknown},
	}
	for _, tc := range tests {
		if got := radioWord(tc.state); got != tc.want {
			t.Errorf("radioWord(%d) = %q, want %q", tc.state, got, tc.want)
		}
	}
}

// nmcli answers "wifi" in the device vocabulary and "802-11-wireless" in
// the connection vocabulary; both mean the panel can control this row.
func TestIsWifiType(t *testing.T) {
	for _, ok := range []string{"wifi", "WiFi", "  wifi  ", "802-11-wireless"} {
		if !isWifiType(ok) {
			t.Errorf("isWifiType(%q) = false", ok)
		}
	}
	for _, no := range []string{"", "ethernet", "802-11-wireless-security", "802-3-ethernet", "gsm", "loopback"} {
		if isWifiType(no) {
			t.Errorf("isWifiType(%q) = true", no)
		}
	}
}

func TestWirelessDevicePicksFirstWifiRow(t *testing.T) {
	tests := []struct {
		name     string
		devices  []network.Device
		wantName string
		wantConn string
	}{
		{
			name: "first wireless row wins",
			devices: []network.Device{
				{Interface: "eth0", Type: "ethernet", State: "connected", Connection: "Wired"},
				{Interface: "wlan0", Type: "wifi", State: "connected", Connection: "Café"},
				{Interface: "wlan1", Type: "wifi", State: "unavailable"},
			},
			wantName: "wlan0", wantConn: "Café",
		},
		{
			name:     "a radio-off adapter is still the adapter",
			devices:  []network.Device{{Interface: "wlan0", Type: "wifi", State: "unavailable"}},
			wantName: "wlan0",
		},
		{name: "no wireless device", devices: []network.Device{{Interface: "eth0", Type: "ethernet"}}},
		{name: "no devices at all"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			name, conn := wirelessDevice(tc.devices)

			if name != tc.wantName || conn != tc.wantConn {
				t.Errorf("wirelessDevice = (%q, %q), want (%q, %q)", name, conn, tc.wantName, tc.wantConn)
			}
		})
	}
}

func TestWifiConnectionViewsFilterToWireless(t *testing.T) {
	conns := []network.Connection{
		{Name: "Café", UUID: fakeCafeUUID, Type: "802-11-wireless", Device: "wlan0"},
		{Name: "Wired", UUID: fakeWired, Type: "802-3-ethernet"},
		{Name: "Hidden", Type: "wifi"},            // no UUID: saved but unaddressable
		{Name: "", UUID: fakeWired, Type: "wifi"}, // no name: nothing to show
	}

	names := wifiConnectionNames(conns)
	uuids := savedConnectionUUIDs(conns)

	// "Hidden" stays in the NAMES list: it is genuinely saved, and the
	// panel marking its AP saved-but-unaddressable is the honest display.
	// The UUID map is what gates addressability — and it excludes it.
	if want := []string{"Café", "Hidden"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if len(uuids) != 1 || uuids["Café"] != fakeCafeUUID {
		t.Errorf("uuids = %v, want only Café", uuids)
	}
}

// fakeNMCLI answers the canonical argv set (issue #69 contracts) with
// canned nmcli output, so the adapter's composition is testable without a
// process, a PATH, or NetworkManager.
type fakeNMCLI struct {
	out     map[string]string
	fail    map[string]fakeFailure
	runs    *[][]string
	missing bool // the lookup fails: the binaries are not installed
}

type fakeFailure struct {
	stderr string
	code   int
	err    error // when set it stands for the exec error itself
}

func (f fakeFailure) runErr() error {
	if f.err != nil {
		return f.err
	}
	return fakeExit{code: f.code}
}

// fakeExit is the *exec.ExitError shape the client's classifier looks for.
type fakeExit struct{ code int }

func (e fakeExit) Error() string { return "exit status " + strconv.Itoa(e.code) }
func (e fakeExit) ExitCode() int { return e.code }

var errNoBinary = errors.New("exec: not found")

// client builds the client under test. LookPath and Run are both fakes,
// so nothing is exec'd and no binary has to exist.
func (f *fakeNMCLI) client(t *testing.T) *network.Client {
	t.Helper()
	lookup := func() (string, string, error) {
		if f.missing {
			return "", "", errNoBinary
		}
		return nmcliPath, "sudo", nil
	}
	run := func(_ context.Context, argv []string) (string, string, error) {
		*f.runs = append(*f.runs, append([]string(nil), argv...))
		key := nmcliKey(argv)
		if fail, ok := f.fail[key]; ok {
			return "", fail.stderr, fail.runErr()
		}
		if out, ok := f.out[key]; ok {
			return out, "", nil
		}
		t.Errorf("fake nmcli has no answer for %q (%v)", key, argv)
		return "", "", nil
	}
	return network.NewClient(network.Options{Sudo: true, LookPath: lookup, Run: run})
}

// nmcliKey names the command by its subcommand words, so the tables below
// read like the contracts' argv set rather than like a token list.
func nmcliKey(argv []string) string {
	joined := strings.Join(argv, " ")
	switch {
	case strings.Contains(joined, "general status"):
		return "status"
	case strings.Contains(joined, "radio wifi on"):
		return "radio on"
	case strings.Contains(joined, "radio wifi off"):
		return "radio off"
	case strings.Contains(joined, "radio wifi"):
		return "radio"
	case strings.Contains(joined, "device status"):
		return "devices"
	case strings.Contains(joined, "connection show"):
		return "connections"
	case strings.Contains(joined, "device wifi list --rescan yes"):
		return "wifi list yes"
	case strings.Contains(joined, "device wifi list --rescan no"):
		return "wifi list no"
	case strings.Contains(joined, "connection up uuid"):
		return "connect"
	case strings.Contains(joined, "connection down uuid"):
		return "disconnect"
	}
	return joined
}

// newFakeWiring builds the wiring over the fake client and records every
// line it logs.
func newFakeWiring(t *testing.T, f *fakeNMCLI) (*networkWiring, *[]string) {
	t.Helper()
	logs := &[]string{}
	w := newNetworkWiring(f.client(t), func(level, msg string) {
		*logs = append(*logs, level+" "+msg)
	})
	return w, logs
}

// The composed reading is what the whole tab renders: installed, running,
// the radio word, the wireless device and its connection, the saved names.
func TestNetworkWiringInfoComposesTheReading(t *testing.T) {
	runs := [][]string{}
	f := &fakeNMCLI{runs: &runs, out: map[string]string{
		"status": statusRunning, "radio": radioEnabled,
		"devices": deviceRows, "connections": connectionRows,
	}}
	w, logs := newFakeWiring(t, f)

	info, err := w.info(context.Background())

	if err != nil {
		t.Fatalf("info: %v", err)
	}
	want := app.NetworkInfo{
		Available: true, NMRunning: true, State: "connected", Connectivity: "full",
		Radio: app.RadioOn, WirelessDevice: "wlan0", ActiveConnection: "Café",
		Connections: []string{"Café"},
	}
	if !reflect.DeepEqual(info, want) {
		t.Errorf("info = %+v, want %+v", info, want)
	}
	if len(*logs) != 0 {
		t.Errorf("a clean read logs nothing: %v", *logs)
	}
	if len(runs) != 4 {
		t.Errorf("reads = %d, want status, radio, devices, connections: %v", len(runs), runs)
	}
}

// The partial reading is the point: "nmcli is installed and the service
// is down" is what the tab must show, and the reads stop at the refusal.
func TestNetworkWiringInfoKeepsPartialReading(t *testing.T) {
	runs := [][]string{}
	f := &fakeNMCLI{
		runs: &runs,
		fail: map[string]fakeFailure{"status": {stderr: "Error: NetworkManager is not running.", code: 4}},
		out:  map[string]string{"radio": radioEnabled, "devices": deviceRows, "connections": connectionRows},
	}
	w, logs := newFakeWiring(t, f)

	info, err := w.info(context.Background())

	if !errors.Is(err, app.ErrNetworkNotRunning) {
		t.Fatalf("err = %v, want the not-running sentinel", err)
	}
	if !info.Available || info.NMRunning || info.Radio != app.RadioUnknown {
		t.Errorf("the partial reading must survive: %+v", info)
	}
	if len(runs) != 1 {
		t.Errorf("reads = %v, want only the status command that refused", runs)
	}
	if !logContains(*logs, "network: status") {
		t.Errorf("the refused read must reach the log: %v", *logs)
	}
}

func TestNetworkWiringInfoReportsMissingBinaries(t *testing.T) {
	runs := [][]string{}
	f := &fakeNMCLI{
		runs:    &runs,
		missing: true,
		fail: map[string]fakeFailure{
			"status": {err: fmt.Errorf("exec.CommandContext: %w", exec.ErrNotFound)},
		},
	}
	w, _ := newFakeWiring(t, f)

	info, err := w.info(context.Background())

	if info.Available {
		t.Error("Available must say the binaries are not installed")
	}
	if !errors.Is(err, app.ErrNetworkUnavailable) {
		t.Errorf("err = %v, want the not-installed sentinel", err)
	}
}

// nmcli's rows arrive escaped and in its own yes/no vocabulary; the
// panel's rows carry no Saved fields, which the controller joins.
func TestNetworkWiringAccessPointsMapsRows(t *testing.T) {
	runs := [][]string{}
	f := &fakeNMCLI{runs: &runs, out: map[string]string{"wifi list yes": wifiListRows}}
	w, _ := newFakeWiring(t, f)

	aps, err := w.accessPoints(context.Background(), true)

	if err != nil {
		t.Fatalf("accessPoints: %v", err)
	}
	if len(aps) != 2 {
		t.Fatalf("rows = %+v", aps)
	}
	first := aps[0]
	if first.SSID != "Café" || first.BSSID != "aa:bb:cc:00:00:01" || first.Signal != 74 {
		t.Errorf("first row = %+v", first)
	}
	if !first.Active || !first.InUse || !reflect.DeepEqual(first.Security, []string{"WPA2"}) {
		t.Errorf("first row flags and security = %+v", first)
	}
	if first.Saved || first.SavedUUID != "" {
		t.Error("the join is the controller's: the raw rows carry no Saved fields")
	}
	if aps[1].Signal != -1 {
		t.Errorf("an unknown signal must arrive as -1, got %d", aps[1].Signal)
	}
	if !strings.Contains(strings.Join(runs[0], " "), "--rescan yes") {
		t.Errorf("the forced rescan did not reach argv: %v", runs[0])
	}
}

// A refused action keeps its taxonomy AND its log line: the panel shows
// the sentence, support reads the reason (spec § Errors the person sees).
func TestNetworkWiringActionFailureKeepsTaxonomyAndLog(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		stderr  string
		code    int
		wantErr error
	}{
		{"sudo refuses", "radio on", "sudo: a password is required", 1, app.ErrNetworkDenied},
		{"service down", "connect", "Error: NetworkManager is not running.", 4, app.ErrNetworkNotRunning},
		{"no stored secret", "connect", "Error: Secret words required.", 1, app.ErrNetworkNeedsSecrets},
		{"anything else", "disconnect", "wpa_supplicant exploded", 1, app.ErrNetworkFailed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runs := [][]string{}
			f := &fakeNMCLI{runs: &runs, fail: map[string]fakeFailure{tc.key: {stderr: tc.stderr, code: tc.code}}}
			w, logs := newFakeWiring(t, f)
			ctx := context.Background()

			var err error
			switch tc.key {
			case "radio on":
				err = w.setRadio(ctx, true)
			case "connect":
				err = w.connect(ctx, fakeCafeUUID)
			case "disconnect":
				err = w.disconnect(ctx, fakeCafeUUID)
			}

			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if !logContains(*logs, "network:") {
				t.Errorf("the failure must reach the log: %v", *logs)
			}
		})
	}
}

// A successful action is silent: no log line, no error.
func TestNetworkWiringActionsSucceedQuietly(t *testing.T) {
	runs := [][]string{}
	out := map[string]string{"radio on": "", "connect": "", "disconnect": ""}
	f := &fakeNMCLI{runs: &runs, out: out}
	w, logs := newFakeWiring(t, f)
	ctx := context.Background()

	if err := w.setRadio(ctx, true); err != nil {
		t.Fatalf("setRadio: %v", err)
	}
	if err := w.connect(ctx, fakeCafeUUID); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := w.disconnect(ctx, fakeCafeUUID); err != nil {
		t.Fatalf("disconnect: %v", err)
	}

	if len(*logs) != 0 {
		t.Errorf("successful actions log nothing: %v", *logs)
	}
	joined := []string{}
	for _, argv := range runs {
		joined = append(joined, strings.Join(argv, " "))
	}
	all := strings.Join(joined, "\n")
	for _, want := range []string{"radio wifi on", "connection up uuid " + fakeCafeUUID,
		"connection down uuid " + fakeCafeUUID} {
		if !strings.Contains(all, want) {
			t.Errorf("argv set %q missing %q", all, want)
		}
	}
}

// The saved table is the controller's only handle on a connection, so a
// broken connection read must answer empty rather than pretend.
func TestNetworkWiringSavedConnectionsRefuseToGuess(t *testing.T) {
	runs := [][]string{}
	f := &fakeNMCLI{runs: &runs, out: map[string]string{"connections": connectionRows}}
	w, _ := newFakeWiring(t, f)

	got := w.savedConnections(context.Background())

	if len(got) != 1 || got["Café"] != fakeCafeUUID {
		t.Fatalf("saved = %v, want only the wireless profile", got)
	}

	broken := &fakeNMCLI{runs: &runs, fail: map[string]fakeFailure{
		"connections": {stderr: "Error: connection show is not allowed.", code: 1},
	}}
	w2, logs2 := newFakeWiring(t, broken)

	if got := w2.savedConnections(context.Background()); len(got) != 0 {
		t.Errorf("a broken read = %v, want empty", got)
	}
	if !logContains(*logs2, "network: connections") {
		t.Errorf("a swallowed read must still be logged: %v", *logs2)
	}
}

func logContains(logs []string, sub string) bool {
	for _, l := range logs {
		if strings.Contains(l, sub) {
			return true
		}
	}
	return false
}

// appNetworkCode reads the stable code back off an app error the way the
// controller does when it fills the snapshot.
func appNetworkCode(err error) string {
	var ne *app.NetworkError
	if errors.As(err, &ne) {
		return ne.Code()
	}
	return ""
}
