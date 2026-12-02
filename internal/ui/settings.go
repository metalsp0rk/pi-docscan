package ui

import (
	"fmt"
	"image"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// Settings: the gear, not a fifth scan-path mode (spec § The panel →
// Settings). Four tabs (issue #58): Device, Pipeline, Destinations,
// Profiles. Back in the header always leaves Settings; a sub-menu's Back
// returns to its tab.

const (
	tabDevice = iota
	tabPipeline
	tabDestinations
	tabProfiles
)

var tabNames = []string{"Device", "Pipeline", "Destinations", "Profiles"}

type settingsState struct {
	back widget.Clickable

	// Scroll state WITHOUT a drag gesture (see settingsScroll):
	// wheel/trackpad offset, page buttons, last frame's measured
	// content height. scrollTag is the wheel hit-area's event tag.
	scrollY          int
	contentH         int
	lastTab          int
	lastOptsFor      string
	scrollTag        *scrollArea
	pageUp, pageDown widget.Clickable
	railActive       bool // arrows laid out this frame (test seam)
	vpH              int  // viewport height, for the rail's page step

	// Tab bar: one row of four fixed-width cells (design standards:
	// chipGrid, the same control everywhere).
	tab  int
	tabs chipBar

	device   deviceTabState
	pipeline pipelineTabState
	dests    settingsDestState
	profiles settingsProfileState
}

// scrollArea is the Settings viewport's wheel-scroll event tag. It
// filters ONLY pointer.Scroll. A drag-claiming gesture over the content
// area — the scrolling list it replaced — grabs any pointer that
// wobbles past 3dp mid-press (gesture.go: touchSlop=3, then GrabCmd)
// and the grab cancels the button underneath: taps vanish on mouse
// wobble and on EVERY touch press. A scroll-only filter never claims
// presses, so taps belong to the buttons alone.
type scrollArea struct{}

// --- tab state -------------------------------------------------------------

// deviceTabState: connected scanner + status up top, the device list to
// tap-select, three honest maintenance buttons at the bottom. Async
// actions follow the destination-test pattern: one busy flag per action
// (muted AND drained while running), one sentence of result.
type deviceTabState struct {
	mu                     sync.Mutex
	retry, rescan, restart widget.Clickable
	rows                   map[string]*widget.Clickable
	busy                   map[string]bool
	line                   string
}

func (d *deviceTabState) clickFor(name string) *widget.Clickable {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.rows == nil {
		d.rows = map[string]*widget.Clickable{}
	}
	c := d.rows[name]
	if c == nil {
		c = &widget.Clickable{}
		d.rows[name] = c
	}
	return c
}

func (d *deviceTabState) isBusy(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.busy[key]
}

func (d *deviceTabState) setBusy(key string, v bool) {
	d.mu.Lock()
	if d.busy == nil {
		d.busy = map[string]bool{}
	}
	d.busy[key] = v
	d.mu.Unlock()
}

func (d *deviceTabState) setLine(s string) {
	d.mu.Lock()
	d.line = s
	d.mu.Unlock()
}

func (d *deviceTabState) getLine() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.line
}

// pipelineTabState: three stage rows (tap = on/off toggle), each with an
// Options button; optsFor names the open sub-menu ("" = none). Edits
// target the ACTIVE profile (issue #58).
type pipelineTabState struct {
	deskew, sharpen, text             widget.Clickable
	optsDeskew, optsSharpen, optsText widget.Clickable
	backFromOpts                      widget.Clickable
	modeBars                          [1]chipBar
	optsFor                           string
}

// settingsProfileState: the scrollable list (tap = select), the four
// buttons, the delete confirmation, one result sentence, and the
// size/mode/resolution editor for the selected profile. All keys are
// profile IDs (issue #58: names are display-only).
type settingsProfileState struct {
	selected   string
	rows       []widget.Clickable
	newOne     widget.Clickable
	deleteBtn  widget.Clickable
	apply      widget.Clickable
	update     widget.Clickable
	confirmYes widget.Clickable
	confirmNo  widget.Clickable
	confirming bool
	note       string
	noteBad    bool

	// Editor grids (design standards: fixed 3-wide cells via chipGrid).
	sizeBars [3]chipBar // up to 9 short-list sizes
	modeBars [1]chipBar
	resBars  [1]chipBar
}

// settingsDestState lists destinations with async test state. Tests answer
// "does the host respond" (spec § Settings); the panel shows exactly one
// sentence per outcome, never details.
type settingsDestState struct {
	mu    sync.Mutex
	cells []settingsDestCells
	lines map[string]string
	busy  map[string]bool
}

type settingsDestCells struct {
	use, makeDefault, test widget.Clickable
}

