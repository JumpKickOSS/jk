package sched

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// simStep is a step of a simulated job: it is asked for at `at`, says it takes cost (0: nothing
// said) and takes runs.
type simStep struct {
	id    string
	job   string
	at    time.Duration
	slots int
	mem   int64
	locks []string
	cost  time.Duration
	runs  time.Duration

	req        *request
	start, end time.Duration
}

// simulate runs steps on s in simulated time, and returns the slot-time the host had free while a
// step that fit it waited.
func simulate(t *testing.T, cfg Config, steps []*simStep) (idle time.Duration) {
	t.Helper()
	clock := newFakeClock()
	cfg.Clock = clock
	s := New(cfg)
	jobs := map[string]*jobRun{}
	for _, st := range steps {
		if jobs[st.job] == nil {
			jobs[st.job] = &jobRun{s: s, clock: clock, wake: make(chan struct{}, 1), priced: true,
				job: Job{ID: st.job}, g: &Graph{}}
			s.join(jobs[st.job])
		}
		j := jobs[st.job]
		st.start = -1
		st.req = s.newSimRequest(j, st)
	}
	const tick = 500 * time.Millisecond
	left := len(steps)
	for now := time.Duration(0); left > 0; now += tick {
		if now > 2*time.Hour {
			t.Fatal("not done after two simulated hours")
		}
		for _, st := range steps {
			if st.start >= 0 && st.end == 0 && now >= st.start+st.runs {
				st.end = now
				left--
				s.release(st.req)
			}
		}
		for _, st := range steps {
			if st.at <= now && st.at > now-tick {
				s.exchange(nil, []*request{st.req})
			}
		}
		s.mu.Lock()
		s.dispatch()
		for _, st := range steps {
			if st.start < 0 && st.req.granted {
				st.start = now
			}
		}
		for _, r := range s.waiting {
			if s.room(nil).holds(r) {
				idle += tick * time.Duration(cfg.Slots-s.usedSlots)
				break
			}
		}
		s.mu.Unlock()
		clock.Advance(tick)
	}
	return idle
}

func (s *Scheduler) newSimRequest(j *jobRun, st *simStep) *request {
	n := &Node{ID: st.id, Needs: Needs{Slots: st.slots, Memory: st.mem, Locks: st.locks}}
	j.g.nodes = append(j.g.nodes, n)
	j.costs = append(j.costs, st.cost.Milliseconds())
	return s.newRequest(j, len(j.g.nodes)-1, n, 1)
}

// A wide step that has to wait for a long one starts soon after it, however many small steps keep
// coming; and until then the small steps have what it cannot use.
func TestAWideStepWaitsNoLongerThanItMustAndTheHostWorksMeanwhile(t *testing.T) {
	const s, m = time.Second, time.Minute
	stream := func(n int, every, cost, runs time.Duration) []*simStep {
		var out []*simStep
		for i := range n {
			out = append(out, &simStep{id: fmt.Sprintf("small%d", i), job: fmt.Sprintf("small%d", i/9), at: 3*s + time.Duration(i)*every, slots: 1, cost: cost, runs: runs})
		}
		return out
	}
	for _, tt := range []struct {
		name  string
		long  simStep // what is in the way
		wide  simStep
		small []*simStep
		by    time.Duration // when the wide step is to have started
		idle  time.Duration // slot-time the host may have free meanwhile
	}{
		{"nothing is priced", simStep{slots: 2, runs: 5 * m}, simStep{slots: 6}, stream(900, s, 0, 2*s), 5*m + 5*s, 40 * s},
		{"all is priced", simStep{slots: 2, cost: 5 * m, runs: 5 * m}, simStep{slots: 6, cost: m}, stream(900, s, 2*s, 2*s), 5*m + 5*s, 40 * s},
		{"the long step runs far past its price", simStep{slots: 2, cost: 5 * s, runs: 5 * m}, simStep{slots: 6, cost: m}, stream(900, s, 2*s, 2*s), 5*m + 5*s, 60 * s},
		{"the small ones run past theirs", simStep{slots: 2, cost: m, runs: m}, simStep{slots: 6, cost: m}, stream(600, s, s, 15*s), 2 * m, 5 * m},
		{"a small one hangs on", simStep{slots: 2, cost: 30 * s, runs: 30 * s}, simStep{slots: 7, cost: m},
			append([]*simStep{{id: "stuck", job: "stuck", at: 3 * s, slots: 2, cost: s, runs: 8 * m}}, stream(900, s, 2*s, 2*s)...), 8*m + 40*s, 12 * m},
		{"by memory", simStep{slots: 1, mem: 4, cost: 5 * m, runs: 5 * m}, simStep{slots: 1, mem: 8, cost: m}, stream(900, s, 2*s, 2*s), 5*m + 5*s, 40 * s},
		{"by a lock", simStep{slots: 1, locks: []string{"L"}, cost: 5 * m, runs: 5 * m}, simStep{slots: 4, locks: []string{"L"}, cost: m}, stream(900, s, 2*s, 2*s), 5*m + 8*s, 40 * s},
	} {
		t.Run(tt.name, func(t *testing.T) {
			long, wide := tt.long, tt.wide
			long.id, long.job = "long", "long"
			wide.id, wide.job, wide.at, wide.runs = "wide", "wide", 2*s, m
			for _, st := range tt.small {
				st.mem = min(1, wide.mem)
			}
			cfg := Config{Slots: 7}
			if wide.mem > 0 {
				cfg.Memory = 11
			}
			idle := simulate(t, cfg, append([]*simStep{&long, &wide}, tt.small...))
			t.Logf("the wide step started at %v, %v of slot-time free", wide.start, idle)
			if wide.start > tt.by {
				t.Errorf("the wide step started at %v, want by %v", wide.start, tt.by)
			}
			if idle > tt.idle {
				t.Errorf("%v of slot-time free while steps that fit it waited, at most %v wanted", idle, tt.idle)
			}
		})
	}
}

