package pack

import (
	"context"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/sched"
)

// An input edited after the action's key was computed (while it waited for a slot or ran) must
// not have its outputs stored under the old key: reverting the edit would restore the edited
// file's outputs (review C5).
func TestInputEditedDuringRunIsNotStoredUnderTheOldKey(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn v1\n"})
	p := w.plan(lib)
	x := w.m.Executor(p, RunOptions{Sink: w})
	edit := sched.RunnerFunc(func(ctx context.Context, n *sched.Node, step *sched.Step) error {
		w.write("lib", "src/a.txt", "pub fn v2\n") // the agent saves while the compile is queued
		return x.Run(ctx, n, step)
	})
	r, err := w.s.Run(context.Background(), sched.Job{ID: "j1", Graph: p.Graph, Runner: edit, Cache: x, Mode: sched.KeepGoing})
	if err != nil || !r.Success {
		t.Fatalf("run: %v %+v", err, r)
	}
	if got := w.out("lib", "api.txt"); !strings.Contains(got, "v2") {
		t.Fatalf("the run compiled %q, want v2", got)
	}
	w.executed()

	// Back to v1: the v1 key must not answer with v2's outputs.
	w.write("lib", "src/a.txt", "pub fn v1\n")
	r = w.run(context.Background(), w.plan(lib))
	if !r.Success {
		t.Fatalf("second run: %+v", r.Nodes)
	}
	if got := w.out("lib", "api.txt"); !strings.Contains(got, "v1") {
		t.Fatalf("reverting to v1 restored %q: v2's outputs were stored under v1's key", got)
	}
	if s := statuses(r)["lib:toy:compile"]; s != "succeeded" {
		t.Fatalf("lib compile %s on the reverted input, want a run", s)
	}
}
