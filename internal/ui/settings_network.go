package ui

import (
	"errors"
	"image"
	"image/color"
	"strings"
	"sync"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// The Network tab (issue #69): the Wi-Fi radio, the access points the
// adapter can see, and connect/disconnect for the networks
// NetworkManager already stores. The Device tab is the pattern point for
// point (design standards: layout never blocks): every frame reads the
// controller's cached NetworkSnapshot — never nmcli — and every hardware
// action rides a tap into one busy-tracked goroutine that invalidates on
// completion. While a read is in flight the list is emptied, a spinner
// explains it, and the controls are muted AND drained.
//
// The person deals in network NAMES. UUIDs are the controller's private
// arithmetic: ConnectNetwork takes an SSID and resolves the saved
// connection's UUID from its own cache (spec § Security), so this file
// never even names the snapshot's saved-UUID field — a test pins that
// at the source. Likewise no error text ever reaches the panel: each
// failure shows the fixed sentence for the controller's stable code
// (spec § Errors the person sees).
//
// The tab itself EXISTS ONLY when ctrl.Enabled() (network.control); the
// strip is built per frame in settings.go, so nothing here may assume
// six-vs-seven cells.

// The Network tab's shipped strings (spec § The panel → Network). Label
// tests pin every one of these verbatim; renaming a word is a spec
// change first, code second.
const (
	// Busy lines: what the tab says while its own hardware waits.
	netBusyRadioOn    = "Turning Wi-Fi on…"
	netBusyRadioOff   = "Turning Wi-Fi off…"
	netBusyConnect    = "Connecting…"
	netBusyDisconnect = "Disconnecting…"
	netBusyScan       = "Scanning…"               // the Rescan tap (forced radio scan)
	netBusyRefresh    = "Searching for networks…" // any other read in flight

	// Status lines, in precedence order (see networkStatusLine).
	netStatusUnavailable  = "Network control is not installed."
	netStatusDenied       = "Network control is not allowed from the panel."
	netStatusNotRunning   = "The network service is not running."
	netStatusNoWireless   = "No wireless adapter was found."
	netStatusRadioOff     = "Wi-Fi is off." // also the radio-off result sentence
	netStatusNotConnected = "Not connected."

	// Action results.
	netRadioOnLine    = "Wi-Fi is on."
	netRadioOffLine   = "Wi-Fi is off."
	netLineConnectOK  = "Connected."
	netLineDisconnect = "Disconnected."

	// Fixed failure sentences (the stable-code taxonomy).
	netNeedsSecrets = "That network needs a password. Set it over SSH."
	netFailed       = "Network control failed. See the log."

	// Access-point rows.
	netHiddenAP   = "Hidden network"
	netEmptyScan  = "No networks found."
	netOpenAP     = "Open"
	netMarkConn   = "connected"
	netMarkSaved  = "saved"
	netRadioOn    = "On"  // the radio chip labels
	netRadioOffCh = "Off" // ("Off", not netStatusRadioOff — chips are chips)

	// Card and column titles.
	netCardWifi   = "Wi-Fi"
	netCardConn   = "Connection"
	netCardNets   = "Networks"
	netColNetwork = "Network"
	netColSignal  = "Signal"
	netColSec     = "Security"
	netColState   = "State"
)

// netRadioOpts is the Wi-Fi chip bar's two cells, in order.
var netRadioOpts = []string{netRadioOn, netRadioOffCh}

// The Network tab's three result-line slots (lines map keys): one line
// per card, so a radio answer never overwrites a connect answer.
const (
	netLineRadio = "radio"
	netLineConn  = "conn"
	netLineList  = "list"
)

// The Network tab's own busy keys (the Device tab's deviceTabState keys,
// same discipline). The forced radio scan reports through the
// controller instead: RequestWifiScan is fire-and-forget, so its busy
// flag lives there and rescanPending names the sentence here.
const (
	netKeyRadio      = "radio"
	netKeyConnect    = "connect"
	netKeyDisconnect = "disconnect"
)

// settingsNetworkState is the Network tab's widget and result state.
// Like deviceTabState, a mutex guards what async completions write
// (busy, lines); selection and the rescan intent are local UI state and
// ride into settingsSig, so every one of these writes wakes the panel
// (design standards: local writes wake too) while idle frames
// provably do not.
type settingsNetworkState struct {
	mu       sync.Mutex
	lines    map[string]string // netLine* key → the card's last sentence
	busy     map[string]bool   // netKey* → one of the tab's own actions runs
	selected string            // tapped saved AP's SSID ("" = none); a NAME, never a UUID
	// rescanPending records that the last spinner this tab started was
	// the Rescan button, so the busy sentence says "Scanning…" instead
	// of "Searching for networks…". Cleared when the controller's busy
	// flag drops (the controller itself ignores a second request).
	rescanPending bool
	rows          map[string]*widget.Clickable
	rescan        widget.Clickable
	connect       widget.Clickable
	disconnect    widget.Clickable
	radioChips    chipBar
	// Test seams (the railActive precedent): what the Networks card
	// laid out THIS frame. Derived from controller state every frame,
	// so they stay out of settingsSig.
	spinnerOn bool
	busyLine  string
}

func (n *settingsNetworkState) isBusy(key string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.busy[key]
}

func (n *settingsNetworkState) setBusy(key string, v bool) {
	n.mu.Lock()
	if n.busy == nil {
		n.busy = map[string]bool{}
	}
	n.busy[key] = v
	n.mu.Unlock()
}

func (n *settingsNetworkState) setLine(key, s string) {
	n.mu.Lock()
	if n.lines == nil {
		n.lines = map[string]string{}
	}
	n.lines[key] = s
	n.mu.Unlock()
}

func (n *settingsNetworkState) getLine(key string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lines[key]
}

func (n *settingsNetworkState) getSelected() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.selected
}

