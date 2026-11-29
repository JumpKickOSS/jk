package form

import (
	"context"
	"fmt"
	"io"
	"strings"

	"jumpkick.build/jk/internal/term"
)

// InlineConfirm asks yes/no on one row after a lead the caller painted (a wedge and a question):
// "<lead> [Yes] No". Live, the toggle sits on the lead's row (← → move, y / n answer at once,
// Enter takes the focused one) and settles to "<lead> ➜ Yes"; keys typed before the row appeared
// are discarded first, so a keystroke meant for the next command cannot answer it. Plain, it is a
// "<lead> [Y/n]: " line, and end of input backs out. Unattended it declines unless the asker
// assumes yes.
func (a *Asker) InlineConfirm(ctx context.Context, lead string, defaultYes bool) (bool, error) {
	if a.assumeYes {
		return true, nil
	}
	def := DefaultNo
	if defaultYes {
		def = DefaultYes
	}
	q := newYesNo(lead, "", def)
	switch a.mode {
	case Live:
		return a.inlineLive(ctx, lead, q)
	case Plain:
		return a.inlinePlain(ctx, plainText(lead), q)
	}
	return false, nil
}

func (a *Asker) inlineLive(ctx context.Context, lead string, q *yesNo) (bool, error) {
	s := a.session
	if a.drain > 0 {
		s.Drain(a.drain)
	}
	guard := s.Enter(term.ModePrompt)
	defer guard.Close()
	out := s.Out()
	painter := term.NewRegionPainter(term.ParkInRow)
	io.WriteString(out, "\r"+term.HideCursor)
	defer io.WriteString(out, term.ShowCursor)

	paint := func(row, tail string) {
		var b strings.Builder
		painter.Paint(&b, []string{row}, s.Size().Cols, 0, 0)
		b.WriteString(tail)
		io.WriteString(out, b.String())
	}
	live := func() string { return lead + " " + q.segments(a.look) }
	paint(live(), "")
	for {
		if ctx.Err() != nil {
			paint(lead, "\r\n")
			return false, fmt.Errorf("%w: %w", ErrCancelled, context.Cause(ctx))
		}
		k, ok := s.ReadKey(pollEvery)
		if !ok {
			if s.Live() {
				continue
			}
			paint(lead, "\r\n")
			return false, fmt.Errorf("%w: the terminal went away", ErrCancelled)
		}
		if k.Kind == term.KeyCtrlC {
			paint(lead, "\r\n")
			return false, ErrInterrupted
		}
		r := q.key(k)
		switch r.state {
		case done:
			paint(lead+" "+a.look.answer(yesNoText(r.value)), "\r\n")
			return r.value, nil
		case cancelled:
			paint(lead, "\r\n")
			return false, ErrCancelled
		}
		paint(live(), "")
	}
}

func (a *Asker) inlinePlain(ctx context.Context, lead string, q *yesNo) (bool, error) {
	for {
		if err := ctx.Err(); err != nil {
			return false, fmt.Errorf("%w: %w", ErrCancelled, context.Cause(ctx))
		}
		a.print(lead + " " + q.cue() + ": ")
		text, ok := a.readLine()
		if !ok {
			a.print("\n")
			return false, ErrCancelled
		}
		r := q.line(strings.TrimSpace(text))
		if r.state == done {
			a.print(settledPlain + yesNoText(r.value) + "\n")
			return r.value, nil
		}
		for _, l := range r.lines {
			a.print(l + "\n")
		}
	}
}
