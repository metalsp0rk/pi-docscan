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
	"github.com/metalsp0rk/pi-docscan/internal/config"
)

// Settings: the gear, not a fifth scan-path mode (spec § The panel →
// Settings). A root item list of sections — Device, Capture, Pipeline,
// Destinations, Network, Profiles, Log (issues #58, #68, #66, #69, #94) —
// replaces the old tab strip. The Network section EXISTS ONLY when
// network.control is on, so the list is built per frame from the
// controller — and everything downstream addresses sections by the
// logical constant, never by a list position. Back on the root list
// leaves Settings; Back on a section page returns to the root list;
// Back while a popup is open is swallowed (the #67 popup modality).

// Section identity is the logical constant below, never a row index:
// when the Network section appears it shifts every row behind
// Destinations one place (issue #69).
const (
	tabDevice = iota
	tabCapture
	tabPipeline
	tabDestinations
	tabNetwork
	tabProfiles
	tabLog
)

// pageSettingsRoot is settingsState.page while the root item list
// shows; any other value is the logical id of the open section (#94).
const pageSettingsRoot = -1

// tabSpec binds one logical tab to its strip label.
type tabSpec struct {
	id    int
	label string
}

// allTabs is the whole tab set in strip order; the Network slot sits
// between Destinations and Profiles (issue #69). tabStrip drops it
// while the switch is off.
var allTabs = []tabSpec{
	{tabDevice, "Device"},
	{tabCapture, "Capture"},
	{tabPipeline, "Pipeline"},
	{tabDestinations, "Destinations"},
	{tabNetwork, "Network"},
	{tabProfiles, "Profiles"},
	{tabLog, "Log"},
}

// tabStrip answers the visible cells for this controller: seven with
// network.control on, six with it off — the section exists only when the
// controller can act on it.
func (a *App) tabStrip() []tabSpec {
	if a.ctrl.Enabled() {
		return allTabs
	}
	out := make([]tabSpec, 0, len(allTabs)-1)
	for _, t := range allTabs {
		if t.id != tabNetwork {
			out = append(out, t)
		}
	}
	return out
}

// tabLabel answers a logical tab's strip label ("" for one the visible
// strip never shows, which presses no chip).
func tabLabel(id int) string {
	for _, t := range allTabs {
		if t.id == id {
			return t.label
		}
	}
	return ""
}

// inTabStrip reports whether the visible strip offers a logical tab.
func inTabStrip(strip []tabSpec, id int) bool {
	for _, t := range strip {
		if t.id == id {
			return true
		}
	}
	return false
}

// Capture dropdown kinds (which field the open popup is editing).
const (
	ddNone = iota
	ddProfile
	ddSize
	ddMode
	ddRes
	ddSource
)

type settingsState struct {
	back widget.Clickable

	// Scroll state WITHOUT a drag gesture (see settingsScroll):
	// wheel/trackpad offset, page buttons, last frame's measured
	// content height. scrollTag is the wheel hit-area's event tag.
	scrollY          int
	contentH         int
	lastPage         int
	lastOptsFor      string
	scrollTag        *scrollArea
	pageUp, pageDown widget.Clickable
	railActive       bool // arrows laid out this frame (test seam)
	vpH              int  // viewport height, for the rail's page step

	// Navigation (issue #94): the root item list (pageSettingsRoot) or
	// one open section. Root rows address tap targets by the LOGICAL
	// section id, so a strip that grows (Network, #69) never shifts a
	// tap onto the wrong row.
	page     int
	rootRows map[int]*widget.Clickable
	// rootOrder is the test seam of the frame that laid out the root
	// list: the logical ids of its rows, in visual order. It lets nav
	// tests prove a growing list (#69) never shifts a position onto
	// the wrong section, without pixels.
	rootOrder []int

	device   deviceTabState
	capture  settingsCaptureState
	kbd      keyboardState // the on-screen keyboard popup (issue #59)
	pipeline pipelineTabState
	dests    settingsDestState
	network  settingsNetworkState // the Network section (issue #69)
	profiles settingsProfileState
	log      settingsLogState
}

// rootRow is the tap target of the root list's row for one logical
// section, created on first use.
func (s *settingsState) rootRow(id int) *widget.Clickable {
	if s.rootRows == nil {
		s.rootRows = map[int]*widget.Clickable{}
	}
	c := s.rootRows[id]
	if c == nil {
		c = &widget.Clickable{}
		s.rootRows[id] = c
	}
	return c
}