func (n *settingsNetworkState) setSelected(ssid string) {
	n.mu.Lock()
	n.selected = ssid
	n.mu.Unlock()
}

func (n *settingsNetworkState) pending() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.rescanPending
}

func (n *settingsNetworkState) setPending(v bool) {
	n.mu.Lock()
	n.rescanPending = v
	n.mu.Unlock()
}

func (n *settingsNetworkState) clickFor(ssid string) *widget.Clickable {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.rows == nil {
		n.rows = map[string]*widget.Clickable{}
	}
	c := n.rows[ssid]
	if c == nil {
		c = &widget.Clickable{}
		n.rows[ssid] = c
	}
	return c
}

func (n *settingsNetworkState) setSeam(spinner bool, line string) {
	n.mu.Lock()
	n.spinnerOn = spinner
	n.busyLine = line
	n.mu.Unlock()
}

func (n *settingsNetworkState) seam() (bool, string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.spinnerOn, n.busyLine
}

// --- cards ------------------------------------------------------------

// networkWifiCard: the radio switch. The chipBar shows the CURRENT radio
// (unknown presses neither chip); a tap runs SetWifiRadio through the
// deviceButton discipline — muted AND drained chips while it runs, and
// one busy sentence — and the caller's refresh afterwards re-paints the
// truth from the controller.
func (a *App) networkWifiCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	n := &st.settings.network
	snap := a.ctrl.NetworkSnapshot()
	busy := n.isBusy(netKeyRadio)
	return settingsCard(th, gtx, netCardWifi, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				n.radioChips.disable = busy // disabled means muted AND drained
				d, i := n.radioChips.layout(th, gtx, netRadioOpts, netRadioPressed(snap.Info.Radio))
				if i >= 0 { // drained while busy: chipBar never reports a tap then
					on := i == 0
					n.setBusy(netKeyRadio, true)
					n.setLine(netLineRadio, netTurningLine(on))
					go func() {
						defer func() { n.setBusy(netKeyRadio, false); a.invalidate() }()
						if err := a.ctrl.SetWifiRadio(a.runCtx, on); err != nil {
							n.setLine(netLineRadio, networkErrLine(err))
							return
						}
						if on {
							n.setLine(netLineRadio, netRadioOnLine)
						} else {
							n.setLine(netLineRadio, netRadioOffLine)
						}
						a.ctrl.RequestNetworkRefresh(a.runCtx)
					}()
				}
				return d
			}),
		}
		if line := n.getLine(netLineRadio); line != "" {
			children = append(children, layout.Rigid(txt(th, sizeSmallSp, T.faint, line).Layout))
		}
		return col.Layout(gtx, children...)
	})
}

