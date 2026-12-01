package ui

import (
	"image/color"

	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget/material"
)

// Theme tokens live here and nowhere else (spec § The panel): the panel
// renders with these colors and sizes and no screen hardcodes a color. The
// palette is deliberately plain — visual design is deferred; this exists so
// tokens have one home the design pass will later change in a single place.
type tokens struct {
	bg        color.NRGBA // window background
	surface   color.NRGBA // raised panels, buttons
	primary   color.NRGBA // the action: Scan, Send, selection
	onPrimary color.NRGBA // text on primary
	text      color.NRGBA // primary text
	faint     color.NRGBA // secondary text, disabled
	danger    color.NRGBA // destructive: discard, remove, terminal failure
	ok        color.NRGBA // positive mark: sent, on
}

// The one token set. A design pass changes these values only.
var T = tokens{
	bg:        rgb(0x12, 0x12, 0x12),
	surface:   rgb(0x24, 0x24, 0x24),
	primary:   rgb(0x2e, 0x7d, 0x32),
	onPrimary: rgb(0xff, 0xff, 0xff),
	text:      rgb(0xec, 0xec, 0xec),
	faint:     rgb(0x9a, 0x9a, 0x9a),
	danger:    rgb(0xc6, 0x28, 0x28),
	ok:        rgb(0x43, 0xa0, 0x47),
}

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{R: r, G: g, B: b, A: 0xff} }

// Type scale, in sp (spec § The panel: primary text readable at arm's
// length). The scan-path headline is huge; Settings rows are smaller but
// never below the touch-target rule for their controls.
const (
	sizeHugeSp  unit.Sp = 48 // the one word on Sent
	sizeTitleSp unit.Sp = 28 // screen titles, Scan label
	sizeBodySp  unit.Sp = 22 // body and control labels
	sizeSmallSp unit.Sp = 16 // secondary lines, marks
)

// Minimum touch target (spec § The panel: every tappable control at least
// 64×64 pixels). Scan and Send sizes are larger still, set in ready.go.
const minTouchDp unit.Dp = 64

// buildTheme returns a material theme whose only font is the shipped panel
// face (spec § Build and install → Fonts): no fontconfig, no fallback. A
// face that fails to parse is an error, not a degraded theme.
func buildTheme(fontData []byte) (*material.Theme, error) {
	face, err := opentype.Parse(fontData)
	if err != nil {
		return nil, err
	}
	ff := face.Font()
	shaper := text.NewShaper(
		text.NoSystemFonts(),
		text.WithCollection([]text.FontFace{{Font: ff, Face: face}}),
	)
	th := material.NewTheme()
	th.Shaper = shaper
	th.Face = ff.Typeface
	if th.Face == "" {
		// Degenerate face without a family name: the shaper has exactly one
		// face, so every lookup falls through to it regardless of the name.
		th.Face = font.Typeface("Panel")
	}
	th.TextSize = sizeBodySp
	th.FingerSize = minTouchDp

	th.Bg = T.bg
	th.Fg = T.text
	th.ContrastBg = T.primary
	th.ContrastFg = T.onPrimary
	return th, nil
}
