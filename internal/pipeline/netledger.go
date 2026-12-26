package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/protocol"
)

// hostLedger is jkd's account of the registry hosts it asks for packs (a pack's fetch/get and the
// package files a plan names), by host: the requests sent, the HTTP 429 answers, the requests not
// sent because the host was cooling down, the time spent waiting (a short Retry-After, a slot),
// and when a host that rate-limited this machine may be asked again. One per daemon: every
// workspace's pack hosts and package fetches share it, so a host that refused one workspace is
// left alone by the next, and a run can tell its own work from waiting on a registry
// (protocol.HostTraffic, in a job's outcome and in daemon/status).
//
// It also bounds how many requests go to one host at once (hostSlots), and fewer to a host once
// it has answered 429 (hostSlotsLimited): a registry's quota is per address, and a burst after a
// cooldown lapses would only draw the next refusal.
//
// A cooldown outlives the daemon: it is kept in file, so a jkd that restarts asks a host that refused
// it no sooner than the one before would have.
type hostLedger struct {
	now  func() time.Time
	file string // the cooldowns in force, by host (unix ms); "" keeps none

	mu    sync.Mutex
	hosts map[string]*hostCount
}

// hostCount is one host's running totals since jkd started.
type hostCount struct {
	requests, limited, refused int64
	waited                     time.Duration
	until                      time.Time // cooling down until; zero when not
	inflight                   int
	wake                       chan struct{} // closed and replaced when a slot frees
}

const (
	// hostSlots is how many requests jkd sends one host at once: a backstop above the packs' own
	// caps (the Java pack's: 6 for Maven Central, 20 for its mirror). 8 held a cold lock's 1,000
	// mirror requests 15-30 s in all waiting for a slot.
	hostSlots = 32
	// hostSlotsLimited is the cap for a host that has answered 429 since jkd started.
	hostSlotsLimited = 2
	// maxCooldown bounds a Retry-After taken as a cooldown: a header does not wedge a host for
	// longer (jk's HostCooldown.MAX_COOLDOWN).
	maxCooldown = time.Hour
)

func newHostLedger() *hostLedger {
	return &hostLedger{now: time.Now, hosts: map[string]*hostCount{}}
}

// keepIn keeps the cooldowns in file from now on, and takes over those another daemon left there.
func (l *hostLedger) keepIn(file string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.file = file
	l.takeKept()
}

// takeKept adds the kept cooldowns still in force, none longer than one may be; under l.mu. A file
// that does not read holds none.
func (l *hostLedger) takeKept() {
	kept := map[string]int64{}
	if b, err := os.ReadFile(l.file); err != nil || json.Unmarshal(b, &kept) != nil {
		return
	}
	now := l.now()
	for host, ms := range kept {
		until := time.UnixMilli(ms)
		if last := now.Add(maxCooldown); until.After(last) {
			until = last
		}
		if c := l.get(host); until.After(now) && until.After(c.until) {
			c.until = until
		}
	}
}

// keep writes the cooldowns in force, with those another daemon of this home kept; under l.mu.
func (l *hostLedger) keep() {
	if l.file == "" {
		return
	}
	l.takeKept()
	kept := map[string]int64{}
	for host, c := range l.hosts {
		if c.until.After(l.now()) {
			kept[host] = c.until.UnixMilli()
		}
	}
	if b, err := json.Marshal(kept); err == nil {
		_ = cas.WriteFileAtomic(l.file, b, 0o600)
	}
}

func ledgerKey(host string) string { return strings.ToLower(host) }

// get is host's count, made on first use; under l.mu.
func (l *hostLedger) get(host string) *hostCount {
	k := ledgerKey(host)
	c := l.hosts[k]
	if c == nil {
		c = &hostCount{wake: make(chan struct{})}
		l.hosts[k] = c
	}
	return c
}

// acquire waits for one of host's slots; the wait counts as time waited. The returned func
// releases it.
func (l *hostLedger) acquire(ctx context.Context, host string) (func(), error) {
	start := l.now()
	for {
		l.mu.Lock()
		c := l.get(host)
		limit := hostSlots
		if c.limited > 0 {
			limit = hostSlotsLimited
		}
		if c.inflight < limit {
			c.inflight++
			if d := l.now().Sub(start); d > 0 {
				c.waited += d
			}
			l.mu.Unlock()
			var once sync.Once
			return func() {
				once.Do(func() {
					l.mu.Lock()
					c.inflight--
					close(c.wake)
					c.wake = make(chan struct{})
					l.mu.Unlock()
				})
			}, nil
		}
		wake := c.wake
		l.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-wake:
		}
	}
}

