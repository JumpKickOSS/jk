package sched

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recorder is a sink that keeps every event and fails the test if two arrive at once.
type recorder struct {
	t      *testing.T
	mu     sync.Mutex
	inside atomic.Bool
	events []Event
	seen   chan Event
}

func newRecorder(t *testing.T) *recorder { return &recorder{t: t, seen: make(chan Event, 1024)} }

func (r *recorder) Event(e Event) {
	if !r.inside.CompareAndSwap(false, true) {
		r.t.Error("two events of one job were delivered at once")
	}
	defer r.inside.Store(false)
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
	select {
	case r.seen <- e:
	default:
	}
}

// lines renders events as "kind node" strings, job events as the kind alone.
func (r *recorder) lines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if e.Node == nil {
			out = append(out, e.Kind.String())
			continue
		}
		out = append(out, e.Kind.String()+" "+e.Node.ID)
	}
	return out
}

func (r *recorder) of(kind EventKind) []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Event
	for _, e := range r.events {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// await waits for the first kind event on node, whether it already arrived or not.
func (r *recorder) await(kind EventKind, id string) Event { r.t.Helper(); return r.awaitN(kind, id, 1) }

// awaitN waits for the nth kind event on node.
func (r *recorder) awaitN(kind EventKind, id string, n int) Event {
	r.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		r.mu.Lock()
		seen := 0
		for _, e := range r.events {
			if e.Kind == kind && e.Node != nil && e.Node.ID == id {
				if seen++; seen == n {
					r.mu.Unlock()
					return e
				}
			}
		}
		r.mu.Unlock()
		select {
		case <-r.seen:
		case <-deadline:
			r.t.Fatalf("no %s %s (#%d); saw %q", kind, id, n, r.lines())
			return Event{}
		}
	}
}

// startedOrder is the order the job started nodes in.
func (r *recorder) startedOrder() []string {
	var out []string
	for _, e := range r.of(Started) {
		out = append(out, e.Node.ID)
	}
	return out
}

// eventually waits until cond holds.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// gates is a runner whose nodes run until the test releases them, or fail when told to.
type gates struct {
	mu       sync.Mutex
	release  map[string]chan error
	running  atomic.Int32
	peak     atomic.Int32
	started  []string
	deafTo   map[string]bool // ignore cancellation
	instant  bool            // nodes finish at once unless gated
	delay    time.Duration   // how long an instant node takes
	failures map[string]error
}

func newGates() *gates {
	return &gates{release: map[string]chan error{}, deafTo: map[string]bool{}, failures: map[string]error{}}
}

func (g *gates) ch(id string) chan error {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.release[id]
	if !ok {
		c = make(chan error, 1)
		g.release[id] = c
	}
	return c
}

func (g *gates) finish(id string, err error) { g.ch(id) <- err }

func (g *gates) Run(ctx context.Context, n *Node, _ *Step) error {
	g.mu.Lock()
	g.started = append(g.started, n.ID)
	fail := g.failures[n.ID]
	instant := g.instant
	delay := g.delay
	deaf := g.deafTo[n.ID]
	g.mu.Unlock()
	cur := g.running.Add(1)
	defer g.running.Add(-1)
	for {
		p := g.peak.Load()
		if cur <= p || g.peak.CompareAndSwap(p, cur) {
			break
		}
	}
	if instant {
		time.Sleep(delay)
		return fail
	}
	if deaf {
		return <-g.ch(n.ID)
	}
	select {
	case err := <-g.ch(n.ID):
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gates) order() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.started)
}

