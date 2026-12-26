package tui

import "strings"

// The status and marker glyphs (the earlier client's cli/tui/Glyphs), with their plain-ASCII stand-ins.
const (
	GlyphCheck     = "✓"
	GlyphCross     = "✘"
	GlyphBang      = "‼"
	GlyphUp        = "↑"
	GlyphCancelled = "⊛"
	GlyphPending   = "□"
	GlyphPlay      = "▶"
	GlyphStop      = "■"
	GlyphBullet    = "•"
	GlyphMenu      = "≡"
	GlyphPulse     = "●"
	GlyphWaiting   = "○"
	GlyphEllipsis  = "…"

	PlainCheck = "+"
	// A failure and a warning differ in plain output too: x and !. What was stopped on purpose is
	// what was cancelled: o.
	PlainCross     = "x"
	PlainBang      = "!"
	PlainUp        = "^"
	PlainCancelled = "o"
	PlainPending   = "[ ]"
	PlainPlay      = ">"
	PlainStop      = "o"
	PlainBullet    = "-"
	PlainMenu      = "="
	PlainPulse     = "*"
	PlainWaiting   = "o"
	PlainHold      = "#"

	// The four private-use codepoints jk paints: the powerline triangles (wedge axis) and the
	// half circles (pill axis).
	SegmentEndNerd  = ""
	SegmentBackNerd = ""
	PillLeftNerd    = ""
	PillRightNerd   = ""

	barFullPlain  = '#'
	barEmptyPlain = '-'
	fullBlock     = '█'
)

// fillPhases is the work-row spinner: ○ ◎ ◉ ◎, each held fillHold frames.
var fillPhases = [...]string{"○", "◎", "◉", "◎"}

const (
	fillHold    = 4
	fillFrames  = len(fillPhases) * fillHold
	pulseFrames = 25
)

// fillGlyph is the work-row spinner glyph for animator frame i.
func fillGlyph(i int) string {
	return fillPhases[((i%fillFrames)+fillFrames)%fillFrames/fillHold]
}

// asciiRewrites is the earlier client's PlainAscii table: every Unicode glyph jk's chrome uses and its ASCII
// form.
var asciiRewrites = map[rune]string{
	'…': "...", '•': "-", '●': "*", '○': "o", '›': ">", '│': "|",
	'✓': "+", '✔': "+", '✘': "x", '✗': "x", '‼': "!", '▶': ">", '■': "o", '≡': "=",
	'□': "[ ]", '·': "-", '⠒': "-", '↑': "^", '⊛': "o", '—': "--", '–': "-",
	'→': "->", '➜': "->", '←': "<-", '∩': "&", '▰': "#", '▱': "-", '⎋': "^",
}

// PlainASCII rewrites jk's Unicode chrome to ASCII (ellipsis to "...", bullets and middle dots to
// "-", check to "+", …). Text outside the table passes through.
func PlainASCII(text string) string {
	ascii := true
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return text
	}
	var b strings.Builder
	b.Grow(len(text) + 8)
	for _, r := range text {
		if s, ok := asciiRewrites[r]; ok {
			b.WriteString(s)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Icon is a wedge's leading glyph: a fixed glyph with its ASCII stand-in, or the pulsing spinner.
type Icon struct {
	Unicode, ASCII string
	spinner        bool
	hold           bool
}

// The icons the wedges use.
var (
	IconCheck     = Icon{Unicode: GlyphCheck, ASCII: PlainCheck}
	IconCross     = Icon{Unicode: GlyphCross, ASCII: PlainCross}
	IconBang      = Icon{Unicode: GlyphBang, ASCII: PlainBang}
	IconUp        = Icon{Unicode: GlyphUp, ASCII: PlainUp}
	IconCancelled = Icon{Unicode: GlyphCancelled, ASCII: PlainCancelled}
	IconPlay      = Icon{Unicode: GlyphPlay, ASCII: PlainPlay}
	IconStop      = Icon{Unicode: GlyphStop, ASCII: PlainStop}
	IconMenu      = Icon{Unicode: GlyphMenu, ASCII: PlainMenu}
	IconPulse     = Icon{Unicode: GlyphPulse, ASCII: PlainPulse}
	// IconSpinner is the breathing orb of a running plan; IconHold the still square on hold.
	IconSpinner = Icon{Unicode: GlyphPulse, ASCII: PlainPulse, spinner: true}
	IconHold    = Icon{Unicode: GlyphStop, ASCII: PlainHold, spinner: true, hold: true}
)

// glyph is the icon's text in theme t.
func (i Icon) glyph(t Theme) string {
	if t.ANSI {
		return i.Unicode
	}
	if i.ASCII == "" {
		return PlainBullet
	}
	return i.ASCII
}
