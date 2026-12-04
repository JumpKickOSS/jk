package sched

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

// runOrder runs g on one slot with instant nodes and returns the order they ran in.
func runOrder(t *testing.T, g *Graph, price PriceModel) []string {
	t.Helper()
	run := newGates()
	run.instant = true
	r, _ := New(Config{Slots: 1, Clock: newFakeClock()}).Run(context.Background(), Job{ID: "j", Graph: g, Runner: run, Price: price})
	if !r.Success {
		t.Fatal(statuses(r))
	}
	return run.order()
}

// A chain of three quick steps is taller by weight than one slow step; once their runs are
// remembered, the slow step's chain is the longer and it is admitted first.
func TestRememberedRunsAdmitTheLongestChainFirst(t *testing.T) {
	mk := func() *Graph {
		return mustGraph(t, node("a"), node("b", "a"), node("c", "b"), node("slow"))
	}
	if got := runOrder(t, mk(), nil); !slices.Equal(got, []string{"a", "b", "c", "slow"}) {
		t.Fatalf("by weight: %q", got)
	}
	price := fixedPrice{"a": time.Second, "b": time.Second, "c": time.Second, "slow": 30 * time.Second}
	if got := runOrder(t, mk(), price); !slices.Equal(got, []string{"slow", "a", "b", "c"}) {
		t.Fatalf("by remembered runs: %q", got)
	}
}

// A first build (a model that knows no node) is ordered exactly as by weights.
func TestNoHistoryOrdersAsTheWeightsDo(t *testing.T) {
	mk := func() *Graph {
		return mustGraph(t,
			weighted("leaf-a", 1), weighted("leaf-b", 1),
			weighted("io", 2), weighted("engine", 5, "io"), weighted("cli", 4, "engine"),
		)
	}
	want := runOrder(t, mk(), nil)
	if got := runOrder(t, mk(), fixedPrice{}); !slices.Equal(got, want) {
		t.Fatalf("no history %q, by weights %q", got, want)
	}
	if hs, _, _ := chainHeights(mk(), fixedPrice{}); !slices.Equal(hs, mk().heights) {
		t.Fatalf("heights %v", hs)
	}
}

// A step never run is priced at its weight times what a weight unit of its kind took: a test step
// of three units, beside one of one unit remembered at 10 s, outranks a compile remembered at 20 s.
func TestAnUnknownStepIsPricedByItsKindsRememberedRate(t *testing.T) {
	g := mustGraph(t,
		&Node{ID: "compile", Kind: "x:compile", Weight: 1},
		&Node{ID: "small-test", Kind: "x:test", Weight: 1},
		&Node{ID: "big-test", Kind: "x:test", Weight: 3},
		&Node{ID: "other", Kind: "x:lint", Weight: 2},
	)
	price := fixedPrice{"compile": 20 * time.Second, "small-test": 10 * time.Second}
	hs, _, _ := chainHeights(g, price)
	want := []int64{20_000, 10_000, 30_000, 30_000} // other: no kind known, the median rate (15 s a unit, of 10 and 20)
	if !slices.Equal(hs, want) {
		t.Fatalf("heights %v, want %v", hs, want)
	}
	if got := runOrder(t, g, price); !slices.Equal(got, []string{"big-test", "other", "compile", "small-test"}) {
		t.Fatalf("order %q", got)
	}
}

// Off the chain is never starved: on two slots, the long chain holds one and the short steps take
// the other as they become ready, before the chain ends.
func TestOffChainStepsRunBesideTheChain(t *testing.T) {
	g := mustGraph(t, node("c1"), node("c2", "c1"), node("c3", "c2"), node("leaf1"), node("leaf2"))
	price := fixedPrice{"c1": 10 * time.Second, "c2": 10 * time.Second, "c3": 10 * time.Second, "leaf1": time.Second, "leaf2": time.Second}
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 2}), context.Background(), Job{ID: "j", Graph: g, Runner: run, Sink: rec, Price: price})
	rec.await(Started, "c1")
	rec.await(Started, "leaf1")
	run.finish("leaf1", nil)
	rec.await(Started, "leaf2")
	run.finish("leaf2", nil)
	for _, id := range []string{"c1", "c2", "c3"} {
		rec.await(Started, id)
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
	if got := rec.startedOrder(); !slices.Equal(got, []string{"c1", "leaf1", "leaf2", "c2", "c3"}) {
		t.Fatalf("started %q", got)
	}
}

// headroomJob is a long chain (compile, then test) and five short steps off it, on four slots.
func headroomJob(t *testing.T) *Graph {
	return mustGraph(t, node("compile"), node("test", "compile"),
		node("s1"), node("s2"), node("s3"), node("s4"), node("s5"))
}

var headroomPrices = fixedPrice{"compile": 15 * time.Second, "test": 14 * time.Second,
	"s1": 2 * time.Second, "s2": 2 * time.Second, "s3": 2 * time.Second, "s4": 2 * time.Second, "s5": 2 * time.Second}

// While a step whose chain is far longer than the others runs, it keeps the headroom: on four
// slots with two kept, one short step runs beside the compile, then one beside the test; once
// nothing on the chain is left to protect, the rest take every slot.
func TestALeadKeepsHeadroomFromStepsFarOffItsChain(t *testing.T) {
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 4, Headroom: 2}), context.Background(),
		Job{ID: "j", Graph: headroomJob(t), Runner: run, Sink: rec, Price: headroomPrices})
	rec.await(Started, "compile")
	rec.await(Started, "s1")
	held := rec.await(Held, "s2")
	if held.Hold.Reason != HoldSlots || held.Hold.Detail != "2/4 slots in use, 2 kept for compile's chain" {
		t.Fatalf("s2 hold %+v", held.Hold)
	}
	eventually(t, "the compile and one short step", func() bool { return run.running.Load() == 2 })
	run.finish("s1", nil)
	rec.await(Started, "s2")
	run.finish("compile", nil)
	rec.await(Started, "test")
	eventually(t, "the test and one short step", func() bool { return run.running.Load() == 2 })
	run.finish("test", nil)
	rec.await(Started, "s3")
	rec.await(Started, "s4")
	rec.await(Started, "s5")
	for _, id := range []string{"s2", "s3", "s4", "s5"} {
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
	if got := rec.startedOrder(); !slices.Equal(got[:4], []string{"compile", "s1", "s2", "test"}) {
		t.Fatalf("started %q", got)
	}
}