func (s *settingsDestState) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lines == nil {
		s.lines = map[string]string{}
		s.busy = map[string]bool{}
	}
}

func (s *settingsDestState) isBusy(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy[name]
}

func (s *settingsDestState) setBusy(name string, v bool) {
	s.mu.Lock()
	s.busy[name] = v
	s.mu.Unlock()
}

// queueListState carries the shared queue list (Ready badge sheet). Rows
// are SQLite-backed, so they are cached briefly against per-frame refresh.
type queueListState struct {
	rows   []app.QueueRow
	cached time.Time
	err    string
	cells  []queueRowClicks
}

type queueRowClicks struct {
	retry, discard widget.Clickable
}

// --- screen ------------------------------------------------------------------

// layoutSettings renders the Settings screen: header, tab bar, and one
// scrolling column carrying the active tab's cards.
func (a *App) layoutSettings(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	sst := &st.settings
	sst.dests.init()
	before := a.settingsSig(st)
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		flex.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				d := row.Layout(gtx,
					layout.Rigid(txt(th, sizeTitleSp, T.text, "Settings").Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButton(th, gtx, &sst.back, "Back", T.surface, T.text, sizeBodySp)
						if clicked {
							a.ctrl.CloseSettings()
						}
						return d
					}),
				)
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, i := sst.tabs.layout(th, gtx, tabNames, tabNames[sst.tab])
				if i >= 0 {
					sst.tab = i
				}
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.settingsScroll(th, st, gtx)
			}),
		)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	})
	// Local state is not controller state: switching tabs, selecting a
	// row, or opening a confirmation changes nothing the controller knows
	// about, so notify() never fires and the frame that CONSUMED the tap
	// has already committed to painting the old colors. Without this
	// wake the panel sits on the stale frame until the next unrelated
	// event (issue #58 live-usage report: "clicking doesn't always
	// update"). The signature captures everything the tabs paint from
	// local state; any write during layout (which is synchronous) shows
	// up as a diff and schedules the repaint.
	if after := a.settingsSig(st); after != before {
		a.invalidate()
	}
}

// settingsSig flattens every piece of Settings-local state that affects
// painting into one comparable string. Map keys are sorted so two equal
// states always hash equal (random map order would invalidate every
// frame and spin the loop).
func (a *App) settingsSig(st *panelState) string {
	s := &st.settings
	s.dests.mu.Lock()
	lines := make([]string, 0, len(s.dests.lines))
	for k, v := range s.dests.lines {
		lines = append(lines, k+"\x00"+v)
	}
	busy := make([]string, 0, len(s.dests.busy))
	for k, v := range s.dests.busy {
		busy = append(busy, fmt.Sprintf("%s\x00%v", k, v))
	}
	s.dests.mu.Unlock()
	sort.Strings(lines)
	sort.Strings(busy)
	s.device.mu.Lock()
	devLine := s.device.line
	s.device.mu.Unlock()
	p := &s.profiles
	return fmt.Sprintf("%d|%s|%s|%s|%v|%v|%v|%v|%v|%s|%s|%s|%d|%d",
		s.tab,
		s.pipeline.optsFor,
		p.selected, p.note, p.confirming, p.noteBad,
		s.device.isBusy("retry"), s.device.isBusy("rescan"), s.device.isBusy("restart"),
		devLine,
		strings.Join(lines, "\x01"), strings.Join(busy, "\x01"),
		len(p.rows), len(s.tabs.clicks))
}

// tabCards builds the active tab's cards as closures over this frame.
func (a *App) tabCards(th *material.Theme, st *panelState) []layout.Widget {
	switch st.settings.tab {
	case tabDevice:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.deviceStatusCard(th, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.deviceListCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.deviceMaintenanceCard(th, st, gtx) },
		}
	case tabPipeline:
		if st.settings.pipeline.optsFor != "" {
			return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
				return a.pipelineOptionsCard(th, st, gtx)
			}}
		}
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return a.pipelineStagesCard(th, st, gtx)
		}}
	case tabDestinations:
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return a.destinationsCard(th, st, gtx)
		}}
	default:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.profilesListCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.profilesEditorCard(th, st, gtx) },
		}
	}
}

