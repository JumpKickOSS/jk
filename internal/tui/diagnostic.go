package tui

import (
	"strconv"
	"strings"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// The report rails (the earlier client's DiagnosticReport).
const (
	rail   = "┃"
	footer = "┗━"
)

// DiagTitle is the pill title of a diagnostic: the step title-cased ("parse-build" is "Parse
// Build"), else the code, else "Build".
func DiagTitle(step, code string) string {
	key := strings.TrimSpace(step)
	if i := strings.IndexByte(key, '/'); i > 0 {
		key = key[:i]
	}
	if key == "" || key == "composite" || key == "workspace" {
		if code != "" && code != "workspace" {
			// A person reads what it is, not whose code it is: core:unclaimed is Unclaimed.
			code = code[strings.LastIndexByte(code, ':')+1:]
			return titleCase(strings.NewReplacer("-", " ", "_", " ").Replace(code))
		}
		return "Build"
	}
	return titleCase(strings.NewReplacer("-", " ", "_", " ").Replace(key))
}

// locus is "file:line:col", as far as the location goes.
func locus(l *protocol.Location) string {
	if l == nil || l.File == "" {
		return ""
	}
	s := l.File
	if l.Line > 0 {
		s += ":" + strconv.Itoa(l.Line)
		if l.Col > 0 {
			s += ":" + strconv.Itoa(l.Col)
		}
	}
	return s
}

func severityWord(s protocol.Severity) string {
	switch s {
	case protocol.SeverityError:
		return "error"
	case protocol.SeverityNotice:
		return "notice"
	case protocol.SeverityInfo:
		return "info"
	}
	return "warning"
}

// RenderDiagnostic renders one diagnostic of member's step: a located one in the compiler's own
// shape (path:line:col: severity: message, the source line, a caret), anything else as one
// "severity: Title in member: message" line in plain mode, or under ANSI as a coloured pill over a
// railed body.
func RenderDiagnostic(t Theme, member, step string, d protocol.Diagnostic) []string {
	sev := severityWord(d.Severity)
	title := DiagTitle(step, d.Code)
	msgLines := strings.Split(strings.TrimRight(d.Message, "\n"), "\n")
	src := snippetAt(d)
	if !t.ANSI {
		var out []string
		if loc := locus(d.Location); loc != "" {
			out = append(out, loc+": "+sev+": "+msgLines[0])
			for _, l := range msgLines[1:] {
				out = append(out, l)
			}
			if src != "" {
				out = append(out, src)
				if d.Location.Col > 0 {
					out = append(out, strings.Repeat(" ", d.Location.Col-1)+"^")
				}
			}
			return plainLines(out)
		}
		head := sev + ": " + title
		if member != "" {
			head += " in " + member
		}
		first := strings.TrimSpace(msgLines[0])
		first = strings.TrimPrefix(first, "jk: ")
		for _, leader := range []string{"error: ", "warning: "} {
			first = strings.TrimPrefix(first, leader)
		}
		out = append(out, head+": "+first)
		for _, l := range msgLines[1:] {
			if strings.TrimSpace(l) != "" {
				out = append(out, "  "+strings.TrimRight(l, " \t"))
			}
		}
		return plainLines(out)
	}
	look := severityLook(d.Severity)
	railStyle := t.fg(look.rail)
	railed := func(content string) string { return " " + t.Paint(rail, railStyle) + " " + content }
	out := []string{diagHeader(t, title, look, member)}
	if loc := locus(d.Location); loc != "" {
		out = append(out, railed(t.Paint(loc, t.path())))
	}
	for _, l := range msgLines {
		out = append(out, railed(t.Paint(l, t.midGray())))
	}
	if src != "" {
		gutter := strconv.Itoa(d.Location.Line) + "│ "
		out = append(out, railed(t.Paint(gutter, t.darkGray())+src))
		if d.Location.Col > 0 {
			out = append(out, railed(strings.Repeat(" ", len(gutter)-2+d.Location.Col)+t.Paint("^", railStyle)))
		}
	}
	return append(out, " "+t.Paint(footer, railStyle))
}

// look is how a severity is painted under ANSI: the pill's word, chip and ink, and the rail.
type look struct {
	word       string
	chip, rail term.RGB
	ink        term.RGB
}

// severityLook: an error is a red Failure, a warning (or a severity this build does not know) a
// yellow Warning; a notice and an info are quiet, a blue Notice and a gray Info, never painted as
// a warning.
func severityLook(s protocol.Severity) look {
	switch s {
	case protocol.SeverityError:
		return look{"Failure", rgbNormalRed, rgbNormalRed, rgbWhite}
	case protocol.SeverityNotice:
		return look{"Notice", rgbHeaderBlue, rgbBrightBlue, rgbWhite}
	case protocol.SeverityInfo:
		return look{"Info", rgbBrightBlack, rgbBrightBlack, rgbForeground}
	}
	return look{"Warning", rgbNormalYellow, rgbNormalYellow, rgbBlack}
}

// diagHeader is the pill and "Failure in member" (or Warning, Notice, Info).
func diagHeader(t Theme, title string, lk look, member string) string {
	body := t.on(t.fg(lk.ink), lk.chip)
	var pill string
	if t.Pill {
		pill = t.Paint(PillLeftNerd, t.fg(lk.chip)) + t.Paint(title, body) + t.Paint(PillRightNerd, t.fg(lk.chip))
	} else {
		pill = t.Paint(" "+title+" ", body)
	}
	s := pill + " " + t.Paint(lk.word, t.midGray())
	if member != "" {
		s += t.Paint(" in ", t.midGray()) + t.Paint(member, t.coordName())
	}
	return s
}

// snippetAt is the source line the diagnostic points at, from its snippet.
func snippetAt(d protocol.Diagnostic) string {
	if d.Snippet == nil || d.Location == nil || d.Location.Line <= 0 {
		return ""
	}
	i := d.Location.Line - d.Snippet.Start
	if i < 0 || i >= len(d.Snippet.Lines) {
		return ""
	}
	return d.Snippet.Lines[i]
}

func plainLines(lines []string) []string {
	for i, l := range lines {
		lines[i] = PlainASCII(l)
	}
	return lines
}

// RenderTestFailures renders one member's failed tests as one block (the earlier client's TestFailureHighlight
// shape): "Test Failure in member › N tests failed", then per test its name, message, location
// and exception, on a red rail.
func RenderTestFailures(t Theme, member string, fails []protocol.Diagnostic) []string {
	if len(fails) == 0 {
		return nil
	}
	railStyle := t.errorStyle()
	r := func(content string) string {
		if !t.ANSI {
			if content == "" {
				return " |"
			}
			return " | " + content
		}
		if content == "" {
			return " " + t.Paint(rail, railStyle)
		}
		return " " + t.Paint(rail, railStyle) + " " + content
	}
	count := plural(len(fails), "test") + " failed"
	head := t.Paint("Test Failure", t.errorStyle().Bold())
	if member != "" {
		head += t.Paint(" in ", t.midGray()) + t.Paint(member, t.coordName())
	}
	head += " " + t.Paint("›", t.darkGray()) + " " + t.Paint(count, t.midGray())
	out := []string{head}
	for _, d := range fails {
		out = append(out, r(""))
		out = append(out, r(t.Paint("FAILED", t.errorStyle().Bold())+" "+t.Paint(testName(d.Test), t.brightWhite())))
		out = append(out, r(""))
		for _, l := range strings.Split(strings.TrimRight(d.Message, "\n"), "\n") {
			out = append(out, r(t.Paint(l, t.midGray())))
		}
		if loc := locus(d.Location); loc != "" {
			out = append(out, r(""))
			out = append(out, r("    "+t.Paint(loc, t.path())))
			if ex := simpleName(d.Exception); ex != "" && d.Location.Line > 0 {
				out = append(out, r("    "+t.Paint(ex, t.errorStyle())+t.Paint(" thrown at line "+strconv.Itoa(d.Location.Line), t.midGray())))
			}
		} else if ex := simpleName(d.Exception); ex != "" {
			out = append(out, r("    "+t.Paint(ex, t.errorStyle())))
		}
	}
	if !t.ANSI {
		out = append(out, " +--")
		return plainLines(out)
	}
	return append(out, " "+t.Paint(footer, railStyle))
}

// testName is "Container.case" with the container's last segment only.
func testName(id *protocol.TestID) string {
	if id == nil {
		return "?"
	}
	c := ""
	if n := len(id.Container); n > 0 {
		c = simpleName(id.Container[n-1])
	}
	switch {
	case c == "":
		return id.Case
	case id.Case == "":
		return c
	}
	return c + "." + id.Case
}

// simpleName is the part after the last '.' or '/', of a name with parameters (`a.b.c(x.Y)`) the last
// before them.
func simpleName(s string) string {
	name, _, _ := strings.Cut(s, "(")
	if i := strings.LastIndexAny(name, "./"); i >= 0 {
		return s[i+1:]
	}
	return s
}