func mustGraph(t *testing.T, nodes ...*Node) *Graph {
	t.Helper()
	g, err := NewGraph(nodes...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func runAsync(s *Scheduler, ctx context.Context, job Job) <-chan *Result {
	out := make(chan *Result, 1)
	go func() {
		r, err := s.Run(ctx, job)
		if err != nil {
			panic(err)
		}
		out <- r
	}()
	return out
}

func wait(t *testing.T, c <-chan *Result) *Result {
	t.Helper()
	select {
	case r := <-c:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("job did not finish")
		return nil
	}
}

func statuses(r *Result) map[string]string {
	out := map[string]string{}
	for id, n := range r.Nodes {
		out[id] = n.Status.String()
	}
	return out
}

func eqMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// One slot runs strictly serially in dependency order, and the event stream is the same every time.
func TestOneSlotRunsSeriallyAndDeterministically(t *testing.T) {
	var first []string
	for round := 0; round < 5; round++ {
		g := mustGraph(t, node("app", "lib", "util"), node("lib", "util"), node("util"), node("docs"))
		s := New(Config{Slots: 1, Clock: newFakeClock()})
		rec := newRecorder(t)
		run := newGates()
		run.instant = true
		r, err := s.Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec})
		if err != nil || !r.Success {
			t.Fatalf("result %+v err %v", r, err)
		}
		got := rec.lines()
		want := []string{
			"job-started",
			"queued util", "queued docs",
			"started util", "held docs", "finished util",
			"queued lib", "started lib", "finished lib",
			"queued app", "started app", "finished app",
			"started docs", "finished docs",
			"job-finished",
		}
		if !slices.Equal(got, want) {
			t.Fatalf("round %d events:\n%s\nwant:\n%s", round, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if round == 0 {
			first = got
		} else if !slices.Equal(got, first) {
			t.Fatal("a second run emitted another order")
		}
		for i, e := range rec.events {
			if e.Seq != uint64(i+1) || e.Job != "j" {
				t.Fatalf("event %d: seq %d job %q", i, e.Seq, e.Job)
			}
		}
	}
}

func TestParallelismIsBoundedBySlotsAndByTheJob(t *testing.T) {
	tests := []struct {
		name     string
		slots    int
		jobLimit int
		want     int32
	}{
		{"two slots", 2, 0, 2},
		{"job limit below the slots", 8, 3, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var nodes []*Node
			for i := 0; i < 12; i++ {
				nodes = append(nodes, node(fmt.Sprintf("n%02d", i)))
			}
			nodes = append(nodes, node("last", "n00", "n11"))
			run := newGates()
			run.instant, run.delay = true, 2*time.Millisecond
			s := New(Config{Slots: tt.slots})
			rec := newRecorder(t)
			r, _ := s.Run(context.Background(), Job{ID: "j", Graph: mustGraph(t, nodes...), Runner: run, Sink: rec, MaxParallel: tt.jobLimit})
			if !r.Success {
				t.Fatalf("%+v", r)
			}
			if p := run.peak.Load(); p > tt.want || p < 2 {
				t.Fatalf("peak %d, want at most %d", p, tt.want)
			}
			order := rec.startedOrder()
			if order[len(order)-1] != "last" {
				t.Fatalf("order %q", order)
			}
		})
	}
}

// First-ready: a node starts the moment its own dependencies are done, not when its level is.
func TestADependentStartsWhenItsOwnDependenciesAreDoneNotItsLevel(t *testing.T) {
	g := mustGraph(t, node("slow"), node("fast"), node("after-fast", "fast"))
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 4}), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec})
	rec.await(Started, "slow")
	rec.await(Started, "fast")
	run.finish("fast", nil)
	rec.await(Started, "after-fast")
	run.finish("after-fast", nil)
	run.finish("slow", nil)
	if r := wait(t, res); !r.Success {
		t.Fatalf("%+v", r)
	}
}

// Admission prefers the longest remaining weighted chain over declaration order.
func TestAdmissionPrefersTheLongestRemainingChain(t *testing.T) {
	g := mustGraph(t,
		weighted("leaf-a", 1), weighted("leaf-b", 1),
		weighted("io", 2), weighted("engine", 5, "io"), weighted("cli", 4, "engine"),
	)
	run := newGates()
	run.instant = true
	s := New(Config{Slots: 1})
	if r, _ := s.Run(context.Background(), Job{ID: "j", Graph: g, Runner: run}); !r.Success {
		t.Fatal(r)
	}
	if got := run.order(); !slices.Equal(got, []string{"io", "engine", "cli", "leaf-a", "leaf-b"}) {
		t.Fatalf("order %q", got)
	}
}