func (a *App) settingsScroll(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	sst := &st.settings
	if sst.scrollTag == nil {
		sst.scrollTag = new(scrollArea)
	}
	vpW, vpH := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if vpW <= 0 || vpH <= 0 {
		return layout.Dimensions{}
	}
	sst.vpH = vpH
	// A new tab or sub-menu starts at the top of its own content.
	if sst.tab != sst.lastTab || sst.pipeline.optsFor != sst.lastOptsFor {
		sst.lastTab, sst.lastOptsFor = sst.tab, sst.pipeline.optsFor
		sst.scrollY = 0
	}
	// Wheel / trackpad only. Scroll events arrive WITH the gesture (a
	// frame is scheduled anyway); drag-scrolling is deliberately absent
	// — the drag claim is what used to eat the taps — and touch scrolls
	// with the page buttons below.
	for {
		e, ok := gtx.Event(pointer.Filter{
			Target:  sst.scrollTag,
			Kinds:   pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			sst.scrollY += int(pe.Scroll.Y)
		}
	}
	// Clamp with last frame's content height (stable layouts make the
	// one-frame lag invisible; measuring first would double every
	// card's layout work).
	sst.scrollY = clampScroll(sst.scrollY, sst.contentH, vpH)
	overflows := sst.contentH-vpH > 0
	sst.railActive = overflows
	cards := a.tabCards(th, st)

	contentH := 0
	stack := layout.Stack{Alignment: layout.N}
	children := []layout.StackChild{
		// Wheel hit-area: the whole viewport, registered in viewport
		// space (not the translated content), bottom of the z-order.
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			event.Op(gtx.Ops, sst.scrollTag)
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			// Content and rail are SIBLING COLUMNS: when the arrows
			// appear they take their own width, and nothing ever
			// paints under them (owner: the overlay arrows covered
			// the scanner status row; edge rows were unreadable).
			row := layout.Flex{Axis: layout.Horizontal}
			kids := []layout.FlexChild{
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					col := layout.Flex{Axis: layout.Vertical}
					rows := make([]layout.FlexChild, 0, len(cards))
					for _, c := range cards {
						c := c
						rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, c)
						}))
					}
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					gtx.Constraints.Max.Y = 1 << 20
					trans := op.Offset(image.Pt(0, -sst.scrollY)).Push(gtx.Ops)
					d := col.Layout(gtx, rows...)
					trans.Pop()
					contentH = d.Size.Y
					return d
				}),
			}
			if overflows {
				kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return a.scrollRail(th, gtx, st)
				}))
			}
			return row.Layout(gtx, kids...)
		}),
	}
	// clip the stack to the viewport: tall content must not paint over
	// the tab bar, and hit areas outside the viewport must not exist.
	area := clip.Rect{Max: image.Pt(vpW, vpH)}.Push(gtx.Ops)
	stack.Layout(gtx, children...)
	area.Pop()
	sst.contentH = contentH
	// A page-button tap may overshoot a content height measured this
	// frame; settle it immediately.
	sst.scrollY = clampScroll(sst.scrollY, contentH, vpH)
	return layout.Dimensions{Size: gtx.Constraints.Min}
}

// clampScroll confines an offset to [0, contentH-vpH]; content that
// fits never scrolls at all.
func clampScroll(off, contentH, vpH int) int {
	maxOff := contentH - vpH
	if maxOff < 0 {
		maxOff = 0
	}
	if off < 0 {
		return 0
	}
	if off > maxOff {
		return maxOff
	}
	return off
}

// --- device tab ----------------------------------------------------------------

// scrollRail is the fixed-width page-button column: ▲ pins the top,
// ▼ pins the bottom, content lives in its own column beside it
// (design standards: pin columns that hold Flexed children; nothing
// draws over the page).
func (a *App) scrollRail(th *material.Theme, gtx layout.Context, st *panelState) layout.Dimensions {
	sst := &st.settings
	rw := gtx.Dp(unit.Dp(64))
	gtx.Constraints.Min.X = rw
	gtx.Constraints.Max.X = rw
	col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
	return col.Layout(gtx,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButtonH(th, gtx, &sst.pageUp, "\u25b2", T.surface, T.text, sizeBodySp, 44)
				if clicked {
					sst.scrollY = clampScroll(sst.scrollY-(sst.vpH*4)/5, sst.contentH, sst.vpH)
					a.invalidate()
				}
				return d
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButtonH(th, gtx, &sst.pageDown, "\u25bc", T.surface, T.text, sizeBodySp, 44)
				if clicked {
					sst.scrollY = clampScroll(sst.scrollY+(sst.vpH*4)/5, sst.contentH, sst.vpH)
					a.invalidate()
				}
				return d
			})
		}),
	)
}

func (a *App) deviceStatusCard(th *material.Theme, gtx layout.Context) layout.Dimensions {
	det := a.ctrl.Scanner()
	name := det.Name
	if !det.Available || name == "" {
		name = "None"
	}
	status := a.ctrl.ScannerStatusLine()
	col := T.faint
	switch status {
	case "Ready":
		col = T.ok
	case "Error":
		col = T.danger
	}
	return settingsCard(th, gtx, "Scanner", func(gtx layout.Context) layout.Dimensions {
		row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
		d := row.Layout(gtx,
			layout.Rigid(txt(th, sizeTitleSp, T.text, name).Layout),
			layout.Rigid(txt(th, sizeBodySp, col, status).Layout),
		)
		return d
	})
}

