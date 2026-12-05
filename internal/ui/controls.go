package ui

import (
	"image"
	"image/color"
	"math"
	"strconv"

	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"

	apppkg "github.com/metalsp0rk/pi-docscan/internal/app"
)

// Shared panel controls. Every tappable helper enforces the 64×64 minimum
// touch target (spec § The panel); Scan and Send carry larger sizes at
// their call sites.

// txt builds a label style in the theme's face at the given size and color.
// spinner draws a rotating arc overlay. The angle comes from the wall
// clock (gtx.Now), so every painted frame shows a correct position; the
// panel wakes frames fast while hardware probes run (App.spin) so it
// visibly turns.
func spinner(gtx layout.Context, d unit.Dp, col color.NRGBA) layout.Dimensions {
	size := gtx.Dp(d)
	if size < 12 {
		size = gtx.Dp(24)
	}
	w := float32(gtx.Dp(unit.Dp(3)))
	c := f32.Pt(float32(size)/2, float32(size)/2)
	r := float32(size)/2 - w
	rot := float32(float64(gtx.Now.UnixNano()%1400000000)/1.4e9) * 2 * math.Pi
	const segs = 28
	sweep := float32(1.5 * math.Pi)
	p := new(clip.Path)
	p.Begin(gtx.Ops)
	for i := 0; i <= segs; i++ {
		a := rot + float32(i)/segs*sweep
		pt := f32.Pt(c.X+r*float32(math.Cos(float64(a))), c.Y+r*float32(math.Sin(float64(a))))
		if i == 0 {
			p.MoveTo(pt)
		} else {
			p.LineTo(pt)
		}
	}
	stroke := clip.Stroke{Path: p.End(), Width: w}.Op()
	macro := op.Record(gtx.Ops)
	paint.Fill(gtx.Ops, col)
	call := macro.Stop()
	defer stroke.Push(gtx.Ops).Pop()
	call.Add(gtx.Ops)
	return layout.Dimensions{Size: image.Pt(size, size)}
}

func txt(th *material.Theme, size unit.Sp, col color.NRGBA, s string) material.LabelStyle {
	l := material.Body1(th, s)
	l.TextSize = size
	l.Color = col
	l.Font.Typeface = th.Face
	return l
}

// itoa keeps strconv use terse in labels.
func itoa(v int) string { return strconv.Itoa(v) }

// paintBehind lays out content, then paints a rounded rectangle of col
// exactly behind the content's final size, then replays the content on top.
// Backgrounds therefore match the laid-out card, not a guessed constraint.
func paintBehind(gtx layout.Context, col color.NRGBA, radius int, w layout.Widget) layout.Dimensions {
	macro := op.Record(gtx.Ops)
	dims := w(gtx)
	call := macro.Stop()
	size := dims.Size
	if gtx.Constraints.Min.X > size.X {
		size.X = gtx.Constraints.Min.X
	}
	if gtx.Constraints.Min.Y > size.Y {
		size.Y = gtx.Constraints.Min.Y
	}
	defer clip.RRect{
		Rect: image.Rectangle{Max: size},
		NW:   radius, NE: radius, SW: radius, SE: radius,
	}.Push(gtx.Ops).Pop()
	paint.Fill(gtx.Ops, col)
	call.Add(gtx.Ops)
	if dims.Size.X < size.X {
		dims.Size.X = size.X
	}
	if dims.Size.Y < size.Y {
		dims.Size.Y = size.Y
	}
	return dims
}

// tapButton draws a filled, rounded button with centered text and reports
// the click exactly once per frame; callers must not read the Clickable
// themselves.
func tapButton(th *material.Theme, gtx layout.Context, b *widget.Clickable, s string, bg, fg color.NRGBA, textSize unit.Sp) (layout.Dimensions, bool) {
	return tapButtonH(th, gtx, b, s, bg, fg, textSize, minTouchDp)
}

// tapButtonH is tapButton with a minimum height (Scan, Send, prompts).
func tapButtonH(th *material.Theme, gtx layout.Context, b *widget.Clickable, s string, bg, fg color.NRGBA, textSize unit.Sp, minH unit.Dp) (layout.Dimensions, bool) {
	clicked := b.Clicked(gtx)
	dims := b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		r := gtx.Dp(unit.Dp(10))
		return paintBehind(gtx, bg, r, func(gtx layout.Context) layout.Dimensions {
			inner := minSize(gtx, minTouchDp)
			if gtx.Dp(minH) > inner.Constraints.Min.Y {
				inner.Constraints.Min.Y = clamp(gtx.Dp(minH), inner.Constraints.Max.Y)
			}
			return layout.Center.Layout(inner, txt(th, textSize, fg, s).Layout)
		})
	})
	return dims, clicked
}

