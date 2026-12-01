package ui

import (
	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
)

const (
	pad   unit.Dp = 12
	scanW unit.Dp = 260 // Scan is "larger than 64" by a wide margin
)

// layoutReady: the screen the device sits on (spec § The panel → Ready).
// Left: the choices as rows. Right: queue mark and gear above the Scan
// button. Overlays (destination/profile pickers, the queue sheet) replace
// the whole screen.
func (a *App) layoutReady(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	pst := &st.ready
	switch {
	case pst.destPicker.open:
		a.layoutPicker(th, gtx, &pst.destPicker, snap.Destinations, snap.Destination, func(name string) {
			_ = a.ctrl.SelectDestination(name)
		}, func() { pst.destPicker.open = false })
		return
	case pst.profilePicker.open:
		a.layoutPicker(th, gtx, &pst.profilePicker, snap.Profiles, snap.Profile, func(name string) {
			_ = a.ctrl.SelectProfile(name)
		}, func() { pst.profilePicker.open = false })
		return
	case pst.queueSheet.open:
		a.layoutQueueSheet(th, st, gtx)
		return
	}

	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.readyChoices(th, pst, gtx, snap)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				// Stretch the action column to the full panel height so the
				// Scan button claims all remaining space (800×480).
				if h := gtx.Constraints.Max.Y; h > 0 {
					gtx.Constraints.Min.Y = h
				}
				return a.readyAction(th, pst, gtx, snap)
			}),
		)
		return layout.Dimensions{Size: gtx.Constraints.Min}
	})
}

func (a *App) readyChoices(th *material.Theme, pst *readyState, gtx layout.Context, snap app.Snapshot) layout.Dimensions {
	flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
	children := []layout.FlexChild{
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.choiceRow(th, gtx, &pst.dest, "Destination", snap.Destination, len(snap.Destinations) > 1, func() {
				pst.profilePicker.open = false
				pst.destPicker.open = true
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.choiceRow(th, gtx, &pst.profile, "Profile", snap.Profile, len(snap.Profiles) > 1, func() {
				pst.destPicker.open = false
				pst.profilePicker.open = true
			})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.toggleRow(th, gtx, "Sides", &pst.sides,
				[]string{"One side", "Both sides"}, sidesLabel(snap.Sides), func(i int) {
					if i == 0 {
						a.ctrl.SetSides(scan.OneSide)
					} else {
						a.ctrl.SetSides(scan.BothSides)
					}
				})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.toggleRow(th, gtx, "Pages", &pst.pages,
				[]string{"This page", "Whole stack"}, pagesLabel(snap.Pages), func(i int) {
					if i == 0 {
						a.ctrl.SetPages(scan.ThisPage)
					} else {
						a.ctrl.SetPages(scan.WholeStack)
					}
				})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.markRow(th, gtx, pst, snap)
		}),
	}
	dims := flex.Layout(gtx, children...)
	return dims
}

// sidesLabel and pagesLabel are the panel's exact spec words; pure so the
// choice strings are testable.
func sidesLabel(s scan.Side) string {
	if s == scan.BothSides {
		return "Both sides"
	}
	return "One side"
}

func pagesLabel(p scan.PagesIntent) string {
	if p == scan.WholeStack {
		return "Whole stack"
	}
	return "This page"
}

// choiceRow shows "Destination — name". With a single option the name shows
// and tapping does nothing: do not pretend there is a choice (spec § Ready).
func (a *App) choiceRow(th *material.Theme, gtx layout.Context, b *widget.Clickable, caption, value string, choosable bool, open func()) layout.Dimensions {
	dims, clicked := tapRow(gtx, b, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, txt(th, sizeSmallSp, T.faint, caption).Layout)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				label := value
				if choosable {
					label += "  ›"
				}
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, txt(th, sizeBodySp, T.text, label).Layout)
			}),
		}
		d := flex.Layout(gtx, children...)
		return d
	})
	if clicked && choosable {
		open()
	}
	return dims
}