func (a *App) deviceListCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	// Everything here reads the controller's in-memory cache: the tab
	// cannot stall the panel on scanimage the way the old synchronous
	// DeviceOptions did (owner report: Device tab sluggish). While a
	// probe runs the list is empty and a spinner explains it.
	devs := a.ctrl.DeviceOptions()
	busy := a.ctrl.DevicesBusy()
	d := &st.settings.device
	return settingsCard(th, gtx, "Tap a device to select it", func(gtx layout.Context) layout.Dimensions {
		stack := layout.Stack{Alignment: layout.Center}
		children := []layout.StackChild{
			layout.Expanded(func(gtx layout.Context) layout.Dimensions {
				if len(devs) == 0 {
					if busy {
						return layout.Dimensions{Size: image.Point{Y: gtx.Dp(unit.Dp(56))}}
					}
					return txt(th, sizeBodySp, T.faint, "No devices found.").Layout(gtx)
				}
				col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
				rows := make([]layout.FlexChild, 0, len(devs))
				for _, dev := range devs {
					dev := dev
					rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						mark, mcol := "", T.faint
						switch {
						case dev.Current:
							mark, mcol = "connected", T.ok
						case dev.Configured:
							mark, mcol = "configured", T.primary
						}
						dims, clicked := tapRowPadded(gtx, d.clickFor(dev.Name), func(gtx layout.Context) layout.Dimensions {
							row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
							return row.Layout(gtx,
								layout.Rigid(txt(th, sizeBodySp, T.text, dev.Label).Layout),
								layout.Rigid(txt(th, sizeSmallSp, mcol, mark).Layout),
							)
						})
						if clicked {
							if d.isBusy("select") {
								return dims // drained while applying (design standards)
							}
							d.setBusy("select", true)
							d.setLine("Applying…")
							go func() {
								defer func() { d.setBusy("select", false); a.invalidate() }()
								if err := a.ctrl.SelectDevice(a.runCtx, dev.Name); err != nil {
									d.setLine("That device could not be selected.")
								} else {
									d.setLine("")
								}
							}()
						}
						return dims
					}))
				}
				return col.Layout(gtx, rows...)
			}),
		}
		if busy {
			children = append(children, layout.Stacked(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
				return row.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return spinner(gtx, unit.Dp(24), T.primary)
					}),
					layout.Rigid(txt(th, sizeBodySp, T.faint, "Searching for devices…").Layout),
				)
			}))
		}
		return stack.Layout(gtx, children...)
	})
}

func (a *App) deviceMaintenanceCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	d := &st.settings.device
	return settingsCard(th, gtx, "Maintenance", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
				return row.Layout(gtx,
					a.deviceButton(th, d, "retry", &d.retry, "Retry", func() {
						if err := a.ctrl.RetryScanner(a.runCtx); err != nil {
							d.setLine("The scanner did not answer.")
						} else {
							d.setLine("Status: " + a.ctrl.ScannerStatusLine())
						}
					}),
					a.deviceButton(th, d, "rescan", &d.rescan, "Re-scan", func() {
						// Kick the async list enumeration first (spins
						// the list immediately), then re-probe the
						// current scanner; both off the layout thread.
						a.ctrl.RequestDeviceRefresh(a.runCtx)
						if err := a.ctrl.RescanScanner(a.runCtx); err != nil {
							d.setLine("The scanner did not answer.")
						} else {
							d.setLine("Status: " + a.ctrl.ScannerStatusLine())
						}
					}),
					a.deviceButton(th, d, "restart", &d.restart, "Service restart", func() {
						out, err := a.ctrl.RestartScannerServices(a.runCtx)
						if err != nil {
							d.setLine("No services are configured to restart.")
							return
						}
						anyFail := false
						for _, o := range out {
							if !o.OK {
								anyFail = true
							}
						}
						if anyFail {
							d.setLine("A service restart failed.")
						} else {
							d.setLine("Services restarted.")
						}
					}),
				)
			}),
		}
		if line := d.getLine(); line != "" {
			children = append(children, layout.Rigid(txt(th, sizeSmallSp, T.faint, line).Layout))
		}
		return col.Layout(gtx, children...)
	})
}

// deviceButton: async action button. Disabled means muted AND drained
// (design standards): while the action runs the button renders inert and
// its clicks are consumed.
func (a *App) deviceButton(th *material.Theme, d *deviceTabState, key string, b *widget.Clickable, label string, run func()) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			if d.isBusy(key) {
				return inert(th, gtx, b, key+"ing…", sizeSmallSp)
			}
			dims, clicked := tapButton(th, gtx, b, label, T.surface, T.text, sizeSmallSp)
			if clicked {
				d.setBusy(key, true)
				go func() {
					defer func() { d.setBusy(key, false); a.invalidate() }()
					run()
				}()
			}
			return dims
		})
	})
}