// At the job's limit, the slot a finished node frees goes to the head of the tallest remaining
// chain, ahead of leaves that were waiting before it was ready.
func TestTheSlotAFinishedNodeFreesGoesToTheTallestChain(t *testing.T) {
	g := mustGraph(t,
		weighted("x", 1), weighted("spine", 10, "x"),
		weighted("leaf1", 1), weighted("leaf2", 1), weighted("leaf3", 1),
	)
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 8}), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, MaxParallel: 2})
	rec.await(Started, "x")
	rec.await(Started, "leaf1")
	held := rec.await(Held, "leaf2")
	if held.Hold.Reason != HoldSlots || held.Hold.Detail != "job limit (2/2 running)" {
		t.Fatalf("leaf2 hold %+v", held.Hold)
	}
	run.finish("x", nil)
	rec.await(Started, "spine")
	if len(rec.of(Started)) != 3 {
		t.Fatalf("started %q", rec.lines())
	}
	for _, id := range []string{"spine", "leaf1", "leaf2", "leaf3"} {
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(r)
	}
	if started := rec.startedOrder(); !slices.Equal(started[:3], []string{"x", "leaf1", "spine"}) {
		t.Fatalf("started %q", rec.startedOrder())
	}
}

func TestFailFastStopsTheJobAndRecordsWhatTheFailureStopped(t *testing.T) {
	g := mustGraph(t, node("bad"), node("sibling"), node("later", "bad"), node("queued"))
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 2}), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec})
	rec.await(Started, "bad")
	rec.await(Started, "sibling")
	boom := errors.New("compile error")
	run.finish("bad", boom)
	r := wait(t, res)
	want := map[string]string{"bad": "failed", "sibling": "cancelled", "later": "skipped", "queued": "skipped"}
	if !eqMap(statuses(r), want) {
		t.Fatalf("statuses %v", statuses(r))
	}
	if r.Success || r.Cancelled || !slices.Equal(r.Failed, []string{"bad"}) {
		t.Fatalf("result %+v", r)
	}
	if !errors.Is(r.Nodes["bad"].Err, boom) || r.Nodes["later"].Cause != "stopped after bad failed" {
		t.Fatalf("nodes %+v", r.Nodes)
	}
	if !errors.Is(r.Nodes["sibling"].Err, context.Canceled) || r.Nodes["sibling"].Cause != "stopped after bad failed" {
		t.Fatalf("sibling %+v", r.Nodes["sibling"])
	}
	if slices.Contains(run.order(), "queued") || slices.Contains(run.order(), "later") {
		t.Fatalf("ran %q after the failure", run.order())
	}
	if last := rec.lines(); last[len(last)-1] != "job-finished" {
		t.Fatalf("events after the end: %q", last)
	}
}

func TestKeepGoingFinishesEveryIndependentNode(t *testing.T) {
	g := mustGraph(t, node("a"), node("bad"), node("c"), node("d", "bad"), node("e", "d"), node("f", "a"))
	run := newGates()
	run.instant = true
	run.failures["bad"] = errors.New("red test")
	rec := newRecorder(t)
	r, _ := New(Config{Slots: 1}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, Mode: KeepGoing})
	want := map[string]string{"a": "succeeded", "bad": "failed", "c": "succeeded", "d": "skipped", "e": "skipped", "f": "succeeded"}
	if !eqMap(statuses(r), want) {
		t.Fatalf("statuses %v", statuses(r))
	}
	if r.Success || r.Nodes["e"].Cause != "dependency bad failed" {
		t.Fatalf("result %+v", r)
	}
	skips := rec.of(Skipped)
	if len(skips) != 2 || skips[0].Node.ID != "d" || skips[1].Node.ID != "e" {
		t.Fatalf("skips %+v", skips)
	}
}

