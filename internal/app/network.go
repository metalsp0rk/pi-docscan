package app

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// The Network tab (issue #69): the Wi-Fi radio, the access points the
// adapter can see, and connect/disconnect for the networks
// NetworkManager already stores. The discipline is the Device tab's
// (devices.go) point for point: hardware stays behind Deps callbacks so
// this package never imports internal/network and never shells out,
// layout reads a cache only, and cmd/docscan adapts the nmcli client to
// the plain types below, mapping the nmcli error taxonomy onto the
// sentinels here.
//
// Wi-Fi passwords never pass through this layer: the panel activates only
// connections NetworkManager already stores, by UUID (spec § Security),
// and a network that needs a password is refused in words, not retried.

// The panel's vocabulary for the Wi-Fi radio switch. The wiring
// translates nmcli's "enabled"/"disabled" into these words.
const (
	RadioOn      = "on"
	RadioOff     = "off"
	RadioUnknown = "unknown"
)

// The stable Code strings a NetworkSnapshot carries (and a failed action
// returns). The first five are the shared nmcli taxonomy, so one word
// explains a panel state and a log line; the UI picks the fixed sentence
// for the code and never parses a message (spec § Errors the person
// sees). NetworkCodeNoWireless is the controller's own: nothing failed,
// this box simply has no Wi-Fi adapter to control.
const (
	NetworkCodeUnavailable  = "nm_unavailable"
	NetworkCodeNotRunning   = "nm_not_running"
	NetworkCodeDenied       = "nm_denied"
	NetworkCodeNeedsSecrets = "nm_needs_secrets"
	NetworkCodeFailed       = "nm_failed"
	NetworkCodeNoWireless   = "no_wifi_hw"
)

// NetworkError is one entry of the panel-side network taxonomy: the
// stable Code plus an app message for the log. The sentinels below are
// the only instances a network call ever returns; callers match them
// with errors.Is and read Code for the sentence.
type NetworkError struct {
	code string
	msg  string
}

// Error is the log-facing message, never the panel's line: the UI renders
// the fixed sentence for Code.
func (e *NetworkError) Error() string { return e.msg }

// Code is the stable string the snapshot carries for this failure.
func (e *NetworkError) Code() string { return e.code }

// The network sentinels, one per row of the issue #69 error taxonomy.
var (
	// ErrNetworkUnavailable means nmcli (or sudo) is not installed.
	ErrNetworkUnavailable = &NetworkError{code: NetworkCodeUnavailable, msg: "app: network control is not installed"}
	// ErrNetworkNotRunning means NetworkManager itself is down.
	ErrNetworkNotRunning = &NetworkError{code: NetworkCodeNotRunning, msg: "app: the network service is not running"}
	// ErrNetworkDenied means the operator's rules refuse the panel's
	// network commands (the sudoers contract is missing or too narrow).
	ErrNetworkDenied = &NetworkError{code: NetworkCodeDenied, msg: "app: network control is not allowed from the panel"}
	// ErrNetworkNeedsSecrets means the connection has no stored
	// password, and the panel has no way to ask for one.
	ErrNetworkNeedsSecrets = &NetworkError{code: NetworkCodeNeedsSecrets, msg: "app: that network needs a password"}
	// ErrNetworkFailed is the generic bucket: something answered no.
	ErrNetworkFailed = &NetworkError{code: NetworkCodeFailed, msg: "app: network control failed"}
)

// The honest refusals: states where acting would be fiction rather than a
// failure of the network itself.
var (
	// errNetworkNotWired refuses an action whose dependency is absent
	// (cmd wires none of them while network.control is off).
	errNetworkNotWired = errors.New("app: network control is not wired")
	// errNetworkDisabled refuses every action while the switch is off.
	errNetworkDisabled = errors.New("app: network control is disabled")
	// errNetworkNeedsName refuses an action aimed at no network at all.
	errNetworkNeedsName = errors.New("app: network name must not be empty")
	// errNetworkNotLoaded refuses connect and disconnect before the
	// first refresh: the controller has no connection list to resolve a
	// name against, and inventing one is the silently-good fiction the
	// spec bans.
	errNetworkNotLoaded = errors.New("app: network list is not loaded yet; refresh first")
	// errNetworkNoAddress refuses a saved connection the panel has no
	// UUID for: known, but not addressable from here.
	errNetworkNoAddress = errors.New("app: that saved connection cannot be addressed from the panel")
	// errNetworkNothingActive refuses a disconnect with nothing
	// attached to the wireless device.
	errNetworkNothingActive = errors.New("app: no network connection is active")
)