// popupOpen reports whether a popup owns the screen (the #67 modality):
// while one is open, Settings-level Back is swallowed.
func (s *settingsState) popupOpen() bool {
	return s.capture.dd.open || s.kbd.open || s.pipeline.dd.open || s.log.dd.open
}

// settingsLogState: the Log section (issue #66). The verbosity floor is
// local (Normal hides debug lines; Debug shows every ring line); the
// ring itself lives in the controller, fed only at the sink. The view
// ONLY reads — a rendered line is not an event, so the section cannot feed
// its own ring (the amplification loop the owner called out).
type settingsLogState struct {
	dd     dropdownState
	floor  string // "info" (Normal, default) | "debug"
	page   int    // touch-safe paging (no drag claim, #66)
	clear  widget.Clickable
	verbos widget.Clickable
	newer  widget.Clickable
	older  widget.Clickable
}

// settingsCaptureState drives the Capture section (issue #68): the profile
// being configured and ONE popup dropdown at a time (owner layout:
// scrolling list, rail arrows, ✕ above ✓). Options come from the
// controller's device-capability cache — the UI never touches the
// driver; a device that cannot do a thing does not offer that thing.
type settingsCaptureState struct {
	dd                  dropdownState
	kind                int
	profileBtn, sizeBtn widget.Clickable
	modeBtn, resBtn     widget.Clickable
	sourceBtn           widget.Clickable
}

// scrollArea is the Settings viewport's wheel-scroll event tag. It
// filters ONLY pointer.Scroll. A drag-claiming gesture over the content
// area — the scrolling list it replaced — grabs any pointer that
// wobbles past 3dp mid-press (gesture.go: touchSlop=3, then GrabCmd)
// and the grab cancels the button underneath: taps vanish on mouse
// wobble and on EVERY touch press. A scroll-only filter never claims
// presses, so taps belong to the buttons alone.
type scrollArea struct{}

// --- section state -------------------------------------------------------------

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
	// Real per-stage knobs (issue #60): one dropdown popup at a time.
	dd      dropdownState
	ddKind  int // 0 none, 1 deskew range, 2 sharpen strength
	knobBtn widget.Clickable
}

