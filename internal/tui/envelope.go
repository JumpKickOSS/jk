package tui

import (
	"io"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/term"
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

// Out writes lines to stdout, opening the envelope first.
func (c *Console) Out(lines ...string) { c.write(c.out, c.outTheme, lines) }

// Err writes lines to stderr, opening the envelope first.
func (c *Console) Err(lines ...string) { c.write(c.err, c.errTheme, lines) }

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
