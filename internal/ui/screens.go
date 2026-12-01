package ui

import (
	"image"
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
)

// layoutWorking: progress in pages, Cancel, and the single-prompt
// confirmations (spec § The panel → Working). A prompt replaces progress
// with one sentence and one or two confirmations.
func (a *App) layoutWorking(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	wst := &st.working
	if snap.Prompt != nil {
		a.layoutPrompt(th, wst, gtx, *snap.Prompt)
		return
	}

	line, showCancel := workLine(snap.Busy)
	pageLine := ""
	if snap.Busy != app.BusySending && snap.ProgressPages > 0 {
		pageLine = itoa(snap.ProgressPages) + " pages"
	}

	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				col := layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}
				textChildren := []layout.FlexChild{
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Center.Layout(gtx, txt(th, sizeTitleSp, T.text, line).Layout)
					}),
				}
				if pageLine != "" {
					textChildren = append(textChildren, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return layout.Center.Layout(gtx, txt(th, sizeBodySp, T.faint, pageLine).Layout)
					}))
				}
				d := col.Layout(gtx, textChildren...)
				return d
			}),
		}
		if showCancel {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				d, clicked := tapButtonH(th, gtx, &wst.cancel, "Cancel", T.surface, T.text, sizeBodySp, unit.Dp(80))
				if clicked {
					a.ctrl.CancelScan()
				}
				return d
			}))
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}

// workLine maps the busy kind to its panel sentence and says whether Cancel
// applies: it stops a scan; the send itself is not cancellable in v1 — the
// queue retries instead (spec § Jobs and spool).
func workLine(busy app.Busy) (line string, showCancel bool) {
	switch busy {
	case app.BusyAppending:
		return "Scanning one more sheet…", true
	case app.BusySending:
		return "Sending…", false
	default:
		return "Scanning…", true
	}
}

// layoutPrompt: one sentence, its confirmation (plus "Done" for the flatbed
// stack), and Cancel (spec § Working: single prompt and single
// confirmation; Cancel remains the way out of every scan).
func (a *App) layoutPrompt(th *material.Theme, wst *workingState, gtx layout.Context, p app.Prompt) {
	confirmLabel, showAlternate := promptButtons(p.Kind)
	layout.UniformInset(unit.Dp(24)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
			flex := layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle, Spacing: layout.SpaceEvenly}
			children := []layout.FlexChild{
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					return layout.Center.Layout(gtx, txt(th, sizeTitleSp, T.text, p.Text).Layout)
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
					rowChildren := []layout.FlexChild{
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButtonH(th, gtx, &wst.confirm, confirmLabel, T.primary, T.onPrimary, sizeTitleSp, unit.Dp(88))
							if clicked {
								a.ctrl.ResolvePrompt(promptAction(p.Kind, false))
							}
							return d
						}),
					}
					if showAlternate {
						rowChildren = append(rowChildren, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							d, clicked := tapButtonH(th, gtx, &wst.alternate, "Done", T.surface, T.text, sizeBodySp, unit.Dp(88))
							if clicked {
								a.ctrl.ResolvePrompt(promptAction(p.Kind, true))
							}
							return d
						}))
					}
					d := row.Layout(gtx, rowChildren...)
					return d
				}),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					d, clicked := tapButton(th, gtx, &wst.abort, "Cancel", T.surface, T.faint, sizeBodySp)
					if clicked {
						a.ctrl.ResolvePrompt(scan.Cancel)
					}
					return d
				}),
			}
			dims := flex.Layout(gtx, children...)
			return dims
		})
	})
}

// promptButtons names the primary confirmation per prompt kind (spec § The
// panel → Working); showAlternate adds the flatbed stack's second button.
func promptButtons(kind scan.PromptKind) (label string, showAlternate bool) {
	switch kind {
	case scan.PromptFlatbedAddAnother:
		return "Add another sheet", true
	case scan.PromptFlatbedFlip, scan.PromptFeederTurnOverStack:
		return "Done", false
	case scan.PromptFeederEmpty:
		return "Start scanning", false
	default:
		return "OK", false
	}
}

// promptAction maps taps onto scan-layer actions: primary means continue
// (Proceed), alternate means finish (Done). The panel never invents
// behavior per kind beyond labels.
func promptAction(kind scan.PromptKind, alternate bool) scan.PromptAction {
	_ = kind
	if alternate {
		return scan.Done
	}
	return scan.Proceed
}