// settingsProfileState: the scrollable list (tap = select), the
// buttons (New/Rename/Delete/Apply/Update), the delete confirmation,
// and one result sentence. The size/mode/resolution editor lives on
// the Capture section; the note shows on both. All keys are profile IDs
// (issue #58: names are display-only).
type settingsProfileState struct {
	selected   string
	rows       []widget.Clickable
	newOne     widget.Clickable
	deleteBtn  widget.Clickable
	apply      widget.Clickable
	update     widget.Clickable
	renameBtn  widget.Clickable
	confirmYes widget.Clickable
	confirmNo  widget.Clickable
	confirming bool
	note       string
	noteBad    bool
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

// layoutSettings renders the Settings screen (issue #94): header over
// the root item list, or over one open section page. Popups draw over both.
func (a *App) layoutSettings(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	sst := &st.settings
	sst.dests.init()
	before := a.settingsSig(st)
	// The Network section can vanish (control switched off between
	// visits): an open section the list no longer offers falls back to
	// the root list, never to a surprise section.
	if sst.page > pageSettingsRoot && !inTabStrip(a.tabStrip(), sst.page) {
		sst.page = pageSettingsRoot
	}
	title := "Settings"
	if sst.page > pageSettingsRoot {
		title = tabLabel(sst.page)
	}
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		flex.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				d := row.Layout(gtx,
					layout.Rigid(txt(th, sizeTitleSp, T.text, title).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						// Width-pinned cell (see the Network geometry
						// constants): Back keeps its width whatever the
						// section title is, so the tap target never
						// shifts with content.
						bpx := gtx.Dp(netBackW)
						gtx.Constraints.Min.X, gtx.Constraints.Max.X = bpx, bpx
						d, clicked := tapButton(th, gtx, &sst.back, "Back", T.surface, T.text, sizeBodySp)
						if clicked {
							// Three-level Back (issue #94): a popup
							// owns the screen and swallows it; a
							// section page returns to the root list;
							// the root list leaves Settings.
							switch {
							case sst.popupOpen():
							case sst.page > pageSettingsRoot:
								sst.page = pageSettingsRoot
								a.invalidate()
							default:
								a.ctrl.CloseSettings()
							}
						}
						return d
					}),
				)
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.settingsScroll(th, st, gtx)
			}),
		)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	})
	// Popups draw OVER the section content (owner: the dropdown is a
	// popup on the main display). Painted BEFORE the signature diff so a
	// tap inside the popup — toggle, ✕, ✓ — wakes the next frame too.
	if sst.capture.dd.open {
		a.layoutDropdown(th, gtx, &sst.capture.dd)
	}
	if sst.kbd.open {
		a.layoutKeyboard(th, gtx, &sst.kbd) // typing over the sections (#59)
	}
	if sst.pipeline.dd.open {
		a.layoutDropdown(th, gtx, &sst.pipeline.dd) // pipeline knobs (#60)
	}
	if sst.log.dd.open {
		a.layoutDropdown(th, gtx, &sst.log.dd) // verbosity picker (#66)
	}
	// Local state is not controller state: switching pages, selecting a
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
	net := &s.network
	net.mu.Lock()
	netLines := make([]string, 0, len(net.lines))
	for k, v := range net.lines {
		netLines = append(netLines, k+"\x00"+v)
	}
	netBusy := make([]string, 0, len(net.busy))
	for k, v := range net.busy {
		netBusy = append(netBusy, fmt.Sprintf("%s\x00%v", k, v))
	}
	netSelected, netPending := net.selected, net.rescanPending
	net.mu.Unlock()
	sort.Strings(netLines)
	sort.Strings(netBusy)
	p := &s.profiles
	c := &s.capture
	return fmt.Sprintf("%d|%s|%s|%s|%v|%v|%v|%v|%v|%s|%s|%s|%d|%d|%d|%d|%s|%v|%s|%v|%s|%v|%d|%s|%s|%s|%v",
		s.page,
		s.pipeline.optsFor,
		p.selected, p.note, p.confirming, p.noteBad,
		s.device.isBusy("retry"), s.device.isBusy("rescan"), s.device.isBusy("restart"),
		devLine,
		strings.Join(lines, "\x01"), strings.Join(busy, "\x01"),
		len(p.rows), len(s.rootRows),
		c.kind, b2i(c.dd.open), strings.Join(c.dd.pending, "\x02"),
		s.kbd.open, s.kbd.value, s.kbd.shift,
		s.log.floor, b2i(s.log.dd.open), s.log.page,
		strings.Join(netLines, "\x01"), strings.Join(netBusy, "\x01"),
		netSelected, netPending)
}

// settingsPageCards builds the visible page's cards as closures over this
// frame: the root item list, or one section's cards (issue #94).
func (a *App) settingsPageCards(th *material.Theme, st *panelState) []layout.Widget {
	switch st.settings.page {
	case pageSettingsRoot:
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return a.settingsRootList(th, st, gtx)
		}}
	case tabDevice:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.deviceStatusCard(th, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.deviceListCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.deviceMaintenanceCard(th, st, gtx) },
		}
	case tabCapture:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.captureProfileCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.captureFieldsCard(th, st, gtx) },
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
	case tabNetwork:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.networkWifiCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.networkConnectionCard(th, st, gtx) },
			func(gtx layout.Context) layout.Dimensions { return a.networkNetworksCard(th, st, gtx) },
		}
	case tabLog:
		return []layout.Widget{func(gtx layout.Context) layout.Dimensions {
			return a.logCard(th, st, gtx)
		}}
	default:
		return []layout.Widget{
			func(gtx layout.Context) layout.Dimensions { return a.profilesListCard(th, st, gtx) },
		}
	}
}

