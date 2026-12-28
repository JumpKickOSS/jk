package sched

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A step granted while its job handles a failure gives back what it was granted: the grant is in
// the job's inbox, and the job ends without reading it (JK-HABYP). Each case forces the grant
// into that window from the sink, which runs between the failure and the job's stop.
func TestAStopGivesBackAGrantTheJobHasNotRead(t *testing.T) {
	boom := errors.New("boom")
	idle := func(t *testing.T, s *Scheduler) {
		t.Helper()
		if u := s.Usage(); u.SlotsUsed != 0 || u.MemUsed != 0 || len(u.Locks) != 0 || u.Waiting != 0 || u.Jobs != 0 {
			t.Fatalf("after the job returned the budget is still in use: %+v", u)
		}
	}

	t.Run("another job's step ends", func(t *testing.T) {
		s := New(Config{Slots: 2, Memory: 4 << 30})
		other := newGates()
		otherSeen := newRecorder(t)
		otherDone := make(chan struct{})
		go func() {
			defer close(otherDone)
			_, _ = s.Run(context.Background(), Job{ID: "other", Runner: other, Sink: otherSeen,
				Graph: mustGraph(t, &Node{ID: "x", Needs: Needs{Slots: 1, Locks: []string{"L"}}})})
		}()
		otherSeen.await(Started, "x")
		a := make(chan error)
		sink := SinkFunc(func(e Event) {
			switch {
			case e.Kind == Held && e.Node.ID == "b":
				go func() { a <- boom }()
			case e.Kind == Failed:
				other.ch("x") <- nil // b's lock and slot are free: b is granted before this returns
				<-otherDone
				if s.Usage().Locks["L"] != "j/b" {
					t.Error("b was not granted while the failure was handled")
				}
			}
		})
		res, err := s.Run(context.Background(), Job{ID: "j", Sink: sink,
			Runner: RunnerFunc(func(context.Context, *Node, *Step) error { return <-a }),
			Graph: mustGraph(t, &Node{ID: "a", Needs: Needs{Slots: 1}},
				&Node{ID: "b", Needs: Needs{Slots: 1, Memory: 1 << 30, Locks: []string{"L"}}})})
		if err != nil || res.Nodes["a"].Status != FailedStatus || res.Nodes["b"].Status != SkippedStatus {
			t.Fatalf("%+v %v", res, err)
		}
		idle(t, s)
	})

	t.Run("the stop itself frees room", func(t *testing.T) {
		// big waits for two slots and, passed over once by d, has them reserved until a ends, before
		// what is left would; with it withdrawn, last fits.
		s := New(Config{Slots: 2, StarveAfter: 1})
		fail := make(chan struct{})
		sink := SinkFunc(func(e Event) {
			if e.Kind == Finished && e.Node.ID == "d" {
				close(fail)
			}
		})
		var ran []string
		run := RunnerFunc(func(_ context.Context, n *Node, _ *Step) error {
			switch n.ID {
			case "a":
				<-fail
				return boom
			case "d":
			default:
				ran = append(ran, n.ID)
			}
			return nil
		})
		price := fixedPrice{"a": 5 * time.Second, "big": time.Second, "d": time.Second, "last": time.Minute,
			"after-a": 9 * time.Minute, "after-big": 6 * time.Minute, "after-d": 3 * time.Minute}
		res, err := s.Run(context.Background(), Job{ID: "j", Runner: run, Sink: sink, Price: price, Graph: mustGraph(t,
			node("a"), &Node{ID: "big", Needs: Needs{Slots: 2}}, node("d"), node("last"),
			node("after-a", "a"), node("after-big", "big"), node("after-d", "d"))})
		if err != nil || res.Nodes["last"].Status != SkippedStatus || len(ran) != 0 {
			t.Fatalf("%+v %v, ran %v", res, err, ran)
		}
		idle(t, s)
	})
}

// A job whose sink panics gives back what its running steps held.
func TestAJobThatPanicsGivesBackItsShare(t *testing.T) {
	s := New(Config{Slots: 1})
	func() {
		defer func() { _ = recover() }()
		_, _ = s.Run(context.Background(), Job{ID: "j", Graph: mustGraph(t, &Node{ID: "a", Needs: Needs{Slots: 1, Locks: []string{"L"}}}),
			Runner: RunnerFunc(func(ctx context.Context, _ *Node, _ *Step) error { <-ctx.Done(); return nil }),
			Sink: SinkFunc(func(e Event) {
				if e.Kind == Started {
					panic("sink")
				}
			})})
	}()
	if u := s.Usage(); u.SlotsUsed != 0 || len(u.Locks) != 0 || u.Jobs != 0 {
		t.Fatalf("in use after the panic: %+v", u)
	}
}
