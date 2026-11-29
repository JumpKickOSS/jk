package form

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/tui"
)

// Mode is how an Asker asks.
type Mode uint8

const (
	// Unattended asks nobody: every question takes its default, or fails with ErrNoAnswer.
	Unattended Mode = iota
	// Plain asks in whole lines on a reader and a writer, ASCII only.
	Plain
	// Live asks on a terminal session: keys in prompt mode, the question repainted in place.
	Live
)

func (m Mode) String() string {
	switch m {
	case Unattended:
		return "unattended"
	case Plain:
		return "plain"
	case Live:
		return "live"
	}
	return fmt.Sprintf("Mode(%d)", m)
}

// Facts are what decides how to ask.
type Facts struct {
	// NonInteractive is set when no person may be asked even at a terminal: CI,
	// JK_NONINTERACTIVE or TERM=dumb (output.ForcedNonInteractive), agent mode, or machine
	// output.
	NonInteractive bool
	// StdinTTY reports whether standard input is a terminal. With it redirected (a pipe,
	// /dev/null, NUL) the answers are the flags and the defaults, even with a terminal attached.
	StdinTTY bool
	// SessionLive reports whether the controlling terminal can be read and written.
	SessionLive bool
	// ANSI is the theme's ANSI axis.
	ANSI bool
}

// Decide picks the mode: unattended when nobody can answer, live on a live terminal under ANSI,
// plain lines otherwise.
func Decide(f Facts) Mode {
	switch {
	case f.NonInteractive || !f.StdinTTY:
		return Unattended
	case f.SessionLive && f.ANSI:
		return Live
	}
	return Plain
}

// Config builds an Asker.
type Config struct {
	Mode Mode
	// Session is where a live asker reads keys and paints (its Out is the terminal).
	Session term.Session
	// In and Out carry a plain asker's lines. Out also takes an unattended asker's chrome
	// (Println, Summary); nil discards it.
	In  io.Reader
	Out io.Writer
	// Theme paints a live asker's rows. A plain asker paints nothing.
	Theme tui.Theme
	// AssumeYes (--yes) answers every Confirm yes without asking, and every other question with
	// its default, as an unattended asker does.
	AssumeYes bool
}

// pollEvery is how often a live question looks up from the keyboard, so a terminal that went
// away or a context that ended is noticed.
const pollEvery = 75 * time.Millisecond

// typeaheadDrain is how long pending input is discarded before an inline confirm appears.
const typeaheadDrain = 40 * time.Millisecond

// Asker asks one question at a time. Not safe for concurrent use.
type Asker struct {
	mode      Mode
	session   term.Session
	in        *bufio.Reader
	out       io.Writer
	look      look
	assumeYes bool
	ended     bool
	drain     time.Duration
}

// New returns an asker for c. A live asker without a live session falls back to plain lines
// when c.In is set, and a plain asker without c.In is unattended.
func New(c Config) *Asker {
	a := &Asker{mode: c.Mode, session: c.Session, out: c.Out, assumeYes: c.AssumeYes, drain: typeaheadDrain}
	if a.mode == Live && (c.Session == nil || !c.Session.Live()) {
		a.mode = Plain
	}
	if a.mode == Plain && c.In == nil {
		a.mode = Unattended
	}
	if c.In != nil {
		if br, ok := c.In.(*bufio.Reader); ok {
			a.in = br
		} else {
			a.in = bufio.NewReader(c.In)
		}
	}
	if a.mode == Live {
		a.look = look{c.Theme}
	}
	switch {
	case a.mode == Live:
		a.out = c.Session.Out()
	case a.out == nil:
		a.out = io.Discard
	}
	return a
}

// Mode is how the asker asks.
func (a *Asker) Mode() Mode { return a.mode }

// Theme is the theme rows are painted in: plain unless the asker is live.
func (a *Asker) Theme() tui.Theme { return a.look.t }

// Ended reports whether a plain asker's input has ended; every question since takes its default.
func (a *Asker) Ended() bool { return a.ended }

// unattended reports whether questions take their defaults without asking.
func (a *Asker) unattended() bool { return a.mode == Unattended || a.assumeYes }

// Println prints one line of chrome outside any question.
func (a *Asker) Println(line string) {
	if a.mode == Live {
		io.WriteString(a.out, line+"\r\n")
		return
	}
	io.WriteString(a.out, plainText(line)+"\n")
}

// given prints the settled row of an answer given up front, so the transcript shows every field.
func (a *Asker) given(label, answer string) {
	switch a.mode {
	case Live:
		a.Println(a.look.settled(label, answer))
	case Plain:
		a.Println(label + "\n" + settledPlain + answer)
	}
}

// replyState is what a key or a line did to a question.
type replyState uint8

const (
	pending   replyState = iota // keep asking; repaint
	done                        // the answer
	cancelled                   // backed out
	retry                       // a plain line that is not an answer: print lines, ask again
)

type reply[T any] struct {
	state replyState
	value T
	lines []string
}

func keepAsking[T any]() reply[T]           { return reply[T]{} }
func answer[T any](v T) reply[T]            { return reply[T]{state: done, value: v} }
func backOut[T any]() reply[T]              { return reply[T]{state: cancelled} }
func again[T any](lines ...string) reply[T] { return reply[T]{state: retry, lines: lines} }