// NetworkAP is one visible NETWORK in the panel's own shape: one entry
// per SSID (hidden rows are keyed per BSSID), strongest signal first.
type NetworkAP struct {
	SSID      string   // network name; empty means a hidden network
	BSSID     string   // access point MAC address; the representative of its SSID
	Signal    int      // link quality 0-100 of that representative; -1 means unknown
	Security  []string // e.g. "WPA2"; empty means an open network
	Active    bool     // NM is using some access point of this network
	InUse     bool     // some access point of this network is in use by its device
	Saved     bool     // a saved connection carries this SSID as its NAME
	SavedUUID string   // that connection's UUID; empty means not addressable
}

// NetworkInfo is one composed reading of NetworkManager: what is
// installed, what is running, and what the wireless side looks like. The
// access-point list is deliberately not here — it is the expensive part.
type NetworkInfo struct {
	Available        bool     // the nmcli (and sudo) binaries are installed
	NMRunning        bool     // NetworkManager itself answers
	State            string   // NM's STATE field, verbatim
	Connectivity     string   // NM's CONNECTIVITY field, verbatim
	Radio            string   // RadioOn, RadioOff, or RadioUnknown
	WirelessDevice   string   // first Wi-Fi device; empty means no adapter
	ActiveConnection string   // connection attached to it; empty means none
	Connections      []string // saved Wi-Fi connection names
}

// NetworkSnapshot is the Network tab's whole view: everything one frame
// needs, read from the cache.
type NetworkSnapshot struct {
	Info   NetworkInfo // what NetworkManager said
	APs    []NetworkAP // visible access points, Saved fields joined
	Failed bool        // the last read failed; Code says how
	Code   string      // stable code, "" when all is well
}

// networkCache is the Network tab's in-memory view, fed asynchronously
// behind the Deps callbacks. Layout must never shell out (one nmcli call
// can take seconds), so it reads ONLY this cache — the contract
// devicesCache makes for the Device tab. saved is the join's left side:
// every saved Wi-Fi connection name, mapped to its UUID where the wiring
// could supply one ("" where it could not). loaded records that at least
// one refresh has completed, so an action never acts on an empty guess.
type networkCache struct {
	info     NetworkInfo
	aps      []NetworkAP
	saved    map[string]string
	failed   bool
	code     string
	infoBusy bool
	scanBusy bool
	loaded   bool
}

// Enabled reports whether the Network tab exists at all (network.control,
// issue #69). The UI renders the tab only when this is true, and
// cmd/docscan wires no network dependency when it is false.
func (c *Controller) Enabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Network.Control
}

// RequestNetworkRefresh starts an asynchronous network read — composed
// status plus the access-point list, in one goroutine — and returns
// immediately. Concurrent requests are ignored: one probe at a time, one
// spinner to watch. The cache is REPLACED by the outcome; a failed read
// keeps whatever the probe did manage to read (an honest partial) and
// records the code so the tab can name it. Safe from any goroutine,
// layout included; a controller with nothing wired does nothing.
func (c *Controller) RequestNetworkRefresh(ctx context.Context) {
	c.mu.Lock()
	if c.network.infoBusy || c.deps.NetworkStatus == nil {
		c.mu.Unlock()
		return
	}
	c.network.infoBusy = true
	status, listAPs, saved := c.deps.NetworkStatus, c.deps.NetworkAPs, c.deps.NetworkSaved
	c.mu.Unlock()
	c.notify()

	go func() {
		info, infoErr := status(ctx)
		var aps []NetworkAP
		var apsErr error
		if infoErr == nil && listAPs != nil {
			// The status read is the gate: with nmcli missing or
			// NetworkManager down, every later read fails the same way,
			// and the first answer is the one worth showing.
			aps, apsErr = listAPs(ctx, false)
		}
		uuids := fetchSaved(ctx, saved)
		c.mu.Lock()
		c.applyNetworkReadLocked(info, infoErr, uuids, aps, apsErr)
		c.mu.Unlock()
		c.notify()
	}()
}

