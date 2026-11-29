package sched

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestProgressNeverGoesBackwardsAndCountsCacheHitsWhole(t *testing.T) {
	g := mustGraph(t,
		&Node{ID: "resolve", Stage: StageResolve, Weight: 1},
		&Node{ID: "compile", Stage: StageCompile, Weight: 4, Deps: []string{"resolve"}},
		&Node{ID: "test", Stage: StageTest, Weight: 5, Deps: []string{"compile"}},
	)
	p := NewProgress(g, nil)
	at := epoch
	ev := func(kind EventKind, id string, done, total int64) {
		at = at.Add(time.Second)
		p.Event(Event{Kind: kind, Node: g.Node(id), At: at, Done: done, Total: total})
	}
	steps := []struct {
		apply func()
		frac  float64
		phase Stage
	}{
		{func() {}, 0, StageResolve},
		{func() { ev(CacheHit, "resolve", 0, 0) }, 0.1, StageCompile},
		{func() { ev(Started, "compile", 0, 0); ev(Progressed, "compile", 1, 2) }, 0.3, StageCompile},
		{func() { ev(Progressed, "compile", 1, 4) }, 0.3, StageCompile}, // a lower report does not move it back
		{func() { ev(Finished, "compile", 0, 0) }, 0.5, StageTest},
		{func() { ev(Failed, "test", 0, 0) }, 1, ""},
	}
	for i, s := range steps {
		s.apply()
		if f := p.Fraction(); f < s.frac-1e-9 || f > s.frac+1e-9 {
			t.Fatalf("step %d: fraction %.3f, want %.3f", i, f, s.frac)
		}
		if ph := p.Phase(); ph != s.phase {
			t.Fatalf("step %d: phase %q, want %q", i, ph, s.phase)
		}
	}
}

func TestProgressFollowsARealJob(t *testing.T) {
	g := mustGraph(t, node("a"), node("b", "a"), node("c"))
	p := NewProgress(g, nil)
	var fracs []float64
	var mu sync.Mutex
	sink := Tee(p, SinkFunc(func(Event) {
		mu.Lock()
		fracs = append(fracs, p.Fraction())
		mu.Unlock()
	}))
	run := newGates()
	run.instant = true
	if r, _ := New(Config{Slots: 2}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: sink}); !r.Success {
		t.Fatal(r)
	}
	if !slices.IsSorted(fracs) || fracs[len(fracs)-1] != 1 {
		t.Fatalf("fractions %v", fracs)
	}
}

type fixedPrice map[string]time.Duration

func (f fixedPrice) Price(n *Node) (time.Duration, bool) {
	d, ok := f[n.ID]
	return d, ok
}

func TestRemainingIsTheLongerOfTheCriticalPathAndTheSpreadWork(t *testing.T) {
	g := mustGraph(t, node("a"), node("b", "a"), node("c"), node("d"))
	prices := fixedPrice{"a": 10 * time.Second, "b": 20 * time.Second, "c": 5 * time.Second, "d": 5 * time.Second}
	tests := []struct {
		name     string
		events   []Event
		parallel int
		now      time.Time
		want     time.Duration
	}{
		{name: "critical path dominates", parallel: 4, now: epoch, want: 30 * time.Second},
		{name: "one slot: the total", parallel: 1, now: epoch, want: 40 * time.Second},
		{name: "a running node is priced at what is left", parallel: 4, now: epoch.Add(4 * time.Second),
			events: []Event{{Kind: Started, Node: g.Node("a"), At: epoch}}, want: 26 * time.Second},
		{name: "past its price it keeps a quarter of its run", parallel: 4, now: epoch.Add(40 * time.Second),
			events: []Event{{Kind: Started, Node: g.Node("a"), At: epoch}}, want: 30 * time.Second},
		{name: "finished nodes cost nothing", parallel: 4, now: epoch,
			events: []Event{{Kind: Finished, Node: g.Node("a")}, {Kind: Finished, Node: g.Node("b")}}, want: 5 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewProgress(g, nil)
			for _, e := range tt.events {
				p.Event(e)
			}
			got, ok := p.Remaining(prices, tt.parallel, tt.now)
			if !ok || got != tt.want {
				t.Fatalf("remaining %v (%v), want %v", got, ok, tt.want)
			}
		})
	}
	if _, ok := NewProgress(g, nil).Remaining(fixedPrice{}, 1, epoch); ok {
		t.Error("a model that prices nothing gave an estimate")
	}
	if d, _ := NewProgress(g, nil).Remaining(WeightPrice{Unit: time.Second}, 1, epoch); d != 4*time.Second {
		t.Errorf("weight price %v", d)
	}
}