// question is one question as a state machine: keys in on a live terminal, whole lines in plain
// mode. It paints only its body; the asker owns the label row, the settled row and the cursor.
type question[T any] interface {
	label() string
	help() string
	// body is the rows under the label on a live terminal cols wide.
	body(l look, cols int) []string
	key(k term.Key) reply[T]
	// menu is the lines printed once before a plain prompt: a numbered menu, or nothing.
	menu() []string
	// cue is the plain prompt's tail, such as "[y/N]" or "Select [1]".
	cue() string
	// line reads one plain line (trimmed); never pending. line("") is the default.
	line(s string) reply[T]
	// settled is how an answer reads once given.
	settled(v T) string
}

// ask asks q the asker's way. name names q in a NoAnswerError.
func ask[T any](ctx context.Context, a *Asker, name string, q question[T]) (T, error) {
	switch {
	case a.unattended():
		return byDefault(name, q)
	case a.mode == Live:
		return askLive(ctx, a, q)
	}
	return askPlain(ctx, a, name, q)
}

// byDefault is q's default, or ErrNoAnswer.
func byDefault[T any](name string, q question[T]) (T, error) {
	if r := q.line(""); r.state == done {
		return r.value, nil
	}
	var zero T
	return zero, &NoAnswerError{Name: name}
}

func askLive[T any](ctx context.Context, a *Asker, q question[T]) (T, error) {
	var zero T
	s := a.session
	guard := s.Enter(term.ModePrompt)
	defer guard.Close()
	out := s.Out()
	painter := term.NewRegionPainter(term.ParkBelow)
	io.WriteString(out, "\r"+term.HideCursor)
	defer io.WriteString(out, term.ShowCursor)

	paint := func() {
		win := s.Size()
		rows := append([]string{a.look.header(q.label(), q.help())}, q.body(a.look, win.Cols)...)
		var b strings.Builder
		painter.Paint(&b, rows, win.Cols, 0, max(0, win.Rows-1))
		io.WriteString(out, b.String())
	}
	settle := func(row string) {
		var b strings.Builder
		painter.Lift(&b, 0, max(0, s.Size().Rows-1))
		b.WriteString(row + "\r\n")
		io.WriteString(out, b.String())
	}
	paint()
	for {
		if ctx.Err() != nil {
			settle(a.look.cancelled(q.label()))
			return zero, fmt.Errorf("%w: %w", ErrCancelled, context.Cause(ctx))
		}
		k, ok := s.ReadKey(pollEvery)
		if !ok {
			if s.Live() {
				continue
			}
			settle(a.look.cancelled(q.label()))
			return zero, fmt.Errorf("%w: the terminal went away", ErrCancelled)
		}
		if k.Kind == term.KeyCtrlC {
			settle(a.look.cancelled(q.label()))
			return zero, ErrInterrupted
		}
		r := q.key(k)
		switch r.state {
		case done:
			settle(a.look.settled(q.label(), q.settled(r.value)))
			return r.value, nil
		case cancelled:
			settle(a.look.cancelled(q.label()))
			return zero, ErrCancelled
		}
		paint()
	}
}

func askPlain[T any](ctx context.Context, a *Asker, name string, q question[T]) (T, error) {
	var zero T
	label, help, cue := plainText(q.label()), plainText(q.help()), plainText(q.cue())
	var prompt string
	if menu := q.menu(); len(menu) == 0 {
		if help != "" {
			help = "(" + help + ")"
		}
		prompt = joinNonEmpty(label, help, cue)
	} else {
		head := label
		if help != "" {
			head += "  " + help
		}
		a.print(head + "\n")
		for _, m := range menu {
			a.print(plainText(m) + "\n")
		}
		prompt = cue
	}
	for {
		if err := ctx.Err(); err != nil {
			return zero, fmt.Errorf("%w: %w", ErrCancelled, context.Cause(ctx))
		}
		a.print(prompt + ": ")
		text, ok := a.readLine()
		if !ok {
			a.print("\n")
			// End of input takes the default; a question without one has no answer.
			if r := q.line(""); r.state == done {
				a.print(settledPlain + plainText(q.settled(r.value)) + "\n")
				return r.value, nil
			}
			return zero, &NoAnswerError{Name: name}
		}
		r := q.line(strings.TrimSpace(text))
		switch r.state {
		case done:
			a.print(settledPlain + plainText(q.settled(r.value)) + "\n")
			return r.value, nil
		case cancelled:
			return zero, ErrCancelled
		case retry:
			for _, l := range r.lines {
				a.print(plainText(l) + "\n")
			}
		}
	}
}

func (a *Asker) print(s string) { io.WriteString(a.out, s) }

// readLine reads one line of plain input; false once input has ended.
func (a *Asker) readLine() (string, bool) {
	if a.ended || a.in == nil {
		a.ended = true
		return "", false
	}
	s, err := a.in.ReadString('\n')
	if err != nil && s == "" {
		a.ended = true
		return "", false
	}
	return strings.TrimRight(s, "\r\n"), true
}

func nameOf(key, label string) string {
	if key != "" {
		return key
	}
	return label
}