// networkConnectionCard: one honest status line (the precedence table,
// spec § The panel → Network) and the Disconnect button — disabled
// (muted and drained) while nothing is connected, busy while working.
func (a *App) networkConnectionCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	n := &st.settings.network
	snap := a.ctrl.NetworkSnapshot()
	active := netIsActive(snap)
	return settingsCard(th, gtx, netCardConn, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(txt(th, sizeBodySp, T.text, networkStatusLine(snap)).Layout),
			a.netButton(th, n, netKeyDisconnect, netBusyDisconnect, "Disconnect",
				&n.disconnect, n.isBusy(netKeyDisconnect), !active, func() {
					if err := a.ctrl.DisconnectNetwork(a.runCtx); err != nil {
						n.setLine(netLineConn, networkErrLine(err))
						return
					}
					n.setLine(netLineConn, netLineDisconnect)
					a.ctrl.RequestNetworkRefresh(a.runCtx)
				}),
		}
		if line := n.getLine(netLineConn); line != "" {
			children = append(children, layout.Rigid(txt(th, sizeSmallSp, T.faint, line).Layout))
		}
		return col.Layout(gtx, children...)
	})
}

// networkNetworksCard: the access-point list with Rescan and Connect.
// While any controller read runs the list is EMPTY and a spinner with
// the busy sentence holds its place — the Device tab's pattern exactly.
func (a *App) networkNetworksCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	n := &st.settings.network
	snap := a.ctrl.NetworkSnapshot()
	ctrlBusy := a.ctrl.NetworkBusy()
	// The rescan intent only lives as long as the scan does; the frame
	// that sees the controller go idle settles it (a local write: it
	// rides settingsSig and wakes exactly once).
	if !ctrlBusy && n.pending() {
		n.setPending(false)
	}
	busyLine := netBusyRefresh
	if n.pending() {
		busyLine = netBusyScan
	}
	n.setSeam(ctrlBusy, busyLine) // test seam (the railActive precedent)

	return settingsCard(th, gtx, netCardNets, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				stack := layout.Stack{Alignment: layout.Center}
				children := []layout.StackChild{
					layout.Expanded(func(gtx layout.Context) layout.Dimensions {
						if ctrlBusy {
							// Empty list, a place for the spinner
							// to turn in (the device card's trick).
							return layout.Dimensions{Size: image.Point{Y: gtx.Dp(unit.Dp(56))}}
						}
						if len(snap.APs) == 0 {
							return txt(th, sizeBodySp, T.faint, netEmptyScan).Layout(gtx)
						}
						list := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
						rows := make([]layout.FlexChild, 0, len(snap.APs)+1)
						rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return a.netAPRow(th, gtx, netColNetwork, netColSignal, netColSec,
								netColState, T.faint, T.faint, T.faint)
						}))
						selected := n.getSelected()
						for _, ap := range snap.APs {
							ap := ap
							sel := ap.Saved && selected != "" && selected == ap.SSID
							nameCol := T.text
							if sel {
								nameCol = T.primary // the tap highlight (primary tint)
							}
							rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								dims, clicked := tapRowPadded(gtx, n.clickFor(ap.SSID),
									func(gtx layout.Context) layout.Dimensions {
										return a.netAPRow(th, gtx, apNameText(ap),
											apSignalText(ap), apSecurityText(ap), apMarkText(ap),
											nameCol, T.faint, apMarkColor(ap))
									})
								if clicked {
									// No drag claim anywhere: rows are
									// buttons, nothing else (widget.List
									// tap-death rule, design standards).
									switch {
									case ap.Saved && sel:
										n.setSelected("") // tap again to let go
									case ap.Saved:
										n.setSelected(ap.SSID) // a NAME; the UUID stays the controller's
									default:
										n.setLine(netLineList, netNeedsSecrets)
									}
								}
								return dims
							}))
						}
						return list.Layout(gtx, rows...)
					}),
				}
				if ctrlBusy {
					children = append(children, layout.Stacked(func(gtx layout.Context) layout.Dimensions {
						row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
						return row.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return spinner(gtx, unit.Dp(24), T.primary)
							}),
							layout.Rigid(txt(th, sizeBodySp, T.faint, busyLine).Layout),
						)
					}))
				}
				return stack.Layout(gtx, children...)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
				return row.Layout(gtx,
					// Rescan: the controller serializes its own reads,
					// so NetworkBusy is the honest busy condition; the
					// button drains its clicks while ANY read runs.
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							if ctrlBusy {
								lbl := "Rescan"
								if n.pending() {
									lbl = netBusyScan
								}
								return inert(th, gtx, &n.rescan, lbl, sizeSmallSp)
							}
							dims, clicked := tapButton(th, gtx, &n.rescan, "Rescan", T.surface, T.text, sizeSmallSp)
							if clicked {
								n.setPending(true)
								a.ctrl.RequestWifiScan(a.runCtx)
							}
							return dims
						})
					}),
					a.netButton(th, n, netKeyConnect, netBusyConnect, "Connect",
						&n.connect, n.isBusy(netKeyConnect), n.getSelected() == "", func() {
							ssid := n.getSelected()
							if err := a.ctrl.ConnectNetwork(a.runCtx, ssid); err != nil {
								n.setLine(netLineList, networkErrLine(err))
								return
							}
							n.setSelected("")
							n.setLine(netLineList, netLineConnectOK)
							a.ctrl.RequestNetworkRefresh(a.runCtx)
						}),
				)
			}),
		}
		if line := n.getLine(netLineList); line != "" {
			children = append(children, layout.Rigid(txt(th, sizeSmallSp, T.faint, line).Layout))
		}
		return col.Layout(gtx, children...)
	})
}

