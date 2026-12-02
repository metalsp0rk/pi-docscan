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

	// chipPad is the breathing room on all sides of every discrete tap
	// surface (chips, picker rows): adjacent targets must read as
	// separate, never as one connected bar (design standards).
	chipPad unit.Dp = 2

	// sizePerRow/sizeRowsMax bound the page-size chip block: a tidy 3×2
	// grid fits the 800×480 panel beside the action column (issue #52,
	// grid shape per the owner's walk-through). Cells are grid-wide even
	// on a short row, so one last chip never stretches across the panel.
	// More than 6 configured sizes is a config smell; the extras stay
	// reachable in Settings' profile editor.
	sizePerRow  = 3
	sizeRowsMax = 2
)

// layoutReady and the busy (Working) view share one shell (issue #52):
// the page-size chips and the two short toggles on the left, the action
// column on the right with Destination next to Settings, and a progress
// bar plus status message box docked at the very bottom. While a job
// runs, the choices render disabled and Scan becomes a red Abort.
func (a *App) layoutReady(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	a.layoutShell(th, st, gtx, snap, false)
}

func (a *App) layoutShell(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot, busy bool) {
	pst := &st.ready
	switch {
	case pst.destPicker.open:
		a.layoutPicker(th, gtx, &pst.destPicker, snap.Destinations, snap.Destination, func(name string) {
			_ = a.ctrl.SelectDestination(name)
		}, func() { pst.destPicker.open = false })
		return
	case pst.queueSheet.open:
		a.layoutQueueSheet(th, st, gtx)
		return
	}

	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical}
		return flex.Layout(gtx,
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				return row.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return a.shellChoices(th, pst, gtx, snap, busy)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return a.shellActions(th, pst, gtx, snap, busy)
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Inset{Top: pad}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return a.statusStrip(th, gtx, snap, busy)
				})
			}),
		)
	})
}

// shellChoices: the page-size chips on top, then the two short toggles
// (issue #52 — everything packs upward; the freed bottom is the status
// strip's). The old deskew/sharpen/text mark row is gone: it only
// navigated to Settings, which Settings still does via its own button.
func (a *App) shellChoices(th *material.Theme, pst *readyState, gtx layout.Context, snap app.Snapshot, busy bool) layout.Dimensions {
	sizes := a.ctrl.PageSizes()
	flex := layout.Flex{Axis: layout.Vertical}
	children := []layout.FlexChild{
		layout.Rigid(txt(th, sizeSmallSp, T.faint, "Page size").Layout),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.sizeChips(th, pst, gtx, sizes, busy)
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.toggleRow(th, gtx, "Sides", &pst.sides, busy,
				[]string{"One side", "Both sides"}, sidesLabel(snap.Sides), func(i int) {
					if i == 0 {
						a.ctrl.SetSides(scan.OneSide)
					} else {
						a.ctrl.SetSides(scan.BothSides)
					}
				})
		}),
		layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			return a.toggleRow(th, gtx, "Pages", &pst.pages, busy,
				[]string{"One page", "Whole stack"}, pagesLabel(snap.Pages), func(i int) {
					if i == 0 {
						a.ctrl.SetPages(scan.ThisPage)
					} else {
						a.ctrl.SetPages(scan.WholeStack)
					}
				})
		}),
	}
	return flex.Layout(gtx, children...)
}