func TestCancelStopsRunningNodesSkipsTheRestAndEmitsNothingAfter(t *testing.T) {
	g := mustGraph(t, node("a"), node("b", "a"), node("c"))
	run := newGates()
	rec := newRecorder(t)
	ctx, cancel := context.WithCancel(context.Background())
	res := runAsync(New(Config{Slots: 1}), ctx, Job{ID: "j", Graph: g, Runner: run, Sink: rec})
	rec.await(Started, "a")
	cancel()
	r := wait(t, res)
	want := map[string]string{"a": "cancelled", "b": "skipped", "c": "skipped"}
	if !eqMap(statuses(r), want) || !r.Cancelled || r.Success {
		t.Fatalf("result %+v %v", r, statuses(r))
	}
	n := len(rec.lines())
	time.Sleep(10 * time.Millisecond)
	if len(rec.lines()) != n {
		t.Fatal("an event arrived after Run returned")
	}
}

// A runner that ignores its cancel delays the job by the drain window and no more.
func TestARunnerThatIgnoresTheCancelIsAbandonedAfterTheDrain(t *testing.T) {
	g := mustGraph(t, node("deaf"), node("bad"))
	run := newGates()
	run.deafTo["deaf"] = true
	rec := newRecorder(t)
	s := New(Config{Slots: 2})
	res := runAsync(s, context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, DrainTimeout: 50 * time.Millisecond})
	rec.await(Started, "deaf")
	rec.await(Started, "bad")
	run.finish("bad", errors.New("x"))
	r := wait(t, res)
	if st := r.Nodes["deaf"]; st.Status != CancelledStatus || !errors.Is(st.Err, ErrAbandoned) {
		t.Fatalf("deaf %+v", st)
	}
	if u := s.Usage(); u.SlotsUsed != 0 {
		t.Fatalf("an abandoned node still holds %d slots", u.SlotsUsed)
	}
	run.finish("deaf", nil) // its late answer is dropped
}

func TestACacheHitShortCircuitsTheNode(t *testing.T) {
	g := mustGraph(t, node("cached"), node("dependent", "cached"), node("broken-cache"))
	run := newGates()
	run.instant = true
	cache := CacheFunc(func(_ context.Context, n *Node) (bool, error) {
		switch n.ID {
		case "cached":
			return true, nil
		case "broken-cache":
			return true, errors.New("remote cache unreachable") // an error is a miss
		}
		return false, nil
	})
	rec := newRecorder(t)
	r, _ := New(Config{Slots: 2}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, Cache: cache})
	want := map[string]string{"cached": "cache-hit", "dependent": "succeeded", "broken-cache": "succeeded"}
	if !eqMap(statuses(r), want) || !r.Success {
		t.Fatalf("statuses %v", statuses(r))
	}
	if slices.Contains(run.order(), "cached") {
		t.Fatal("a cache hit ran")
	}
	if hits := rec.of(CacheHit); len(hits) != 1 || hits[0].Node.ID != "cached" {
		t.Fatalf("hits %+v", hits)
	}
}

func TestARunnerThatFindsItsOutputsCurrentEndsAsACacheHit(t *testing.T) {
	g := mustGraph(t, node("up-to-date"))
	runner := RunnerFunc(func(_ context.Context, _ *Node, s *Step) error {
		s.Progress(1, 2)
		s.Cached()
		return nil
	})
	rec := newRecorder(t)
	r, _ := New(Config{Slots: 1}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: runner, Sink: rec})
	if r.Nodes["up-to-date"].Status != CachedHit {
		t.Fatal(statuses(r))
	}
	if got := rec.lines(); !slices.Equal(got, []string{"job-started", "queued up-to-date", "started up-to-date", "progress up-to-date", "cache-hit up-to-date", "job-finished"}) {
		t.Fatalf("events %q", got)
	}
}