// A job whose chains count nodes (no step priced, no weight declared: a first build of a pack that
// estimates nothing) keeps no headroom: the short steps take every free slot, as before.
func TestNoHeadroomWithoutEstimates(t *testing.T) {
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 4, Headroom: 2}), context.Background(),
		Job{ID: "j", Graph: headroomJob(t), Runner: run, Sink: rec, Price: fixedPrice{}})
	rec.await(Started, "compile")
	eventually(t, "four running", func() bool { return run.running.Load() == 4 })
	for _, id := range []string{"compile", "test", "s1", "s2", "s3", "s4", "s5"} {
		rec.await(Started, id)
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
}

// However much headroom is asked for, one slot is left to the steps off the chain: they are never
// starved while it runs.
func TestHeadroomLeavesOneSlotOffTheChain(t *testing.T) {
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 4, Headroom: 10}), context.Background(),
		Job{ID: "j", Graph: headroomJob(t), Runner: run, Sink: rec, Price: headroomPrices})
	rec.await(Started, "compile")
	for _, id := range []string{"s1", "s2", "s3", "s4", "s5"} {
		rec.await(Started, id)
		eventually(t, "the compile and "+id, func() bool { return run.running.Load() == 2 })
		if got := len(rec.of(Started)); got != 2+slices.Index([]string{"s1", "s2", "s3", "s4", "s5"}, id) {
			t.Fatalf("%d started with %s: %q", got, id, rec.startedOrder())
		}
		run.finish(id, nil)
	}
	run.finish("compile", nil)
	rec.await(Started, "test")
	run.finish("test", nil)
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
}

// When the work off the chain would not fit beside it in what the headroom leaves (by the
// estimates it would end after the chain), the lead keeps none: here twenty short steps of 2 s
// need 40 slot-seconds and one slot beside a 29 s chain gives 29.
func TestNoHeadroomWhenTheWorkOffTheChainIsTheLongerPart(t *testing.T) {
	nodes := []*Node{node("compile"), node("test", "compile")}
	price := fixedPrice{"compile": 15 * time.Second, "test": 14 * time.Second}
	for i := range 20 {
		id := fmt.Sprintf("s%02d", i)
		nodes = append(nodes, node(id))
		price[id] = 2 * time.Second
	}
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 4, Headroom: 2}), context.Background(),
		Job{ID: "j", Graph: mustGraph(t, nodes...), Runner: run, Sink: rec, Price: price})
	rec.await(Started, "compile")
	eventually(t, "four running", func() bool { return run.running.Load() == 4 })
	for _, n := range nodes {
		rec.await(Started, n.ID)
		run.finish(n.ID, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
}

// When the lead ends, the next step of its chain (in its cache check, then waiting) keeps the
// headroom from short steps, even while a medium step off the chain runs: one short step takes
// what the headroom leaves, the other waits, and the test starts as soon as it is checked.
func TestTheNextStepOfTheChainKeepsTheHeadroomThroughItsCheck(t *testing.T) {
	g := mustGraph(t,
		node("compile"), &Node{ID: "test", Kind: "test:step", Deps: []string{"compile"}, Needs: Needs{Slots: 2}},
		&Node{ID: "medium", Kind: "test:step", Needs: Needs{Slots: 2}},
		&Node{ID: "a", Kind: "test:step", Needs: Needs{Slots: 2}}, &Node{ID: "b", Kind: "test:step", Needs: Needs{Slots: 2}},
	)
	price := fixedPrice{"compile": 15 * time.Second, "test": 15 * time.Second, "medium": 4 * time.Second, "a": time.Second, "b": time.Second}
	// The short steps are checked after the compile and the medium step are running; the test's
	// check takes a while, the window in which its lead's slots are free.
	check := CacheFunc(func(_ context.Context, n *Node) (bool, error) {
		switch n.ID {
		case "a", "b":
			time.Sleep(50 * time.Millisecond)
		case "test":
			time.Sleep(20 * time.Millisecond)
		}
		return false, nil
	})
	run := newGates()
	rec := newRecorder(t)
	res := runAsync(New(Config{Slots: 7, Headroom: 3}), context.Background(),
		Job{ID: "j", Graph: g, Runner: run, Sink: rec, Price: price, Cache: check})
	rec.await(Started, "compile")
	rec.await(Started, "medium")
	eventually(t, "a and b held", func() bool { return len(rec.of(Held)) >= 2 && len(rec.of(Started)) == 2 })
	run.finish("compile", nil)
	rec.await(Started, "test")
	for _, e := range rec.of(Held) {
		if e.Node.ID == "test" {
			t.Fatalf("the test waited (%+v): the short steps took its slots; started %q", e.Hold, rec.startedOrder())
		}
	}
	if n := len(rec.of(Started)); n > 4 {
		t.Fatalf("started %q: both short steps ran inside the headroom", rec.startedOrder())
	}
	for _, id := range []string{"test", "medium", "a", "b"} {
		run.finish(id, nil)
	}
	if r := wait(t, res); !r.Success {
		t.Fatal(statuses(r))
	}
}
