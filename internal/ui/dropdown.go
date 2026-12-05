package ui

import (
	"image"
	"image/color"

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

// dropdown is the popup selector (issue #67): a vertically scrolling list
// that pops over the main display, with a right rail carrying the scroll
// arrows, an ✕ that closes WITHOUT applying (the previous choice stands),
// and a ✓ checkbox button that commits the pending choice. Selection is
// always pending-until-✓; the list highlights pending items and marks
// what is applied right now. Multi mode (caller-enabled) lets a tap
// toggle several items before committing.
//
// Like every scroller here it carries NO drag claim (the List tap-death
// lesson): wheel/trackpad scrolls, the ▲▼ rail pages. Scroll is local
// state, so every handler that changes it calls a.invalidate().

type dropdownOption struct {
	ID      string
	Label   string
	Note    string // right-hand note: "active", "panel", …
	Current bool   // applied right now
}

type dropdownState struct {
	open             bool
	title            string
	multi            bool
	rows             []*widget.Clickable
	offY             int
	contentH         int
	vpH              int
	tag              *scrollArea
	pageUp, pageDown widget.Clickable
	confirm, cancel  widget.Clickable
	pending          []string
	list             []dropdownOption
	commit           func(ids []string)
}

// openWith arms the popup: the caller's current IDs seed the pending
// set; commit receives the IDs chosen at ✓ (empty only if the caller
// allows an empty selection).
func (d *dropdownState) openWith(title string, multi bool, opts []dropdownOption, current []string, commit func([]string)) {
	d.open = true
	d.title, d.multi, d.list, d.commit = title, multi, opts, commit
	d.pending = append([]string{}, current...)
	d.offY, d.contentH = 0, 0
}

// toggle is the selection semantic, kept pure so it is testable without
// a frame: single mode replaces the pending set, multi mode toggles.
func (d *dropdownState) toggle(id string) {
	if !d.multi {
		d.pending = []string{id}
		return
	}
	for i, p := range d.pending {
		if p == id {
			d.pending = append(d.pending[:i], d.pending[i+1:]...)
			return
		}
	}
	d.pending = append(d.pending, id)
}

func (d *dropdownState) isPending(id string) bool {
	for _, p := range d.pending {
		if p == id {
			return true
		}
	}
	return false
}

// layoutDropdown paints the full-screen popup.
func (a *App) layoutDropdown(th *material.Theme, gtx layout.Context, d *dropdownState) {
	if d.tag == nil {
		d.tag = new(scrollArea)
	}
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
			inner := layout.UniformInset(unit.Dp(10))
			return inner.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				col := layout.Flex{Axis: layout.Vertical}
				return col.Layout(gtx,
					layout.Rigid(txt(th, sizeTitleSp, T.text, d.title).Layout),
					layout.Rigid(func(gtx layout.Context) layout.Dimensions {
						return a.dropdownBody(th, gtx, d)
					}),
				)
			})
		})
	})
}

