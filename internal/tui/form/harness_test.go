package form

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/internal/term/vtscreen"
	"jumpkick.build/jk/internal/tui"
)

// Keystrokes as a terminal sends them.
const (
	enter     = "\r"
	up        = "\x1b[A"
	down      = "\x1b[B"
	right     = "\x1b[C"
	left      = "\x1b[D"
	tab       = "\t"
	backspace = "\x7f"
	ctrlC     = "\x03"
	esc       = "\x1b"
)

// scriptMode is one way a script is run: the two live themes and plain lines.
type scriptMode uint8

const (
	nerd scriptMode = iota
	ansi
	plain
)

func (m scriptMode) String() string { return [...]string{"nerd", "ansi", "plain"}[m] }

var liveModes = []scriptMode{nerd, ansi}

var allModes = []scriptMode{nerd, ansi, plain}

func themeOf(m scriptMode) tui.Theme {
	switch m {
	case nerd:
		return tui.Theme{ANSI: true, Color: true, Wedge: true, Pill: true}
	case ansi:
		return tui.Theme{ANSI: true, Color: true}
	}
	return tui.Plain
}

// recorder is a memory session whose every write is replayed on a virtual screen, keeping the
// screen after each write as a frame.
type recorder struct {
	*term.Memory
	t       *testing.T
	mu      sync.Mutex
	screen  *vtscreen.Screen
	frames  []string
	written bytes.Buffer
}

func newRecorder(t *testing.T, keys string) *recorder {
	return &recorder{Memory: term.NewMemory([]byte(keys)), t: t, screen: vtscreen.New(24, 80)}
}

func (r *recorder) Out() io.Writer { return recorderWriter{r} }

type recorderWriter struct{ r *recorder }

func (w recorderWriter) Write(p []byte) (int, error) {
	r := w.r
	r.mu.Lock()
	defer r.mu.Unlock()
	r.written.Write(p)
	if _, err := r.screen.Write(p); err != nil {
		r.t.Errorf("screen: %v", err)
	}
	r.frames = append(r.frames, r.screen.String())
	return len(p), nil
}

// result is what a script left: the answer, the error, and what a person saw.
type result[T any] struct {
	t       *testing.T
	answer  T
	err     error
	frames  []string // the screen after each write (live)
	screen  string   // the final screen (live)
	written string   // every byte written
}

// script runs ask in mode m: keys typed on a live terminal, or lines on a plain reader.
func script[T any](t *testing.T, m scriptMode, keys, lines string, ask func(context.Context, *Asker) (T, error)) result[T] {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if m == plain {
		var out bytes.Buffer
		a := New(Config{Mode: Plain, In: strings.NewReader(lines), Out: &out, Theme: themeOf(ansi)})
		v, err := ask(ctx, a)
		return result[T]{t: t, answer: v, err: err, written: out.String()}
	}
	rec := newRecorder(t, keys)
	a := New(Config{Mode: Live, Session: rec, Theme: themeOf(m)})
	a.drain = 0
	v, err := ask(ctx, a)
	if got := rec.Mode(); got != term.ModeCooked {
		t.Errorf("terminal left in %v mode", got)
	}
	if w := rec.written.String(); strings.Count(w, term.HideCursor) != strings.Count(w, term.ShowCursor) {
		t.Errorf("cursor left hidden: %q", w)
	}
	return result[T]{t: t, answer: v, err: err, frames: rec.frames, screen: rec.screen.String(), written: rec.written.String()}
}

// rows is the non-blank rows of a screen.
func rows(screen string) []string {
	var out []string
	for _, l := range strings.Split(screen, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

// last is the final screen's non-blank rows.
func (r result[T]) last() []string { return rows(r.screen) }

// first is the first frame that shows anything.
func (r result[T]) first() []string {
	for _, f := range r.frames {
		if rs := rows(f); len(rs) > 0 {
			return rs
		}
	}
	r.t.Fatalf("no frame showed anything")
	return nil
}

// frameWith is the first frame containing s.
func (r result[T]) frameWith(s string) string {
	r.t.Helper()
	for _, f := range r.frames {
		if strings.Contains(f, s) {
			return f
		}
	}
	r.t.Fatalf("no frame contains %q; last screen:\n%s", s, r.screen)
	return ""
}

func wantRows(t *testing.T, what string, got, want []string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func wantContains(t *testing.T, what, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			t.Errorf("%s: missing %q in:\n%s", what, sub, s)
		}
	}
}

func wantLacks(t *testing.T, what, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			t.Errorf("%s: unexpected %q in:\n%s", what, sub, s)
		}
	}
}
