// Package network is the panel's client for NetworkManager. The app
// never links libnm and never talks to D-Bus: NM speaks to us through
// exactly one channel — the fixed set of nmcli commands assembled by
// the builders in argv.go, run via `sudo -n` (the appliance path).
// Those argv shapes are the panel's narrow, statically verifiable
// contract: they match the canonical argv set and the sudoers rule in
// /etc/sudoers.d/docscan (issue #69 contracts), and the sudoers
// wildcard `[0-9a-f-]*` is paired with the strict UUID validation in
// ConnectArgs/DisconnectArgs — free-form text never enters argv
// (spec § Decisions: shell-out to pinned tools, mirroring
// scanimage/tesseract, and § Appliance: restart paths via sudo like
// scanner.services in cmd/docscan/wiring.go).
//
// Wi-Fi PSKs never pass through this package. Keys live only in NM's
// own storage (/etc/NetworkManager/system-connections, root 0600);
// the panel connects to connections ALREADY configured in NM, by
// UUID, and no command line we build carries a secret (spec §
// Security: no secret in process arguments). Raw nmcli stderr never
// reaches the panel either: callers get a stable code plus one fixed
// sentence, and stderr is folded into a capped single log line
// (spec § Errors the person sees).
package network

// RadioState is the state of the Wi-Fi radio switch as NM reports it.
type RadioState int

const (
	// RadioUnknown means nmcli printed something unrecognized (for
	// example "--"): we cannot tell.
	RadioUnknown RadioState = iota
	// RadioOn means the Wi-Fi radio is enabled.
	RadioOn
	// RadioOff means the Wi-Fi radio is disabled.
	RadioOff
)

// Status is one reading of NM's general status: is the service up,
// and what does it think the world looks like.
type Status struct {
	// Running is true when the RUNNING field reads "running".
	Running bool

	// State is the STATE field verbatim ("connected",
	// "connected (site only)", "--", ...).
	State string

	// Connectivity is the CONNECTIVITY field verbatim ("full",
	// "limited", "--", ...).
	Connectivity string
}

// Device is one row of `nmcli device status`.
type Device struct {
	// Interface is the device name, for example "wlan0".
	Interface string

	// Type is the device type, for example "wifi" or "ethernet".
	Type string

	// State is the device state, for example "connected".
	State string

	// Connection is the attached connection name; empty when nmcli
	// prints "--" (nothing attached).
	Connection string
}

// Connection is one configured NM connection — one entry of the panel's
// network list. Connect and Disconnect address these by UUID.
type Connection struct {
	// Name is the user-visible connection name.
	Name string

	// UUID is the stable identifier, lower-cased on the way to argv.
	UUID string

	// Type is the connection type, for example "wifi".
	Type string

	// Device is the device this profile is active on; empty when
	// nmcli prints "--" (inactive).
	Device string
}

// AccessPoint is one row of `nmcli device wifi list`.
type AccessPoint struct {
	// SSID is the network name, unescaped. Empty means a hidden-SSID
	// network — the row is kept; the panel labels it.
	SSID string

	// BSSID is the access point MAC address, unescaped.
	BSSID string

	// Signal is link quality, 0-100; -1 means unknown.
	Signal int

	// Security is the SECURITY field split on commas ("WPA2", or
	// "WPA2", "WPS", ...); empty means an open network.
	Security []string

	// Active is true when this is the connection NM is using.
	Active bool

	// InUse is true for the row currently in use by its device.
	InUse bool
}