// applyNetworkReadLocked replaces the cache with one refresh's outcome
// (must hold c.mu).
func (c *Controller) applyNetworkReadLocked(info NetworkInfo, infoErr error, uuids map[string]string, aps []NetworkAP, apsErr error) {
	c.network.infoBusy = false
	c.network.loaded = true
	c.network.info = info
	c.network.saved = composeSaved(info.Connections, uuids)
	c.network.aps = nil
	c.network.failed = false
	c.network.code = ""
	switch {
	case infoErr != nil:
		c.markNetworkFailureLocked(infoErr)
	case apsErr != nil:
		c.markNetworkFailureLocked(apsErr)
	default:
		c.network.aps = joinSaved(c.network.saved, aps)
	}
}

// RequestWifiScan starts an asynchronous forced rescan (the tab's
// "Re-scan") and returns immediately: the access-point list only, on its
// own busy flag, so a slow radio never blocks a status refresh. A
// successful scan replaces the list and clears a list failure; the info
// half of the snapshot stands as it was, and the next refresh re-paints
// the whole thing.
func (c *Controller) RequestWifiScan(ctx context.Context) {
	c.mu.Lock()
	if c.network.scanBusy || c.deps.NetworkAPs == nil {
		c.mu.Unlock()
		return
	}
	c.network.scanBusy = true
	listAPs, saved := c.deps.NetworkAPs, c.deps.NetworkSaved
	names := c.network.info.Connections // read-only: composeSaved copies
	c.mu.Unlock()
	c.notify()

	go func() {
		aps, err := listAPs(ctx, true)
		uuids := fetchSaved(ctx, saved)
		c.mu.Lock()
		c.network.scanBusy = false
		c.network.saved = composeSaved(names, uuids)
		if err != nil {
			c.network.aps = nil
			c.markNetworkFailureLocked(err)
		} else {
			c.network.aps = joinSaved(c.network.saved, aps)
			c.network.failed = false
			c.network.code = ""
		}
		c.mu.Unlock()
		c.notify()
	}()
}

// markNetworkFailureLocked records a failed network read (must hold
// c.mu). A failure outside the taxonomy still lands in the generic
// bucket: the panel has a sentence for every code, never for "unknown".
func (c *Controller) markNetworkFailureLocked(err error) {
	c.network.failed = true
	c.network.code = networkErrorCodeOr(err, NetworkCodeFailed)
}

// NetworkBusy reports a network read in flight, refresh or rescan. The
// panel wakes frames while it is true so the spinner turns.
func (c *Controller) NetworkBusy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.network.infoBusy || c.network.scanBusy
}

// NetworkSnapshot is the Network tab's only read: the cache, copied. It
// never shells out and never blocks — layout calls it every frame, the
// same discipline DeviceOptions keeps.
func (c *Controller) NetworkSnapshot() NetworkSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := NetworkSnapshot{
		Info:   copyNetworkInfo(c.network.info),
		APs:    copyNetworkAPs(c.network.aps),
		Failed: c.network.failed,
		Code:   c.network.code,
	}
	// Honest state rather than a failure: nmcli and NetworkManager are
	// both fine and this box simply has no wireless adapter, so the tab
	// must never say "failed" about working software.
	if !snap.Failed && snap.Code == "" &&
		snap.Info.Available && snap.Info.NMRunning && snap.Info.WirelessDevice == "" {
		snap.Code = NetworkCodeNoWireless
	}
	return snap
}

// --- actions ----------------------------------------------------------

