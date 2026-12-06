package proc

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) add(s string) { l.mu.Lock(); l.lines = append(l.lines, s); l.mu.Unlock() }

func (l *logLines) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

func newCut(p PressureSource, clock Clock, log *logLines) *PressureBudget {
	c := ParsePressureBudget("1")
	c.Source, c.Clock, c.Log = p, clock, log.add
	return c
}

func TestPressureBudgetParse(t *testing.T) {
	for _, off := range []string{"", "0", "off", "warn", "warn=x", "speed=2"} {
		if ParsePressureBudget(off) != nil {
			t.Errorf("%q turned it on", off)
		}
	}
	d := ParsePressureBudget("1")
	if d.Warn != 0.75 || d.Critical != 0.5 || d.Min != 0.25 || d.Step != 0.05 || d.Window != 10*time.Second || d.Every != 5*time.Second {
		t.Errorf("defaults %+v", d)
	}
	c := ParsePressureBudget("warn=0.9,critical=0.6,window=20s,step=0.1,every=2s,min=0.5")
	if c.Warn != 0.9 || c.Critical != 0.6 || c.Min != 0.5 || c.Step != 0.1 || c.Window != 20*time.Second || c.Every != 2*time.Second {
		t.Errorf("tuned %+v", c)
	}
	if a := ParsePressureBudget("some=1,full=5"); a == nil || a.SomeWarn != 1 || a.FullCritical != 5 || a.Warn != 0.75 {
		t.Errorf("thresholds %+v", a)
	}
	text := "some avg10=1.50 avg60=0.20 avg300=0.05 total=10\nfull avg10=0.40 avg60=0.10 avg300=0.01 total=5\n"
	if psiLevel(text) != PressureNormal || psiLevelAt(text, 1, 5) != PressureWarn || psiLevelAt(text, 1, 0.4) != PressureCritical {
		t.Error("thresholds not applied")
	}
}

// A warning cuts by 0.75, critical pressure by 0.5, at most once per window and never under the
// minimum; back under normal pressure a step comes back every interval, the first a full interval
// after the last cut, until the budget is whole.
func TestPressureBudgetCutsOncePerWindowAndStepsBack(t *testing.T) {
	p, clock, log := &fakePressure{}, NewFakeClock(epoch), &logLines{}
	c := newCut(p, clock, log)
	frac := func(want float64) {
		t.Helper()
		if got := c.Fraction(8 * GiB); got < want-1e-9 || got > want+1e-9 {
			t.Fatalf("fraction %.4f, want %.4f", got, want)
		}
	}
	frac(1)
	p.set(PressureWarn)
	frac(0.75)
	clock.Advance(9 * time.Second)
	frac(0.75) // the same window
	clock.Advance(time.Second)
	frac(0.5625)
	p.set(PressureCritical)
	clock.Advance(10 * time.Second)
	frac(0.28125)
	clock.Advance(10 * time.Second)
	frac(0.25) // the minimum
	clock.Advance(10 * time.Second)
	frac(0.25)
	if got := c.Why(); got != "cut to 25% by critical memory pressure" {
		t.Errorf("why %q", got)
	}
	p.set(PressureNormal)
	frac(0.25) // the last cut was just now
	clock.Advance(4 * time.Second)
	frac(0.25)
	clock.Advance(time.Second)
	frac(0.30)
	clock.Advance(time.Second)
	frac(0.30) // one step per interval
	for i := 0; i < 20; i++ {
		clock.Advance(5 * time.Second)
		c.Fraction(8 * GiB)
	}
	frac(1)
	if c.Why() != "" {
		t.Errorf("why %q once whole", c.Why())
	}
	text := log.text()
	for _, want := range []string{"memory pressure warn: lease budget cut to 6.0 GiB of 8.0 GiB (75%)",
		"memory pressure critical: lease budget cut to 2.0 GiB of 8.0 GiB (25%)", "memory pressure normal: lease budget back to 8.0 GiB"} {
		if !strings.Contains(text, want) {
			t.Errorf("log lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "cut to"); n != 4 {
		t.Errorf("%d cuts logged, want 4:\n%s", n, text)
	}
}

func cutLedger(budget int64, p PressureSource, log *logLines) (*Leases, *FakeClock) {
	clock := NewFakeClock(epoch)
	cut := newCut(p, clock, log)
	return NewLeases(LeaseConfig{Capacity: func() int64 { return budget }, Slots: func() int { return 8 }, Clock: clock, Pressure: cut}), clock
}

// Under a cut new leases are granted from the lower budget: one that no longer fits beside what is
// held waits, its wait line naming the cut, and is granted when the holder goes; one bigger than
// the cut budget is clamped to it and runs alone, as a lease bigger than the budget does.
func TestALeaseUnderAPressureCutWaitsForTheCutRoomAndIsGranted(t *testing.T) {
	p := &fakePressure{}
	l, _ := cutLedger(8*GiB, p, &logLines{})
	p.set(PressureCritical)
	a := mustAcquire(t, l, Demand{Bytes: 3 * GiB, Owner: "a"})
	var line string
	var mu sync.Mutex
	b := acquireAsync(l, Demand{Bytes: 2 * GiB, Owner: "b", OnWait: func(w Wait) {
		mu.Lock()
		if w.Line != "" {
			line = w.Line
		}
		mu.Unlock()
	}})
	awaitQueued(t, l, 1)
	s := l.Snapshot()
	if s.Budget != 8*GiB || s.Effective != 4*GiB || s.Cut != "cut to 50% by critical memory pressure" {
		t.Errorf("snapshot budget %d effective %d cut %q", s.Budget, s.Effective, s.Cut)
	}
	if !strings.Contains(s.Waiting, "1.0 GiB free of the 4.0 GiB worker budget, cut to 50% by critical memory pressure from 8.0 GiB") {
		t.Errorf("waiting %q", s.Waiting)
	}
	a.Release()
	granted(t, b).Release()
	mu.Lock()
	if !strings.Contains(line, "cut to 50% by critical memory pressure") {
		t.Errorf("wait line %q", line)
	}
	mu.Unlock()
	big := mustAcquire(t, l, Demand{Bytes: 6 * GiB, Ceiling: 6 * GiB, Owner: "big"})
	if big.Bytes() != 4*GiB || !big.Clamped() {
		t.Errorf("big leased %d clamped=%v", big.Bytes(), big.Clamped())
	}
	big.Release()
}

// A lease that queued before the cut, for more than the cut leaves, is held to the cut room once
// it heads the line, so its wait ends when what is held goes: never a wait that only the pressure
// ending could end.
func TestALeaseQueuedBeforeACutIsClampedToItAndGranted(t *testing.T) {
	p := &fakePressure{}
	l, _ := cutLedger(8*GiB, p, &logLines{})
	a := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "a"})
	b := acquireAsync(l, Demand{Bytes: 7 * GiB, Ceiling: 7 * GiB, Owner: "b"})
	awaitQueued(t, l, 1)
	p.set(PressureCritical)
	if s := l.Snapshot(); s.Effective != 4*GiB {
		t.Fatalf("effective %d", s.Effective)
	}
	pending(t, b)
	a.Release()
	g := granted(t, b)
	if g.Bytes() != 4*GiB || !g.Clamped() {
		t.Errorf("b leased %d clamped=%v", g.Bytes(), g.Clamped())
	}
	g.Release()
}