// --- pipeline tab -----------------------------------------------------------------

func (a *App) pipelineStagesCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.pipeline
	snap := a.ctrl.Snapshot()
	details := a.ctrl.ProfileDetails()
	active := snap.Profile
	var cur app.ProfileDetail
	for _, d := range details {
		if d.ID == snap.ProfileID {
			active, cur = d.Name, d
		}
	}
	return settingsCard(th, gtx, "Editing the profile Ready scans with: "+active, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			a.stageRow(th, &pst.deskew, &pst.optsDeskew, "Deskew", cur.Deskew, app.StageDeskew, pst),
			a.stageRow(th, &pst.sharpen, &pst.optsSharpen, "Sharpen", cur.Sharpen, app.StageSharpen, pst),
			a.stageRow(th, &pst.text, &pst.optsText, "Text recognition", cur.Text == app.StageOn, app.StageText, pst),
		}
		return col.Layout(gtx, children...)
	})
}

// stageRow: the row toggles on tap; the Options button beside it opens
// the sub-menu. Two separate tap zones, never nested (design standards).
func (a *App) stageRow(th *material.Theme, toggle, opts *widget.Clickable, name string, on bool, stage string, pst *pipelineTabState) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
			active := a.ctrl.ActiveProfileID()
			d := row.Layout(gtx,
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					dims, clicked := tapRow(gtx, toggle, func(gtx layout.Context) layout.Dimensions {
						state, col := "off", T.faint
						if on {
							state, col = "on", T.ok
						}
						r := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
						return r.Layout(gtx,
							layout.Rigid(txt(th, sizeBodySp, T.text, name).Layout),
							layout.Rigid(txt(th, sizeBodySp, col, state).Layout),
						)
					})
					if clicked {
						_ = a.ctrl.ToggleProfileStage(active, stage, !on)
					}
					return dims
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						dims, clicked := tapButton(th, gtx, opts, "Options", T.surface, T.text, sizeSmallSp)
						if clicked {
							pst.optsFor = stage
						}
						return dims
					})
				}),
			)
			return d
		})
	})
}

// pipelineOptionsCard: the stage's sub-menu. Back returns to the
// Pipeline tab, never exits Settings (issue #58).
func (a *App) pipelineOptionsCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.pipeline
	stage := pst.optsFor
	title := "Options"
	switch stage {
	case app.StageDeskew:
		title = "Deskew options"
	case app.StageSharpen:
		title = "Sharpen options"
	case app.StageText:
		title = "Text recognition options"
	}
	return settingsCard(th, gtx, title, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		var children []layout.FlexChild
		if stage == app.StageText {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				snap := a.ctrl.Snapshot()
				cur := "auto"
				for _, d := range a.ctrl.ProfileDetails() {
					if d.ID == snap.ProfileID {
						cur = d.OCRMode
					}
				}
				keys := []string{"auto", "on", "off"}
				labels := []string{"Auto", "On", "Off"}
				d, i := chipGrid(th, gtx, pst.modeBars[:], labels, labelForOCR(cur), sizePerRow, false)
				if i >= 0 {
					_ = a.ctrl.SetProfileOCRMode(snap.ProfileID, keys[i])
				}
				return d
			}))
		} else {
			children = append(children,
				layout.Rigid(txt(th, sizeBodySp, T.faint, "Nothing else to configure.").Layout),
				layout.Rigid(txt(th, sizeSmallSp, T.faint, "On and off live on the Pipeline tab.").Layout),
			)
		}
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButton(th, gtx, &pst.backFromOpts, "Back", T.surface, T.text, sizeBodySp)
				if clicked {
					pst.optsFor = ""
				}
				return d
			})
		}))
		return col.Layout(gtx, children...)
	})
}

func labelForOCR(mode string) string {
	switch mode {
	case "on":
		return "On"
	case "off":
		return "Off"
	default:
		return "Auto"
	}
}

// --- destinations tab ----------------------------------------------------------------