func (a *App) dropdownBody(th *material.Theme, gtx layout.Context, d *dropdownState) layout.Dimensions {
	vpW, vpH := gtx.Constraints.Max.X, gtx.Constraints.Max.Y
	if vpW <= 0 || vpH <= 0 {
		return layout.Dimensions{}
	}
	d.vpH = vpH
	// Wheel over the whole body; the rail never claims drags.
	for {
		e, ok := gtx.Event(pointer.Filter{
			Target:  d.tag,
			Kinds:   pointer.Scroll,
			ScrollY: pointer.ScrollRange{Min: -1 << 20, Max: 1 << 20},
		})
		if !ok {
			break
		}
		if pe, ok := e.(pointer.Event); ok {
			d.offY = clampScroll(d.offY+int(pe.Scroll.Y), d.contentH, vpH)
		}
	}
	for len(d.rows) < len(d.list) {
		d.rows = append(d.rows, new(widget.Clickable))
	}
	overflows := d.contentH-vpH > 0

	contentH := 0
	stack := layout.Stack{Alignment: layout.N}
	children := []layout.StackChild{
		layout.Expanded(func(gtx layout.Context) layout.Dimensions {
			event.Op(gtx.Ops, d.tag)
			return layout.Dimensions{Size: gtx.Constraints.Min}
		}),
		layout.Stacked(func(gtx layout.Context) layout.Dimensions {
			row := layout.Flex{Axis: layout.Horizontal}
			kids := []layout.FlexChild{
				layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
					list := layout.Flex{Axis: layout.Vertical}
					rows := make([]layout.FlexChild, 0, len(d.list))
					for i, opt := range d.list {
						i, opt := i, opt
						rows = append(rows, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
							pending := d.isPending(opt.ID)
							bg := T.bg
							fg := T.text
							switch {
							case pending:
								bg, fg = T.primary, T.onPrimary
							}
							return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
								dims, clicked := tapRow(gtx, d.rows[i], func(gtx layout.Context) layout.Dimensions {
									return dropdownRowFace(th, gtx, bg, fg, opt, pending)
								})
								if clicked {
									d.toggle(opt.ID)
									a.invalidate()
								}
								return dims
							})
						}))
					}
					if len(d.list) == 0 {
						rows = append(rows, layout.Rigid(txt(th, sizeBodySp, T.faint, "Nothing to choose.").Layout))
					}
					gtx.Constraints.Min.X = gtx.Constraints.Max.X
					gtx.Constraints.Max.Y = 1 << 20
					trans := op.Offset(image.Pt(0, -d.offY)).Push(gtx.Ops)
					dims := list.Layout(gtx, rows...)
					trans.Pop()
					contentH = dims.Size.Y
					return dims
				}),
			}
			// The rail (owner spec): ▲▼ on top, ✕ just above the ✓
			// checkbox at the bottom — a fixed-width sibling column,
			// never an overlay (design standards).
			kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
				rw := gtx.Dp(unit.Dp(64))
				gtx.Constraints.Min.X = rw
				gtx.Constraints.Max.X = rw
				rail := layout.Flex{Axis: layout.Vertical}
				// Muted AND drained when nothing overflows (design
				// standards): the arrows never pretend to page.
				upBg, upFg := T.surface, T.text
				if !overflows {
					upBg, upFg = T.bg, T.faint
				}
				pager := func(dir int) func() {
					return func() {
						if !overflows {
							return
						}
						d.offY = clampScroll(d.offY+dir*(d.vpH*4)/5, d.contentH, d.vpH)
						a.invalidate()
					}
				}
				railKids := []layout.FlexChild{
					layout.Rigid(a.ddButton(th, &d.pageUp, "▲", upBg, upFg, pager(-1))),
					layout.Rigid(a.ddButton(th, &d.pageDown, "▼", upBg, upFg, pager(1))),
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						return layout.Dimensions{}
					}),
					layout.Rigid(a.ddButton(th, &d.cancel, "✕", T.surface, T.danger, func() {
						d.open = false // previous settings stand: nothing committed
						a.invalidate()
					})),
					layout.Rigid(a.ddButton(th, &d.confirm, "✓", T.primary, T.onPrimary, func() {
						if d.commit != nil {
							d.commit(append([]string{}, d.pending...))
						}
						d.open = false
						a.invalidate()
					})),
				}
				return rail.Layout(gtx, railKids...)
			}))
			return row.Layout(gtx, kids...)
		}),
	}
	area := clip.Rect{Max: image.Pt(vpW, vpH)}.Push(gtx.Ops)
	stack.Layout(gtx, children...)
	area.Pop()
	d.contentH = contentH
	d.offY = clampScroll(d.offY, contentH, vpH)
	return layout.Dimensions{Size: gtx.Constraints.Min}
}

// ddButton is one rail button: padded, min 44dp tall.
func (a *App) ddButton(th *material.Theme, b *widget.Clickable, label string, bg, fg color.NRGBA, run func()) layout.Widget {
	return func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(unit.Dp(4)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			d, clicked := tapButtonH(th, gtx, b, label, bg, fg, sizeBodySp, 44)
			if clicked {
				run()
			}
			return d
		})
	}
}

func dropdownRowFace(th *material.Theme, gtx layout.Context, bg, fg color.NRGBA, opt dropdownOption, pending bool) layout.Dimensions {
	return paintBehind(gtx, bg, gtx.Dp(unit.Dp(10)), func(gtx layout.Context) layout.Dimensions {
		// Issue #93: rows are ≥64dp and their text used to pin to the
		// top edge. Material labels clamp their reported size to the
		// context minimum, so the row's children already "fill" the
		// cell and no cross-alignment inside them can center ink that
		// sits at the top of its own full-height box. Center the text
		// BLOCK in the cell (layout.Center clears the vertical
		// minimum), then align label and note on a shared BASELINE —
		// the one centerline for mixed sizes the owner asked for. The
		// width pin is restored inside Center so SpaceBetween still
		// pushes the status note to the right edge.
		return layout.Center.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			row := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceBetween, Alignment: layout.Baseline}
			return row.Layout(gtx,
				layout.Rigid(txt(th, sizeBodySp, fg, opt.Label).Layout),
				layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					note := opt.Note
					mark := ""
					if pending {
						mark = "✓ "
					}
					if note == "" {
						return layout.Dimensions{}
					}
					// token math: the note's right edge lands
					// statusInsetDp from the row cell's edge; tapRow
					// already insets rowInnerPad of it.
					return layout.Inset{Right: statusInsetDp - rowInnerPad}.Layout(gtx,
						txt(th, sizeSmallSp, T.faint, mark+note).Layout)
				}),
			)
		})
	})
}

// profileDropdownOptions maps the controller's profile list (which
// already includes panel-created profiles, issue #58) onto dropdown rows.
func profileDropdownOptions(opts []app.ProfileOption) []dropdownOption {
	out := make([]dropdownOption, 0, len(opts))
	for _, o := range opts {
		note := ""
		switch {
		case o.Active:
			note = "active"
		case !o.FromYAML:
			note = "panel"
		}
		out = append(out, dropdownOption{ID: o.ID, Label: o.Label, Note: note, Current: o.Active})
	}
	return out
}