// A step that takes over a run made ahead of the schedule ends as that run ended, with its wall as
// the step's elapsed time; a failed one fails the job as a run of its own would.
func TestAStepThatRanAheadReportsTheRunsOwnWall(t *testing.T) {
	for _, fail := range []bool{false, true} {
		g := mustGraph(t, node("compile"))
		runner := RunnerFunc(func(_ context.Context, _ *Node, s *Step) error {
			s.RanFor(7 * time.Second)
			if fail {
				return errors.New("compile errors")
			}
			return nil
		})
		rec := newRecorder(t)
		r, _ := New(Config{Slots: 1}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: runner, Sink: rec})
		want, kind := Succeeded, Finished
		if fail {
			want, kind = FailedStatus, Failed
		}
		n := r.Nodes["compile"]
		if n.Status != want || n.Elapsed != 7*time.Second {
			t.Fatalf("fail=%v: %v %v", fail, n.Status, n.Elapsed)
		}
		if ev := rec.of(kind); len(ev) != 1 || ev[0].Elapsed != 7*time.Second {
			t.Fatalf("fail=%v: events %+v", fail, ev)
		}
	}
}

func TestAPanickingRunnerFailsItsNode(t *testing.T) {
	g := mustGraph(t, node("p"))
	runner := RunnerFunc(func(context.Context, *Node, *Step) error { panic("boom") })
	r, _ := New(Config{Slots: 1}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: runner})
	if st := r.Nodes["p"]; st.Status != FailedStatus || !strings.Contains(st.Err.Error(), "p panicked: boom") {
		t.Fatalf("%+v", st)
	}
}

func TestAReadyNodeSaysWhyItWaits(t *testing.T) {
	const gib = 1 << 30
	tests := []struct {
		name   string
		cfg    Config
		first  *Node
		second *Node
		reason HoldReason
		detail string
	}{
		{name: "memory", cfg: Config{Slots: 4, Memory: 2 * gib},
			first: &Node{ID: "first", Needs: Needs{Memory: 3 * gib / 2}}, second: &Node{ID: "second", Needs: Needs{Memory: gib}},
			reason: HoldMemory, detail: "needs 1.0 GiB (512 MiB free of 2.0 GiB)"},
		{name: "slots", cfg: Config{Slots: 2},
			first: &Node{ID: "first", Needs: Needs{Slots: 2}}, second: &Node{ID: "second"},
			reason: HoldSlots, detail: "2/2 slots in use"},
		{name: "lock", cfg: Config{Slots: 4},
			first: &Node{ID: "first", Needs: Needs{Locks: []string{"tree:/src"}}}, second: &Node{ID: "second", Needs: Needs{Locks: []string{"tree:/src"}}},
			reason: HoldLock, detail: "tree:/src held by j/first"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.first.Weight = 2 // admitted first
			g := mustGraph(t, tt.first, tt.second)
			run := newGates()
			rec := newRecorder(t)
			res := runAsync(New(tt.cfg), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec})
			rec.await(Started, "first")
			h := rec.await(Held, "second")
			if h.Hold.Reason != tt.reason || h.Hold.Detail != tt.detail {
				t.Fatalf("hold %+v", h.Hold)
			}
			run.finish("first", nil)
			if st := rec.await(Started, "second"); st.Waited < 0 {
				t.Fatal(st)
			}
			run.finish("second", nil)
			wait(t, res)
		})
	}
}

func TestARunningNodeReportsItsOwnWaits(t *testing.T) {
	g := mustGraph(t, node("leasing"))
	proceed := make(chan struct{})
	runner := RunnerFunc(func(_ context.Context, _ *Node, s *Step) error {
		s.Hold(Hold{Reason: HoldMemory, Detail: "needs 2.0 GiB (1.0 GiB free)"})
		<-proceed
		s.Hold(Hold{})
		return nil
	})
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 1}), context.Background(), Job{ID: "j", Graph: g, Runner: runner, Sink: rec})
	if h := rec.await(Held, "leasing"); h.Hold.Reason != HoldMemory {
		t.Fatal(h)
	}
	close(proceed)
	if h := rec.awaitN(Held, "leasing", 2); h.Hold != (Hold{}) {
		t.Fatal(h)
	}
	wait(t, res)
}