func (a *App) destinationsCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	sst := &st.settings.dests
	details := a.ctrl.DestinationDetails()
	sst.mu.Lock()
	for len(sst.cells) < len(details) {
		sst.cells = append(sst.cells, settingsDestCells{})
	}
	sst.mu.Unlock()

	return settingsCard(th, gtx, "Tap a destination to select it", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := make([]layout.FlexChild, 0, len(details))
		for i, d := range details {
			i, d := i, d
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				cells := &sst.cells[i]
				inner := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
				rowChildren := []layout.FlexChild{
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						name := d.Name + " (" + d.Type + ")"
						mark, mcol := "", T.faint
						switch {
						case d.IsCurrent && d.IsDefault:
							mark, mcol = "in use · default", T.ok
						case d.IsCurrent:
							mark, mcol = "in use", T.ok
						case d.IsDefault:
							mark, mcol = "default", T.primary
						}
						dims, clicked := tapRowPadded(gtx, &cells.use, func(gtx layout.Context) layout.Dimensions {
							row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
							return row.Layout(gtx,
								layout.Rigid(txt(th, sizeBodySp, T.text, name).Layout),
								layout.Rigid(txt(th, sizeSmallSp, mcol, mark).Layout),
							)
						})
						if clicked {
							_ = a.ctrl.SelectDestination(d.Name)
						}
						return dims
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						btns := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
						btnChildren := []layout.FlexChild{}
						if !d.IsDefault {
							btnChildren = append(btnChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									dims, clicked := tapButton(th, gtx, &cells.makeDefault, "Make default", T.surface, T.text, sizeSmallSp)
									if clicked {
										_ = a.ctrl.SetDefaultDestination(d.Name)
									}
									return dims
								})
							}))
						}
						if d.Testable {
							btnChildren = append(btnChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								if sst.isBusy(d.Name) {
									// Disabled means muted AND
									// drained (design standards).
									return inert(th, gtx, &cells.test, "Testing…", sizeSmallSp)
								}
								dims, clicked := tapButton(th, gtx, &cells.test, "Test", T.surface, T.text, sizeSmallSp)
								if clicked {
									sst.setBusy(d.Name, true)
									go a.runDestTest(sst, d.Name)
								}
								return dims
							}))
						}
						dims := btns.Layout(gtx, btnChildren...)
						return dims
					}),
				}
				sst.mu.Lock()
				line := sst.lines[d.Name]
				sst.mu.Unlock()
				if line != "" {
					rowChildren = append(rowChildren, layout.Rigid(txt(th, sizeSmallSp, T.faint, line).Layout))
				}
				dims := inner.Layout(gtx, rowChildren...)
				return dims
			}))
		}
		return col.Layout(gtx, children...)
	})
}

func (a *App) runDestTest(sst *settingsDestState, name string) {
	err := a.ctrl.TestDestination(a.runCtx, name)
	line := "The host answers."
	if err != nil {
		line = "No answer from the host."
	}
	sst.mu.Lock()
	sst.lines[name] = line
	sst.busy[name] = false
	sst.mu.Unlock()
	a.invalidate()
}

// --- profiles tab ----------------------------------------------------------------------

