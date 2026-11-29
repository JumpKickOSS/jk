package tui

import (
	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/term"
)

// HelpPainter colours help and usage errors in theme t (the earlier client's help-semantic styles): headings
// bold green, command and option names bold cyan, labels cyan, "error:" bold red, the offending
// token amber, a suggestion bright green, the --help hint bold bright cyan. Plain text on a plain
// theme.
func HelpPainter(t Theme) args.Painter { return helpPainter{t} }

type helpPainter struct{ t Theme }

func (p helpPainter) Paint(role args.Role, text string) string {
	t := p.t
	if !t.ANSI {
		return text
	}
	var s term.Style
	switch role {
	case args.RoleSectionHeading:
		s = t.fg(rgbNormalGreen).Bold()
	case args.RoleCommandName:
		s = t.fg(rgbNormalCyan).Bold()
	case args.RoleParamLabel:
		s = t.fg(rgbNormalCyan)
	case args.RoleErrorLabel:
		s = t.fg(rgbNormalRed).Bold()
	case args.RoleHighlight:
		s = t.fg(rgbNormalYellow)
	case args.RoleSuccess:
		// The legacy 16-colour accents the earlier client keeps for these two.
		return term.SGR("92") + text + term.Reset
	case args.RoleHelpHint:
		return term.SGR("1;96") + text + term.Reset
	}
	return t.Paint(text, s)
}

// Chip is a settled one-line wedge for a command's result, in the theme t: the icon and title on
// the variant's chip, then the message.
func Chip(t Theme, icon Icon, variant Variant, title, msg string) string {
	return Wedge{Icon: icon, Title: title, Message: msg, Variant: variant}.Line(t, 0)
}

// Bright paints text bright white (a value in a settle line, a pid).
func (t Theme) Bright(text string) string { return t.Paint(text, t.brightWhite()) }

// Dim paints text dark gray.
func (t Theme) Dim(text string) string { return t.Paint(text, t.darkGray()) }

// Good paints text in the completed-step green (a check that passed).
func (t Theme) Good(text string) string { return t.Paint(text, t.fg(rgbNormalGreen)) }

// Warn paints text amber.
func (t Theme) Warn(text string) string { return t.Paint(text, t.warning()) }

// Bad paints text in the error red.
func (t Theme) Bad(text string) string { return t.Paint(text, t.errorStyle()) }

// Name paints a name (a check, a key) cyan.
func (t Theme) Name(text string) string { return t.Paint(text, t.fg(rgbNormalCyan)) }

// Strong paints text bold bright white (a count in a summary).
func (t Theme) Strong(text string) string { return t.Paint(text, t.focused()) }