// netAPRow lays one Networks-card row (or its header): name left; right,
// three honest slots — signal ("N%" or nothing), security, state mark.
// chipPad on every cell, and a row is a tapRowPadded button — never a
// drag claim.
func (a *App) netAPRow(th *material.Theme, gtx layout.Context, name, signal, sec, mark string, nameCol, detailCol, markCol color.NRGBA) layout.Dimensions {
	row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
	return row.Layout(gtx,
		layout.Rigid(txt(th, sizeBodySp, nameCol, name).Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			inner := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
			return inner.Layout(gtx,
				layout.Rigid(txt(th, sizeSmallSp, detailCol, signal).Layout),
				layout.Rigid(txt(th, sizeSmallSp, detailCol, sec).Layout),
				layout.Rigid(txt(th, sizeSmallSp, markCol, mark).Layout),
			)
		}),
	)
}

// netButton is deviceButton's sibling with the busy and disabled
// conditions handed in: busy renders the tab's own pinned sentence,
// disabled renders the plain name — both muted AND drained (design
// standards: the look never leaks a tap into the controller).
func (a *App) netButton(th *material.Theme, n *settingsNetworkState, key, busyLabel, label string, b *widget.Clickable, busy, disabled bool, run func()) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			switch {
			case busy:
				return inert(th, gtx, b, busyLabel, sizeSmallSp)
			case disabled:
				return inert(th, gtx, b, label, sizeSmallSp)
			}
			dims, clicked := tapButton(th, gtx, b, label, T.surface, T.text, sizeSmallSp)
			if clicked {
				n.setBusy(key, true)
				go func() {
					defer func() { n.setBusy(key, false); a.invalidate() }()
					run()
				}()
			}
			return dims
		})
	})
}

// --- pure panel words ---------------------------------------------------

// netRadioPressed answers which chip wears the press for a radio state;
// "" (unknown) presses neither.
func netRadioPressed(radio string) string {
	switch radio {
	case app.RadioOn:
		return netRadioOn
	case app.RadioOff:
		return netRadioOffCh
	}
	return ""
}