func (a *App) profilesListCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.profiles
	opts := a.ctrl.ProfileOptions()
	if pst.selected == "" || !profileOptionIDE(opts, pst.selected) {
		pst.selected = a.ctrl.Snapshot().ProfileID
	}
	for len(pst.rows) < len(opts) {
		pst.rows = append(pst.rows, widget.Clickable{})
	}

	return settingsCard(th, gtx, "New copies the current settings; Delete asks first", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		var children []layout.FlexChild

		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			list := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
			rows := make([]layout.FlexChild, 0, len(opts))
			for i, o := range opts {
				i, o := i, o
				rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					mark, mcol := "", T.faint
					switch {
					case o.Active && o.ID == pst.selected:
						mark, mcol = "selected · active", T.ok
					case o.Active:
						mark, mcol = "active", T.ok
					case o.ID == pst.selected:
						mark, mcol = "selected", T.primary
					}
					suffix := ""
					if !o.FromYAML {
						suffix = " (panel)"
					}
					dims, clicked := tapRowPadded(gtx, &pst.rows[i], func(gtx layout.Context) layout.Dimensions {
						row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
						return row.Layout(gtx,
							layout.Rigid(txt(th, sizeBodySp, T.text, o.Label+suffix).Layout),
							layout.Rigid(txt(th, sizeSmallSp, mcol, mark).Layout),
						)
					})
					if clicked {
						pst.selected = o.ID
						pst.note = ""
					}
					return dims
				}))
			}
			return list.Layout(gtx, rows...)
		}))

		if pst.confirming {
			name := "it"
			for _, o := range opts {
				if o.ID == pst.selected {
					name = "“" + o.Label + "”"
				}
			}
			children = append(children,
				layout.Rigid(txt(th, sizeBodySp, T.danger, "Delete "+name+" for good?").Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
					return row.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								d, clicked := tapButton(th, gtx, &pst.confirmYes, "Yes, delete", T.danger, T.bg, sizeBodySp)
								if clicked {
									err := a.ctrl.DeleteProfile(a.runCtx, pst.selected)
									pst.confirming = false
									if err != nil {
										pst.note, pst.noteBad = deleteSentence(err), true
									} else {
										pst.note, pst.noteBad = "Deleted.", false
										pst.selected = a.ctrl.Snapshot().ProfileID
									}
								}
								return d
							})
						}),
						layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								d, clicked := tapButton(th, gtx, &pst.confirmNo, "Keep it", T.surface, T.text, sizeBodySp)
								if clicked {
									pst.confirming = false
								}
								return d
							})
						}),
					)
				}),
			)
		} else {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
				return row.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButton(th, gtx, &pst.newOne, "New", T.surface, T.text, sizeSmallSp)
							if clicked {
								id, err := a.ctrl.NewProfile(a.runCtx)
								if err != nil {
									pst.note, pst.noteBad = "Could not create one.", true
								} else {
									pst.selected, pst.note, pst.noteBad = id, "Created.", false
								}
							}
							return d
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButton(th, gtx, &pst.deleteBtn, "Delete", T.surface, T.danger, sizeSmallSp)
							if clicked {
								pst.confirming = true
								pst.note = ""
							}
							return d
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButton(th, gtx, &pst.apply, "Apply", T.surface, T.text, sizeSmallSp)
							if clicked {
								if err := a.ctrl.ApplyProfile(pst.selected); err != nil {
									pst.note, pst.noteBad = "Could not apply it.", true
								} else {
									pst.note, pst.noteBad = "Now scanning with it.", false
								}
							}
							return d
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButton(th, gtx, &pst.update, "Update", T.surface, T.text, sizeSmallSp)
							if clicked {
								if err := a.ctrl.UpdateProfile(a.runCtx, pst.selected); err != nil {
									pst.note, pst.noteBad = "Could not save it.", true
								} else {
									pst.note, pst.noteBad = "Saved. It survives restarts.", false
								}
							}
							return d
						})
					}),
				)
			}))
		}
		if pst.note != "" {
			col := T.faint
			if pst.noteBad {
				col = T.danger
			}
			children = append(children, layout.Rigid(txt(th, sizeSmallSp, col, pst.note).Layout))
		}
		return col.Layout(gtx, children...)
	})
}

// profilesEditorCard edits the SELECTED profile's page identity (size,
// mode, dots). Panel profiles persist every edit; YAML profiles need
// Update — the card says which, in one line.
func (a *App) profilesEditorCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.profiles
	var cur app.ProfileDetail
	fromYAML := true
	for _, d := range a.ctrl.ProfileDetails() {
		if d.ID == pst.selected {
			cur = d
		}
	}
	for _, o := range a.ctrl.ProfileOptions() {
		if o.ID == pst.selected {
			fromYAML = o.FromYAML
		}
	}
	if cur.ID == "" {
		return layout.Dimensions{}
	}
	return settingsCard(th, gtx, "Settings of “"+cur.Name+"”", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				sizeNames := make([]string, len(app.ProfilePageSizes))
				for k, key := range app.ProfilePageSizes {
					sizeNames[k] = app.PageSizeLabel(key)
				}
				d, i := chipGrid(th, gtx, pst.sizeBars[:], sizeNames, app.PageSizeLabel(cur.PageSize), sizePerRow, false)
				if i >= 0 {
					_ = a.ctrl.SetProfileSize(pst.selected, app.ProfilePageSizes[i], cur.Mode, cur.Resolution)
				}
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				modeNames := make([]string, len(app.ProfileModes))
				for k, key := range app.ProfileModes {
					modeNames[k] = app.ModeLabel(key)
				}
				d, i := chipGrid(th, gtx, pst.modeBars[:], modeNames, app.ModeLabel(cur.Mode), sizePerRow, false)
				if i >= 0 {
					_ = a.ctrl.SetProfileSize(pst.selected, cur.PageSize, app.ProfileModes[i], cur.Resolution)
				}
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, i := chipGrid(th, gtx, pst.resBars[:], resChoices(), strconv.Itoa(cur.Resolution), sizePerRow, false)
				if i >= 0 {
					_ = a.ctrl.SetProfileSize(pst.selected, cur.PageSize, cur.Mode, app.ProfileResolutions[i])
				}
				return d
			}),
			layout.Rigid(txt(th, sizeSmallSp, T.faint, editorHint(fromYAML)).Layout),
		}
		return col.Layout(gtx, children...)
	})
}

func editorHint(fromYAML bool) string {
	if fromYAML {
		return "From config. Tap Update to keep these changes."
	}
	return "Panel profile: every change here is saved."
}

// deleteSentence maps the controller's honest errors to panel words.
func deleteSentence(err error) string {
	if err != nil && strings.Contains(err.Error(), "last profile") {
		return "The last profile must stay."
	}
	return "Could not delete it."
}