// sizeChips shows the configured page sizes as a chip block: common sizes
// first (PageSizes' order), up to sizeRowsMax rows of sizePerRow. A chip
// selects the profile carrying that size.
func (a *App) sizeChips(th *material.Theme, pst *readyState, gtx layout.Context, sizes []app.PageSizeOption, busy bool) layout.Dimensions {
	shown := sizes
	if len(shown) > sizePerRow*sizeRowsMax {
		shown = shown[:sizePerRow*sizeRowsMax]
	}
	rows := (len(shown) + sizePerRow - 1) / sizePerRow
	if rows == 0 {
		rows = 1
	}
	outer := layout.Flex{Axis: layout.Vertical}
	children := make([]layout.FlexChild, 0, rows)
	for r := 0; r < rows; r++ {
		r := r
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			lo := r * sizePerRow
			hi := lo + sizePerRow
			if hi > len(shown) {
				hi = len(shown)
			}
			opts := make([]string, 0, hi-lo)
			current := ""
			for _, s := range shown[lo:hi] {
				opts = append(opts, s.Label)
				if s.Selected {
					current = s.Label
				}
			}
			pst.sizeRows[r].disable = busy
			// Fix the cell width to the FULL grid width divided by
			// sizePerRow, then pad the row's remainder with empty
			// space: a 4-chip grid's last row of 1 must not stretch
			// that one chip across the whole panel.
			full := gtx.Constraints.Max.X
			if full > 0 {
				cell := gtx
				cell.Constraints.Max.X = full * len(opts) / sizePerRow
				d, i := pst.sizeRows[r].layout(th, cell, opts, current)
				if len(opts) < sizePerRow && full > d.Size.X {
					tail := layout.Flex{Axis: layout.Horizontal}
					d = tail.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return d }),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return layout.Dimensions{}
						}),
					)
				}
				if i >= 0 {
					_ = a.ctrl.SelectPageSize(shown[lo+i].Size)
				}
				return d
			}
			d, i := pst.sizeRows[r].layout(th, gtx, opts, current)
			if i >= 0 {
				_ = a.ctrl.SelectPageSize(shown[lo+i].Size)
			}
			return d
		}))
	}
	return outer.Layout(gtx, children...)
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
	return "One page"
}

// toggleRow is a caption above a two-chip choice.
func (a *App) toggleRow(th *material.Theme, gtx layout.Context, caption string, cb *chipBar, disable bool, opts []string, current string, choose func(int)) layout.Dimensions {
	return layout.Inset{Top: unit.Dp(6), Bottom: unit.Dp(3)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical}
		return flex.Layout(gtx,
			layout.Rigid(txt(th, sizeSmallSp, T.faint, caption).Layout),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				cb.disable = disable
				d, i := cb.layout(th, gtx, opts, current)
				cb.disable = false
				if i >= 0 {
					choose(i)
				}
				return d
			}),
		)
	})
}

// shellActions stacks the nav buttons above the big action button:
// Destination (its own screen, next to Settings by the owner's request),
// the queue mark when jobs wait, then Scan — which is a red Abort while a
// scan runs and a drained "Sending…" while a send runs (a send cannot be
// cancelled; the queue retries it, so the panel never promises an abort
// that cannot abort).
func (a *App) shellActions(th *material.Theme, pst *readyState, gtx layout.Context, snap app.Snapshot, busy bool) layout.Dimensions {
	return layout.Inset{Left: pad}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		// Pin the column to scanW in BOTH axes. Flexed children distribute
		// mainMax, so an unpinned Max.X here once measured the whole panel
		// wide and starved the choices column to zero (visible in the live
		// shell: everything crammed to the left). The parent asked for this
		// column's width; hand its children exactly that box.
		if w := clamp(gtx.Dp(scanW), gtx.Constraints.Max.X); w > 0 {
			gtx.Constraints.Min.X = w
			gtx.Constraints.Max.X = w
		}
		if h := gtx.Constraints.Max.Y; h > 0 {
			gtx.Constraints.Min.Y = h // Scan/Abort claims all remaining height
		}

		nav := layout.Flex{Axis: layout.Vertical}
		navChildren := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				label := "Destination: " + snap.Destination
				if len(snap.Destinations) > 1 {
					d, clicked := tapButton(th, gtx, &pst.dest, label+"  ›", T.surface, T.text, sizeBodySp)
					if clicked {
						pst.destPicker.open = true
					}
					return d
				}
				return inert(th, gtx, &pst.dest, label, sizeBodySp)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				children := []layout.FlexChild{}
				if snap.QueueCount > 0 {
					children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButton(th, gtx, &pst.queue, "Queue: "+itoa(snap.QueueCount), T.surface, T.text, sizeBodySp)
						if clicked {
							pst.queueSheet.open = true
						}
						return d
					}))
				}
				children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					d, clicked := tapButton(th, gtx, &pst.gear, "Settings", T.surface, T.text, sizeBodySp)
					if clicked {
						a.ctrl.OpenSettings()
					}
					return d
				}))
				return layout.Inset{Top: unit.Dp(6)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
					return row.Layout(gtx, children...)
				})
			}),
		}

		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
		return flex.Layout(gtx,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return nav.Layout(gtx, navChildren...)
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Min.Y = 0 // the Abort/Scan block fills what the nav left
				switch {
				case busy && snap.Busy != app.BusySending:
					d, clicked := tapButtonH(th, gtx, &pst.abort, "Abort", T.danger, T.onPrimary, sizeTitleSp, unit.Dp(0))
					if clicked {
						a.ctrl.CancelScan()
					}
					return d
				case busy:
					return inert(th, gtx, &pst.abort, "Sending…", sizeTitleSp)
				case !snap.ScanEnabled:
					return inert(th, gtx, &pst.scan, "Scan", sizeTitleSp)
				default:
					d, clicked := tapButtonH(th, gtx, &pst.scan, "Scan", T.primary, T.onPrimary, sizeTitleSp, unit.Dp(0))
					if clicked {
						_ = a.ctrl.PressScan(a.runCtx)
					}
					return d
				}
			}),
		)
	})
}

