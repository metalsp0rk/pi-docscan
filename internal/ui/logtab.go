package ui

import (
	"image/color"
	"strconv"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// The Log tab (issue #66): the service's own lines, newest first, from
// the in-memory ring the sink feeds. Two rules shape this file:
//
//   - READ-ONLY. Nothing here calls the logger. A rendered log line is
//     not an event; drawing the view cannot loop a line back into the
//     ring it shows (the owner's amplification callout, pinned by
//     TestLogTabRendersDoNotFeedTheRing). UI events worth logging go
//     through the same single sink, and the ring's category filter
//     (app.LogUICategory) drops anything from the log view's path.
//   - HONEST WINDOW. The ring is the last few hundred lines of
//     memory, not the journal; the tab says so, and says so again
//     when the caps had to drop lines. The journal on disk stays the
//     full record (spec § Logging).
//
// Touch: the list carries NO drag claim — it is plain text rows, so
// the wheel (the whole Settings viewport already takes it) and the
// page buttons below are the only movers. Same rule that killed the
// old drag list over tap targets (#54); #65 may revisit it.

// logPageSize: lines per page. 12 small rows plus the controls and
// footer stay inside the 480dp panel without any scrolling at all.
const logPageSize = 12

func (a *App) logCard(th *material.Theme, st *panelState, gtx layout.Context) layout.Dimensions {
	lg := &st.settings.log
	floor := lg.floor
	if floor == "" {
		floor = "info"
	}
	entries := a.ctrl.LogLines(floor)
	total := len(entries)

	pages := (total + logPageSize - 1) / logPageSize
	if pages < 1 {
		pages = 1
	}
	if lg.page >= pages { // floor change or Clear shrank the window
		lg.page = pages - 1
	}
	start := lg.page * logPageSize
	end := start + logPageSize
	if end > total {
		end = total
	}

	floorLabel := "Normal"
	if floor == "debug" {
		floorLabel = "Debug"
	}
	return settingsCard(th, gtx, "System log", func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical}
		kids := []layout.FlexChild{
			// Controls: verbosity dropdown + memory-only clear.
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				return row.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &lg.verbos, "Show: "+floorLabel+"  ›", T.surface, T.text, sizeSmallSp, unit.Dp(44))
						if clicked {
							lg.dd.openWith("Verbosity", false,
								[]dropdownOption{
									{ID: "info", Label: "Normal", Current: floor != "debug"},
									{ID: "debug", Label: "Debug", Current: floor == "debug"},
								},
								[]string{floor},
								func(ids []string) {
									if len(ids) == 1 {
										lg.floor, lg.page = ids[0], 0
									}
								})
							a.invalidate()
						}
						return d
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &lg.clear, "Clear", T.surface, T.danger, sizeSmallSp, unit.Dp(44))
						if clicked {
							a.ctrl.ClearLog() // journal keeps everything
							lg.page = 0
							a.invalidate()
						}
						return d
					}),
				)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Spacer{Height: unit.Dp(6)}.Layout(gtx)
			}),
		}
		if total == 0 {
			kids = append(kids, layout.Rigid(txt(th, sizeBodySp, T.faint, "Nothing logged yet in this session.").Layout))
		}
		for _, e := range entries[start:end] {
			e := e
			kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				line := e.At.Format("15:04:05") + "  " + e.Level + "  " + e.Msg
				return txt(th, sizeSmallSp, levelColor(e.Level), line).Layout(gtx)
			}))
		}
		if d := a.ctrl.LogDropped(); d > 0 {
			kids = append(kids, layout.Rigid(txt(th, sizeSmallSp, T.danger, droppedSentence(d)).Layout))
		}
		// Page buttons: the touch-safe movers (no drag claim). Muted
		// AND drained at the ends, like every other disabled surface.
		kids = append(kids,
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Spacer{Height: unit.Dp(6)}.Layout(gtx)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				newerBg, newerFg, newerOK := T.bg, T.faint, lg.page > 0
				olderBg, olderFg, olderOK := T.bg, T.faint, lg.page < pages-1
				return row.Layout(gtx,
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &lg.newer, "‹  Newer", newerBg, newerFg, sizeSmallSp, unit.Dp(44))
						if clicked && newerOK {
							lg.page--
							a.invalidate()
						}
						return d
					}),
					layout.Rigid(txt(th, sizeSmallSp, T.faint,
						"Page "+strconv.Itoa(lg.page+1)+"/"+strconv.Itoa(pages)).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &lg.older, "Older  ›", olderBg, olderFg, sizeSmallSp, unit.Dp(44))
						if clicked && olderOK {
							lg.page++
							a.invalidate()
						}
						return d
					}),
				)
			}),
			layout.Rigid(txt(th, sizeSmallSp, T.faint,
				"In-memory window (last 500 lines, newest first). The service journal on disk keeps everything.").Layout),
		)
		return col.Layout(gtx, kids...)
	})
}

// levelColor: quiet lines stay quiet; loud lines cannot be missed.
func levelColor(level string) color.NRGBA {
	switch level {
	case "error":
		return T.danger
	case "warning":
		return T.primary
	case "debug":
		return T.faint
	default:
		return T.text
	}
}

func droppedSentence(d int64) string {
	if d == 1 {
		return "1 line was dropped (the caps protect the panel)."
	}
	return strconv.FormatInt(d, 10) + " lines were dropped (the caps protect the panel)."
}
