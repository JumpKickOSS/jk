package pack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// phaseRun is what one build of pa said of its parts: the labels as they came, what
// StepFinished would carry, and how it ended.
type phaseRun struct {
	labels []string // "<phase>: <text>"
	phases []protocol.StepPhase
	hit    bool
	err    error
}

func (p phaseRun) names() []string {
	var out []string
	for _, ph := range p.phases {
		out = append(out, ph.Phase)
	}
	return out
}

// build checks pa and, on a miss, runs it, as the scheduler does.
func (r *markedRig) build(ctx context.Context, pa *PlannedAction) phaseRun {
	r.t.Helper()
	var out phaseRun
	x := r.m.Executor(&Plan{}, RunOptions{Sink: EventSinkFunc(func(e protocol.JobEvent) {
		if l, ok := e.(*protocol.StepLabel); ok {
			out.labels = append(out.labels, l.Phase+": "+l.Text)
		}
	})})
	n := &sched.Node{ID: pa.ID, Data: pa}
	if out.hit, out.err = x.Check(ctx, n); out.err == nil && !out.hit {
		out.err = x.Run(ctx, n, nil)
	}
	out.phases = x.Phases(pa.ID)
	return out
}

// TestStepPhases: a step whose output is an installer's tree says whether its tool runs or jk is
// saving or restoring, and what each part took; a restore never says a tool ran; a tree that is
// current says nothing; a small one is not worth a label; and however many files, a part is one
// label.
func TestStepPhases(t *testing.T) {
	const files = saidFiles + 100
	r := newMarkedRig(t)
	write := func(n int) func(context.Context, *CoreRun) error {
		return func(_ context.Context, c *CoreRun) error {
			nm := c.outs["modules"].Path
			for i := range n {
				p := filepath.Join(nm, fmt.Sprintf("p%02d", i%50), fmt.Sprintf("f%d.js", i))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					return err
				}
				if err := os.WriteFile(p, fmt.Appendf(nil, "module.exports = %d\n", i), 0o644); err != nil {
					return err
				}
			}
			return os.WriteFile(filepath.Join(nm, ".package-lock.json"), []byte("{}"), 0o644)
		}
	}
	install := func(checkout, material string, core func(context.Context, *CoreRun) error) *PlannedAction {
		pa := r.install(r.checkout(checkout), func(a *protocol.Action) {
			a.Label = "npm ci --no-audit --no-fund"
			a.Key.Material = append(a.Key.Material, value("test", material))
		})
		pa.Core = core
		return pa
	}
	check := func(what string, got phaseRun, hit bool, labels, phases []string) {
		t.Helper()
		if got.hit != hit || !slices.Equal(got.labels, labels) || !slices.Equal(got.names(), phases) {
			t.Errorf("%s: hit %v, labels %q, phases %v (%v); want hit %v, labels %q, phases %v", what, got.hit, got.labels, got.phases, got.err, hit, labels, phases)
		}
	}
	ctx := context.Background()
	const running = "run: running npm ci"
	saving, restoring := fmt.Sprintf("save: saving %d files to cache", files+1), fmt.Sprintf("restore: restoring %d files from cache", files+1)

	first := install("one", "large", write(files))
	got := r.build(ctx, first)
	check("first", got, false, []string{running, saving}, []string{"run", "save"})
	if len(got.phases) == 2 && (got.phases[1].Files != files+1 || got.phases[1].Bytes == 0 || got.phases[0].Files != 0) {
		t.Errorf("counts %+v", got.phases)
	}
	check("current", r.build(ctx, first), true, nil, nil)
	second := install("two", "large", func(context.Context, *CoreRun) error { return errors.New("the tool ran on a hit") })
	check("restored", r.build(ctx, second), true, []string{restoring}, []string{"restore"})

	// The cache lost a blob: the tool runs, and no restore is claimed.
	var lost cas.Info
	if err := r.cas.Walk(func(b cas.Info) error {
		if b.Size > lost.Size {
			lost = b
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.cas.Path(lost.Digest)); err != nil {
		t.Fatal(err)
	}
	third := install("three", "large", write(files))
	check("after a lost blob", r.build(ctx, third), false, []string{running, saving}, []string{"run", "save"})

	check("small", r.build(ctx, install("four", "small", write(3))), false, []string{running}, []string{"run", "save"})
	check("small, restored", r.build(ctx, install("five", "small", write(3))), true, nil, []string{"restore"})

	failed := r.build(ctx, install("six", "failed", func(context.Context, *CoreRun) error { return errors.New("exit 1") }))
	check("failed", failed, false, []string{running}, []string{"run"})
	cancelled, cancel := context.WithCancel(ctx)
	stopped := r.build(cancelled, install("seven", "cancelled", func(ctx context.Context, _ *CoreRun) error { cancel(); return ctx.Err() }))
	check("cancelled", stopped, false, []string{running}, []string{"run"})
	if failed.err == nil || stopped.err == nil {
		t.Errorf("errors %v, %v", failed.err, stopped.err)
	}
}
