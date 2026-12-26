package pack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/bundle"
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

// TestRestoreCounts: a restore that lasts says how many files are in, out of what its index names:
// never more than the total, never backwards, all of them only once the marker is in place, and
// nothing at all for a restore shorter than the interval or for a tree that is current. The step's
// wall is known.
func TestRestoreCounts(t *testing.T) {
	r := newMarkedRig(t)
	const files = 3 * bundle.MaxFiles
	write := func(_ context.Context, c *CoreRun) error {
		nm := c.outs["modules"].Path
		if err := os.MkdirAll(nm, 0o755); err != nil {
			return err
		}
		for i := range files {
			if err := os.WriteFile(filepath.Join(nm, fmt.Sprintf("f%04d.js", i)), fmt.Appendf(nil, "%d", i), 0o644); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(nm, ".package-lock.json"), []byte("{}"), 0o644)
	}
	was := progressEvery
	defer func() { progressEvery = was }()
	run := func(checkout string) (said []*protocol.StepProgress, pa *PlannedAction, x *Executor) {
		t.Helper()
		pa = r.install(r.checkout(checkout), nil)
		pa.Core = write
		marker := filepath.Join(pa.Dir, "node_modules", ".package-lock.json")
		var mu sync.Mutex
		x = r.m.Executor(&Plan{}, RunOptions{Sink: EventSinkFunc(func(e protocol.JobEvent) {
			if p, ok := e.(*protocol.StepProgress); ok {
				mu.Lock()
				defer mu.Unlock()
				said = append(said, p)
				if there := exists(marker); there != (p.Done == p.Total) {
					t.Errorf("%d of %d said with the marker there: %v", p.Done, p.Total, there)
				}
			}
		})})
		n := &sched.Node{ID: pa.ID, Data: pa}
		hit, err := x.Check(t.Context(), n)
		if err == nil && !hit {
			err = x.Run(t.Context(), n, nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		return said, pa, x
	}
	progressEvery = 0
	if said, _, _ := run("one"); len(said) != 0 {
		t.Errorf("an install that ran counted %d times", len(said))
	}
	said, pa, x := run("two")
	if len(said) < 2 || said[len(said)-1].Done != files+1 {
		t.Fatalf("%d counts, want several, the last of %d files", len(said), files+1)
	}
	for i, p := range said {
		if p.Total != files+1 || p.Done > p.Total || (i > 0 && p.Done < said[i-1].Done) {
			t.Errorf("count %d: %d of %d", i, p.Done, p.Total)
		}
	}
	if took, ok := x.Restored(pa.ID); !ok || took <= 0 || took.Milliseconds() < x.Phases(pa.ID)[0].DurationMs {
		t.Errorf("the restored step took %v (%v), its phases %+v", took, ok, x.Phases(pa.ID))
	}
	said, pa, x = run("two")
	if _, ok := x.Restored(pa.ID); ok || len(said) != 0 {
		t.Errorf("a current tree: restored %v, counted %d times", ok, len(said))
	}
	progressEvery = time.Hour
	if said, _, _ := run("three"); len(said) != 0 {
		t.Errorf("a short restore counted %d times", len(said))
	}
}

// TestMarkerHitOpensNothing: a tree whose marker is current is judged by the marker alone. Its
// index and bundles are spoiled in the store, sizes kept: reading any of them would refuse it.
func TestMarkerHitOpensNothing(t *testing.T) {
	r := newMarkedRig(t)
	ran := 0
	pa := r.install(r.checkout("one"), nil)
	pa.Core = func(_ context.Context, c *CoreRun) error {
		ran++
		nm := c.outs["modules"].Path
		if err := os.MkdirAll(nm, 0o755); err != nil {
			return err
		}
		return errors.Join(os.WriteFile(filepath.Join(nm, "a.js"), []byte("one"), 0o644),
			os.WriteFile(filepath.Join(nm, ".package-lock.json"), []byte("{}"), 0o644))
	}
	if got := r.build(t.Context(), pa); got.err != nil || got.hit {
		t.Fatalf("%+v", got)
	}
	spoiled := 0
	if err := r.cas.Walk(func(b cas.Info) error {
		p := r.cas.Path(b.Digest)
		spoiled++
		return errors.Join(os.Chmod(p, 0o644), os.WriteFile(p, make([]byte, b.Size), 0o644))
	}); err != nil || spoiled < 2 {
		t.Fatalf("%d blobs spoiled: %v", spoiled, err)
	}
	if got := r.build(t.Context(), pa); got.err != nil || !got.hit || ran != 1 || len(got.phases) != 0 {
		t.Errorf("the current tree was not a hit: %+v, the tool ran %d times", got, ran)
	}
}
