package tui

import (
	"bytes"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/internal/term"
	"jumpkick.build/jk/protocol"
)

// jk dev's renderer lets the same facts through as every human one: operational notes and info
// diagnostics only under -v, a registry's trouble when the session failed. -O jsonl has them all.
func TestDevFollowsTheHumanGate(t *testing.T) {
	show := func(d output.Decision, verbose bool, outcome *protocol.JobOutcome) string {
		var out bytes.Buffer
		o := Options{Verb: protocol.VerbDev, Decision: d, Verbose: verbose, NoTicker: true}
		if d.Machine {
			o.Printer = output.NewPrinter(&out)
		} else {
			o.Console = NewConsole(&out, &out, Theme{}, Theme{})
		}
		r := NewRenderer(o)
		seq := int64(0)
		for _, f := range audienceFacts {
			r.Event(ev(7, &seq, f.event))
		}
		r.Finish(outcome, nil)
		return term.StripANSI(out.String())
	}
	stopped := &protocol.JobOutcome{Job: 7, Status: protocol.JobCancelled, ExitCode: 130}
	detached := &protocol.JobOutcome{Job: 7, Status: protocol.JobSucceeded}
	for _, c := range []struct {
		name    string
		d       output.Decision
		verbose bool
		outcome *protocol.JobOutcome
		hidden  []string
	}{
		{"a person", output.Decision{}, false, detached, []string{"info", "job-level info", "note", "network note"}},
		{"a person, the session cut short", output.Decision{}, false, stopped, []string{"info", "job-level info", "note"}},
		{"verbose", output.Decision{}, true, detached, nil},
		{"an agent", output.Decision{Machine: true}, false, detached, nil},
	} {
		got := show(c.d, c.verbose, c.outcome)
		for _, f := range audienceFacts {
			want := true
			for _, h := range c.hidden {
				want = want && h != f.name
			}
			if strings.Contains(got, f.text) != want {
				t.Errorf("%s: %s shown is %v, want %v:\n%s", c.name, f.name, !want, want, got)
			}
		}
	}
}