// layoutCheck: thumbnails in reading order with a remove control each, then
// Add another sheet / Discard / Send (spec § The panel → Check). No
// filename field, no keyboard: the title is generated.
func (a *App) layoutCheck(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	cst := &st.check
	for len(cst.remove) < len(snap.CheckPages) {
		cst.remove = append(cst.remove, new(widget.Clickable))
	}

	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		flex := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceBetween}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				head := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
				d := head.Layout(gtx,
					layout.Rigid(txt(th, sizeTitleSp, T.text, "Check").Layout),
					layout.Rigid(txt(th, sizeBodySp, T.faint, itoa(len(snap.CheckPages))+" pages").Layout),
				)
				return d
			}),
			layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				return a.thumbsStrip(th, st, cst, gtx, snap)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				if len(snap.Skipped) == 0 {
					return layout.Dimensions{}
				}
				return layout.UniformInset(unit.Dp(4)).Layout(gtx,
					txt(th, sizeSmallSp, T.faint, "Skipped: "+strings.Join(snap.Skipped, ", ")).Layout)
			}),
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}
				d := row.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &cst.add, "Add another sheet", T.surface, T.text, sizeBodySp, unit.Dp(80))
						if clicked {
							_ = a.ctrl.AddSheet(a.runCtx)
						}
						return d
					}),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &cst.discard, "Discard", T.surface, T.danger, sizeBodySp, unit.Dp(80))
						if clicked {
							_ = a.ctrl.DiscardJob()
						}
						return d
					}),
					layout.Flexed(1.4, func(gtx layout.Context) layout.Dimensions {
						d, clicked := tapButtonH(th, gtx, &cst.send, "Send", T.primary, T.onPrimary, sizeTitleSp, unit.Dp(96))
						if clicked {
							_ = a.ctrl.Send(a.runCtx)
						}
						return d
					}),
				)
				return d
			}),
		}
		dims := flex.Layout(gtx, children...)
		return dims
	})
}

// thumbsStrip scrolls page thumbnails horizontally in order; each carries
// its number and a remove button.
func (a *App) thumbsStrip(th *material.Theme, st *panelState, cst *checkState, gtx layout.Context, snap app.Snapshot) layout.Dimensions {
	cardW := gtx.Dp(unit.Dp(150))
	box := image.Point{X: cardW - gtx.Dp(unit.Dp(28)), Y: clamp(gtx.Constraints.Max.Y-gtx.Dp(unit.Dp(80)), 0) - gtx.Dp(unit.Dp(16))}
	if box.Y < 24 {
		box.Y = 24
	}
	lst := &st.check.strip
	return lst.Layout(gtx, len(snap.CheckPages), func(gtx layout.Context, i int) layout.Dimensions {
		pg := snap.CheckPages[i]
		gtx.Constraints.Min.X = cardW
		return layout.Inset{Top: unit.Dp(4), Right: unit.Dp(8)}.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
				col := layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle}
				dims := col.Layout(gtx,
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return st.thumbWidget(gtx, pg.Path, box)
					}),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween}
						d := row.Layout(gtx,
							layout.Rigid(txt(th, sizeSmallSp, T.text, itoa(pg.Number)).Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								d, clicked := tapButton(th, gtx, cst.remove[i], "×", T.surface, T.danger, sizeBodySp)
								if clicked {
									_ = a.ctrl.RemovePage(pg.Number)
								}
								return d
							}),
						)
						return d
					}),
				)
				return dims
			})
		})
	})
}

// layoutSent: one line, then auto-return; a non-retryable failure waits for
// the tap (spec § The panel → Sent). The whole surface is the tap target.
func (a *App) layoutSent(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	_, clicked := fullTap(gtx, &st.sent, func(gtx layout.Context) layout.Dimensions {
		col := layout.Flex{Axis: layout.Vertical, Alignment: layout.Middle, Spacing: layout.SpaceEvenly}
		children := []layout.FlexChild{
			layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, txt(th, sizeHugeSp, T.text, snap.SentLine).Layout)
			}),
		}
		if snap.SentSticky {
			children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				return layout.Center.Layout(gtx, txt(th, sizeBodySp, T.faint, "Tap anywhere to continue").Layout)
			}))
		}
		d := col.Layout(gtx, children...)
		return d
	})
	if clicked {
		a.ctrl.AckSent()
	}
}