// coolUntil is when host may be asked again, or zero; a lapsed cooldown is forgotten.
func (l *hostLedger) coolUntil(host string) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.hosts[ledgerKey(host)]
	if c == nil || c.until.IsZero() {
		return time.Time{}
	}
	if !l.now().Before(c.until) {
		c.until = time.Time{}
		return time.Time{}
	}
	return c.until
}

// sent counts one request sent to host.
func (l *hostLedger) sent(host string) {
	l.mu.Lock()
	l.get(host).requests++
	l.mu.Unlock()
}

// refused counts one request not sent because host was cooling down.
func (l *hostLedger) refused(host string) {
	l.mu.Lock()
	l.get(host).refused++
	l.mu.Unlock()
}

// waited adds d to the time spent waiting on host (a Retry-After waited out).
func (l *hostLedger) wait(host string, d time.Duration) {
	if d <= 0 {
		return
	}
	l.mu.Lock()
	l.get(host).waited += d
	l.mu.Unlock()
}

// rateLimited records host's HTTP 429. cool > 0 starts (or extends) its cooldown, bounded by
// maxCooldown; the time it ends is returned (zero when cool is 0: a pause waited out in place).
func (l *hostLedger) rateLimited(host string, cool time.Duration) time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.get(host)
	c.limited++
	if cool <= 0 {
		return time.Time{}
	}
	until := l.now().Add(min(cool, maxCooldown))
	if until.After(c.until) {
		c.until = until
		l.keep()
	}
	return c.until
}

// ledgerMark is the ledger's totals at one moment, to diff a job's traffic against.
type ledgerMark map[string]hostCount

// mark is the totals now.
func (l *hostLedger) mark() ledgerMark {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	m := make(ledgerMark, len(l.hosts))
	for k, c := range l.hosts {
		m[k] = hostCount{requests: c.requests, limited: c.limited, refused: c.refused, waited: c.waited, until: c.until}
	}
	return m
}

// since is each host's traffic after m (every host's since jkd started for a nil m), sorted by
// host; a host with nothing new is left out. A cooldown still in force is reported whether or not
// it began after m.
func (l *hostLedger) since(m ledgerMark) []protocol.HostTraffic {
	if l == nil {
		return nil
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []protocol.HostTraffic
	for k, c := range l.hosts {
		was := m[k]
		t := protocol.HostTraffic{Host: k, Requests: c.requests - was.requests, RateLimited: c.limited - was.limited,
			Refused: c.refused - was.refused, WaitedMs: (c.waited - was.waited).Milliseconds()}
		if t.Requests == 0 && t.RateLimited == 0 && t.Refused == 0 {
			continue
		}
		if c.until.After(now) {
			t.CoolingUntil = c.until.UnixMilli()
		}
		out = append(out, t)
	}
	slices.SortFunc(out, func(a, b protocol.HostTraffic) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// trafficNotes are the lines a run keeps about hosts that rate-limited it: once per host, in
// plain words, with what it cost and how long the host is left alone. They are network notes
// (protocol.NoteNetwork): every agent's channel keeps them; a person's terminal shows them when the
// run failed, where they explain a slow or failed resolve.
func trafficNotes(ts []protocol.HostTraffic) []string {
	var out []string
	for _, t := range ts {
		if t.RateLimited == 0 && t.Refused == 0 {
			continue
		}
		var parts []string
		if t.RateLimited > 0 {
			parts = append(parts, countOf(t.RateLimited, "refusal"))
		}
		if t.Refused > 0 {
			parts = append(parts, countOf(t.Refused, "request")+" not sent")
		}
		if t.WaitedMs > 0 {
			parts = append(parts, (time.Duration(t.WaitedMs)*time.Millisecond).Round(100*time.Millisecond).String()+" waited")
		}
		s := t.Host + " is rate-limiting this network (HTTP 429: " + strings.Join(parts, ", ") + ")"
		if t.CoolingUntil > 0 {
			s += "; jkd sends it nothing until " + time.UnixMilli(t.CoolingUntil).Format(time.TimeOnly) + ", and a pack with a mirror asks that"
		}
		out = append(out, s)
	}
	return out
}

func countOf(n int64, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.FormatInt(n, 10) + " " + word + "s"
}