// Two jobs on one budget take turns: the second job starts long before the first is done.
func TestTwoJobsShareTheBudgetFairly(t *testing.T) {
	s := New(Config{Slots: 2})
	mk := func(prefix string) *Graph {
		var ns []*Node
		for i := 0; i < 6; i++ {
			ns = append(ns, node(fmt.Sprintf("%s%d", prefix, i)))
		}
		return mustGraph(t, ns...)
	}
	runA, runB := newGates(), newGates()
	recA, recB := newRecorder(t), newRecorder(t)
	resA := runAsync(s, context.Background(), Job{ID: "a", Graph: mk("a"), Runner: runA, Sink: recA})
	recA.await(Started, "a0")
	recA.await(Started, "a1")
	resB := runAsync(s, context.Background(), Job{ID: "b", Graph: mk("b"), Runner: runB, Sink: recB})
	recB.await(Held, "b0")
	// Each slot that frees goes to the job holding fewer: b, until the two hold one each.
	runA.finish("a0", nil)
	recB.await(Started, "b0")
	runA.finish("a1", nil)
	recA.await(Started, "a2")
	eventually(t, "one node of each job running", func() bool { return runB.running.Load() == 1 && runA.running.Load() == 1 })
	if len(recA.of(Started)) != 3 || len(recB.of(Started)) != 1 {
		t.Fatalf("a started %d, b started %d", len(recA.of(Started)), len(recB.of(Started)))
	}
	for i := 0; i < 6; i++ {
		runB.finish(fmt.Sprintf("b%d", i), nil)
		if i >= 2 {
			runA.finish(fmt.Sprintf("a%d", i), nil)
		}
	}
	if !wait(t, resA).Success || !wait(t, resB).Success {
		t.Fatal("a job failed")
	}
	if u := s.Usage(); u.SlotsUsed != 0 || u.Jobs != 0 || u.Waiting != 0 {
		t.Fatalf("usage after both %+v", u)
	}
}

// A large node passed over again and again for smaller ones reserves what it needs; without the
// reservation it runs only once the small ones run out.
func TestALargeNodePassedOverReservesItsMemory(t *testing.T) {
	const gib = 1 << 30
	tests := []struct {
		name        string
		starveAfter int
		beforeLast  bool
	}{
		{name: "reserved after two passes", starveAfter: 2, beforeLast: true},
		{name: "never reserved", starveAfter: -1, beforeLast: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			nodes := []*Node{
				{ID: "holder", Weight: 20, Needs: Needs{Memory: gib}},
				{ID: "big", Weight: 10, Needs: Needs{Memory: 4 * gib}},
			}
			for i := 0; i < 12; i++ {
				nodes = append(nodes, &Node{ID: fmt.Sprintf("small%02d", i), Weight: 1, Needs: Needs{Memory: gib}})
			}
			run := newGates()
			run.instant, run.delay = true, 3*time.Millisecond
			s := New(Config{Slots: 16, Memory: 4 * gib, StarveAfter: tt.starveAfter})
			rec := newRecorder(t)
			r, _ := s.Run(context.Background(), Job{ID: "j", Graph: mustGraph(t, nodes...), Runner: run, Sink: rec})
			if !r.Success {
				t.Fatal(statuses(r))
			}
			order := rec.startedOrder()
			at := slices.Index(order, "big")
			if (at < len(order)-1) != tt.beforeLast {
				t.Fatalf("big at %d of %d: %q", at, len(order), order)
			}
		})
	}
}

func TestRunRefusesAJobItCannotStart(t *testing.T) {
	s := New(Config{})
	if _, err := s.Run(context.Background(), Job{}); err == nil {
		t.Error("no graph")
	}
	if _, err := s.Run(context.Background(), Job{Graph: mustGraph(t, node("a"))}); err == nil {
		t.Error("no runner")
	}
}

func TestAnEmptyGraphSucceeds(t *testing.T) {
	r, err := New(Config{}).Run(context.Background(), Job{ID: "e", Graph: mustGraph(t), Runner: newGates()})
	if err != nil || !r.Success {
		t.Fatal(r, err)
	}
}