// settingsRootList renders the Settings root item list (issue #94):
// one tapRow cell per visible section, in list order, each a ≥64dp
// touch target separated by chipPad (design standards: stacked rows
// read as separate targets). The Network row appears only when the
// controller offers the section (#69), and rows address tap targets
// by the LOGICAL id, so a growing list never shifts a tap sideways.
func (a *App) settingsRootList(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	sst := &st.settings
	strip := a.tabStrip()
	sst.rootOrder = sst.rootOrder[:0]
	list := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
	children := make([]layout.FlexChild, 0, len(strip))
	for _, t := range strip {
		t := t
		sst.rootOrder = append(sst.rootOrder, t.id)
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			dims, clicked := navRow(gtx, sst.rootRow(t.id), func(gtx layout.Context) layout.Dimensions {
				// The #93 row grammar: layout.Center clears the
				// vertical minimum a material label would clamp to
				// and pin its ink to the top of, so the label rides
				// the cell's centerline. Re-pinning Min.X keeps the
				// row flush left instead of centered sideways.
				return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
					return row.Layout(gtx, layout.Rigid(txt(th, sizeBodySp, T.text, t.label).Layout))
				})
			})
			if clicked {
				sst.page = t.id
				a.invalidate() // local state: wake the panel
			}
			return dims
		}))
	}
	return list.Layout(gtx, children...)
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
	// A new page or sub-menu starts at the top of its own content.
	if sst.page != sst.lastPage || sst.pipeline.optsFor != sst.lastOptsFor {
		sst.lastPage, sst.lastOptsFor = sst.page, sst.pipeline.optsFor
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
	cards := a.settingsPageCards(th, st)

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
	// the header, and hit areas outside the viewport must not exist.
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

// --- device section ----------------------------------------------------------------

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
	// Everything here reads the controller's in-memory cache: the page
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

// --- pipeline section -----------------------------------------------------------------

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
// Pipeline section, never exits Settings (issues #58, #94).
// knobRow is a label + value button opening a knob dropdown (the same
// row grammar as the Capture section).
func knobRow(th *material.Theme, gtx layout.Context, b *widget.Clickable, label, value string, open func()) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
		return row.Layout(gtx,
			layout.Rigid(txt(th, sizeSmallSp, T.faint, label).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButtonH(th, gtx, b, value+"  ›", T.surface, T.text, sizeBodySp, unit.Dp(48))
				if clicked {
					open()
				}
				return d
			}),
		)
	})
}

// cap1 upper-cases the first rune ("gentle" → "Gentle").
func cap1(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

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
		} else if stage == app.StageDeskew || stage == app.StageSharpen {
			// Real knobs (issue #60): dropdown popups writing the
			// controller's pipeline params. Runtime state — the next
			// scan honors them; restart re-reads YAML.
			rng, strength := a.ctrl.PipelineParams()
			if stage == app.StageDeskew {
				children = append(children, knobRow(th, gtx, &pst.knobBtn, "Search range",
					fmt.Sprintf("± %g°", rng), func() {
						opts := make([]dropdownOption, 0, len(config.DeskewRanges))
						for _, v := range config.DeskewRanges {
							id := strconv.FormatFloat(v, 'f', -1, 64)
							opts = append(opts, dropdownOption{ID: id, Label: "± " + id + "°", Current: v == rng})
						}
						pst.ddKind = 1
						pst.dd.openWith("Deskew search range", false, opts,
							[]string{strconv.FormatFloat(rng, 'f', -1, 64)},
							func(ids []string) {
								if len(ids) == 1 {
									if v, err := strconv.ParseFloat(ids[0], 64); err == nil {
										_ = a.ctrl.SetDeskewRange(v)
									}
								}
							})
						a.invalidate()
					}))
			} else {
				children = append(children, knobRow(th, gtx, &pst.knobBtn, "Strength",
					cap1(strength), func() {
						opts := make([]dropdownOption, 0, len(config.SharpenStrengths))
						for _, w := range config.SharpenStrengths {
							opts = append(opts, dropdownOption{ID: w, Label: cap1(w), Current: w == strength})
						}
						pst.ddKind = 2
						pst.dd.openWith("Sharpen strength", false, opts, []string{strength},
							func(ids []string) {
								if len(ids) == 1 {
									_ = a.ctrl.SetSharpenStrength(ids[0])
								}
							})
						a.invalidate()
					}))
			}
			children = append(children,
				layout.Rigid(txt(th, sizeSmallSp, T.faint,
					"Applies to the next scan. Restart restores the config value.").Layout),
			)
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

// --- destinations section ----------------------------------------------------------------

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

// --- profiles section ----------------------------------------------------------------------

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
								// Issue #59: the panel has no keyboard,
								// so naming is a tap-in popup. The
								// profile is created AT ✓, so ✕ leaves
								// nothing behind.
								k := &st.settings.kbd
								st.settings.capture.dd.open = false // one popup at a time
								k.openWith("Name the new profile", "", func(name string) {
									id, err := a.ctrl.NewProfileNamed(a.runCtx, name)
									if err != nil {
										pst.note, pst.noteBad = "That name didn't work.", true
									} else {
										pst.selected, pst.note, pst.noteBad = id, "Created.", false
									}
								})
								a.invalidate()
							}
							return d
						})
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButton(th, gtx, &pst.renameBtn, "Rename", T.surface, T.text, sizeSmallSp)
							if clicked {
								fromYAML, curName := true, ""
								for _, o := range a.ctrl.ProfileOptions() {
									if o.ID == pst.selected {
										fromYAML = o.FromYAML
									}
								}
								for _, dd := range a.ctrl.ProfileDetails() {
									if dd.ID == pst.selected {
										curName = dd.Name
									}
								}
								k := &st.settings.kbd
								st.settings.capture.dd.open = false
								k.openWith("Rename the profile", curName, func(name string) {
									if err := a.ctrl.RenameProfile(a.runCtx, pst.selected, name); err != nil {
										pst.note, pst.noteBad = "That name didn't work.", true
									} else if fromYAML {
										pst.note, pst.noteBad = "Renamed. Update it to keep the name.", false
									} else {
										pst.note, pst.noteBad = "Renamed.", false
									}
								})
								a.invalidate()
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

// b2i folds a bool into the settings signature string (false wake noise).
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// --- Capture section (issue #68) -------------------------------------------
//
// The old "Settings of PROFILE_NAME" chip grid moved here and became
// dropdowns. The owner framing: this is the device-configuration pane.
// Its options come from the device's stored capabilities — the same
// object the Device section reads — so a device that cannot feed A4 does
// not offer A4. Where capabilities are unknown the config short lists
// stand, and the card says so. Selection semantics belong to the
// dropdown component (pending until ✓; ✕ keeps the previous choice).

func (a *App) captureDetail(st *panelState) (app.ProfileDetail, bool) {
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
	return cur, fromYAML
}

// captureProfileCard picks WHICH profile the Capture section configures —
// the same selection the Profiles list uses (one source of truth).
func (a *App) captureProfileCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.profiles
	if pst.selected == "" {
		// The Profiles list normally defaults the selection; landing
		// on Capture first must do the same (one source of truth).
		pst.selected = a.ctrl.ActiveProfileID()
	}
	cur, _ := a.captureDetail(st)
	if len(a.ctrl.ProfileOptions()) == 0 {
		return settingsCard(th, gtx, "Capture", func(gtx layout.Context) layout.Dimensions {
			return txt(th, sizeBodySp, T.faint, "No profiles configured.").Layout(gtx)
		})
	}
	name := cur.Name
	if name == "" {
		name = "Choose a profile"
	}
	return settingsCard(th, gtx, "Configuring profile", func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			d, clicked := tapButtonH(th, gtx, &st.settings.capture.profileBtn, name+"  ›", T.surface, T.text, sizeBodySp, unit.Dp(52))
			if clicked {
				c := &st.settings.capture
				c.kind = ddProfile
				c.dd.openWith("Profile", false,
					profileDropdownOptions(a.ctrl.ProfileOptions()),
					[]string{pst.selected},
					func(ids []string) {
						if len(ids) == 1 && ids[0] != "" {
							pst.selected = ids[0]
						}
					})
				a.invalidate()
			}
			return d
		})
	})
}

