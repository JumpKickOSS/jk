package tui

import (
	"context"
	"errors"
	"hash/fnv"
	"strconv"
	"sync"
	"time"

	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// devRenderer shows a dev session (jk dev) on a terminal or in a log: the application's lines as
// its own, every sidecar's line behind its name in a colour chosen from the name ("web │ …"), and on
// stderr what the human gate lets through (audience.go): the session's notes, each build's errors
// and warnings. A build's progress is not drawn: the
// session's notes say when one starts and how it ended.
type devRenderer struct {
	mu   sync.Mutex
	o    Options
	done bool
	// failed is the last build's failed steps, so a failure is said once per step.
	failed map[string]bool
	held   heldNotes
}

func newDev(o Options) *devRenderer { return &devRenderer{o: o, failed: map[string]bool{}} }

// devPalette are the colours a sidecar's name is drawn in: the same name, the same colour.
var devPalette = []term.RGB{rgbNormalCyan, rgbBrightMagenta, rgbNormalYellow, rgbBrightBlue, rgbNormalGreen, rgbPath}

func devColour(name string) term.RGB {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return devPalette[int(h.Sum32()%uint32(len(devPalette)))]
}

// Event implements Renderer.
func (r *devRenderer) Event(e protocol.JobEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	con := r.o.Console
	out, errT := con.OutTheme(), con.ErrTheme()
	switch ev := e.(type) {
	case *protocol.AppOutput:
		con.Out(ev.Line)
	case *protocol.SidecarOutput:
		con.Out(out.Paint(ev.Name, out.fg(devColour(ev.Name))) + out.Dim(" │ ") + ev.Line)
	case *protocol.Note:
		for _, l := range r.held.note(ev, r.o.Verbose) {
			con.Err(errT.Dim(l))
		}
	case *protocol.Plan:
		r.failed = map[string]bool{}
	case *protocol.DiagnosticEvent:
		if humanSees(ev.Diagnostic.Severity, r.o.Verbose) {
			con.Err(RenderDiagnostic(errT, ev.Member, ev.Step, ev.Diagnostic)...)
		}
	case *protocol.StepFinished:
		if ev.Status == "failed" && !r.failed[ev.Member+"\x00"+ev.Step] {
			r.failed[ev.Member+"\x00"+ev.Step] = true
			con.Err(errT.Bad("✗ ") + ev.Member + " " + ev.Step + " failed")
		}
	case *protocol.Output:
		if ev.Member == "" && ev.Step == "" {
			con.Err(ev.Line)
		} else if r.o.Verbose {
			con.Err(errT.Dim(ev.Member+" "+ev.Step+" │ ") + ev.Line)
		}
	case *protocol.SidecarExited:
		what := "exited " + strconv.Itoa(ev.Exit)
		if ev.RestartInMs > 0 {
			what += ", restarting in " + Human(time.Duration(ev.RestartInMs)*time.Millisecond)
		}
		con.Err(errT.Paint(ev.Name, errT.fg(devColour(ev.Name))) + errT.Dim(" │ ") + errT.Warn(what))
	}
}

// Finish implements Renderer.
func (r *devRenderer) Finish(outcome *protocol.JobOutcome, err error) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	con := r.o.Console
	for _, l := range r.held.settle(outcome) {
		con.Err(con.ErrTheme().Dim(l))
	}
	byUser := r.o.Interrupted != nil && r.o.Interrupted()
	switch {
	case err != nil && (byUser || errors.Is(err, context.Canceled)):
		con.Err(con.ErrTheme().Dim("jk dev: stopped"))
		return ExitInterrupted
	case err != nil:
		con.Err(con.ErrTheme().Bad("jk dev: ") + err.Error())
		return errorExit(err)
	case outcome == nil:
		return ExitSoftware
	case outcome.Status == protocol.JobCancelled:
		con.Err(con.ErrTheme().Dim("jk dev: stopped; every process the session started is gone"))
		return ExitInterrupted
	case outcome.Status == protocol.JobSucceeded:
		return ExitOK
	}
	if outcome.ExitCode != 0 {
		return int(outcome.ExitCode)
	}
	return ExitFailure
}