// SetWifiRadio flips the Wi-Fi radio switch (the tab's toggle). It is
// SYNCHRONOUS like RestartScannerServices: the tap arrives in the UI's
// busy-tracked goroutine, and the caller gets the honest error there. The
// caller refreshes the tab afterwards (RequestNetworkRefresh) so the
// panel shows what the radio actually did.
func (c *Controller) SetWifiRadio(ctx context.Context, on bool) error {
	c.mu.Lock()
	fn, gate := c.deps.NetworkSetRadio, c.networkGateLocked()
	c.mu.Unlock()
	if gate != nil {
		return gate
	}
	if fn == nil {
		return errNetworkNotWired
	}
	if err := fn(ctx, on); err != nil {
		return networkActionError("wifi radio", err)
	}
	return nil
}

// ConnectNetwork activates the SAVED connection named ssid. The UUID is
// resolved from the cache FIRST: a name nothing saves is refused with
// ErrNetworkNeedsSecrets without shelling out, because the panel
// connects only to connections NetworkManager already stores and never
// carries a password (spec § Security).
func (c *Controller) ConnectNetwork(ctx context.Context, ssid string) error {
	c.mu.Lock()
	fn, gate := c.deps.NetworkConnect, c.networkGateLocked()
	uuid, target := c.connectTargetLocked(ssid)
	c.mu.Unlock()
	if gate != nil {
		return gate
	}
	if fn == nil {
		return errNetworkNotWired
	}
	if target != nil {
		return target
	}
	if err := fn(ctx, uuid); err != nil {
		return networkActionError("network connect", err)
	}
	return nil
}

// DisconnectNetwork deactivates the connection the wireless device is
// using. Resolving its UUID is the controller's job: the panel deals in
// network names and never sees a UUID.
func (c *Controller) DisconnectNetwork(ctx context.Context) error {
	c.mu.Lock()
	fn, gate := c.deps.NetworkDisconnect, c.networkGateLocked()
	uuid, target := c.activeTargetLocked()
	c.mu.Unlock()
	if gate != nil {
		return gate
	}
	if fn == nil {
		return errNetworkNotWired
	}
	if target != nil {
		return target
	}
	if err := fn(ctx, uuid); err != nil {
		return networkActionError("network disconnect", err)
	}
	return nil
}

// networkGateLocked answers the refusal every network action shares: the
// master switch is off (must hold c.mu).
func (c *Controller) networkGateLocked() error {
	if !c.cfg.Network.Control {
		return errNetworkDisabled
	}
	return nil
}

// connectTargetLocked resolves the tap's target: the UUID of the saved
// connection called ssid (must hold c.mu), or the honest refusal that
// says why there is none.
func (c *Controller) connectTargetLocked(ssid string) (string, error) {
	if ssid == "" {
		return "", errNetworkNeedsName
	}
	if !c.network.loaded {
		return "", errNetworkNotLoaded
	}
	uuid, saved := c.network.saved[ssid]
	switch {
	case !saved:
		return "", ErrNetworkNeedsSecrets
	case uuid == "":
		return "", errNetworkNoAddress
	default:
		return uuid, nil
	}
}

// activeTargetLocked resolves the active connection's UUID (must hold
// c.mu). The saved-name join is the controller's, so the UUID it produces
// never has to leave this layer.
func (c *Controller) activeTargetLocked() (string, error) {
	if !c.network.loaded {
		return "", errNetworkNotLoaded
	}
	name := c.network.info.ActiveConnection
	if name == "" {
		return "", errNetworkNothingActive
	}
	uuid, saved := c.network.saved[name]
	switch {
	case !saved:
		return "", errNetworkNothingActive
	case uuid == "":
		return "", errNetworkNoAddress
	default:
		return uuid, nil
	}
}

// --- helpers ----------------------------------------------------------

// fetchSaved calls the optional NetworkSaved dep (nil-safe: no dep, no
// UUIDs). It runs in the reader goroutine, never under the lock.
func fetchSaved(ctx context.Context, fn func(context.Context) map[string]string) map[string]string {
	if fn == nil {
		return nil
	}
	return fn(ctx)
}

