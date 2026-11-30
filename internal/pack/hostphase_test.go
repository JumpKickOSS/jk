package pack

import (
	"errors"
	"os"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/proc"
)

type phaseRSS struct {
	mu  sync.Mutex
	rss int64
}

func (f *phaseRSS) TreeRSS(int) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rss < 0 {
		return -1, errors.New("gone")
	}
	return f.rss, nil
}

func (f *phaseRSS) set(v int64) { f.mu.Lock(); f.rss = v; f.mu.Unlock() }

// JK-PJQNW: a host that compiles and then only drives tests reserves, once its phases are
// remembered, what each phase held: its compile's peak while it compiles, the test phase's own
// while only the test pool runs, and its whole reservation for a phase it has not run before.
// The memory the compile left resident counts in the phase after it (MarkPeak), so a test phase
// that starts on a full heap remembers that.
func TestAHostReservesWhatItsPhaseHeld(t *testing.T) {
	const GiB = int64(1) << 30
	rss := &phaseRSS{}
	leases := proc.NewLeases(proc.LeaseConfig{Capacity: func() int64 { return 16 * GiB }, Slots: func() int { return 8 }, RSS: rss})
	book := &fakeBook{}
	m := New(Config{Memory: book, MemoryBudget: 16 * GiB, Leases: leases})
	run := func(check func(hp *hostPhases, g *proc.Grant)) {
		t.Helper()
		g, err := leases.Acquire(t.Context(), proc.Demand{Bytes: 3 * GiB, Ceiling: 4 * GiB, Owner: "jk-java"})
		if err != nil {
			t.Fatal(err)
		}
		defer g.Release()
		g.Watch(os.Getpid())
		hp := newHostPhases(m, g, "java/jk-java", 3*GiB, 4*GiB, 512<<20)
		check(hp, g)
		hp.remember()
	}
	sample := func(v int64) { rss.set(v); leases.Sample() }
	run(func(hp *hostPhases, g *proc.Grant) {
		sample(GiB / 2) // planning
		endCompile := hp.enter("javac")
		if g.Bytes() != 3*GiB {
			t.Errorf("nothing remembered: the compile reserves %d MiB, want the host's 3 GiB", g.Bytes()>>20)
		}
		sample(2 * GiB)
		endCompile()
		sample(GiB) // the heap given back
		endTests := hp.enter("junit")
		sample(GiB + GiB/4)
		endTests()
	})
	if got := book.Recall("java/jk-java@javac"); len(got) != 1 || got[0].Peak != 2*GiB {
		t.Fatalf("the compile phase remembered %+v, want its 2 GiB", got)
	}
	if got := book.Recall("java/jk-java@junit"); len(got) != 1 || got[0].Peak != GiB+GiB/4 {
		t.Fatalf("the test phase remembered %+v, want 1.25 GiB", got)
	}
	run(func(hp *hostPhases, g *proc.Grant) {
		end := hp.enter("junit")
		if want := GiB + GiB/4 + (GiB+GiB/4)*15/100; g.Bytes() != want {
			t.Errorf("the test phase reserves %d MiB, want %d (its peak and the margin)", g.Bytes()>>20, want>>20)
		}
		both := hp.enter("javac")
		if g.Bytes() != 3*GiB {
			t.Errorf("a phase never run (javac+junit) reserves %d MiB, want the host's whole 3 GiB", g.Bytes()>>20)
		}
		both()
		end()
		endCompile := hp.enter("javac")
		if want := 2*GiB + 2*GiB*15/100; g.Bytes() != want {
			t.Errorf("the compile phase reserves %d MiB, want %d", g.Bytes()>>20, want>>20)
		}
		sample(2 * GiB)
		endCompile()
		// The compile's heap still resident when the tests start: the test phase holds it.
		end = hp.enter("junit")
		end()
	})
	if got := book.Recall("java/jk-java@junit"); len(got) != 2 || got[0].Peak != 2*GiB {
		t.Errorf("a test phase that started on the compile's 2 GiB remembered %+v, want 2 GiB", got)
	}
}
