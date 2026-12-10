package proc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// toyHost is a resident (a pack host, a warm worker) that serves executions: busy while any runs,
// it exits when asked to yield once it is idle, as the pack's hosts and workers do. The ledger asks
// on a goroutine of its own, so a host may be on its way out, its lease not yet back, when the
// executions it served have all ended: released is closed once Release has returned.
type toyHost struct {
	name     string
	mu       sync.Mutex
	grant    *Grant
	busy     int
	asked    bool
	gone     bool
	released chan struct{}
}

func newToyHost(name string, busy int) *toyHost {
	return &toyHost{name: name, busy: busy, released: make(chan struct{})}
}

func (h *toyHost) Idle() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.busy == 0
}

func (h *toyHost) Yield() {
	h.mu.Lock()
	h.asked = true
	exit := h.busy == 0 && !h.gone && h.grant != nil
	h.gone = h.gone || exit
	h.mu.Unlock()
	if exit {
		h.exit()
	}
}

// done ends one execution; the last one ends a host asked to yield.
func (h *toyHost) done() {
	h.mu.Lock()
	h.busy--
	exit := h.busy == 0 && h.asked && !h.gone
	h.gone = h.gone || exit
	h.mu.Unlock()
	if exit {
		h.exit()
	}
}

// granted hands the host its lease; a host that was asked to yield before it had one (a start the
// ledger asked while Acquire returned) exits now if it is idle.
func (h *toyHost) granted(g *Grant) {
	h.mu.Lock()
	h.grant = g
	exit := h.busy == 0 && h.asked && !h.gone
	h.gone = h.gone || exit
	h.mu.Unlock()
	if exit {
		h.exit()
	}
}

func (h *toyHost) exit() {
	h.grant.Release()
	close(h.released)
}

// A group root's first build under a small memory budget (ticket JK-VEZWM): hosts that serve
// executions hold their leases while those executions wait for their processes' leases (children
// of the host's lease), and other work waits for room at the head of the line. A host's room comes
// back only once its executions end, and they end only once their children are granted: a child
// queued behind a lease that waits for its own host's room, or for room another such host holds,
// waited for good. Every case here fits the budget one host and its largest child at a time;
// every lease must be granted.
func TestABuildWhoseHostsWaitForTheirExecutionsChildrenAlwaysMovesOn(t *testing.T) {
	t.Parallel()
	type host struct {
		name     string
		children []int64 // the leases its executions ask for, one execution each; none: idle
	}
	for _, tc := range []struct {
		name   string
		budget int64
		hosts  []host
		roots  []int64 // leases asked for after the hosts are up and before their children: host or worker starts
	}{
		{
			// The stall at jk-examples' root at 4 GiB: four hosts fill the budget, two idle and two
			// serving, one of which a host start at the head of the line asked to yield; the
			// serving hosts' children wait behind that start, which counts on the busy host's room.
			name: "a host start at the head, busy hosts' children behind it", budget: 4 * GiB,
			hosts: []host{{"a", []int64{512 * MiB, 704 * MiB, 512 * MiB}}, {"idle1", nil}, {"idle2", nil}, {"b", []int64{768 * MiB, 512 * MiB}}},
			roots: []int64{GiB, GiB, GiB},
		},
		{
			// Room for the child beside its host, but the line ahead of it waits for that host.
			name: "a worker start ahead of a busy worker's child that fits beside it", budget: GiB + 512*MiB,
			hosts: []host{{"a", []int64{512 * MiB}}},
			roots: []int64{GiB},
		},
		{
			// Each host's child needs room the other serving host holds.
			name: "two busy hosts, each child short of what the other holds", budget: 2 * GiB,
			hosts: []host{{"a", []int64{512 * MiB}}, {"b", []int64{512 * MiB}}},
		},
		{
			name: "three busy hosts and a start, children short of the others' room", budget: 3*GiB + 512*MiB,
			hosts: []host{{"a", []int64{GiB, 512 * MiB}}, {"b", []int64{512 * MiB}}, {"c", []int64{GiB}}},
			roots: []int64{GiB},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, _ := newLedger(tc.budget, 24, waitAtMost(time.Hour))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			hosts := make([]*toyHost, len(tc.hosts))
			for i, hc := range tc.hosts {
				h := newToyHost(hc.name, len(hc.children))
				g, err := l.Acquire(ctx, Demand{Bytes: GiB, Ceiling: 2 * GiB, Owner: "host " + hc.name, Resident: h})
				if err != nil {
					t.Fatal(err)
				}
				h.granted(g)
				hosts[i] = h
			}
			done := make(chan string, 64)
			want := 0
			for i, b := range tc.roots {
				want++
				go func() {
					r := newToyHost(fmt.Sprintf("start %d", i), 0)
					g, err := l.Acquire(ctx, Demand{Bytes: b, Ceiling: 2 * b, Owner: r.name, Resident: r})
					if err == nil {
						r.granted(g)
						r.Yield() // started, it ends at once
						<-r.released
					}
					done <- fmt.Sprintf("%s: %v", r.name, err)
				}()
				awaitQueued(t, l, i+1)
			}
			queued := len(tc.roots)
			for i, hc := range tc.hosts {
				for j, b := range hc.children {
					want++
					answered := make(chan struct{})
					go func() {
						g, err := l.Acquire(ctx, Demand{Bytes: b, Ceiling: b, Owner: fmt.Sprintf("host %s execution %d (the processes it starts)", hc.name, j), Parent: hosts[i].grant})
						close(answered)
						if err == nil {
							g.Release()
						}
						hosts[i].done()
						done <- fmt.Sprintf("host %s execution %d: %v", hc.name, j, err)
					}()
					// Children that fit at once never queue; the rest join the line in this order.
				wait:
					for l.Queued() <= queued {
						select {
						case <-answered:
							break wait
						case <-time.After(time.Millisecond):
						}
					}
					queued = l.Queued()
				}
			}
			timeout := time.After(10 * time.Second)
			for range want {
				select {
				case got := <-done:
					if !strings.HasSuffix(got, ": <nil>") {
						t.Error(got)
					}
				case <-timeout:
					t.Fatalf("leases still wait after 10 s, the line waiting on itself: %+v", l.Snapshot())
				}
			}
			// Every host is idle now. One the ledger asked to yield may still be on its way out on
			// the ledger's goroutine: its lease is charged until its Release returns.
			for _, h := range hosts {
				h.Yield()
			}
			for _, h := range hosts {
				select {
				case <-h.released:
				case <-timeout:
					t.Fatalf("host %s never released its lease: %+v", h.name, l.Snapshot())
				}
			}
			if s := l.Snapshot(); s.Reserved != 0 || s.Queued != 0 {
				t.Errorf("after every execution and start ended: %+v", s)
			}
		})
	}
}
