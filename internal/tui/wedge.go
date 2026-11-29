package tui

import (
	"strings"

	"jumpkick.build/jk/internal/term"
)

// Variant is a wedge's colour: what the line says about its outcome.
type Variant uint8

// The wedge variants.
const (
	// Work is the blue chip of running work and of menus and tables.
	Work Variant = iota
	// OK is the green chip of success (and of a handoff to a child, ▶).
	OK
	// Fail is the red chip.
	Fail
	// Warning is the amber chip.
	Warning
	// Cancelled is the gray chip of a job someone cancelled.
	Cancelled
)

// PlainPrefix leads every plain chrome line, so jk's lines stand apart from tool output.
const PlainPrefix = "jk: "

// WedgeProgress is the bar a wedge carries.
type WedgeProgress struct {
	Num, Den int64
	// Width is the bar's cells; zero is BarSegments.
	Width int
	// Suffix is pre-painted text after the percentage (the clock).
	Suffix string
	// Header is the plan header's look: the bar starts flush against the chip and the cap blends
	// into the bar's lead colour. Held paints it gray.
	Header, Held bool
}

// Wedge is one line of command chrome: an icon and title on a chip, a cap, then a message or a
// bar (the earlier client's JkWedge). Message is pre-painted for the theme it renders in.
type Wedge struct {
	Icon     Icon
	Title    string
	Message  string
	Variant  Variant
	Progress *WedgeProgress
}

// OKWedge is the green ✓ chip.
func OKWedge(title, msg string) Wedge {
	return Wedge{Icon: IconCheck, Title: title, Message: msg, Variant: OK}
}

// FailWedge is the red ✘ chip.
func FailWedge(title, msg string) Wedge {
	return Wedge{Icon: IconCross, Title: title, Message: msg, Variant: Fail}
}

// WorkWedge is the green ▶ chip of a handoff.
func WorkWedge(title, msg string) Wedge {
	return Wedge{Icon: IconPlay, Title: title, Message: msg, Variant: OK}
}

// MenuWedge is the blue ≡ chip that titles a table or a block of rows.
func MenuWedge(title, msg string) Wedge {
	return Wedge{Icon: IconMenu, Title: title, Message: msg, Variant: Work}
}

// chipColors is the chip body style and the cap colour of a variant.
func (t Theme) chipColors(v Variant) (term.Style, term.RGB) {
	switch v {
	case OK:
		return t.successChip(), rgbPipelineGreen
	case Fail:
		return t.failureChip(), rgbNormalRed
	case Warning:
		return t.warningChip(), rgbNormalYellow
	case Cancelled:
		return t.scopeBadge(), rgbGray
	}
	return t.planChip(), rgbHeaderBlue
}

// pulseStyle is the spinner orb's colour at frame: white at the ends of the cycle, the chip's
// colour at its midpoint, on the chip's background.
func (t Theme) pulseStyle(frame int, chip term.RGB) term.Style {
	n := pulseFrames
	f := ((frame % n) + n) % n
	tt := float64(f) / float64(n-1)
	wave := tt * 2
	if tt > 0.5 {
		wave = (1 - tt) * 2
	}
	return t.on(t.fg(gradient{rgbWhite, chip}.at(wave)), chip)
}

// Line renders the wedge for theme t at animator frame (which only the spinner icon reads).
func (w Wedge) Line(t Theme, frame int) string {
	glyph := w.Icon.glyph(t)
	if !t.ANSI {
		return PlainWedge(glyph, w.Title, w.tail(t))
	}
	chipStyle, capRGB := t.chipColors(w.Variant)
	var b strings.Builder
	if w.Icon.spinner {
		b.WriteString(t.Paint(" ", chipStyle))
		b.WriteString(t.Paint(glyph, t.pulseStyle(frame, capRGB)))
		switch {
		case t.Wedge && w.Title == "":
			b.WriteString(t.Paint(" ", chipStyle))
		case t.Wedge:
			b.WriteString(t.Paint(" "+w.Title+" ", chipStyle))
		case w.Title == "":
			b.WriteString(t.Paint("  ", chipStyle))
		default:
			b.WriteString(t.Paint(" "+w.Title+"  ", chipStyle))
		}
	} else {
		b.WriteString(chip(t, glyph, w.Title, chipStyle))
	}
	header := w.Progress != nil && w.Progress.Header
	if t.Wedge {
		capStyle := t.fg(capRGB)
		if header {
			width := w.Progress.Width
			if width <= 0 {
				width = BarSegments
			}
			capStyle = t.on(capStyle, barLead(w.Progress.Num, max(1, w.Progress.Den), width, w.Progress.Held))
		}
		b.WriteString(t.Paint(SegmentEndNerd, capStyle))
	}
	tail := w.tail(t)
	switch {
	case tail == "":
	case header:
		b.WriteString(tail)
	default:
		b.WriteString(" " + tail)
	}
	return b.String()
}

