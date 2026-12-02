package ui

import (
	"strconv"
	"sync"
	"time"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
)

// Settings: the gear, not a fifth scan-path mode (spec § The panel →
// Settings). It edits choices among things that already exist; creating
// destinations, profiles, or passwords stays YAML in v1.

type settingsState struct {
	list     widget.List
	back     widget.Clickable
	rescan   widget.Clickable
	dests    settingsDestState
	profiles settingsProfileState
	queue    queueListState
}

// settingsProfileState is the profile editor: which existing profile is
// open, plus the control state.
type settingsProfileState struct {
	editing string
	deskew  widget.Clickable
	sharpen widget.Clickable
	text    widget.Clickable
	// One chipBar per grid row (design standards: fixed 3-wide cells,
	// shared with the Ready page-size block via chipGrid).
	nameBars [2]chipBar // up to 6 profiles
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
	makeDefault, test widget.Clickable
}

// queueListState carries the shared queue list (Ready badge sheet and the
// Settings section). Rows are SQLite-backed, so they are cached briefly
// against per-frame refresh.
type queueListState struct {
	rows   []app.QueueRow
	cached time.Time
	err    string
	cells  []queueRowClicks
}

type queueRowClicks struct {
	retry, discard widget.Clickable
}

// layoutSettings renders the Settings screen as one scrolling column.
func (a *App) layoutSettings(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	sst := &st.settings
	sst.dests.init()
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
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
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.settingsScroll(th, st, gtx)
			}),
		)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	})
}

func (s *settingsDestState) init() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lines == nil {
		s.lines = map[string]string{}
		s.busy = map[string]bool{}
	}
}

func (a *App) settingsScroll(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	sst := &st.settings
	sections := []settingsSection{sectionScanner, sectionDefaults, sectionProfile, sectionQueue}
	// widget.List hands elements UNBOUNDED constraints (both axes). Any
	// element that does width math (chipGrid!) must see the viewport
	// width, not 999972 — that overflow once painted every chip row as
	// one full-width strip. Capture the bounded width OUTSIDE the list.
	vpW := gtx.Constraints.Max.X
	return sst.list.Layout(gtx, len(sections), func(gtx layout.Context, i int) layout.Dimensions {
		if gtx.Constraints.Max.X <= 0 || gtx.Constraints.Max.X > vpW {
			gtx.Constraints.Max.X = vpW
		}
		return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			switch sections[i] {
			case sectionScanner:
				return a.settingsScanner(th, sst, gtx)
			case sectionDefaults:
				return a.settingsDestinations(th, st, gtx)
			case sectionProfile:
				return a.settingsProfileEditor(th, st, gtx)
			case sectionQueue:
				return settingsCard(th, gtx, "Queue", func(gtx layout.Context) layout.Dimensions {
					return a.queueList(th, gtx, &sst.queue)
				})
			}
			return layout.Dimensions{}
		})
	})
}

type settingsSection int

const (
	sectionScanner settingsSection = iota
	sectionDefaults
	sectionProfile
	sectionQueue
)

// --- scanner --------------------------------------------------------------

func (a *App) settingsScanner(th *material.Theme, sst *settingsState, gtx layout.Context) layout.Dimensions {
	det := a.ctrl.Scanner()
	status := det.Name
	if !det.Available {
		status = det.Reason
		if status == "" {
			status = app.SentenceNoScanner
		}
	}
	return settingsCard(th, gtx, "Scanner", func(gtx layout.Context) layout.Dimensions {
		row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
		d := row.Layout(gtx,
			layout.Rigid(txt(th, sizeBodySp, T.text, status).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButton(th, gtx, &sst.rescan, "Rescan", T.surface, T.text, sizeBodySp)
				if clicked {
					_ = a.ctrl.RescanScanner(a.runCtx)
				}
				return d
			}),
		)
		return d
	})
}

// --- destinations: defaults and host tests --------------------------------

func (a *App) settingsDestinations(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	sst := &st.settings.dests
	details := a.ctrl.DestinationDetails()
	sst.mu.Lock()
	for len(sst.cells) < len(details) {
		sst.cells = append(sst.cells, settingsDestCells{})
	}
	sst.mu.Unlock()

	return settingsCard(th, gtx, "Destinations", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := make([]layout.FlexChild, 0, len(details))
		for i, d := range details {
			i, d := i, d
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				name := d.Name + " (" + d.Type + ")"
				if d.IsDefault {
					name += " — default"
				}
				inner := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
				rowChildren := []layout.FlexChild{
					layout.Rigid(txt(th, sizeBodySp, T.text, name).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						btns := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
						cells := &sst.cells[i]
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
		dims := col.Layout(gtx, children...)
		return dims
	})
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

// runDestTest answers "does the host respond" (spec § Settings). Exactly
// one sentence on screen either way; the real cause belongs in logs.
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
	a.wake()
}

// --- profile editor ---------------------------------------------------------

func (a *App) settingsProfileEditor(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	pst := &st.settings.profiles
	details := a.ctrl.ProfileDetails()
	// pst.editing keys by profile ID (issue #58): names are display-only
	// and may repeat, so the editor must never resolve by name.
	if pst.editing == "" || !profileIDE(details, pst.editing) {
		pst.editing = a.ctrl.Snapshot().ProfileID
	}
	names := make([]string, 0, len(details))
	for _, d := range details {
		names = append(names, d.Name)
	}
	return settingsCard(th, gtx, "Profile", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		dims := col.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, i := chipGrid(th, gtx, pst.nameBars[:], names, nameOf(details, pst.editing), sizePerRow, false)
				if i >= 0 {
					pst.editing = details[i].ID
				}
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return a.profileFields(th, pst, gtx, details)
			}),
		)
		return dims
	})
}

