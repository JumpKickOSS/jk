package tui

import (
	"math"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
)

// The palette (the earlier client's JkDarkTheme). Values derived there with darker/brighter are precomputed.
var (
	rgbPrimary       = term.RGB{R: 0x3D, G: 0x9B, B: 0xFF}
	rgbPrimaryDark   = term.RGB{R: 0x12, G: 0x4A, B: 0x8C}
	rgbForeground    = term.RGB{R: 0xCF, G: 0xD8, B: 0xDC}
	rgbNormalRed     = term.RGB{R: 0xFF, G: 0x33, B: 0x66}
	rgbNormalGreen   = term.RGB{R: 0x00, G: 0xB3, B: 0x68}
	rgbPipelineGreen = scaled(rgbNormalGreen, 0.70)
	rgbNormalYellow  = term.RGB{R: 0xFF, G: 0xB8, B: 0x00}
	rgbNormalCyan    = term.RGB{R: 0x00, G: 0xD4, B: 0xE0}
	rgbHeaderBlue    = term.RGB{R: 0x0F, G: 0x47, B: 0x86}
	rgbGray          = term.RGB{R: 0x90, G: 0xA4, B: 0xAE}
	rgbMidGray       = term.RGB{R: 0xA0, G: 0xA0, B: 0xA0}
	rgbPath          = term.RGB{R: 0x96, G: 0x9D, B: 0xD4}
	rgbBrightBlack   = term.RGB{R: 0x54, G: 0x6E, B: 0x7A}
	rgbBrightBlue    = term.RGB{R: 0x5A, G: 0xB0, B: 0xFF}
	rgbBrightMagenta = scaled(term.RGB{R: 0xC0, G: 0x4D, B: 0xFF}, 1.15)
	rgbBrightCyan    = term.RGB{R: 0x00, G: 0xF0, B: 0xFF}
	rgbBrightWhite   = term.RGB{R: 0xEC, G: 0xEF, B: 0xF1}
	rgbWhite         = term.RGB{R: 0xFF, G: 0xFF, B: 0xFF}
	rgbBlack         = term.RGB{}
	rgbHeldStart     = term.RGB{R: 110, G: 110, B: 110}
	rgbHeldEnd       = term.RGB{R: 190, G: 190, B: 190}
)

// scaled multiplies each channel by f, rounding and clamping as the earlier client's Rgb.scaled does.
func scaled(c term.RGB, f float64) term.RGB {
	ch := func(v uint8) uint8 {
		x := math.Round(float64(v) * f)
		return uint8(max(0, min(255, x)))
	}
	return term.RGB{R: ch(c.R), G: ch(c.G), B: ch(c.B)}
}

// gradient is a linear blend between two colours.
type gradient struct{ start, end term.RGB }

// at is the colour at t in [0,1], each channel rounded half up as Math.round in the earlier client.
func (g gradient) at(t float64) term.RGB {
	t = max(0, min(1, t))
	lerp := func(a, b uint8) uint8 {
		return uint8(math.Floor(float64(a) + t*(float64(b)-float64(a)) + 0.5))
	}
	return term.RGB{R: lerp(g.start.R, g.end.R), G: lerp(g.start.G, g.end.G), B: lerp(g.start.B, g.end.B)}
}

var (
	progressGradient = gradient{rgbPrimary, rgbBrightMagenta}
	heldGradient     = gradient{rgbHeldStart, rgbHeldEnd}
)

// Theme is what one stream may carry and how it is painted. The zero Theme is plain: no escape
// byte, ASCII glyphs.
type Theme struct {
	// ANSI allows styles, Unicode chrome and animation; false is plain mode.
	ANSI bool
	// Color allows foreground and background colours (NO_COLOR and --color never clear it
	// without clearing ANSI).
	Color bool
	// Wedge and Pill are the two Nerd Font axes: the powerline triangles and the half circles.
	Wedge, Pill bool
	// Links allows OSC 8 hyperlinks.
	Links bool
}

// Plain is the theme of a stream that carries no ANSI.
var Plain = Theme{}

// ThemeFor is the theme of a stream with caps under a decision whose Nerd Font axes are nerd.
func ThemeFor(c output.Caps, nerd output.NerdCaps) Theme {
	if !c.ANSI {
		return Plain
	}
	return Theme{ANSI: true, Color: c.Color, Wedge: nerd.Wedge, Pill: nerd.Pill, Links: c.Links}
}

// Paint renders text in style, or text with its Unicode chrome rewritten to ASCII on a plain
// theme (the earlier client's Theme.paint).
func (t Theme) Paint(text string, style term.Style) string {
	if !t.ANSI {
		return PlainASCII(text)
	}
	return style.Render(text)
}

// fg is a style with foreground c, or no colour when colour is off.
func (t Theme) fg(c term.RGB) term.Style {
	if !t.Color {
		return term.Plain
	}
	return term.Plain.Foreground(c.R, c.G, c.B)
}

// on returns base with background c, unless colour is off.
func (t Theme) on(base term.Style, c term.RGB) term.Style {
	if !t.Color {
		return base
	}
	return base.Background(c.R, c.G, c.B)
}

// The named styles, as the earlier client's Theme roles.
func (t Theme) darkGray() term.Style    { return t.fg(rgbBrightBlack) }
func (t Theme) midGray() term.Style     { return t.fg(rgbMidGray) }
func (t Theme) settled() term.Style     { return t.fg(rgbForeground) }
func (t Theme) brightWhite() term.Style { return t.fg(rgbBrightWhite) }
func (t Theme) focused() term.Style     { return t.fg(rgbBrightWhite).Bold() }
func (t Theme) errorStyle() term.Style  { return t.fg(rgbNormalRed) }
func (t Theme) success() term.Style     { return t.fg(rgbNormalGreen).Bold() }
func (t Theme) warning() term.Style     { return t.fg(rgbNormalYellow) }
func (t Theme) blue() term.Style        { return t.fg(rgbBrightBlue) }
func (t Theme) path() term.Style        { return t.fg(rgbPath) }
func (t Theme) coordName() term.Style   { return t.fg(rgbBrightCyan).Bold() }
func (t Theme) planChip() term.Style    { return t.on(t.fg(rgbWhite), rgbHeaderBlue) }
func (t Theme) successChip() term.Style { return t.on(t.fg(rgbWhite), rgbPipelineGreen) }
func (t Theme) failureChip() term.Style { return t.on(t.fg(rgbWhite), rgbNormalRed) }
func (t Theme) scopeBadge() term.Style  { return t.on(t.fg(rgbBlack), rgbGray) }
func (t Theme) warningChip() term.Style { return t.on(t.fg(rgbBlack), rgbNormalYellow) }