// A step far longer than what the wide one waits for is not let past it.
func TestALongStepDoesNotPassAReservation(t *testing.T) {
	const s = time.Second
	long := &simStep{id: "long", job: "a", slots: 2, cost: 60 * s, runs: 60 * s}
	wide := &simStep{id: "wide", job: "b", at: s, slots: 6, cost: s, runs: s}
	later := &simStep{id: "later", job: "c", at: 30 * s, slots: 2, cost: 600 * s, runs: 600 * s}
	short := []*simStep{long, wide, later}
	for i := range 20 {
		short = append(short, &simStep{id: fmt.Sprint("s", i), job: "d", at: 2 * s, slots: 1, cost: s, runs: s})
	}
	simulate(t, Config{Slots: 7}, short)
	if wide.start != 60*s || later.start < wide.start {
		t.Errorf("wide started at %v, the long step at %v", wide.start, later.start)
	}
}

// What a reservation keeps back is looked at again though nothing ends: a run without an estimate
// is expected to take longer the longer it runs.
func TestAReservationIsReconsideredWithTime(t *testing.T) {
	clock := newFakeClock()
	s := New(Config{Slots: 4, StarveAfter: 1, Clock: clock})
	run := newGates()
	longs, wides, smalls := newRecorder(t), newRecorder(t), newRecorder(t)
	price := fixedPrice{"long": 5 * time.Second, "wide": time.Second, "first": 3 * time.Second, "after-first": 2 * time.Minute, "small": time.Minute}
	res := runAsync(s, context.Background(), Job{ID: "long", Graph: mustGraph(t, node("long")), Runner: run, Sink: longs, Price: price})
	longs.await(Started, "long")
	res2 := runAsync(s, context.Background(), Job{ID: "wide", Runner: run, Sink: wides, Price: price,
		Graph: mustGraph(t, &Node{ID: "wide", Needs: Needs{Slots: 4}})})
	wides.await(Held, "wide")
	res3 := runAsync(s, context.Background(), Job{ID: "small", Runner: run, Sink: smalls, Price: price,
		Graph: mustGraph(t, node("first"), node("small"), node("after-first", "first"))})
	smalls.await(Started, "first")
	if h := smalls.await(Held, "small").Hold; h.Detail != "kept for wide, which waited longer and starts after long" {
		t.Errorf("small holds %+v", h)
	}
	for range 60 {
		clock.BlockUntil(1)
		clock.Advance(time.Second)
	}
	smalls.await(Started, "small")
	for _, id := range []string{"small", "first", "long", "wide", "after-first"} {
		run.finish(id, nil)
	}
	for _, r := range []<-chan *Result{res, res2, res3} {
		if got := wait(t, r); !got.Success {
			t.Error(statuses(got))
		}
	}
}
