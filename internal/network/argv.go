package network

import (
	"fmt"
	"strings"
)

// The builders here are the ONLY place argv is ever assembled in this
// package, and they are pure — no filesystem, no processes, no state.
// Their output is pinned one-for-one against the canonical argv set in
// the issue #69 contracts; argv_test.go is the sudoers cross-check: if
// a builder changes, /etc/sudoers.d/docscan changes in the same commit
// or sudo refuses the command.

// nmcliPath is the pinned nmcli binary. The shipped sudoers rule
// matches this exact path, so PATH luck must never change what runs.
const nmcliPath = "/usr/bin/nmcli"

// sudoBinary is invoked by bare name (resolved via PATH), mirroring the
// systemctl/rc-service lookups of the scanner.services restart path in
// cmd/docscan/wiring.go. The sudoers rule constrains the nmcli command
// line, not sudo's own path.
const sudoBinary = "sudo"

// The -f field lists are the single source of truth shared by builders
// and parsers: argv builders join them, parsers assert their arity.
// Changing one changes the sudoers rule and the fixtures together.
var (
	statusFields     = []string{"RUNNING", "STATE", "CONNECTIVITY"}
	deviceFields     = []string{"DEVICE", "TYPE", "STATE", "CONNECTION"}
	connectionFields = []string{"NAME", "UUID", "TYPE", "DEVICE"}
	wifiFields       = []string{"SSID", "BSSID", "SIGNAL", "SECURITY", "ACTIVE", "IN-USE"}
)

// StatusArgs builds `nmcli -t -f RUNNING,STATE,CONNECTIVITY general
// status` — the NM liveness and connectivity reading.
func StatusArgs(sudo bool) []string {
	return terseArgs(sudo, statusFields, "general", "status")
}

// RadioGetArgs builds `nmcli -t radio wifi` — the radio switch reading
// ("enabled" or "disabled" in terse mode).
func RadioGetArgs(sudo bool) []string {
	return append(baseArgs(sudo), "-t", "radio", "wifi")
}

// RadioSetArgs builds `nmcli radio wifi on` or `... off` — the radio
// switch write.
func RadioSetArgs(sudo, on bool) []string {
	state := "off"
	if on {
		state = "on"
	}
	return append(baseArgs(sudo), "radio", "wifi", state)
}

// DeviceStatusArgs builds `nmcli -t -f DEVICE,TYPE,STATE,CONNECTION
// device status` — the device table.
func DeviceStatusArgs(sudo bool) []string {
	return terseArgs(sudo, deviceFields, "device", "status")
}

// ConnectionsArgs builds `nmcli -t -f NAME,UUID,TYPE,DEVICE connection
// show` — every configured connection.
func ConnectionsArgs(sudo bool) []string {
	return terseArgs(sudo, connectionFields, "connection", "show")
}

// WifiListArgs builds `nmcli -t -f SSID,BSSID,SIGNAL,SECURITY,ACTIVE,
// IN-USE device wifi list --rescan yes|no`. The rescan argument is part
// of the sudoers contract, so both spellings are enumerated here and
// nothing else.
func WifiListArgs(sudo, rescan bool) []string {
	r := "no"
	if rescan {
		r = "yes"
	}
	return terseArgs(sudo, wifiFields, "device", "wifi", "list", "--rescan", r)
}

// ConnectArgs builds `nmcli connection up uuid <uuid>`. The uuid must
// be canonical 8-4-4-4-12 hex; it is lower-cased here and nowhere
// else. This validation is the partner invariant of the sudoers
// wildcard `[0-9a-f-]*` (contracts § Canonical sudoers file): the app
// is stricter than the wildcard, so nothing free-form reaches root.
func ConnectArgs(sudo bool, uuid string) ([]string, error) {
	return connectionUpDownArgs(sudo, "up", uuid)
}

// DisconnectArgs builds `nmcli connection down uuid <uuid>`, with the
// same strict uuid validation as ConnectArgs.
func DisconnectArgs(sudo bool, uuid string) ([]string, error) {
	return connectionUpDownArgs(sudo, "down", uuid)
}

// connectionUpDownArgs is the shared shape: connection {up,down} uuid
// <validated-lowercase-uuid>.
func connectionUpDownArgs(sudo bool, verb, uuid string) ([]string, error) {
	id, err := normalizeUUID(uuid)
	if err != nil {
		return nil, err
	}
	return append(baseArgs(sudo), "connection", verb, "uuid", id), nil
}

// baseArgs is argv's root: the pinned nmcli, prefixed with "sudo -n"
// only when the caller asked for the appliance path.
func baseArgs(sudo bool) []string {
	if sudo {
		return []string{"sudo", "-n", nmcliPath}
	}
	return []string{nmcliPath}
}

// terseArgs adds nmcli's terse flags (-t) and an explicit -f field
// list before the subcommand words, so every parsed row has a
// deterministic field count.
func terseArgs(sudo bool, fields []string, cmd ...string) []string {
	argv := baseArgs(sudo)
	argv = append(argv, "-t", "-f", strings.Join(fields, ","))
	return append(argv, cmd...)
}

// normalizeUUID validates uuid strictly and returns it lower-cased:
// canonical 8-4-4-4-12 hex, upper-case accepted only so it can be
// lower-cased before exec. The check mirrors internal/config's
// isUnitName/isUUID byte-class loop (validate.go) — deliberately no
// regexp, deliberately no free-form acceptance. Anything that fails
// here never becomes argv.
func normalizeUUID(uuid string) (string, error) {
	if !isCanonicalUUID(uuid) {
		return "", fmt.Errorf("network: uuid %q is not canonical 8-4-4-4-12 hex; refusing to build argv", uuid)
	}
	return strings.ToLower(uuid), nil
}

// isCanonicalUUID accepts exactly 36 characters: hex digits with dashes
// at 8, 13, 18 and 23.
func isCanonicalUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}
