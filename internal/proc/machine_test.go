package proc

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakePressure struct{ level atomic.Int32 }

func (f *fakePressure) Level() PressureLevel { return PressureLevel(f.level.Load()) }
func (f *fakePressure) set(l PressureLevel)  { f.level.Store(int32(l)) }

type fakeMemory struct{ total, avail atomic.Int64 }

func (f *fakeMemory) Read() HostMemory {
	return HostMemory{Total: f.total.Load(), Available: f.avail.Load()}
}

func TestMachineGate(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		level     PressureLevel
		avail     int64
		need      int64 // a process remembered to need this much (WaitRoom); 0: a job
		freeTo    int64 // what is available once the shortage ends (default 8 GiB)
		shedFrees bool  // shedding the idle processes ends the shortage
		release   bool  // the shortage ends while the job waits
		wantWait  bool
		wantNote  string
	}{
		{name: "room", level: PressureNormal, avail: 8 * GiB},
		{name: "warn is not a reason to wait", level: PressureWarn, avail: 8 * GiB},
		{name: "critical, shedding frees it", level: PressureCritical, avail: 8 * GiB, shedFrees: true, wantNote: "asked to exit"},
		{name: "low memory, ends while waiting", avail: 100 * MiB, release: true, wantWait: true, wantNote: "under its"},
		{name: "critical for good: starts after MaxWait", level: PressureCritical, avail: 8 * GiB, wantWait: true, wantNote: "starting after"},
		// A host remembered to need 4 GiB under a squeeze: 3 GiB available is above the reserve a
		// job waits for but short of what the host needs, so its launch waits.
		{name: "a need the reserve leaves room for", avail: 8 * GiB, need: 4 * GiB},
		{name: "a need short now, freed by shedding", avail: 3 * GiB, need: 4 * GiB, shedFrees: true, wantNote: "asked to exit"},
		{name: "a need short now, room while waiting", avail: 3 * GiB, need: 4 * GiB, release: true, wantWait: true,
			wantNote: "the machine has 3.0 GiB available, under the 4.0 GiB it needs and its 819 MiB reserve"},
		{name: "a need short for good: starts at it after MaxWait", avail: 3 * GiB, need: 4 * GiB, wantWait: true, wantNote: "starting after 10s although the machine has 3.0 GiB"},
		{name: "room for a job is not room for the need", avail: 4 * GiB, need: 4 * GiB, release: true, freeTo: 5 * GiB, wantWait: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, m := &fakePressure{}, &fakeMemory{}
			p.set(c.level)
			m.total.Store(16 * GiB)
			m.avail.Store(c.avail)
			clock := NewFakeClock(time.Unix(1000, 0))
			g := &MachineGate{Pressure: p, Memory: m, Poll: time.Second, MaxWait: 10 * time.Second, Clock: clock}
			var mu sync.Mutex
			var notes []string
			freeTo := c.freeTo
			if freeTo == 0 {
				freeTo = 8 * GiB
			}
			shed := func() int {
				if c.shedFrees {
					p.set(PressureNormal)
					m.avail.Store(freeTo)
				}
				return 2
			}
			done := make(chan time.Duration)
			go func() {
				w, err := g.WaitRoom(context.Background(), c.need, shed, func(s string) { mu.Lock(); notes = append(notes, s); mu.Unlock() })
				if err != nil {
					t.Error(err)
				}
				done <- w
			}()
			var waited time.Duration
			for i := 0; ; i++ {
				if i > 2000 {
					t.Fatal("the gate never let the job go")
				}
				select {
				case waited = <-done:
				case <-time.After(time.Millisecond):
					if clock.Timers() > 0 {
						if c.release && i > 2 {
							m.avail.Store(freeTo)
						}
						clock.Advance(time.Second)
					}
					continue
				}
				break
			}
			if (waited > 0) != c.wantWait {
				t.Errorf("waited %v, want a wait: %v", waited, c.wantWait)
			}
			mu.Lock()
			all := strings.Join(notes, "\n")
			mu.Unlock()
			if c.wantNote != "" && !strings.Contains(all, c.wantNote) {
				t.Errorf("notes %q lack %q", all, c.wantNote)
			}
		})
	}
}

func TestMachineGateCancel(t *testing.T) {
	t.Parallel()
	p := &fakePressure{}
	p.set(PressureCritical)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := &MachineGate{Pressure: p}
	if _, err := g.Wait(ctx, nil, nil); err == nil {
		t.Fatal("a cancelled job was admitted")
	}
}

func TestHostOverbookAndCachedPressure(t *testing.T) {
	t.Parallel()
	p, m := &fakePressure{}, &fakeMemory{}
	m.avail.Store(4 * GiB)
	clock := NewFakeClock(time.Unix(1000, 0))
	cp := &CachedPressure{Source: p, Every: 5 * time.Second, Clock: clock}
	h := &HostOverbook{Memory: m, Pressure: cp, Every: 2 * time.Second, Clock: clock}
	if r := h.Read(); !r.Enabled || !r.PressureLow || r.FreeBytes != 4*GiB {
		t.Fatalf("reading %+v", r)
	}
	p.set(PressureWarn)
	m.avail.Store(GiB)
	if r := h.Read(); r.FreeBytes != 4*GiB {
		t.Fatalf("not cached: %+v", r)
	}
	clock.Advance(3 * time.Second)
	if r := h.Read(); r.FreeBytes != GiB || !r.PressureLow {
		t.Fatalf("memory read again, pressure still cached: %+v", r)
	}
	clock.Advance(3 * time.Second)
	if r := h.Read(); r.PressureLow {
		t.Fatalf("pressure read again: %+v", r)
	}
	m.avail.Store(-1)
	clock.Advance(3 * time.Second)
	if r := h.Read(); r.Enabled {
		t.Fatalf("overbooking with no memory reading: %+v", r)
	}
}
