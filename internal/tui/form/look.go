package form

import (
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
)

// The palette roles the widgets paint with. The values are tui's palette (the earlier client's
// JkDarkTheme); tui keeps its roles unexported, so the few used here are repeated.
var (
	rgbBrightCyan  = term.RGB{R: 0x00, G: 0xF0, B: 0xFF} // active step: the bullet and the caret
	rgbNormalGreen = term.RGB{R: 0x00, G: 0xB3, B: 0x68} // completed step: ticks, settled bullets
	rgbBrightWhite = term.RGB{R: 0xEC, G: 0xEF, B: 0xF1} // focus
	rgbForeground  = term.RGB{R: 0xCF, G: 0xD8, B: 0xDC} // a settled answer
	rgbGray        = term.RGB{R: 0x90, G: 0xA4, B: 0xAE} // a settled label
	rgbNormalRed   = term.RGB{R: 0xFF, G: 0x33, B: 0x66} // errors
	rgbBrightGreen = term.RGB{R: 0x00, G: 0xFF, B: 0x87} // the settled arrow
	rgbBrightBlack = term.RGB{R: 0x54, G: 0x6E, B: 0x7A} // help and hints
	rgbHeaderBlue  = term.RGB{R: 0x0F, G: 0x47, B: 0x86} // the focused segment's chip
	rgbWhite       = term.RGB{R: 0xFF, G: 0xFF, B: 0xFF}
	rgbShellOrange = term.RGB{R: 0xFF, G: 0x83, B: 0x29} // a shell command
)

// The glyphs of the widgets' rows.
const (
	glyphActive   = "■" // the active question's bullet, a ticked box
	glyphSettled  = "□" // a settled question's bullet, an empty box
	glyphRadioOn  = "●"
	glyphRadioOff = "○"
	glyphCaret    = "▏"
	glyphArrow    = "➜"
	glyphCross    = "✘"
	settledPlain  = "-> " // plain mode's settled prefix, the ASCII twin of "➜ "
	indent        = "   " // a body row under the label's bullet
)

// look paints the widgets' rows in one theme, so colour means one thing across them: the focused
// row in the focus colour, a pick in the completed green, an error in red, a hint in dark gray.
type look struct{ t tui.Theme }

func (l look) fg(c term.RGB) term.Style {
	if !l.t.Color {
		return term.Plain
	}
	return term.Plain.Foreground(c.R, c.G, c.B)
}

func (l look) paint(text string, s term.Style) string { return l.t.Paint(text, s) }

func (l look) active() term.Style    { return l.fg(rgbBrightCyan) }
func (l look) completed() term.Style { return l.fg(rgbNormalGreen) }
func (l look) focused() term.Style   { return l.fg(rgbBrightWhite).Bold() }
func (l look) dark() term.Style      { return l.fg(rgbBrightBlack) }
func (l look) errorStyle() term.Style {
	return l.fg(rgbNormalRed)
}

func (l look) chip() term.Style {
	s := l.fg(rgbWhite)
	if l.t.Color {
		s = s.Background(rgbHeaderBlue.R, rgbHeaderBlue.G, rgbHeaderBlue.B)
	}
	return s
}

// header is "■  Label  help", the active question's first row.
func (l look) header(label, help string) string {
	row := l.paint(glyphActive, l.active()) + "  " + l.paint(label, l.focused())
	if help == "" {
		return row
	}
	return row + "  " + l.paint(help, l.dark())
}

// settled is "□  Label ➜ answer", a settled question left in the transcript: the answer in
// italic after a green arrow (the house style for every answered question).
func (l look) settled(label, answer string) string {
	return l.paint(glyphSettled, l.completed()) + "  " + l.paint(label, l.fg(rgbGray)) + " " + l.answer(answer)
}

// answer is "➜ answer": the green arrow and the answer in italic.
func (l look) answer(answer string) string {
	return l.paint(glyphArrow, l.fg(rgbBrightGreen)) + " " + l.paint(answer, l.fg(rgbForeground).Italic())
}

// cancelled is "✘  Label" in red: a question backed out of.
func (l look) cancelled(label string) string {
	return l.paint(glyphCross+"  "+label, l.errorStyle())
}

// input is the typed text with a caret after it, or the placeholder in dim italic after the caret
// while nothing is typed.
func (l look) input(typed, placeholder string) string {
	caret := l.paint(glyphCaret, l.active())
	if typed == "" && placeholder != "" {
		return indent + caret + l.paint(placeholder, l.dark().Italic())
	}
	return indent + l.paint(typed, l.focused()) + caret
}

func (l look) errorRow(msg string) string { return indent + l.paint(msg, l.errorStyle()) }

func (l look) hint(text string) string { return indent + l.paint(text, l.dark()) }

// segment is one segment of an inline choice: the focused one a pill (half-circle caps when the
// theme has the pill axis, a padded chip otherwise), the others padded dark gray.
func (l look) segment(text string, focused bool) string {
	if !focused {
		return l.paint(" "+text+" ", l.dark())
	}
	if l.t.Pill {
		caps := l.fg(rgbHeaderBlue)
		return l.paint(tui.PillLeftNerd, caps) + l.paint(text, l.chip()) + l.paint(tui.PillRightNerd, caps)
	}
	return l.paint(" "+text+" ", l.chip())
}

// radio is one option of a single choice: a filled dot when picked or focused.
func (l look) radio(label string, on, focused bool, hint string) string {
	glyph, gs := glyphRadioOn, l.completed()
	if !on && !focused {
		glyph, gs = glyphRadioOff, l.dark()
	}
	return l.option(l.paint(glyph, gs), label, focused, hint)
}

// checkbox is one option of a multiple choice: a filled box when ticked.
func (l look) checkbox(label string, ticked, focused bool, hint string) string {
	glyph, gs := glyphSettled, l.dark()
	switch {
	case ticked:
		glyph, gs = glyphActive, l.completed()
	case focused:
		gs = l.focused()
	}
	return l.option(l.paint(glyph, gs), label, focused, hint)
}

func (l look) option(glyph, label string, focused bool, hint string) string {
	ls := l.dark()
	if focused {
		ls = l.focused()
	}
	row := glyph + "  " + l.paint(label, ls)
	if hint != "" {
		row += "  " + l.paint(hint, l.dark())
	}
	return row
}

// plainRadio and plainCheckbox are the ASCII rows of a plain menu.
func plainRadio(label string, on bool, hint string) string {
	return plainOption("( )", "(*)", label, on, hint)
}

func plainCheckbox(label string, ticked bool, hint string) string {
	return plainOption("[ ]", "[x]", label, ticked, hint)
}

func plainOption(off, on, label string, set bool, hint string) string {
	glyph := off
	if set {
		glyph = on
	}
	row := glyph + " " + label
	if hint != "" {
		row += "  " + hint
	}
	return row
}

// numbered is a plain menu: "  1) body" per row.
func numbered(bodies []string) []string {
	out := make([]string, len(bodies))
	for i, b := range bodies {
		out[i] = "  " + strconv.Itoa(i+1) + ") " + b
	}
	return out
}

// windowStart is the first of size rows to show out of total so that focus is among them.
func windowStart(focus, total, size int) int {
	if total <= size {
		return 0
	}
	return max(0, min(focus-size/2, total-size))
}

// plainText makes a caller's text fit plain mode: no escape byte, ASCII chrome.
func plainText(s string) string { return tui.PlainASCII(term.StripANSI(s)) }

func joinNonEmpty(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, " ")
}