func TestGateDrainWaitsForJobsInFlightAndRefusesNewOnes(t *testing.T) {
	g := NewGate()
	_, leave, err := g.Enter(context.Background(), "build #1")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Enter(context.Background(), "build #1"); !errors.Is(err, ErrDuplicateJob) {
		t.Fatalf("duplicate: %v", err)
	}
	drained := make(chan error, 1)
	go func() { drained <- g.Drain(context.Background()) }()
	deadline := time.Now().Add(5 * time.Second)
	for !g.Draining() {
		if time.Now().After(deadline) {
			t.Fatal("never draining")
		}
		time.Sleep(time.Millisecond)
	}
	if _, _, err := g.Enter(context.Background(), "build #2"); !errors.Is(err, ErrDraining) {
		t.Fatalf("a new job during the drain: %v", err)
	}
	if got := g.InFlight(); !slices.Equal(got, []string{"build #1"}) {
		t.Fatalf("in flight %q", got)
	}
	select {
	case <-drained:
		t.Fatal("drained with a job in flight")
	case <-time.After(10 * time.Millisecond):
	}
	leave()
	leave() // twice is harmless
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
}

func TestGateForceCancelsJobsNow(t *testing.T) {
	g := NewGate()
	ctx, leave, _ := g.Enter(context.Background(), "a")
	defer leave()
	short, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := g.Drain(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain %v", err)
	}
	g.Force()
	<-ctx.Done()
	if !errors.Is(context.Cause(ctx), ErrForced) {
		t.Fatalf("cause %v", context.Cause(ctx))
	}
}

func TestGateStopDrainsThenForces(t *testing.T) {
	g := NewGate()
	ctx, leave, _ := g.Enter(context.Background(), "stubborn")
	go func() { <-ctx.Done(); leave() }()
	if !g.Stop(20 * time.Millisecond) {
		t.Fatal("a job that leaves on cancel was not gone after the force")
	}
	if !NewGate().Stop(time.Millisecond) {
		t.Fatal("an idle gate did not stop at once")
	}
}

func TestWatchNotesSilenceRepeatedlyAndNeverCancelsForIt(t *testing.T) {
	clock := newFakeClock()
	var mu sync.Mutex
	var notes []time.Duration
	last := epoch
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Watch(ctx, WatchConfig{
			Clock: clock, Start: epoch, StallAfter: 30 * time.Minute,
			LastActivity: func() time.Time { mu.Lock(); defer mu.Unlock(); return last },
			OnStall:      func(d time.Duration) { mu.Lock(); notes = append(notes, d); mu.Unlock() },
		})
		close(done)
	}()
	step := func(d time.Duration) { clock.BlockUntil(1); clock.Advance(d) }
	step(30 * time.Minute) // 30 min of silence
	step(30 * time.Minute) // 60
	clock.BlockUntil(1)
	mu.Lock()
	last = clock.Now() // the job speaks
	mu.Unlock()
	step(10 * time.Minute) // the old timer fires: no note, the silence restarted
	step(20 * time.Minute) // 30 since it spoke
	clock.BlockUntil(1)
	mu.Lock()
	got := slices.Clone(notes)
	mu.Unlock()
	want := []time.Duration{30 * time.Minute, 60 * time.Minute, 30 * time.Minute}
	if !slices.Equal(got, want) {
		t.Fatalf("notes %v, want %v", got, want)
	}
	cancel()
	<-done
}

func TestWatchFiresTheDeadlineOnce(t *testing.T) {
	clock := newFakeClock()
	fired := make(chan struct{}, 2)
	done := make(chan struct{})
	go func() {
		Watch(context.Background(), WatchConfig{Clock: clock, Start: epoch, Deadline: time.Hour, OnDeadline: func() { fired <- struct{}{} }})
		close(done)
	}()
	clock.BlockUntil(1)
	clock.Advance(59 * time.Minute)
	clock.BlockUntil(1)
	select {
	case <-fired:
		t.Fatal("fired early")
	default:
	}
	clock.Advance(time.Minute)
	<-done
	if len(fired) != 1 {
		t.Fatalf("fired %d times", len(fired))
	}
	Watch(context.Background(), WatchConfig{}) // nothing to watch: returns at once
}

func TestActivityKeepsTheLatestEvent(t *testing.T) {
	var a Activity
	a.Event(Event{At: epoch.Add(time.Minute)})
	a.Event(Event{At: epoch})
	if !a.Last().Equal(epoch.Add(time.Minute)) {
		t.Fatal(a.Last())
	}
}
