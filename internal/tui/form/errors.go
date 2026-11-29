package form

import (
	"errors"
	"strings"
)

// The ways a question ends without an answer. Test them with errors.Is.
var (
	// ErrInterrupted is Ctrl-C on a live question. A command maps it to exit 130, as for SIGINT
	// (the prompt mode turns ISIG off, so Ctrl-C arrives as a key, not a signal).
	ErrInterrupted = errors.New("interrupted")
	// ErrCancelled is the person backing out (Esc), the terminal going away, or the context
	// ending while a live question waited.
	ErrCancelled = errors.New("cancelled")
	// ErrNoAnswer is a question with no default where nobody can answer: an unattended asker,
	// --yes, or end of input in plain mode. The error is a *NoAnswerError or an *UnsettledError.
	ErrNoAnswer = errors.New("no answer")
)

// NoAnswerError is one question left without an answer and without a default.
type NoAnswerError struct {
	// Name is the question's key, or its label when it has none.
	Name string
}

// Error is "<name> needs a value", the form check's message for a required field left empty.
func (e *NoAnswerError) Error() string { return e.Name + " needs a value" }

// Is makes errors.Is(err, ErrNoAnswer) hold.
func (e *NoAnswerError) Is(target error) bool { return target == ErrNoAnswer }

// Problem is why one field of a form is not settled.
type Problem struct {
	Key, Message string
}

// UnsettledError is a form whose answers and defaults do not settle it: each problem names its
// field, so a command can add the flag that answers it.
type UnsettledError struct {
	Problems []Problem
}

// Error joins the problems' messages with "; ".
func (e *UnsettledError) Error() string {
	msgs := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		msgs[i] = p.Message
	}
	return strings.Join(msgs, "; ")
}

// Is makes errors.Is(err, ErrNoAnswer) hold when some field merely lacks a value.
func (e *UnsettledError) Is(target error) bool {
	if target != ErrNoAnswer {
		return false
	}
	for _, p := range e.Problems {
		if strings.HasSuffix(p.Message, " needs a value") {
			return true
		}
	}
	return false
}
