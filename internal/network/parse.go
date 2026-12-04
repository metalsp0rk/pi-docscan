package network

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// nmcli terse ("-t") output is one record per line, fields joined by
// UNESCAPED colons; a colon inside a value is printed \: and a literal
// backslash \\ (contracts § nmcli terse-mode parsing rules). SplitTerse
// is the one decoder; every Parse* goes through it, so escaping is
// handled exactly once.
//
// Parser stance: a row whose field count disagrees with the -f list is
// a contract break (wrong nmcli version, wrong command) and fails the
// parse with an error — but a row that is merely odd (empty SSID,
// non-numeric signal, unidentifiable key field) never kills the list:
// one weird access point must not take the whole Wi-Fi tab down.

const (
	valueRunning = "running"
	valueYes     = "yes"
	valueDashed  = "--"
)

// SplitTerse splits one terse-mode line on unescaped colons and
// unescapes each field: \: becomes a literal colon, \\ a literal
// backslash. A trailing lone backslash is kept as a literal. An empty
// line yields the single empty field [""].
func SplitTerse(line string) []string {
	var fields []string
	var field strings.Builder
	for i := 0; i < len(line); {
		switch line[i] {
		case '\\':
			if i+1 < len(line) {
				field.WriteByte(line[i+1])
				i += 2
			} else {
				field.WriteByte('\\')
				i++
			}
		case ':':
			fields = append(fields, field.String())
			field.Reset()
			i++
		default:
			// Multi-byte UTF-8 bytes contain neither 0x5C nor 0x3A,
			// so the byte-wise copy never splits a rune.
			field.WriteByte(line[i])
			i++
		}
	}
	return append(fields, field.String())
}

// ParseStatus reads `nmcli -t -f RUNNING,STATE,CONNECTIVITY general
// status`: one row of three fields. STATE and CONNECTIVITY are kept
// verbatim ("--" included) for display and logging.
func ParseStatus(out string) (Status, error) {
	for _, line := range contentLines(out) {
		f := SplitTerse(line)
		if len(f) != len(statusFields) {
			return Status{}, fieldCountErr("general status", len(statusFields), line)
		}
		return Status{Running: f[0] == valueRunning, State: f[1], Connectivity: f[2]}, nil
	}
	return Status{}, errors.New("network: nmcli general status produced no fields")
}

// ParseRadio reads `nmcli -t radio wifi`: a single field, "enabled" or
// "disabled". Anything else (for example "--") is RadioUnknown.
func ParseRadio(out string) (RadioState, error) {
	for _, line := range contentLines(out) {
		f := SplitTerse(line)
		if len(f) != 1 {
			return RadioUnknown, fieldCountErr("radio wifi", 1, line)
		}
		switch f[0] {
		case "enabled":
			return RadioOn, nil
		case "disabled":
			return RadioOff, nil
		default:
			return RadioUnknown, nil
		}
	}
	return RadioUnknown, errors.New("network: nmcli radio wifi produced no fields")
}

// ParseDeviceStatus reads `nmcli -t -f DEVICE,TYPE,STATE,CONNECTION
// device status`: one device per row. CONNECTION "--" normalizes to
// "". A row with an empty DEVICE is unidentifiable and silently
// dropped; a wrong field count fails the parse.
func ParseDeviceStatus(out string) ([]Device, error) {
	var devices []Device
	for _, line := range contentLines(out) {
		f := SplitTerse(line)
		if len(f) != len(deviceFields) {
			return nil, fieldCountErr("device status", len(deviceFields), line)
		}
		dev := Device{Interface: f[0], Type: f[1], State: f[2], Connection: noneToEmpty(f[3])}
		if dev.Interface == "" {
			continue
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

// ParseConnections reads `nmcli -t -f NAME,UUID,TYPE,DEVICE connection
// show`: one profile per row. DEVICE "--" (inactive) normalizes to "".
// A row with an empty NAME or UUID is silently dropped — the panel
// addresses connections by UUID, so an unnamed or unaddressable row is
// dead weight at best. A wrong field count fails the parse.
func ParseConnections(out string) ([]Connection, error) {
	var conns []Connection
	for _, line := range contentLines(out) {
		f := SplitTerse(line)
		if len(f) != len(connectionFields) {
			return nil, fieldCountErr("connection show", len(connectionFields), line)
		}
		conn := Connection{Name: f[0], UUID: f[1], Type: f[2], Device: noneToEmpty(f[3])}
		if conn.Name == "" || conn.UUID == "" {
			continue
		}
		conns = append(conns, conn)
	}
	return conns, nil
}

// ParseWifiList reads `nmcli -t -f SSID,BSSID,SIGNAL,SECURITY,ACTIVE,
// IN-USE device wifi list`: one access point per row. Rules from the
// contracts: an empty SSID is a hidden network and the row is kept;
// SECURITY is a comma-separated list, empty means open; SIGNAL "--" or
// non-numeric becomes -1; ACTIVE and IN-USE read yes/no/-- in terse
// mode, and only "yes" is true. A wrong field count fails the parse —
// everything else merely bends the row.
func ParseWifiList(out string) ([]AccessPoint, error) {
	var aps []AccessPoint
	for _, line := range contentLines(out) {
		f := SplitTerse(line)
		if len(f) != len(wifiFields) {
			return nil, fieldCountErr("device wifi list", len(wifiFields), line)
		}
		aps = append(aps, AccessPoint{
			SSID:     f[0],
			BSSID:    f[1],
			Signal:   parseSignal(f[2]),
			Security: splitSecurity(f[3]),
			Active:   isYes(f[4]),
			InUse:    isYes(f[5]),
		})
	}
	return aps, nil
}

// contentLines splits command output into non-empty lines, tolerating
// CRLF and trailing newlines.
func contentLines(out string) []string {
	out = strings.ReplaceAll(out, "\r\n", "\n")
	out = strings.ReplaceAll(out, "\r", "\n")
	var lines []string
	for _, ln := range strings.Split(out, "\n") {
		if ln != "" {
			lines = append(lines, ln)
		}
	}
	return lines
}

// parseSignal turns the SIGNAL field into 0-100 or the -1 unknown
// sentinel ("--", empty, garbage all read as unknown).
func parseSignal(field string) int {
	n, err := strconv.Atoi(field)
	if err != nil {
		return -1
	}
	return n
}

// splitSecurity unpacks the comma-separated SECURITY list; an empty
// field is an open network (nil list). Empty members are dropped.
func splitSecurity(field string) []string {
	if field == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(field, ",") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// isYes is the only affirmative nmcli prints in terse mode; "no" and
// "--" are both false.
func isYes(field string) bool {
	return field == valueYes
}

// noneToEmpty normalizes nmcli's "--" placeholder to the empty string.
func noneToEmpty(field string) string {
	if field == valueDashed {
		return ""
	}
	return field
}

// fieldCountErr is the contract-break error: nmcli answered with a
// different shape than the -f list promised, which is a programming or
// versioning fault, not flaky data.
func fieldCountErr(cmd string, want int, line string) error {
	return fmt.Errorf("network: nmcli %s: got %d fields, want %d in %q (nmcli version drift?)", cmd, len(SplitTerse(line)), want, line)
}