// LiveLine is Line clipped to one row of a terminal cols wide, so a repaint never wraps.
func (w Wedge) LiveLine(t Theme, frame, cols int) string {
	return term.Truncate(w.Line(t, frame), term.RowColumnBudget(cols), GlyphEllipsis)
}

// chip is a chip body: " glyph title" then one space when a cap follows, two when it does not.
func chip(t Theme, glyph, title string, style term.Style) string {
	body := " " + glyph
	if title != "" {
		body += " " + title
	}
	if t.Wedge {
		body += " "
	} else {
		body += "  "
	}
	return t.Paint(body, style)
}

func (w Wedge) tail(t Theme) string {
	if w.Progress == nil {
		return w.Message
	}
	p := w.Progress
	bar := t.Bar(p.Num, p.Den, p.Width, p.Held)
	if p.Suffix != "" {
		bar += " " + p.Suffix
	}
	if w.Message == "" {
		return bar
	}
	return bar + " " + w.Message
}

// PlainWedge is "jk: icon Title >" and the message after a space, all ASCII.
func PlainWedge(icon, title, message string) string {
	if icon == "" {
		icon = PlainBullet
	}
	head := PlainPrefix + icon + " " + PlainASCII(title) + " >"
	if message == "" {
		return head
	}
	return head + " " + PlainASCII(message)
}

// PlainTail is the deliberate endings of a plain one-line status.
type PlainTail uint8

// The plain status tails.
const (
	TailWorking     PlainTail = iota // "message - working..."
	TailDone                         // "message - done."
	TailBare                         // the message alone
	TailPercentDone                  // "100% - done" (the message dropped)
)

// PlainStatusLine is "jk: * message - tail", or "jk: * Command > message - tail" with a command.
func PlainStatusLine(command, message string, tail PlainTail) string {
	msg := message
	if strings.TrimSpace(msg) == "" {
		msg = "working"
	}
	var body string
	switch tail {
	case TailWorking:
		body = msg + " - working..."
	case TailDone:
		body = msg + " - done."
	case TailBare:
		body = msg
	default:
		body = "100% - done"
	}
	if command == "" {
		return PlainPrefix + PlainPulse + " " + PlainASCII(body)
	}
	return PlainWedge(PlainPulse, command, body)
}

// FailedTo is the failure wedge of a plan: "Failed to build <tail>", "Failed" in red.
func FailedTo(t Theme, title, tail string) Wedge {
	verb := ""
	if title != "" {
		verb = " to " + strings.ToLower(title)
	}
	return FailWedge(title, t.Paint("Failed", t.errorStyle())+verb+" "+tail)
}

// CancelledWedge is the gray ⊛ chip: "job was cancelled [by user] took …".
func CancelledWedge(t Theme, title, subject string, byUser bool, took string) Wedge {
	if subject == "" {
		subject = "job"
	}
	by := ""
	if byUser {
		by = " by user"
	}
	if took != "" {
		took = " " + took
	}
	word := t.Paint("cancelled", t.brightWhite().Bold())
	return Wedge{Icon: IconCancelled, Title: title, Message: subject + " was " + word + by + took, Variant: Cancelled}
}

// TitleBar is the wedge as a box table's title: the chip, then "─…╮" (plain "-…+") filling
// width visible columns.
func (w Wedge) TitleBar(t Theme, width int) string {
	glyph := w.Icon.glyph(t)
	if !t.ANSI {
		head := PlainWedge(glyph, w.Title, "") + " "
		return head + strings.Repeat("-", max(1, width-len(head)-1)) + "+"
	}
	chipStyle, capRGB := t.chipColors(w.Variant)
	head := chip(t, glyph, w.Title, chipStyle)
	if t.Wedge {
		head += t.Paint(SegmentEndNerd, t.fg(capRGB))
	}
	fill := max(1, width-term.Columns(head)-1)
	return head + t.Paint(strings.Repeat("─", fill)+"╮", t.darkGray())
}