// captureFieldsCard edits the selected profile's capture settings with
// dropdowns fed by the connected device's capabilities.
func (a *App) captureFieldsCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.profiles
	if pst.selected == "" {
		pst.selected = a.ctrl.ActiveProfileID()
	}
	cur, fromYAML := a.captureDetail(st)
	if cur.ID == "" {
		return layout.Dimensions{}
	}
	ch := a.ctrl.ProfileFieldOptions()
	c := &st.settings.capture

	// One helper per field: label, button, popup with the offered set.
	field := func(label string, kind int, value string, b *widget.Clickable,
		title string, opts []dropdownOption, current string,
		commit func(string)) layout.FlexChild {
		return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
			return row.Layout(gtx,
				layout.Rigid(txt(th, sizeSmallSp, T.faint, label).Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					dd, clicked := tapButtonH(th, gtx, b, value+"  ›", T.surface, T.text, sizeBodySp, unit.Dp(48))
					if clicked {
						c.kind = kind
						c.dd.openWith(title, false, opts, []string{current},
							func(ids []string) {
								if len(ids) == 1 && ids[0] != "" {
									commit(ids[0])
								}
							})
						a.invalidate()
					}
					return dd
				}),
			)
		})
	}

	sizeOpts := make([]dropdownOption, 0, len(ch.Sizes))
	for _, key := range ch.Sizes {
		sizeOpts = append(sizeOpts, dropdownOption{ID: key, Label: app.PageSizeLabel(key), Current: key == cur.PageSize})
	}
	modeOpts := make([]dropdownOption, 0, len(ch.Modes))
	for _, key := range ch.Modes {
		modeOpts = append(modeOpts, dropdownOption{ID: key, Label: app.ModeLabel(key), Current: key == cur.Mode})
	}
	resOpts := make([]dropdownOption, 0, len(ch.Resolutions))
	for _, r := range ch.Resolutions {
		resOpts = append(resOpts, dropdownOption{ID: strconv.Itoa(r), Label: strconv.Itoa(r) + " dpi", Current: r == cur.Resolution})
	}

	// Apply through the SAME controller entry point the old grid used,
	// re-reading the profile at commit time so a stale frame can never
	// write old values over newer ones.
	apply := func(size, mode string, res string) {
		fresh, _ := a.captureDetail(st)
		if fresh.ID == "" {
			return
		}
		resolution := cur.Resolution
		if res != "" {
			if v, err := strconv.Atoi(res); err == nil {
				resolution = v
			}
		}
		ps, pm := fresh.PageSize, fresh.Mode
		if size != "" {
			ps = size
		}
		if mode != "" {
			pm = mode
		}
		if err := a.ctrl.SetProfileSize(fresh.ID, ps, pm, resolution); err != nil {
			pst.note, pst.noteBad = "The scanner won't take that setting.", true
		} else {
			pst.note, pst.noteBad = "", false
		}
	}
	applySource := func(id string) {
		fresh, _ := a.captureDetail(st)
		if fresh.ID == "" {
			return
		}
		if err := a.ctrl.SetProfileSource(fresh.ID, id); err != nil {
			pst.note, pst.noteBad = "The scanner can't feed from that.", true
		} else {
			pst.note, pst.noteBad = "", false
		}
	}

	return settingsCard(th, gtx, "Capture settings for “"+cur.Name+"”", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			field("Page size", ddSize, app.PageSizeLabel(cur.PageSize), &c.sizeBtn, "Page size", sizeOpts, cur.PageSize,
				func(id string) { apply(id, "", "") }),
			field("Mode", ddMode, app.ModeLabel(cur.Mode), &c.modeBtn, "Mode", modeOpts, cur.Mode,
				func(id string) { apply("", id, "") }),
			field("Resolution", ddRes, strconv.Itoa(cur.Resolution)+" dpi", &c.resBtn, "Resolution", resOpts, strconv.Itoa(cur.Resolution),
				func(id string) { apply("", "", id) }),
		}
		// Source only appears when the device REPORTS sources (issue
		// #75): unknown vocabulary means Auto-only, and Auto-only needs
		// no control. "Auto" re-enables the intent matrix.
		if ch.SourcesFromDevice {
			srcOpts := []dropdownOption{{ID: "auto", Label: "Auto", Current: cur.Source == ""}}
			for _, src := range ch.Sources {
				srcOpts = append(srcOpts, dropdownOption{ID: src, Label: src, Current: strings.EqualFold(src, cur.Source)})
			}
			srcVal := "Auto"
			if cur.Source != "" {
				srcVal = cur.Source
			}
			children = append(children,
				field("Source", ddSource, srcVal, &c.sourceBtn, "Source", srcOpts, srcVal, applySource))
		}
		children = append(children,
			layout.Rigid(txt(th, sizeSmallSp, T.faint, capabilityNote(ch)).Layout),
			layout.Rigid(txt(th, sizeSmallSp, T.faint, captureHint(fromYAML)).Layout),
		)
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

// capabilityNote is the honest footer: which offers came from the
// hardware, which from config because the hardware is unknown.
func capabilityNote(ch app.CaptureChoices) string {
	if ch.SizesFromDevice && ch.ModesFromDevice && ch.ResolutionsFromDevice {
		return "Options come from the connected scanner."
	}
	if !ch.SizesFromDevice && !ch.ModesFromDevice && !ch.ResolutionsFromDevice {
		return "Scanner capabilities unknown — options from config."
	}
	var fromCfg []string
	if !ch.SizesFromDevice {
		fromCfg = append(fromCfg, "sizes")
	}
	if !ch.ModesFromDevice {
		fromCfg = append(fromCfg, "modes")
	}
	if !ch.ResolutionsFromDevice {
		fromCfg = append(fromCfg, "resolution")
	}
	return "From the scanner except " + strings.Join(fromCfg, ", ") + " (unknown)."
}

// captureHint replaces editorHint: Update lives on the Profiles section now.
func captureHint(fromYAML bool) string {
	if fromYAML {
		return "From config. Update it on the Profiles tab to keep these changes."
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