// The cut never goes under the largest held lease, never refuses a ceiling the configured budget
// allows, never takes a held lease back, and recovers a step at a time once pressure is normal,
// letting in what waited.
func TestAPressureCutKeepsTheFloorAndRecovers(t *testing.T) {
	p := &fakePressure{}
	log := &logLines{}
	l, clock := cutLedger(8*GiB, p, log)
	held := mustAcquire(t, l, Demand{Bytes: 5 * GiB, Owner: "held"})
	p.set(PressureCritical)
	for i := 0; i < 4; i++ { // down to the 25% minimum, 2 GiB
		l.Snapshot()
		clock.Advance(10 * time.Second)
	}
	if s := l.Snapshot(); s.Effective != 5*GiB {
		t.Errorf("effective %d, want the held 5 GiB", s.Effective)
	}
	if held.Bytes() != 5*GiB {
		t.Errorf("held lease now %d", held.Bytes())
	}
	// A ceiling up to twice the configured budget is not refused under the cut.
	wide := acquireAsync(l, Demand{Bytes: GiB, Ceiling: 12 * GiB, Owner: "wide"})
	awaitQueued(t, l, 1)
	pending(t, wide)
	held.Release()
	granted(t, wide).Release()

	small := mustAcquire(t, l, Demand{Bytes: 2 * GiB, Owner: "small"})
	next := acquireAsync(l, Demand{Bytes: 3 * GiB, Owner: "next"})
	awaitQueued(t, l, 1)
	p.set(PressureNormal)
	// next arrived under the 2 GiB cut: clamped to 2 GiB, it fits beside small at 4 GiB, five
	// steps of 5 s from 25%.
	steps := 0
	for l.Snapshot().Effective < 4*GiB && steps < 20 {
		pending(t, next)
		clock.Advance(5 * time.Second)
		steps++
	}
	if steps != 5 {
		t.Fatalf("4 GiB after %d steps, want 5", steps)
	}
	var g *Grant
	for deadline := time.Now().Add(5 * time.Second); g == nil; {
		select {
		case r := <-next:
			if r.err != nil {
				t.Fatal(r.err)
			}
			g = r.g
		case <-time.After(time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("not granted at 4 GiB")
			}
			clock.Advance(hostPoll)
		}
	}
	if g.Bytes() != 2*GiB || !g.Clamped() {
		t.Fatalf("next leased %d clamped=%v", g.Bytes(), g.Clamped())
	}
	g.Release()
	small.Release()
	for i := 0; i < 20; i++ {
		clock.Advance(5 * time.Second)
		l.Snapshot()
	}
	if s := l.Snapshot(); s.Effective != 8*GiB || s.Cut != "" {
		t.Errorf("effective %d cut %q after recovery", s.Effective, s.Cut)
	}
	if !strings.Contains(log.text(), "lease budget back to 8.0 GiB") {
		t.Errorf("log:\n%s", log.text())
	}
}

// Without the switch, pressure moves nothing.
func TestNoPressureCutWithoutTheSwitch(t *testing.T) {
	l, _ := newLedger(8*GiB, 8)
	if s := l.Snapshot(); s.Effective != 8*GiB || s.Cut != "" {
		t.Errorf("effective %d cut %q", s.Effective, s.Cut)
	}
}
