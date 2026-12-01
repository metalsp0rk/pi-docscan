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
// renders with these colors and sizes and no screen hardcodes a color.
// The palette is Tokyo Night (night variant), chosen by the product owner
// after the first on-hardware look; every value traces to the published
// palette. A future design pass changes these values only.
type tokens struct {
	bg          color.NRGBA // window background
	surface     color.NRGBA // raised panels, buttons
	primary     color.NRGBA // the action: Scan, Send, selection
	onPrimary   color.NRGBA // text on primary
	text        color.NRGBA // primary text
	faint       color.NRGBA // secondary text, disabled
	danger      color.NRGBA // destructive: discard, remove, terminal failure
	ok          color.NRGBA // positive mark: sent, on
	placeholder color.NRGBA // unloaded thumbnails, image wells
}

// The one token set. Tokyo Night: bg #1a1b26, cards #24283b, ink #a9b1d6,
// blue #7aa2f7 with dark ink on it (the palette's own inversion), red
// #f7768e, green #9ece6a, muted #787c99.
var T = tokens{
	bg:          rgb(0x1a, 0x1b, 0x26),
	surface:     rgb(0x24, 0x28, 0x3b),
	primary:     rgb(0x7a, 0xa2, 0xf7),
	onPrimary:   rgb(0x16, 0x16, 0x1e),
	text:        rgb(0xa9, 0xb1, 0xd6),
	faint:       rgb(0x78, 0x7c, 0x99),
	danger:      rgb(0xf7, 0x76, 0x8e),
	ok:          rgb(0x9e, 0xce, 0x6a),
	placeholder: rgb(0x29, 0x2e, 0x42),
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
