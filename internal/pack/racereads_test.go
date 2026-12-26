package pack

import (
	"context"
	"testing"
	"time"

	"jumpkick.build/jk/internal/action"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// onTest is a sink that calls do at the first test result it is given: once the run has ended,
// while its reports are read.
type onTest struct {
	*ws
	do func()
}

func (s *onTest) Event(e protocol.JobEvent) {
	s.ws.Event(e)
	if _, ok := e.(*protocol.TestCase); ok && s.do != nil {
		do := s.do
		s.do = nil
		do()
	}
}

func (w *ws) runTo(ctx context.Context, p *Plan, sink EventSink, env map[string]string) *sched.Result {
	w.t.Helper()
	lookup := func(k string) (string, bool) { v, ok := env[k]; return v, ok }
	r, err := w.m.Run(action.Uploading(ctx, w.uploads), w.s, "job", p, RunOptions{Sink: sink, LookupEnv: lookup}, nil, sched.KeepGoing)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// TestCancelledAfterItsRunIsNotStored: a job cancelled once a worker's run has succeeded, before
// what the run read was keyed, stores nothing: under the planned key the result would answer for
// other values of what it read.
func TestCancelledAfterItsRunIsNotStored(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_READS=env:TOY_READ"))
	lib := w.member("lib", "toy", `{"tests":"pass C/a"}`, map[string]string{"src/a.txt": "x\n"})
	plan := func() *Plan {
		p := w.plan(lib)
		pa := p.Graph.Node("lib:toy:test").Data.(*PlannedAction)
		pa.Tests = nil // a check: a test action's newest run answers alone, and says it was cancelled
		// Packed, so no loose file's copy looks at the context while it is stored.
		pa.Outputs[0].Store = protocol.StorePacked
		return p
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stop := func() {
		cancel()
		time.Sleep(100 * time.Millisecond) // the scheduler hands it on to the action's own context
	}
	w.runTo(ctx, plan(), &onTest{ws: w, do: stop}, map[string]string{"TOY_READ": "a"})
	r := w.runWith(plan(), map[string]string{"TOY_READ": "b"})
	if got := statuses(r)["lib:toy:test"]; got != "succeeded" {
		t.Errorf("after a cancelled run, with what it read changed: %s, want it to run", got)
	}
	if got := statuses(w.runWith(plan(), map[string]string{"TOY_READ": "b"}))["lib:toy:test"]; got != "cache-hit" {
		t.Errorf("the run that ended: %s the next time, want a cache hit", got)
	}
}

// TestTreeMovedDuringTheRunIsNotStored: a tree input edited while the action runs may have shown
// the run the edit, so its result is not kept under the key of the tree as it was before.
func TestTreeMovedDuringTheRunIsNotStored(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"tests":"pass C/a"}`, map[string]string{"src/a.txt": "x\n", "data/golden.txt": "one\n"})
	plan := func() *Plan {
		p := w.plan(lib)
		pa := p.Graph.Node("lib:toy:test").Data.(*PlannedAction)
		pa.Inputs = append(pa.Inputs, protocol.Input{Role: "tree", Path: "data", Tree: true})
		return p
	}
	status := func(sink EventSink) string {
		t.Helper()
		r := w.runTo(context.Background(), plan(), sink, nil)
		if !r.Success {
			t.Fatal(statuses(r))
		}
		return statuses(r)["lib:toy:test"]
	}
	status(&onTest{ws: w, do: func() { w.write("lib", "data/golden.txt", "two\n") }})
	if codes := w.diagnosticCodes(); len(codes) != 1 || codes[0] != CodeTestNotCached {
		t.Errorf("diagnostics %v, want one %s", codes, CodeTestNotCached)
	}
	w.write("lib", "data/golden.txt", "one\n")
	if got := status(w); got != "succeeded" {
		t.Errorf("the tree back as it was: %s, want the tests to run", got)
	}
	if got := status(w); got != "cache-hit" {
		t.Errorf("a run whose tree held still: %s the next time, want a cache hit", got)
	}
}
