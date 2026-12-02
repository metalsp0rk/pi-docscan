package ui

import (
	"image"
	"strings"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	"github.com/metalsp0rk/pi-docscan/internal/app"
	"github.com/metalsp0rk/pi-docscan/internal/scan"
)

// layoutWorking: since issue #52 the busy state shares the Ready shell —
// disabled choices, Scan replaced by a red Abort, progress and the work
// sentence in the bottom strip. Only a prompt takes over the whole
// screen (spec § The panel → Working: one prompt, one or two
// confirmations).
func (a *App) layoutWorking(th *material.Theme, st *panelState, gtx layout.Context, snap app.Snapshot) {
	if snap.Prompt != nil {
		a.layoutPrompt(th, &st.working, gtx, *snap.Prompt)
		return
	}
	a.layoutShell(th, st, gtx, snap, true)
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

// thumbsStrip lays page thumbnails horizontally in order; each carries
// its number and a remove button. Scroll is wheel/trackpad plus ◀▶ page
// buttons — deliberately NO dragging list: a drag claim over the strip
// (3dp slop, then pointer grab) cancels the remove buttons underneath,
// exactly the Settings tap-death.
func (a *App) thumbsStrip(th *material.Theme, st *panelState, cst *checkState, gtx layout.Context, snap app.Snapshot) layout.Dimensions {
	cardW := gtx.Dp(unit.Dp(150))
	box := image.Point{X: cardW - gtx.Dp(unit.Dp(28)), Y: clamp(gtx.Constraints.Max.Y-gtx.Dp(unit.Dp(80)), 0) - gtx.Dp(unit.Dp(16))}
	if box.Y < 24 {
		box.Y = 24
	}
	vpW, vpH := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if vpW <= 0 {
		return layout.Dimensions{}
	}
	ss := &st.check.strip
	if ss.tag == nil {
		ss.tag = new(scrollArea)
	}
	for {
		e, ok := gtx.Event(pointer.Filter{
			Target:  ss.tag,
			Kinds:   pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			// A mouse wheel over a horizontal strip: fold Y into X.
			ss.offX = clampScroll(ss.offX+int(pe.Scroll.X)+int(pe.Scroll.Y), ss.contentW, vpW)
		}
	}
	overflows := ss.contentW-vpW > 0
	contentW := 0
	stack := layout.Stack{Alignment: layout.W}
	children := []layout.StackChild{
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			event.Op(gtx.Ops, ss.tag)
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			// thumbs + rails are sibling columns: arrows take their
			// own width, thumbnails never hide under them.
			outer := layout.Flex{Axis: layout.Horizontal}
			// rail builds a fixed-width, vertically centered arrow
			// column; clicks page by 4/5 of the STRIP width (captured
			// from the enclosing scope).
			rail := func(left bool) layout.Widget {
				return func(gtx layout.Context) layout.Dimensions {
					rw := gtx.Dp(unit.Dp(64))
					gtx.Constraints.Min.X = rw
					gtx.Constraints.Max.X = rw
					return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
						return layout.UniformInset(unit.Dp(8)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
							label := "\u25c0"
							b := &ss.left
							step := -(vpW * 4) / 5
							if !left {
								label, b = "\u25b6", &ss.right
								step = (vpW * 4) / 5
							}
							d, clicked := tapButtonH(th, gtx, b, label, T.surface, T.text, sizeBodySp, 44)
							if clicked {
								ss.offX = clampScroll(ss.offX+step, ss.contentW, vpW)
								a.invalidate()
							}
							return d
						})
					})
				}
			}
			outerKids := []layout.FlexChild{}
			if overflows {
				outerKids = append(outerKids, layout.Rigid(rail(true)))
			}
			outerKids = append(outerKids, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
				gtx.Constraints.Max.X = 1 << 20
				trans := op.Offset(image.Pt(-ss.offX, 0)).Push(gtx.Ops)
				row := layout.Flex{Axis: layout.Horizontal}
				kids := make([]layout.FlexChild, 0, len(snap.CheckPages))
				for i, pg := range snap.CheckPages {
					i, pg := i, pg
					kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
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
												d, clicked := tapButton(th, gtx, cst.remove[i], "\u00d7", T.surface, T.danger, sizeBodySp)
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
					}))
				}
				d := row.Layout(gtx, kids...)
				trans.Pop()
				contentW = d.Size.X
				return d
			}))
			if overflows {
				outerKids = append(outerKids, layout.Rigid(rail(false)))
			}
			return outer.Layout(gtx, outerKids...)
		}),
	}
	area := clip.Rect{Max: image.Pt(vpW, vpH)}.Push(gtx.Ops)
	stack.Layout(gtx, children...)
	area.Pop()
	ss.contentW = contentW
	ss.offX = clampScroll(ss.offX, contentW, vpW)
	return layout.Dimensions{Size: gtx.Constraints.Min}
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
