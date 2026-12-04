package network

// Argv builder pins (issue #69). THIS TABLE IS THE SUDOERS CROSS-CHECK:
// the with-sudo expectations must match, token for token, the commands
// in /etc/sudoers.d/docscan from the issue #69 contracts (§ Canonical
// nmcli argv set / Canonical sudoers file, image/tree ships the file).
// Edit one side and you edit the other in the same commit — a mismatch
// means sudo refuses the panel at runtime with nm_denied.

import (
	"reflect"
	"strings"
	"testing"
)

const validUUID = "11111111-2222-3333-4444-555555555555"

// argvBuilder erases the return-shape difference between the plain
// builders and the UUID-validating pair, which must not fail here with
// a canonical input.
type argvBuilder func(sudo bool) []string

// uuidArgv runs a UUID builder with the canonical UUID; failing to
// accept it is a test-fatal builder bug.
func uuidArgv(t *testing.T, build func(bool, string) ([]string, error), sudo bool) []string {
	t.Helper()
	argv, err := build(sudo, validUUID)
	if err != nil {
		t.Fatalf("builder rejected the canonical UUID: %v", err)
	}
	return argv
}

func TestArgvCanonicalSet(t *testing.T) {
	tests := []struct {
		name     string
		build    argvBuilder
		noSudo   []string
		withSudo []string
	}{
		{
			"status",
			StatusArgs,
			[]string{nmcliPath, "-t", "-f", "RUNNING,STATE,CONNECTIVITY", "general", "status"},
			[]string{"sudo", "-n", nmcliPath, "-t", "-f", "RUNNING,STATE,CONNECTIVITY", "general", "status"},
		},
		{
			"radio get",
			RadioGetArgs,
			[]string{nmcliPath, "-t", "radio", "wifi"},
			[]string{"sudo", "-n", nmcliPath, "-t", "radio", "wifi"},
		},
		{
			"radio on",
			func(sudo bool) []string { return RadioSetArgs(sudo, true) },
			[]string{nmcliPath, "radio", "wifi", "on"},
			[]string{"sudo", "-n", nmcliPath, "radio", "wifi", "on"},
		},
		{
			"radio off",
			func(sudo bool) []string { return RadioSetArgs(sudo, false) },
			[]string{nmcliPath, "radio", "wifi", "off"},
			[]string{"sudo", "-n", nmcliPath, "radio", "wifi", "off"},
		},
		{
			"device status",
			DeviceStatusArgs,
			[]string{nmcliPath, "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status"},
			[]string{"sudo", "-n", nmcliPath, "-t", "-f", "DEVICE,TYPE,STATE,CONNECTION", "device", "status"},
		},
		{
			"connection show",
			ConnectionsArgs,
			[]string{nmcliPath, "-t", "-f", "NAME,UUID,TYPE,DEVICE", "connection", "show"},
			[]string{"sudo", "-n", nmcliPath, "-t", "-f", "NAME,UUID,TYPE,DEVICE", "connection", "show"},
		},
		{
			"wifi list rescan no",
			func(sudo bool) []string { return WifiListArgs(sudo, false) },
			[]string{nmcliPath, "-t", "-f", "SSID,BSSID,SIGNAL,SECURITY,ACTIVE,IN-USE", "device", "wifi", "list", "--rescan", "no"},
			[]string{"sudo", "-n", nmcliPath, "-t", "-f", "SSID,BSSID,SIGNAL,SECURITY,ACTIVE,IN-USE", "device", "wifi", "list", "--rescan", "no"},
		},
		{
			"wifi list rescan yes",
			func(sudo bool) []string { return WifiListArgs(sudo, true) },
			[]string{nmcliPath, "-t", "-f", "SSID,BSSID,SIGNAL,SECURITY,ACTIVE,IN-USE", "device", "wifi", "list", "--rescan", "yes"},
			[]string{"sudo", "-n", nmcliPath, "-t", "-f", "SSID,BSSID,SIGNAL,SECURITY,ACTIVE,IN-USE", "device", "wifi", "list", "--rescan", "yes"},
		},
		{
			"connection up",
			func(sudo bool) []string { return uuidArgv(t, ConnectArgs, sudo) },
			[]string{nmcliPath, "connection", "up", "uuid", validUUID},
			[]string{"sudo", "-n", nmcliPath, "connection", "up", "uuid", validUUID},
		},
		{
			"connection down",
			func(sudo bool) []string { return uuidArgv(t, DisconnectArgs, sudo) },
			[]string{nmcliPath, "connection", "down", "uuid", validUUID},
			[]string{"sudo", "-n", nmcliPath, "connection", "down", "uuid", validUUID},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name+"/sudo", func(t *testing.T) {
			if got := tc.build(true); !reflect.DeepEqual(got, tc.withSudo) {
				t.Errorf("argv =\n%q\nwant\n%q", got, tc.withSudo)
			}
		})
		t.Run(tc.name+"/direct", func(t *testing.T) {
			if got := tc.build(false); !reflect.DeepEqual(got, tc.noSudo) {
				t.Errorf("argv =\n%q\nwant\n%q", got, tc.noSudo)
			}
		})
	}
}

// The UUID gate is the sudoers wildcard's partner invariant: the app
// accepts ONLY canonical 8-4-4-4-12 hex, and the sole forgivable
// deviation is upper case, which it lower-cases before exec. Everything
// shaped like an argument injection, a path, or a shell metacharacter
// must die here, not at sudo.
func TestUUIDCommandsValidate(t *testing.T) {
	const upper = "AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"
	const lowered = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	builders := []struct {
		name  string
		build func(bool, string) ([]string, error)
	}{
		{"connect", ConnectArgs},
		{"disconnect", DisconnectArgs},
	}
	accepted := []struct {
		in   string
		want string
	}{
		{validUUID, validUUID},
		{upper, lowered},
	}
	rejected := []string{
		"",
		"nope",
		"a b",
		"../x",
		"0; rm",
		"11111111-2222-3333-4444-555555555555,",
		"11111111-2222-3333-4444-555555555555:",
		"11111111-2222-3333-4444-555555555555/",
		"11111111-2222-3333-4444-5555555555556",
		"1111111-2222-3333-4444-555555555555",
		"11111111-2222-3333-4444-55555555555",
		"111111112222-3333-4444-555555555555",
		"11111111:2222:3333:4444:555555555555",
		"gggggggg-2222-3333-4444-555555555555",
		"11111111-2222-3333-4444-55555555555g",
		"11111111-2222-3333-4444 555555555555",
		"11111111-2222-3333-4444-55555555555 ",
		"11111111-2222-3333-4444-555555555555\n",
	}
	for _, b := range builders {
		for _, tc := range accepted {
			t.Run(b.name+"/accept", func(t *testing.T) {
				argv, err := b.build(true, tc.in)
				if err != nil {
					t.Fatalf("canonical input rejected: %v", err)
				}
				if got := argv[len(argv)-1]; got != tc.want {
					t.Errorf("argv tail = %q, want %q", got, tc.want)
				}
			})
		}
		for _, bad := range rejected {
			t.Run(b.name+"/reject", func(t *testing.T) {
				argv, err := b.build(false, bad)
				if err == nil {
					t.Fatalf("bad input %q accepted, argv=%q", bad, argv)
				}
				if argv != nil {
					t.Errorf("rejected call must return nil argv, got %q", argv)
				}
				if !strings.Contains(err.Error(), "uuid") {
					t.Errorf("error must name the offending field, got: %v", err)
				}
			})
		}
	}
}