// statusFor is the bottom strip's content: one sentence and a 0…1
// progress fraction (the bar shows only while busy). The bar is an honest
// page ladder — pages counted, percentages never faked (spec § The panel:
// the panel speaks in pages).
func statusFor(snap app.Snapshot, busy bool) (msg string, progress float32) {
	switch {
	case busy && snap.Busy == app.BusySending:
		return "Sending…", 1
	case busy:
		line, _ := workLine(snap.Busy)
		if snap.ProgressPages > 0 {
			line += " " + itoa(snap.ProgressPages) + " pages"
		}
		return line, pageLadder(snap.ProgressPages)
	case snap.ScanReason != "":
		return snap.ScanReason, 0
	case snap.ErrLine != "":
		return snap.ErrLine, 0
	default:
		return "Ready: " + snap.Profile + " → " + snap.Destination, 0
	}
}

// pageLadder maps landed pages onto the bar: nothing yet is a sliver,
// each page closes half the remaining distance, and the bar never claims
// completion before the pipeline finishes on its own.
func pageLadder(pages int) float32 {
	if pages <= 0 {
		return 0.04
	}
	v := float32(pages) / float32(pages+1)
	if v > 0.95 {
		v = 0.95
	}
	return v
}

// statusStrip: the message box at the very bottom — a progress bar while
// busy above the current sentence, on a surface card.
func (a *App) statusStrip(th *material.Theme, gtx layout.Context, snap app.Snapshot, busy bool) layout.Dimensions {
	msg, progress := statusFor(snap, busy)
	return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical}
		children := []layout.FlexChild{}
		if busy {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				pb := material.ProgressBar(th, progress)
				pb.Color = T.primary
				pb.TrackColor = T.bg
				pb.Height = unit.Dp(8)
				pb.Radius = unit.Dp(4)
				return pb.Layout(gtx)
			}))
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Spacer{Height: unit.Dp(6)}.Layout(gtx)
			}))
		}
		children = append(children, layout.Rigid(txt(th, sizeBodySp, T.text, msg).Layout))
		return flex.Layout(gtx, children...)
	})
}

// layoutPicker is the full-screen choice list opened from the shell
// (destination screen): big rows, current highlighted, Back on top.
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
				// chipPad on all sides: picker rows read as separate
				// targets, matching the Ready chips (design standards).
				return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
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
				})
			}))
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}
