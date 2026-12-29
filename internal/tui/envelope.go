package tui

import (
	"io"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// Console is a command's two human streams under jk's blank-line envelope: exactly one blank line
// before the first chrome of the invocation and one after the last, on whichever stream wrote
// last (the earlier client's CliOutput). A plain stream is ASCII-rewritten and stripped of any escape that
// slipped through. Safe for concurrent use; each Line is one write.
type Console struct {
	mu       sync.Mutex
	out, err io.Writer
	outTheme Theme
	errTheme Theme
	started  bool
	last     io.Writer
	// Script mode suppresses the envelope and the rewrite on stdout (its bytes are a payload).
	script bool
	// Bare drops the envelope on both streams: an agent reads the lines, not the spacing.
	bare bool
	// quiet drops hints (-q).
	quiet bool
	// machine, under -O jsonl, takes every line as a record on stdout: the stream parses, and
	// stderr carries no prose.
	machine *output.Printer
}

// NewConsole writes human lines to out and err, each painted for its theme.
func NewConsole(out, err io.Writer, outTheme, errTheme Theme) *Console {
	return &Console{out: out, err: err, outTheme: outTheme, errTheme: errTheme}
}

// OutTheme is the theme stdout lines are painted in.
func (c *Console) OutTheme() Theme { return c.outTheme }

// ErrTheme is the theme stderr lines are painted in.
func (c *Console) ErrTheme() Theme { return c.errTheme }

// Script puts stdout in script mode: no envelope, no rewrite.
func (c *Console) Script() {
	c.mu.Lock()
	c.script = true
	c.mu.Unlock()
}

// Bare drops the blank-line envelope on both streams (agent mode).
func (c *Console) Bare() {
	c.mu.Lock()
	c.bare = true
	c.mu.Unlock()
}

// Quiet drops hints: -q asks for the verb's answer, its errors and its warnings only.
func (c *Console) Quiet() {
	c.mu.Lock()
	c.quiet = true
	c.mu.Unlock()
}

// Machine makes every line a record on p (-O jsonl): a "message" record for a line, a "hint"
// record for a hint, an "error" record for Fail, each with its text in plain ASCII.
func (c *Console) Machine(p *output.Printer) {
	c.mu.Lock()
	c.machine = p
	c.mu.Unlock()
}

// Out writes lines to stdout, opening the envelope first.
func (c *Console) Out(lines ...string) { c.write(c.out, c.outTheme, lines) }

// Err writes lines to stderr, opening the envelope first.
func (c *Console) Err(lines ...string) { c.write(c.err, c.errTheme, lines) }

// Hint writes each text as a Hint on stdout; nothing under Quiet.
func (c *Console) Hint(texts ...string) { c.hint(c.out, c.outTheme, texts) }

// ErrHint writes each text as a Hint on stderr (beside a payload on stdout); nothing under Quiet.
func (c *Console) ErrHint(texts ...string) { c.hint(c.err, c.errTheme, texts) }

func (c *Console) hint(w io.Writer, t Theme, texts []string) {
	c.mu.Lock()
	quiet, machine := c.quiet, c.machine
	c.mu.Unlock()
	if machine != nil {
		for _, s := range texts {
			_ = machine.Emit("hint", output.F("text", plainText(s)))
		}
		return
	}
	if quiet || len(texts) == 0 {
		return
	}
	lines := make([]string, len(texts))
	for i, s := range texts {
		lines[i] = Hint(t, s)
	}
	c.write(w, t, lines)
}

// Fail says the verb failed: the title's failure chip and msg on stderr, or an "error" record
// under Machine. Every verb's failure goes through it, so -O jsonl reads it as a record,
// and no URL in it says its login.
func (c *Console) Fail(title, msg string) {
	msg = secrets.WithoutLogins(msg)
	c.mu.Lock()
	machine := c.machine
	c.mu.Unlock()
	if machine != nil {
		_ = machine.Emit("error", output.F("title", title), output.F("message", plainText(msg)))
		return
	}
	c.Err(Chip(c.errTheme, IconCross, Fail, title, msg))
}

// Warn is a warning the person must act on: the title's warning chip and msg on stderr, or a
// "warning" record under Machine. Quiet keeps it.
func (c *Console) Warn(title, msg string) {
	msg = secrets.WithoutLogins(msg)
	c.mu.Lock()
	machine := c.machine
	c.mu.Unlock()
	if machine != nil {
		_ = machine.Emit("warning", output.F("title", title), output.F("message", plainText(msg)))
		return
	}
	c.Err(Chip(c.errTheme, IconBang, Warning, title, msg))
}

// Diagnostic shows a diagnostic of a verb that runs no job, as a job's are shown (RenderDiagnostic)
// on stderr, through the human gate (an info one only under verbose); under Machine a
// "diagnostic" record carries it whole, whatever its severity.
func (c *Console) Diagnostic(d protocol.Diagnostic, verbose bool) {
	c.mu.Lock()
	machine := c.machine
	c.mu.Unlock()
	if machine != nil {
		_ = machine.Emit("diagnostic", output.F("diagnostic", d)) // as a job's diagnostic event names it
		return
	}
	if !humanSees(d.Severity, verbose) {
		return
	}
	c.Err(RenderDiagnostic(c.errTheme, "", "", d)...)
}

// plainText is s without escapes, in ASCII: what a record carries of a line painted for a person.
func plainText(s string) string { return PlainASCII(term.StripANSI(s)) }

// Begin opens the envelope without writing a line (a live region is about to paint on out).
func (c *Console) Begin() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.open(c.out)
}

func (c *Console) open(w io.Writer) {
	if c.started || c.bare || (c.script && w == c.out) {
		return
	}
	c.started = true
	io.WriteString(w, "\n")
}

func (c *Console) write(w io.Writer, t Theme, lines []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.machine != nil {
		stream := "out"
		if w == c.err {
			stream = "err"
		}
		for _, l := range lines {
			_ = c.machine.Emit("message", output.F("stream", stream), output.F("text", plainText(l)))
		}
		return
	}
	c.open(w)
	var b strings.Builder
	for _, l := range lines {
		if !t.ANSI && !(c.script && w == c.out) {
			l = PlainASCII(term.StripANSI(l))
		}
		b.WriteString(l)
		b.WriteByte('\n')
	}
	io.WriteString(w, b.String())
	c.last = w
}

// Raw writes bytes to stdout as they are, outside the envelope's rewrite; a live region's frames
// go here. It counts as the last write.
func (c *Console) Raw(s string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	io.WriteString(c.out, s)
	c.last = c.out
}

// Close ends the envelope: one blank line on the stream that wrote last, if any chrome was
// written.
func (c *Console) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started || c.last == nil {
		return
	}
	io.WriteString(c.last, "\n")
	c.last = nil
}