// netTurningLine is the radio card's busy sentence for a direction.
func netTurningLine(on bool) string {
	if on {
		return netBusyRadioOn
	}
	return netBusyRadioOff
}

// netCodeLine answers the fixed sentence for the codes the status line
// shows directly (the table's first four rows), "" for the rest.
func netCodeLine(code string) string {
	switch code {
	case app.NetworkCodeUnavailable:
		return netStatusUnavailable
	case app.NetworkCodeDenied:
		return netStatusDenied
	case app.NetworkCodeNotRunning:
		return netStatusNotRunning
	case app.NetworkCodeNoWireless:
		return netStatusNoWireless
	}
	return ""
}

// networkSentence maps any stable code to its fixed sentence. The panel
// shows THESE words for a failure, never a wrapped error message
// (spec § Errors the person sees).
func networkSentence(code string) string {
	if s := netCodeLine(code); s != "" {
		return s
	}
	if code == app.NetworkCodeNeedsSecrets {
		return netNeedsSecrets
	}
	return netFailed
}

// networkErrLine answers the line for a failed action. A refusal the
// taxonomy has no code for (an unwired dependency — unreachable from
// this tab, honest as a last word) still gets a fixed sentence.
func networkErrLine(err error) string {
	var ne *app.NetworkError
	if errors.As(err, &ne) {
		return networkSentence(ne.Code())
	}
	return netFailed
}

// netIsActive is the single reading the status row and the Disconnect
// button's enable rule share: the panel may say "connected" only when no
// code outranks the wireless reading and the radio is not off (the
// precedence table puts radio-off above the connected row).
func netIsActive(snap app.NetworkSnapshot) bool {
	return !snap.Failed && netCodeLine(snap.Code) == "" &&
		snap.Info.Radio != app.RadioOff && snap.Info.ActiveConnection != ""
}

// networkStatusLine is the Connection card's one line, in the spec's
// precedence: unavailable > denied > not-running > no-wireless >
// radio-off > connected > not-connected. The first four ride the
// snapshot's stable Code; the rest read Info and Radio.
func networkStatusLine(snap app.NetworkSnapshot) string {
	if s := netCodeLine(snap.Code); s != "" {
		return s
	}
	if snap.Failed {
		return networkSentence(snap.Code) // any other failed read, by code
	}
	if netIsActive(snap) {
		return "Connected to " + snap.Info.ActiveConnection + "."
	}
	if snap.Info.Radio == app.RadioOff {
		return netStatusRadioOff
	}
	return netStatusNotConnected
}

// apNameText: the network's name, in the person's words; an empty SSID
// is a hidden network, not a blank row.
func apNameText(ap app.NetworkAP) string {
	if ap.SSID == "" {
		return netHiddenAP
	}
	return ap.SSID
}

// apSignalText is the link quality as "N%"; the unknown sentinel shows
// nothing rather than a number the adapter never reported.
func apSignalText(ap app.NetworkAP) string {
	if ap.Signal < 0 {
		return ""
	}
	return itoa(ap.Signal) + "%"
}

// apSecurityText names how the network locks its door: open networks
// say so; otherwise the security flags join with "+".
func apSecurityText(ap app.NetworkAP) string {
	if len(ap.Security) == 0 {
		return netOpenAP
	}
	return strings.Join(ap.Security, "+")
}

// apMarkText: the row's state mark — connected outranks saved, saved
// outranks nothing (and an unsaved row gets no mark and no Connect).
func apMarkText(ap app.NetworkAP) string {
	switch {
	case ap.InUse:
		return netMarkConn
	case ap.Saved:
		return netMarkSaved
	}
	return ""
}

// apMarkColor puts the marks on the token set: connected is a fact (ok),
// saved is an offer (primary).
func apMarkColor(ap app.NetworkAP) color.NRGBA {
	switch {
	case ap.InUse:
		return T.ok
	case ap.Saved:
		return T.primary
	}
	return T.faint
}