// toggleRow is a caption above a two-chip choice.
func (a *App) toggleRow(th *material.Theme, gtx layout.Context, caption string, cb *chipBar, opts []string, current string, choose func(int)) layout.Dimensions {
	return layout.Inset{Top: unit.Dp(3), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical}
		dims := flex.Layout(gtx,
			layout.Rigid(txt(th, sizeSmallSp, T.faint, caption).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, i := cb.layout(th, gtx, opts, current)
				if i >= 0 {
					choose(i)
				}
				return d
			}),
		)
		return dims
	})
}

// markRow shows the active profile's three stage marks (on/off/
// unavailable); tapping opens Settings (spec § Ready: "tapping them opens
// that profile" — Settings opens on the profile editor with the active
// profile selected).
func (a *App) markRow(th *material.Theme, gtx layout.Context, pst *readyState, snap app.Snapshot) layout.Dimensions {
	marks := []struct {
		name string
		t    app.TriState
	}{
		{"deskew", snap.Marks.Deskew},
		{"sharpen", snap.Marks.Sharpen},
		{"text", snap.Marks.Text},
	}
	return layout.Inset{Top: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
		children := make([]layout.FlexChild, 0, len(marks))
		for i, m := range marks {
			i, m := i, m
			children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				s, col := stateText(m.t)
				d, clicked := tapButton(th, gtx, &pst.marks[i], m.name+": "+s, T.surface, col, sizeSmallSp)
				if clicked {
					a.ctrl.OpenSettings()
				}
				return d
			}))
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}

// readyAction stacks the queue mark and gear above the Scan button, and
// prints the scan-disabled reason or the last one-line error underneath
// (spec § Ready, § Errors the person sees).
func (a *App) readyAction(th *material.Theme, pst *readyState, gtx layout.Context, snap app.Snapshot) layout.Dimensions {
	return layout.Inset{Left: pad}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		// Pin the column to scanW; height was stretched by the parent.
		gtx.Constraints.Min.X = clamp(gtx.Dp(scanW), gtx.Constraints.Max.X)

		topRow := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
		topChildren := []layout.FlexChild{}
		if snap.QueueCount > 0 {
			topChildren = append(topChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButton(th, gtx, &pst.queue, "Queue: "+itoa(snap.QueueCount), T.surface, T.text, sizeBodySp)
				if clicked {
					pst.queueSheet.open = true
				}
				return d
			}))
		}
		topChildren = append(topChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			d, clicked := tapButton(th, gtx, &pst.gear, "Settings", T.surface, T.text, sizeBodySp)
			if clicked {
				a.ctrl.OpenSettings()
			}
			return d
		}))

		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d := topRow.Layout(gtx, topChildren...)
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				if !snap.ScanEnabled {
					return inert(th, gtx, &pst.scan, "Scan", sizeTitleSp)
				}
				d, clicked := tapButtonH(th, gtx, &pst.scan, "Scan", T.primary, T.onPrimary, sizeTitleSp, unit.Dp(0))
				if clicked {
					_ = a.ctrl.PressScan(a.runCtx)
				}
				return d
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				line := snap.ScanReason
				if line == "" {
					line = snap.ErrLine
				}
				if line == "" {
					return layout.Dimensions{}
				}
				return layout.UniformInset(unit.Dp(6)).Layout(gtx, txt(th, sizeSmallSp, T.faint, line).Layout)
			}),
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}

// layoutPicker is the full-screen choice list for one tap on a Ready
// selection: big rows, current highlighted, Back on top.
func (a *App) layoutPicker(th *material.Theme, gtx layout.Context, ps *pickerState, items []string, current string, choose func(string), back func()) {
	for len(ps.items) < len(items) {
		ps.items = append(ps.items, new(widget.Clickable))
	}
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButton(th, gtx, &ps.cancel, "Back", T.surface, T.text, sizeBodySp)
				if clicked {
					back()
				}
				return d
			}),
		}
		for i, name := range items {
			i, name := i, name
			children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				bg, fg := T.surface, T.text
				if name == current {
					bg, fg = T.primary, T.onPrimary
				}
				d, clicked := tapButton(th, gtx, ps.items[i], name, bg, fg, sizeTitleSp)
				if clicked {
					choose(name)
					back()
				}
				return d
			}))
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}
