package proc

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// CachedPressure reads Source at most once every Every (5 s by default): pressure is read on
// every admission, lease and reap, and a PSI read is a file read.
type CachedPressure struct {
	Source PressureSource
	Every  time.Duration
	Clock  Clock

	mu    sync.Mutex
	at    time.Time
	level PressureLevel
	read  bool
}

// Level implements PressureSource.
func (c *CachedPressure) Level() PressureLevel {
	clock := c.Clock
	if clock == nil {
		clock = SystemClock()
	}
	every := c.Every
	if every <= 0 {
		every = 5 * time.Second
	}
	now := clock.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.read || now.Sub(c.at) >= every {
		c.level, c.at, c.read = c.Source.Level(), now, true
	}
	return c.level
}

// HostOverbook is the lease ledger's OverbookSource over this machine: its free memory and
// whether memory pressure is normal, read at most every Every (2 s by default).
type HostOverbook struct {
	Memory   MemoryReader
	Pressure PressureSource
	Every    time.Duration
	Clock    Clock

	mu   sync.Mutex
	at   time.Time
	last OverbookReading
	read bool
}

// Read implements OverbookSource.
func (h *HostOverbook) Read() OverbookReading {
	clock := h.Clock
	if clock == nil {
		clock = SystemClock()
	}
	every := h.Every
	if every <= 0 {
		every = 2 * time.Second
	}
	now := clock.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.read && now.Sub(h.at) < every {
		return h.last
	}
	m := h.Memory.Read()
	r := OverbookReading{Enabled: m.Available >= 0, FreeBytes: m.Available, PressureLow: true}
	if h.Pressure != nil {
		r.PressureLow = h.Pressure.Level() == PressureNormal
	}
	h.last, h.at, h.read = r, now, true
	return r
}

// MachineGate admits jobs against the machine rather than the daemon's own heap: a job waits while
// memory pressure is critical or the host's available memory is under Reserve. Before it waits,
// idle hosts and workers are asked to go (shed); busy ones never are. A job that has waited MaxWait
// starts anyway, saying so: the shortage may be someone else's, and a build that never starts
// helps nobody.
type MachineGate struct {
	Pressure PressureSource
	Memory   MemoryReader
	// Reserve is the available memory below which jobs wait; MachineReserve(total) by default.
	Reserve int64
	// Poll is how often a waiting job looks again (1 s), Report how often it hears it still waits
	// (15 s), MaxWait how long it waits at most (2 min).
	Poll, Report, MaxWait time.Duration
	Clock                 Clock
}

// MachineReserve is the free memory a machine keeps before jobs wait: 5 % of it (Gradle's
// low-memory stop), at least 512 MiB.
func MachineReserve(total int64) int64 {
	return max(512*MiB, total/20)
}

// short says why the machine cannot take a job now, "" when it can: with need, one that starts a
// process remembered to need need bytes, which its reserve must still be left beside.
func (g *MachineGate) short(need int64) string {
	if g.Pressure != nil && g.Pressure.Level() == PressureCritical {
		return "memory pressure is critical"
	}
	if g.Memory == nil {
		return ""
	}
	m := g.Memory.Read()
	reserve := g.Reserve
	if reserve <= 0 {
		reserve = MachineReserve(m.Total)
	}
	if m.Available >= 0 && m.Available < reserve+max(0, need) {
		if need > 0 {
			return fmt.Sprintf("the machine has %s available, under the %s it needs and its %s reserve",
				FormatBytes(m.Available), FormatBytes(need), FormatBytes(reserve))
		}
		return fmt.Sprintf("the machine has %s available, under its %s reserve", FormatBytes(m.Available), FormatBytes(reserve))
	}
	return ""
}

// Wait returns when the machine can take a job (after shedding idle processes if it could not),
// when MaxWait has passed, or with ctx's error. shed asks idle hosts and workers to exit and says
// how many went; note hears what the job waits for.
func (g *MachineGate) Wait(ctx context.Context, shed func() int, note func(string)) (time.Duration, error) {
	return g.WaitRoom(ctx, 0, shed, note)
}

// WaitRoom is Wait for a process remembered to need need bytes (0: a job): it also waits while the
// machine's available memory less its reserve is short of need. A process started under what it
// needs dies of it and runs again; one started at what it needs into memory the machine does not
// have is killed. After MaxWait it starts anyway, at the size it needs, saying why: the shortage
// may be someone else's, and a build that never starts helps nobody.
func (g *MachineGate) WaitRoom(ctx context.Context, need int64, shed func() int, note func(string)) (time.Duration, error) {
	why := g.short(need)
	if why == "" {
		return 0, nil
	}
	clock := g.Clock
	if clock == nil {
		clock = SystemClock()
	}
	poll, report, maxWait := g.Poll, g.Report, g.MaxWait
	if poll <= 0 {
		poll = time.Second
	}
	if report <= 0 {
		report = 15 * time.Second
	}
	if maxWait <= 0 {
		maxWait = 2 * time.Minute
	}
	if shed != nil {
		if n := shed(); n > 0 && note != nil {
			note(fmt.Sprintf("%s: %d idle process(es) asked to exit", why, n))
		}
		if why = g.short(need); why == "" {
			return 0, nil
		}
	}
	start := clock.Now()
	lastNote := start
	if note != nil {
		note("waiting for memory: " + why)
	}
	for {
		ch, stop := clock.Timer(poll)
		select {
		case <-ctx.Done():
			stop()
			return clock.Now().Sub(start), ctx.Err()
		case <-ch:
		}
		now := clock.Now()
		if why = g.short(need); why == "" {
			return now.Sub(start), nil
		}
		if now.Sub(start) >= maxWait {
			if note != nil {
				note(fmt.Sprintf("starting after %s although %s", now.Sub(start).Round(time.Second), why))
			}
			return now.Sub(start), nil
		}
		if note != nil && now.Sub(lastNote) >= report {
			lastNote = now
			note(fmt.Sprintf("waiting for memory (%s): %s", now.Sub(start).Round(time.Second), why))
		}
	}
}