// tapRow is a full-width quiet surface row (list items, settings rows).
func tapRow(gtx layout.Context, b *widget.Clickable, content layout.Widget) (layout.Dimensions, bool) {
	clicked := b.Clicked(gtx)
	dims := b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return paintBehind(gtx, T.surface, gtx.Dp(unit.Dp(8)), func(gtx layout.Context) layout.Dimensions {
			inner := minHeight(gtx, minTouchDp)
			return layout.UniformInset(rowInnerPad).Layout(inner, content)
		})
	})
	return dims, clicked
}

// navRow is the Settings root list's tap cell (issue #94). It is the
// tapRow grammar with ONE sizing difference: the min-touch floor
// covers the whole cell INCLUDING its insets, not just the face under
// them. Gio's layout.Inset does not lower Min, so tapRow's insets
// stack on top of its floor (the #93 discovery: 88px cells); six nav
// cells plus the header must fit the 480dp panel, so the floor is
// spent from the inside: cell = minTouchDp, face = cell minus the
// chipPad seam, interior padding inside the face. Grammar carried
// over verbatim: rounded surface face, rowInnerPad interior, chipPad
// seam, content on the centerline. The Clickable wraps the whole
// cell, so the touch target is the full floor.
func navRow(gtx layout.Context, b *widget.Clickable, content layout.Widget) (layout.Dimensions, bool) {
	clicked := b.Clicked(gtx)
	dims := b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			floor := minHeight(gtx, minTouchDp-2*chipPad) // face floor: the cell floor minus the seam
			// Subtract the interior insets from the floor by hand
			// (Inset leaves Min alone), so the face measures the
			// floor and the cell measures minTouchDp exactly.
			floor.Constraints.Min.Y -= 2 * floor.Dp(rowInnerPad)
			return paintBehind(floor, T.surface, floor.Dp(8), func(gtx layout.Context) layout.Dimensions {
				return layout.UniformInset(rowInnerPad).Layout(gtx, content)
			})
		})
	})
	return dims, clicked
}

// inert renders a disabled control: right size, greyed, events drained so
// the tap cannot leak under it (spec § Ready: Scan disabled with a
// one-line reason).
func inert(th *material.Theme, gtx layout.Context, b *widget.Clickable, s string, textSize unit.Sp) layout.Dimensions {
	b.Clicked(gtx)
	dims := b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return paintBehind(gtx, T.surface, gtx.Dp(unit.Dp(10)), func(gtx layout.Context) layout.Dimensions {
			inner := minSize(gtx, minTouchDp)
			return layout.Center.Layout(inner, txt(th, textSize, T.faint, s).Layout)
		})
	})
	return dims
}

// panelBlock paints a rounded surface area behind content (no interaction):
// cards on Settings and the prompt.
func panelBlock(gtx layout.Context, col color.NRGBA, w layout.Widget) layout.Dimensions {
	return paintBehind(gtx, col, gtx.Dp(unit.Dp(12)), func(gtx layout.Context) layout.Dimensions {
		return layout.UniformInset(unit.Dp(14)).Layout(gtx, w)
	})
}

// fullTap lays b over the whole remaining area with content centered on
// top; one click surface, one render pass (the Sent screen).
func fullTap(gtx layout.Context, b *widget.Clickable, content layout.Widget) (layout.Dimensions, bool) {
	clicked := b.Clicked(gtx)
	dims := b.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = gtx.Constraints.Max
		return layout.Center.Layout(gtx, content)
	})
	return dims, clicked
}

// minSize forces the constraints' minimum to at least d dp on both axes.
// It never shrinks the target below d: the 64×64 floor is the spec, and a
// parent too small to hold it clips rather than shrinking the control.
func minSize(gtx layout.Context, d unit.Dp) layout.Context {
	want := gtx.Dp(d)
	if want > gtx.Constraints.Min.X {
		gtx.Constraints.Min.X = want
	}
	if want > gtx.Constraints.Min.Y {
		gtx.Constraints.Min.Y = want
	}
	return gtx
}