// composeSaved builds the controller's saved-connection table: every
// saved Wi-Fi connection name, with its UUID where the wiring could
// supply one. A name without a UUID is still saved — it is simply not
// addressable from the panel, which says so instead of guessing.
func composeSaved(names []string, uuids map[string]string) map[string]string {
	out := make(map[string]string, len(names)+len(uuids))
	for _, n := range names {
		if n != "" {
			out[n] = ""
		}
	}
	for n, u := range uuids {
		if n != "" {
			out[n] = u
		}
	}
	return out
}

// joinSaved fills the Saved and SavedUUID fields the dependency leaves
// zero and merges the access-point flood into one row per network (the
// nmcli list is per BSSID; every real Wi-Fi picker shows per SSID):
// keyed by SSID, or by BSSID for the hidden rows a name can never key.
// The strongest-signal AP represents its network; Active and In-Use are
// hoisted from ALL BSSIDs of the SSID onto the representative, so the
// honest "connected" mark survives a merge onto a louder AP. The list
// is then ordered strongest signal first (stable; -1 unknowns last).
// A hidden-SSID row matches no saved name, so it is never offered as a
// network the person could join.
func joinSaved(saved map[string]string, aps []NetworkAP) []NetworkAP {
	if len(aps) == 0 {
		return nil
	}
	type slot struct {
		ap     NetworkAP
		active bool // hoisted: some BSSID of this key was active/in-use
	}
	var keys []string
	groups := map[string]*slot{}
	for _, ap := range aps {
		ap.Saved, ap.SavedUUID = false, ""
		key := ap.SSID
		if key == "" {
			key = "\x00" + ap.BSSID // hidden rows key on the MAC alone
		}
		g, ok := groups[key]
		if !ok {
			g = &slot{ap: ap}
			groups[key] = g
			keys = append(keys, key)
			continue
		}
		g.active = g.active || ap.Active || ap.InUse
		// -1 is "unknown": any known reading represents the network.
		better := ap.Signal > g.ap.Signal || (ap.Signal >= 0 && g.ap.Signal < 0)
		if better {
			g.ap = ap
		}
	}
	out := make([]NetworkAP, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		ap := g.ap
		ap.Active = ap.Active || g.active
		ap.InUse = ap.InUse || g.active
		if ap.SSID != "" {
			if uuid, ok := saved[ap.SSID]; ok {
				ap.Saved = true
				ap.SavedUUID = uuid
			}
		}
		out = append(out, ap)
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Signal, out[j].Signal
		if si == sj {
			return false // input order for ties, and for -1 against -1
		}
		if si < 0 {
			return false
		}
		if sj < 0 {
			return true
		}
		return si > sj
	})
	return out
}

// networkErrorCode resolves the code an error of the taxonomy carries,
// and "" for anything else.
func networkErrorCode(err error) string {
	var ne *NetworkError
	if errors.As(err, &ne) {
		return ne.code
	}
	return ""
}

// networkErrorCodeOr resolves the code for a failed read, falling back to
// the generic bucket rather than inventing a word the panel has no
// sentence for.
func networkErrorCodeOr(err error, fallback string) string {
	if code := networkErrorCode(err); code != "" {
		return code
	}
	return fallback
}

// networkActionError labels which tap failed. Wrapping keeps the
// sentinel matchable with errors.Is and its code readable with Code.
func networkActionError(op string, err error) error {
	return fmt.Errorf("app: %s: %w", op, err)
}

// copyNetworkInfo deep-copies the composed reading so a caller owns what
// it renders instead of reaching into the cache.
func copyNetworkInfo(in NetworkInfo) NetworkInfo {
	out := in
	out.Connections = append([]string(nil), in.Connections...)
	return out
}

// copyNetworkAPs deep-copies the access-point list, down to the security
// lists, for the same reason.
func copyNetworkAPs(aps []NetworkAP) []NetworkAP {
	if len(aps) == 0 {
		return nil
	}
	out := make([]NetworkAP, 0, len(aps))
	for _, ap := range aps {
		ap.Security = append([]string(nil), ap.Security...)
		out = append(out, ap)
	}
	return out
}
