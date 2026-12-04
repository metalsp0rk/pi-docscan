package network

// Terse-mode parser tests (issue #69, spec § Code shape → Tests:
// fixtures checked into testdata/). Fixtures are hand-written per the
// contracts § nmcli terse-mode parsing rules: unescaped colons split
// fields, \: and \\ inside values, yes/no/-- flags, comma-separated
// SECURITY, empty SSID = hidden, "--" placeholders. The stance under
// test: an odd row bends, a wrong-shape row fails the parse.

import (
	"os"
	"reflect"
	"testing"
)

// readFixture loads a committed nmcli stdout sample.
func readFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(data)
}

func TestSplitTerse(t *testing.T) {
	tests := []struct {
		name string
		line string
		want []string
	}{
		{"plain fields", "a:b:c", []string{"a", "b", "c"}},
		{"escaped colon stays inside the field", "Lab\\:Bridge:x", []string{"Lab:Bridge", "x"}},
		{"escaped backslash becomes one", "Weird\\\\Router:x", []string{`Weird\Router`, "x"}},
		{"backslash ends field then splits", "a\\\\:b", []string{`a\`, "b"}},
		{"full mac is one field", "AA\\:BB\\:CC\\:DD\\:EE\\:FF", []string{"AA:BB:CC:DD:EE:FF"}},
		{"empty line is one empty field", "", []string{""}},
		{"bare colon is two empty fields", ":", []string{"", ""}},
		{"trailing colon keeps empty tail", "x:", []string{"x", ""}},
		{"trailing lone backslash kept literal", "x\\", []string{`x\`}},
		{"multibyte runes pass through", "Grüße:42", []string{"Grüße", "42"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SplitTerse(tc.line); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("SplitTerse(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestParseStatus(t *testing.T) {
	got, err := ParseStatus(readFixture(t, "status_running.txt"))
	if err != nil {
		t.Fatalf("ParseStatus fixture: %v", err)
	}
	want := Status{Running: true, State: "connected", Connectivity: "full"}
	if got != want {
		t.Errorf("Status = %+v, want %+v", got, want)
	}

	tests := []struct {
		name    string
		out     string
		want    Status
		wantErr bool
	}{
		{"not running reads false", "not running:--:--", Status{State: "--", Connectivity: "--"}, false},
		{"crlf tolerated", "running:connected:limited\r\n", Status{Running: true, State: "connected", Connectivity: "limited"}, false},
		{"short row fails the parse", "running:connected", Status{}, true},
		{"no rows fails the parse", "\n\n", Status{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, err := ParseStatus(tc.out)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && st != tc.want {
				t.Errorf("Status = %+v, want %+v", st, tc.want)
			}
		})
	}
}

func TestParseRadio(t *testing.T) {
	tests := []struct {
		name    string
		fixture string
		out     string
		want    RadioState
		wantErr bool
	}{
		{"enabled fixture", "radio_enabled.txt", "", RadioOn, false},
		{"disabled fixture", "radio_disabled.txt", "", RadioOff, false},
		{"dashed is unknown", "", "--", RadioUnknown, false},
		{"junk word is unknown", "", "weird", RadioUnknown, false},
		{"extra field is a contract break", "", "enabled:extra", RadioUnknown, true},
		{"no rows fails the parse", "", "", RadioUnknown, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := tc.out
			if tc.fixture != "" {
				in = readFixture(t, tc.fixture)
			}
			got, err := ParseRadio(in)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil && got != tc.want {
				t.Errorf("RadioState = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseDeviceStatus(t *testing.T) {
	got, err := ParseDeviceStatus(readFixture(t, "device_status.txt"))
	if err != nil {
		t.Fatalf("ParseDeviceStatus fixture: %v", err)
	}
	want := []Device{
		{Interface: "wlan0", Type: "wifi", State: "connected", Connection: "HomeWiFi"},
		{Interface: "eth0", Type: "ethernet", State: "connected", Connection: "Cable"},
		{Interface: "lo", Type: "loopback", State: "unmanaged", Connection: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("devices = %+v, want %+v", got, want)
	}

	skipped, err := ParseDeviceStatus(":wifi:connected:x\n")
	if err != nil {
		t.Fatalf("row with empty DEVICE must skip, not fail: %v", err)
	}
	if len(skipped) != 0 {
		t.Errorf("expected the unidentifiable row dropped, got %+v", skipped)
	}

	if _, err := ParseDeviceStatus("wlan0:wifi:connected\n"); err == nil {
		t.Error("wrong field count must fail the parse")
	}

	empty, err := ParseDeviceStatus("")
	if err != nil || len(empty) != 0 {
		t.Errorf("empty output = %+v, %v; want no devices, no error", empty, err)
	}
}

func TestParseConnections(t *testing.T) {
	got, err := ParseConnections(readFixture(t, "connections.txt"))
	if err != nil {
		t.Fatalf("ParseConnections fixture: %v", err)
	}
	want := []Connection{
		{Name: "HomeWiFi", UUID: "11111111-2222-3333-4444-555555555555", Type: "wifi", Device: "wlan0"},
		{Name: "Cable", UUID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", Type: "ethernet", Device: "eth0"},
		{Name: "Guest", UUID: "99999999-8888-7777-6666-555555555555", Type: "wifi", Device: ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("connections = %+v, want %+v", got, want)
	}

	t.Run("escaped colon in the name survives", func(t *testing.T) {
		row := `Café\:5G:11111111-2222-3333-4444-555555555555:wifi:--` + "\n"
		conns, err := ParseConnections(row)
		if err != nil {
			t.Fatalf("ParseConnections: %v", err)
		}
		if len(conns) != 1 || conns[0].Name != "Café:5G" {
			t.Errorf("conns = %+v, want one named %q", conns, "Café:5G")
		}
	})

	t.Run("unnamed or unaddressable rows are dropped", func(t *testing.T) {
		out := ":11111111-2222-3333-4444-555555555555:wifi:--\nGood::wifi:--\n"
		conns, err := ParseConnections(out)
		if err != nil {
			t.Fatalf("odd rows must skip, not fail: %v", err)
		}
		if len(conns) != 0 {
			t.Errorf("expected both rows dropped, got %+v", conns)
		}
	})

	if _, err := ParseConnections("Home:uuid:wifi\n"); err == nil {
		t.Error("wrong field count must fail the parse")
	}
}

func TestParseWifiListFixtures(t *testing.T) {
	tests := []struct {
		name string
		want []AccessPoint
	}{
		{
			"wifi_list_normal.txt",
			[]AccessPoint{
				{SSID: "CorpNet", BSSID: "AA:BB:CC:DD:EE:01", Signal: 87, Security: []string{"WPA2"}, Active: true, InUse: true},
				{SSID: "GuestNet", BSSID: "AA:BB:CC:DD:EE:02", Signal: 74, Security: []string{"WPA2", "WPS"}},
				{SSID: "CafeOpen", BSSID: "AA:BB:CC:DD:EE:03", Signal: 55},
			},
		},
		{
			"wifi_list_colon_ssid.txt",
			[]AccessPoint{{SSID: "Lab:Bridge", BSSID: "AA:BB:CC:DD:EE:09", Signal: 61, Security: []string{"WPA2"}}},
		},
		{
			"wifi_list_backslash_ssid.txt",
			[]AccessPoint{{SSID: `Weird\Router`, BSSID: "AA:BB:CC:DD:EE:0A", Signal: 40, Security: []string{"WPA"}}},
		},
		{
			"wifi_list_hidden.txt",
			[]AccessPoint{
				{SSID: "", BSSID: "AA:BB:CC:DD:EE:0B", Signal: 33, Security: []string{"WPA"}},
				{SSID: "Visible", BSSID: "AA:BB:CC:DD:EE:0C", Signal: -1},
			},
		},
		{
			"wifi_list_odd_signal.txt",
			[]AccessPoint{{SSID: "Flaky", BSSID: "AA:BB:CC:DD:EE:0D", Signal: -1, Security: []string{"WPA2"}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseWifiList(readFixture(t, tc.name))
			if err != nil {
				t.Fatalf("ParseWifiList: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("access points =\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

func TestParseWifiListKeepsWeirdRows(t *testing.T) {
	// A multibyte SSID with an embedded colon and an unknown ACTIVE
	// spelling: the row bends, the list survives — one weird access
	// point must not kill the tab.
	got, err := ParseWifiList("Grüße\\:5G:AA\\:BB:42:WPA3:maybe:no\n")
	if err != nil {
		t.Fatalf("ParseWifiList: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("rows = %d, want 1", len(got))
	}
	ap := got[0]
	if ap.SSID != "Grüße:5G" || ap.BSSID != "AA:BB" || ap.Signal != 42 || ap.Active || ap.InUse {
		t.Errorf("row = %+v", ap)
	}
}

func TestWrongFieldCountFailsEveryListParser(t *testing.T) {
	tests := []struct {
		name  string
		parse func(string) error
		out   string
	}{
		{"status", func(s string) error { _, err := ParseStatus(s); return err }, "running:connected"},
		{"radio", func(s string) error { _, err := ParseRadio(s); return err }, "enabled:extra"},
		{"devices", func(s string) error { _, err := ParseDeviceStatus(s); return err }, "wlan0:wifi:connected"},
		{"connections", func(s string) error { _, err := ParseConnections(s); return err }, "Home:uuid:wifi"},
		{"wifi list short", func(s string) error { _, err := ParseWifiList(s); return err }, "AP:BSSID:70:WPA2:yes"},
		{"wifi list long", func(s string) error { _, err := ParseWifiList(s); return err }, "AP:B:70:WPA2:yes:yes:extra"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.parse(tc.out)
			if err == nil {
				t.Fatalf("wrong field count in %q parsed clean; it is a contract break and must error", tc.out)
			}
		})
	}
}

func TestSplitSecurityDropsEmptyMembers(t *testing.T) {
	if got := splitSecurity("WPA2,,WPA3"); !reflect.DeepEqual(got, []string{"WPA2", "WPA3"}) {
		t.Errorf("splitSecurity = %q, want the empty member dropped", got)
	}
	if got := splitSecurity(""); got != nil {
		t.Errorf("empty SECURITY = %q, want nil (open network)", got)
	}
}
