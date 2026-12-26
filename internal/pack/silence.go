package pack

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"jumpkick.build/jk/internal/webreq"
)

// silentAfter is how long a streaming call to a pack host (deps/resolve, plan/actions) may go
// without jkd hearing of it — no pack/event, no fetch/get begun or ended — before jkd says what
// the call waits on: in its log and as an operational note of the job. A variable for tests.
var silentAfter = time.Minute

// callWatches is what jkd knows of the streaming calls in flight on one host process, by token:
// when it last heard of each, and the fetches each is waiting on. A pack's host sends its
// registry requests through jkd (fetch/get, naming the call's token), so jkd can name the URL a
// silent plan waits on; when none is in flight, the wait is the host's own work.
type callWatches struct {
	m sync.Map // token -> *callWatch
}

type callWatch struct {
	mu      sync.Mutex
	heard   time.Time
	next    int
	fetches map[int]inflightFetch
}

type inflightFetch struct {
	url   string
	since time.Time
}

// begin watches the call token names until the returned func ends it.
func (w *callWatches) begin(token string) (*callWatch, func()) {
	c := &callWatch{heard: time.Now(), fetches: map[int]inflightFetch{}}
	w.m.Store(token, c)
	return c, func() { w.m.Delete(token) }
}

func (w *callWatches) of(token string) *callWatch {
	if w == nil || token == "" {
		return nil
	}
	v, _ := w.m.Load(token)
	c, _ := v.(*callWatch)
	return c
}

// heard records news of the call token names (a pack/event).
func (w *callWatches) heard(token string) {
	if c := w.of(token); c != nil {
		c.mu.Lock()
		c.heard = time.Now()
		c.mu.Unlock()
	}
}

// fetching records a fetch of url the call token names has begun, and returns its end.
func (w *callWatches) fetching(token, url string) func() {
	c := w.of(token)
	if c == nil {
		return func() {}
	}
	c.mu.Lock()
	now := time.Now()
	c.heard = now
	id := c.next
	c.next++
	c.fetches[id] = inflightFetch{url: url, since: now}
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.fetches, id)
		c.heard = time.Now()
		c.mu.Unlock()
	}
}

// silence is how long nothing was heard of the call at now, and what it waits on said in words.
func (c *callWatch) silence(now time.Time) (time.Duration, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	quiet := now.Sub(c.heard)
	if len(c.fetches) == 0 {
		return quiet, "no registry request of it is in flight through jkd: the host is busy or stuck on its own work"
	}
	fs := make([]inflightFetch, 0, len(c.fetches))
	for _, f := range c.fetches {
		fs = append(fs, f)
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].since.Before(fs[j].since) })
	s := "it waits on GET " + webreq.Redact(fs[0].url) + " (for " + now.Sub(fs[0].since).Round(time.Second).String() + ")"
	if len(fs) > 1 {
		s += fmt.Sprintf(" and %d other registry requests", len(fs)-1)
	}
	return quiet, s
}

// watchSilence says, while the call runs, each time bound (silentAfter) more passes with nothing
// heard of it: in jkd's log, and as a note of the job on ctx (an operational one: agents and -v
// read it). It returns when stop is closed.
func (h *Host) watchSilence(ctx context.Context, method string, c *callWatch, bound time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(bound / 4)
	defer t.Stop()
	var said time.Duration // the silence last said, so each bound passed is said once
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case now := <-t.C:
			quiet, waits := c.silence(now)
			if quiet < bound {
				said = 0
				continue
			}
			if quiet-said < bound {
				continue
			}
			said = quiet
			line := fmt.Sprintf("pack %s: %s has heard nothing for %s; %s", h.name, method, quiet.Round(time.Second), waits)
			if h.m != nil {
				h.m.logf("%s", line)
			}
			NotesOf(ctx)(line)
		}
	}
}
