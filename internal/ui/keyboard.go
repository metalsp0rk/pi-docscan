package ui

import (
	"strings"

	"gioui.org/layout"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

// keyboard is the on-screen QWERTY popup (issue #59): the appliance has
// no physical keyboard, so every typed value — the new profile's name
// today — is entered by tapping. Like every popup here it opens OVER
// the main display with a pinned right rail: ✕ cancels keeping the
// previous state, ✓ hands the typed string to the caller. Keys carry
// no drag claim (they are plain buttons); the value caps at 40 runes,
// the controller's own name bound, so ✓ never opens on a guaranteed
// refusal.

const kbdMaxRunes = 40

// Special key kinds; a zero kind is a plain character.
const (
	kbdChar = iota
	kbdShift
	kbdBackspace
	kbdSpace
	kbdClear
)

type kbdKey struct {
	label string
	kind  int
}

// kbdRows is the layout: digits, two letter rows, shift+letters+⌫,
// then a wide space with Clear. Letter rows follow the physical board
// so muscle memory survives.
var kbdRows = [][]kbdKey{
	keys("1234567890"),
	keys("qwertyuiop"),
	keys("asdfghjkl"),
	append([]kbdKey{{label: "⇧", kind: kbdShift}}, append(keys("zxcvbnm"), kbdKey{label: "⌫", kind: kbdBackspace})...),
	{{label: "space", kind: kbdSpace}, {label: "Clear", kind: kbdClear}},
}

func keys(s string) []kbdKey {
	out := make([]kbdKey, 0, len(s))
	for _, r := range s {
		out = append(out, kbdKey{label: string(r)})
	}
	return out
}

type keyboardState struct {
	open   bool
	title  string
	value  string
	shift  bool
	keys   []*widget.Clickable // flattened, aligned with kbdRows
	done   widget.Clickable
	cancel widget.Clickable
	commit func(name string)
}

// openWith arms the popup; prefill seeds the value (Rename seeds the
// current name), commit receives the typed string at ✓.
func (k *keyboardState) openWith(title, prefill string, commit func(string)) {
	k.open = true
	k.title, k.value, k.commit = title, prefill, commit
	k.shift = false
	want := 0
	for _, row := range kbdRows {
		want += len(row)
	}
	for len(k.keys) < want {
		k.keys = append(k.keys, new(widget.Clickable))
	}
}

// press applies one key's semantic (pure enough to reason about, and
// the test seam clicks the real clickables through the render loop).
func (k *keyboardState) press(key kbdKey) {
	switch key.kind {
	case kbdShift:
		k.shift = !k.shift
	case kbdBackspace:
		r := []rune(k.value)
		if len(r) > 0 {
			k.value = string(r[:len(r)-1])
		}
	case kbdSpace:
		k.add(' ')
	case kbdClear:
		k.value = ""
	default:
		r := []rune(key.label)[0]
		if k.shift {
			r = toUpperASCIIRune(r)
			k.shift = false
		}
		k.add(r)
	}
}

func (k *keyboardState) add(r rune) {
	if len([]rune(k.value)) >= kbdMaxRunes {
		return
	}
	k.value += string(r)
}

func toUpperASCIIRune(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 32
	}
	return r
}

// keyClick is the test seam: the clickable for the key with this label
// ("⇧" for shift in either mode).
func (k *keyboardState) keyClick(label string) *widget.Clickable {
	i := 0
	for _, row := range kbdRows {
		for _, key := range row {
			l := key.label
			if key.kind == kbdShift && k.shift {
				l = "ABC"
			}
			if l == label {
				return k.keys[i]
			}
			i++
		}
	}
	return nil
}

// layoutKeyboard paints the popup over the main display.
func (a *App) layoutKeyboard(th *material.Theme, gtx layout.Context, k *keyboardState) {
	vp := gtx.Constraints.Max
	if vp.X <= 0 || vp.Y <= 0 {
		return
	}
	layout.UniformInset(pad).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		return panelBlock(gtx, T.surface, func(gtx layout.Context) layout.Dimensions {
			return layout.UniformInset(unit.Dp(10)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
				row := layout.Flex{Axis: layout.Horizontal}
				kids := []layout.FlexChild{
					layout.Flexed(1, func(gtx layout.Context) layout.Dimensions {
						col := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEvenly}
						rk := make([]layout.FlexChild, 0, len(kbdRows)+2)
						rk = append(rk,
							layout.Rigid(txt(th, sizeTitleSp, T.text, k.title).Layout),
							layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								return kbdDisplay(th, gtx, k.value)
							}),
						)
						i := 0
						for _, kr := range kbdRows {
							kr := kr
							base := i
							rk = append(rk, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
								row := layout.Flex{Axis: layout.Horizontal}
								cells := make([]layout.FlexChild, 0, len(kr))
								for j, key := range kr {
									key := key
									idx := base + j
									var w float32 = 1
									if key.kind == kbdSpace {
										w = 4
									}
									cells = append(cells, layout.Flexed(w, func(gtx layout.Context) layout.Dimensions {
										return layout.UniformInset(unit.Dp(2)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
											gtx.Constraints.Min.Y = gtx.Dp(unit.Dp(48))
											label := key.label
											bg, fg := T.bg, T.text
											if key.kind == kbdShift && k.shift {
												label, bg, fg = "ABC", T.primary, T.onPrimary
											}
											d, clicked := tapButtonH(th, gtx, k.keys[idx], label, bg, fg, sizeBodySp, unit.Dp(0))
											if clicked {
												k.press(key)
												a.invalidate()
											}
											return d
										})
									}))
								}
								return row.Layout(gtx, cells...)
							}))
							i += len(kr)
						}
						return col.Layout(gtx, rk...)
					}),
				}
				// The pinned rail (owner layout): ✕ just above ✓, its
				// own column, never over the keys (design standards).
				doneReady := strings.TrimSpace(k.value) != ""
				railBg, railFg := T.bg, T.faint
				if doneReady {
					railBg, railFg = T.primary, T.onPrimary
				}
				kids = append(kids, layout.Rigid(func(gtx layout.Context) layout.Dimensions {
					rw := gtx.Dp(unit.Dp(64))
					gtx.Constraints.Min.X = rw
					gtx.Constraints.Max.X = rw
					rail := layout.Flex{Axis: layout.Vertical, Spacing: layout.SpaceEnd}
					return rail.Layout(gtx,
						layout.Rigid(a.ddButton(th, &k.cancel, "✕", T.surface, T.danger, func() {
							k.open = false // previous state stands
							a.invalidate()
						})),
						layout.Rigid(a.ddButton(th, &k.done, "✓", railBg, railFg, func() {
							if !doneReady {
								return // muted AND drained
							}
							if k.commit != nil {
								k.commit(k.value)
							}
							k.open = false
							a.invalidate()
						})),
					)
				}))
				return row.Layout(gtx, kids...)
			})
		})
	})
}

// kbdDisplay is the typed value (or its placeholder) on a recessed
// bar — the panel's word for "type here".
func kbdDisplay(th *material.Theme, gtx layout.Context, value string) layout.Dimensions {
	fg, msg := T.faint, "Tap the keys to name it"
	if value != "" {
		fg, msg = T.text, value
	}
	return paintBehind(gtx, T.bg, gtx.Dp(unit.Dp(10)), func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min.Y = gtx.Dp(unit.Dp(48))
		return layout.UniformInset(unit.Dp(10)).Layout(gtx, func(gtx layout.Context) layout.Dimensions {
			return layout.Center.Layout(gtx, txt(th, sizeTitleSp, fg, msg).Layout)
		})
	})
}