func profileIDE(ds []app.ProfileDetail, id string) bool {
	for _, d := range ds {
		if d.ID == id {
			return true
		}
	}
	return false
}

// nameOf maps the edited profile's ID back to its display label (the chip
// grid speaks words, not UUIDs). Duplicate labels pick the first match —
// a known, accepted trade until renaming/OSK (#59) lands.
func nameOf(ds []app.ProfileDetail, id string) string {
	for _, d := range ds {
		if d.ID == id {
			return d.Name
		}
	}
	return ""
}

func (a *App) profileFields(th *material.Theme, pst *settingsProfileState, gtx layout.Context, details []app.ProfileDetail) layout.Dimensions {
	var cur app.ProfileDetail
	for _, d := range details {
		if d.ID == pst.editing {
			cur = d
		}
	}
	col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
	children := []layout.FlexChild{
		stageToggle(th, &pst.deskew, "Deskew", cur.Deskew, func(on bool) {
			_ = a.ctrl.ToggleProfileStage(pst.editing, app.StageDeskew, on)
		}),
		stageToggle(th, &pst.sharpen, "Sharpen", cur.Sharpen, func(on bool) {
			_ = a.ctrl.ToggleProfileStage(pst.editing, app.StageSharpen, on)
		}),
	}
	if cur.Text == app.StageUnavailable {
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, txt(th, sizeBodySp, T.faint, "Text recognition: unavailable (no tesseract)").Layout)
		}))
	} else {
		children = append(children, stageToggle(th, &pst.text, "Text recognition", cur.Text == app.StageOn, func(on bool) {
			_ = a.ctrl.ToggleProfileStage(pst.editing, app.StageText, on)
		}))
	}
	children = append(children,
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			sizeNames := make([]string, len(app.ProfilePageSizes))
			for k, key := range app.ProfilePageSizes {
				sizeNames[k] = app.PageSizeLabel(key)
			}
			d, i := chipGrid(th, gtx, pst.sizeBars[:], sizeNames, app.PageSizeLabel(cur.PageSize), sizePerRow, false)
			if i >= 0 {
				_ = a.ctrl.SetProfileSize(pst.editing, app.ProfilePageSizes[i], cur.Mode, cur.Resolution)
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
				_ = a.ctrl.SetProfileSize(pst.editing, cur.PageSize, app.ProfileModes[i], cur.Resolution)
			}
			return d
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d, i := chipGrid(th, gtx, pst.resBars[:], resChoices(), strconv.Itoa(cur.Resolution), sizePerRow, false)
			if i >= 0 {
				_ = a.ctrl.SetProfileSize(pst.editing, cur.PageSize, cur.Mode, app.ProfileResolutions[i])
			}
			return d
		}),
	)
	dims := col.Layout(gtx, children...)
	return dims
}

func resChoices() []string {
	out := make([]string, 0, len(app.ProfileResolutions))
	for _, r := range app.ProfileResolutions {
		out = append(out, strconv.Itoa(r))
	}
	return out
}

// stageToggle is one on/off row; the whole row is the touch target.
func stageToggle(th *material.Theme, b *widget.Clickable, name string, on bool, set func(bool)) layout.FlexChild {
	return layout.Rigid(func(gtx layout.Context) layout.Dimensions {
		// chipPad outside the surface: stacked full-width rows must
		// read as separate targets, not one connected bar (design
		// standards). With the 48dp minimum height, the padded cell
		// still clears the touch floor.
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			d, clicked := tapRow(gtx, b, func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				state, col := "off", T.faint
				if on {
					state, col = "on", T.ok
				}
				d := row.Layout(gtx,
					layout.Rigid(txt(th, sizeBodySp, T.text, name).Layout),
					layout.Rigid(txt(th, sizeBodySp, col, state).Layout),
				)
				return d
			})
			if clicked {
				set(!on)
			}
			return d
		})
	})
}

// --- queue ------------------------------------------------------------------

// layoutQueueSheet is the Ready queue badge's overlay: the same list, full
// screen, with Back (spec § Ready: tap = retry or discard).
func (a *App) layoutQueueSheet(th *material.Theme, st *panelState, gtx layout.Context) {
	sheet := &st.ready.queueSheet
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

// settingsCard is a titled surface block.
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
