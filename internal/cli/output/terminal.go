package output

import (
	"os"
	"sync"

	"golang.org/x/term"
)

// Stream is one of the process's two output streams.
type Stream int

// The streams.
const (
	Stdout Stream = iota
	Stderr
)

func (s Stream) String() string {
	if s == Stderr {
		return "stderr"
	}
	return "stdout"
}

// Terminal answers the device facts the decision needs. The terminal layer satisfies it; System
// is the default.
type Terminal interface {
	// IsTerminal reports whether s is attached to a terminal.
	IsTerminal(s Stream) bool
	// Width is s's width in columns, 0 when unknown.
	Width(s Stream) int
}

// Fixed is a Terminal with set answers, for tests and for callers that already know.
type Fixed struct {
	Out, Err bool
	Columns  int
}

// IsTerminal implements Terminal.
func (f Fixed) IsTerminal(s Stream) bool {
	if s == Stderr {
		return f.Err
	}
	return f.Out
}

// Width implements Terminal.
func (f Fixed) Width(Stream) int { return f.Columns }

type system struct {
	tty [2]func() bool
}

// System is the process's real stdout and stderr. Whether each is a terminal is read once: the
// descriptors do not change.
func System() Terminal { return systemTerminal }

var systemTerminal = &system{tty: [2]func() bool{
	sync.OnceValue(func() bool { return term.IsTerminal(int(os.Stdout.Fd())) }),
	sync.OnceValue(func() bool { return term.IsTerminal(int(os.Stderr.Fd())) }),
}}

func (s *system) IsTerminal(st Stream) bool { return s.tty[st]() }

func (s *system) Width(st Stream) int {
	f := os.Stdout
	if st == Stderr {
		f = os.Stderr
	}
	w, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return w
}