func profileOptionIDE(opts []app.ProfileOption, id string) bool {
	for _, o := range opts {
		if o.ID == id {
			return true
		}
	}
	return false
}

func resChoices() []string {
	out := make([]string, 0, len(app.ProfileResolutions))
	for _, r := range app.ProfileResolutions {
		out = append(out, strconv.Itoa(r))
	}
	return out
}

// --- queue (Ready badge sheet) -----------------------------------------------------------

// layoutQueueSheet is the Ready queue badge's overlay: the list, full
// screen, with Back (spec § Ready: tap = retry or discard).
func (a *App) layoutQueueSheet(th *material.Theme, st *panelState, gtx layout.Context) {
	sheet := &st.ready.queueSheet
	before := sheet.open
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
		flex.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButton(th, gtx, &sheet.back, "Back", T.surface, T.text, sizeBodySp)
				if clicked {
					sheet.open = false
				}
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.queueList(th, gtx, &sheet.list)
			}),
		)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	})
	if sheet.open != before { // Back is local state: wake for the repaint
		a.invalidate()
	}
}

// queueList renders waiting jobs with retry/discard.
func (a *App) queueList(th *material.Theme, gtx layout.Context, qs *queueListState) layout.Dimensions {
	if time.Since(qs.cached) > 500*time.Millisecond || qs.rows == nil {
		rows, err := a.ctrl.Queue(a.runCtx)
		qs.rows, qs.err = rows, ""
		if err != nil {
			qs.err = "Queue is unreadable right now."
		}
		qs.cached = time.Now()
	}
	for len(qs.cells) < len(qs.rows) {
		qs.cells = append(qs.cells, queueRowClicks{})
	}
	if qs.err != "" {
		return layout.Center.Layout(gtx, txt(th, sizeBodySp, T.faint, qs.err).Layout)
	}
	if len(qs.rows) == 0 {
		return layout.Center.Layout(gtx, txt(th, sizeBodySp, T.faint, "Nothing waiting.").Layout)
	}
	col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
	children := make([]layout.FlexChild, 0, len(qs.rows))
	for i, r := range qs.rows {
		i, r := i, r
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d := layout.UniformInset(unit.Dp(4)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				d := row.Layout(gtx,
					layout.Rigid(txt(th, sizeBodySp, T.text, queueRowLabel(r)).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						inner := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
						d := inner.Layout(gtx,
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									d, clicked := tapButton(th, gtx, &qs.cells[i].retry, "Retry", T.surface, T.text, sizeSmallSp)
									if clicked {
										_ = a.ctrl.RetryJob(a.runCtx, r.ID)
										qs.cached = time.Time{}
									}
									return d
								})
							}),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
									d, clicked := tapButton(th, gtx, &qs.cells[i].discard, "Discard", T.surface, T.danger, sizeSmallSp)
									if clicked {
										_ = a.ctrl.DiscardQueueJob(a.runCtx, r.ID)
										qs.cached = time.Time{}
									}
									return d
								})
							}),
						)
						return d
					}),
				)
				return d
			})
			return d
		}))
	}
	dims := col.Layout(gtx, children...)
	return dims
}

// queueRowLabel formats one queue line: profile → destination, pages, and
// whether it waits on backoff or is due now. Pure for testability.
func queueRowLabel(r app.QueueRow) string {
	s := r.Profile + " → " + r.Destination + " · " + itoa(r.Pages) + "p"
	if r.DueNow {
		return s + " · due"
	}
	return s + " · in " + shortDur(r.WaitingFor)
}

func shortDur(d time.Duration) string {
	switch {
	case d < time.Minute:
		return itoa(int(d.Seconds())) + "s"
	case d < time.Hour:
		return itoa(int(d.Minutes())) + "m"
	default:
		return itoa(int(d.Hours())) + "h"
	}
}

// --- shared ----------------------------------------------------------------

func settingsCard(th *material.Theme, gtx layout.Context, title string, body layout.Widget) layout.Dimensions {
	return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		dims := col.Layout(gtx,
			layout.Rigid(txt(th, sizeSmallSp, T.faint, title).Layout),
			layout.Rigid(body),
		)
		return dims
	})
}

// tapRowPadded is a tapRow with chipPad on all sides: stacked full-width
// rows must read as separate targets, not one connected bar (design
// standards). With the 48dp minimum height the padded cell still clears
// the touch floor.
func tapRowPadded(gtx layout.Context, b *widget.Clickable, content layout.Widget) (layout.Dimensions, bool) {
	var clicked bool
	d := layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		d, c := tapRow(gtx, b, content)
		clicked = c
		return d
	})
	return d, clicked
}