// minHeight forces only the vertical minimum.
func minHeight(gtx layout.Context, d unit.Dp) layout.Context {
	if want := gtx.Dp(d); want > gtx.Constraints.Min.Y {
		gtx.Constraints.Min.Y = want
	}
	return gtx
}

func clamp(v, max int) int {
	if max > 0 && v > max {
		return max
	}
	return v
}

// chipBar is the horizontal short-list selector (page size, Sides, Pages,
// mode, resolution). The current value wears the primary color; layout
// reports the index tapped this frame, or -1. With disable set (the shell
// is busy) every chip renders muted and its clicks are drained: the
// disabled look never leaks a tap through to the controller (issue #52).
type chipBar struct {
	clicks  []*widget.Clickable
	disable bool
}

func (cb *chipBar) layout(th *material.Theme, gtx layout.Context, opts []string, current string) (layout.Dimensions, int) {
	for len(cb.clicks) < len(opts) {
		cb.clicks = append(cb.clicks, new(widget.Clickable))
	}
	chosen := -1
	children := make([]layout.FlexChild, 0, len(opts))
	for i := range opts {
		i, o := i, opts[i]
		children = append(children, layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(chipPad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				if cb.disable {
					return inert(th, gtx, cb.clicks[i], o, sizeBodySp)
				}
				bg, fg := T.surface, T.text
				if o == current {
					bg, fg = T.primary, T.onPrimary
				}
				d, clicked := tapButton(th, gtx, cb.clicks[i], o, bg, fg, sizeBodySp)
				if clicked {
					chosen = i
				}
				return d
			})
		}))
	}
	dims := layout.Flex{Axis: layout.Horizontal, Spacing: layout.SpaceEvenly}.Layout(gtx, children...)
	return dims, chosen
}

// chipGrid lays opts out as rows of perRow FIXED-WIDTH cells: a cell is
// always row-width ÷ perRow, so a short last row never stretches its
// lone chip across the panel (design standards: fixed cell width beats
// per-row stretching). bars supplies one chipBar per row and must have
// at least ceil(len(opts)/perRow) entries; the caller truncates opts to
// len(bars)*perRow when a hard cap applies. disable mutes every cell
// and drains its clicks. Returns the index into opts tapped this frame,
// or -1. The Ready page-size block and the Settings short lists share
// this one grid: the same control, the same cells, everywhere.
func chipGrid(th *material.Theme, gtx layout.Context, bars []chipBar, opts []string, current string, perRow int, disable bool) (layout.Dimensions, int) {

	rows := (len(opts) + perRow - 1) / perRow
	if rows == 0 {
		rows = 1
	}
	if len(bars) < rows {
		rows = len(bars)
	}
	chosen := -1
	outer := layout.Flex{Axis: layout.Vertical}
	children := make([]layout.FlexChild, 0, rows)
	for r := 0; r < rows; r++ {
		lo := r * perRow
		hi := lo + perRow
		if hi > len(opts) {
			hi = len(opts)
		}
		row := opts[lo:hi]
		bars[r].disable = disable
		children = append(children, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
			if full := gtx.Constraints.Max.X; full > 0 {
				cell := gtx
				cell.Constraints.Max.X = full * len(row) / perRow
				if cell.Constraints.Max.X > full { // never wider than the row
					cell.Constraints.Max.X = full
				}
				d, i := bars[r].layout(th, cell, row, current)
				if len(row) < perRow && full > d.Size.X {
					tail := layout.Flex{Axis: layout.Horizontal}
					d = tail.Layout(gtx,
						layout.Rigid(func(gtx layout.Context) layout.Dimensions { return d }),
						layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
							return layout.Dimensions{}
						}),
					)
				}
				if i >= 0 {
					chosen = lo + i
				}
				return d
			}
			d, i := bars[r].layout(th, gtx, row, current)
			if i >= 0 {
				chosen = lo + i
			}
			return d
		}))
	}
	dims := outer.Layout(gtx, children...)
	return dims, chosen
}

// stateText renders a tri-state stage mark for labels.
func stateText(t apppkg.TriState) (string, color.NRGBA) {
	switch t {
	case apppkg.StageOn:
		return "on", T.ok
	case apppkg.StageUnavailable:
		return "unavailable", T.faint
	default:
		return "off", T.faint
	}
}
