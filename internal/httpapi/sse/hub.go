package sse

import (
	"sync"
)

// Frame is one published event.
type Frame struct {
	// ID is the hub's sequence number, increasing for the hub's life; 0 for a frame delivered to
	// one subscriber outside the sequence (a presence ping, a connect snapshot).
	ID   int64
	Type string
	Data []byte
}

// HubOptions sizes a [Hub]. Zero values take the defaults.
type HubOptions struct {
	// FirstID is the id of the first frame published. Seed it with the process's start time in
	// microseconds and an id from an earlier process is below every id of this one, so a reconnect
	// carrying it is not mistaken for a position in this hub's ring.
	FirstID int64
	// RingFrames and RingBytes bound the replay ring (defaults 2048 frames, 8 MiB).
	RingFrames int
	RingBytes  int
	// QueueFrames bounds each subscriber's queue (default 512).
	QueueFrames int
	// Sheddable reports whether frames of a type may be dropped for a reader that falls behind
	// (default [DefaultSheddable]).
	Sheddable func(eventType string) bool
}

// DefaultSheddable is true for the event types a reader can lose without losing structure: hot
// progress, output lines, and sampled vitals (a newer sample replaces them).
func DefaultSheddable(eventType string) bool {
	switch eventType {
	case "output", "step-progress", "step-label", "progress", "eta", "downloads", "status", "cache":
		return true
	}
	return false
}

// Hub fans published frames out to subscribers. Publish never blocks on a reader: a reader whose
// queue is full loses its oldest sheddable frame, and when it holds none, the reader is cut off
// (its stream ends; the page reconnects with Last-Event-ID and is replayed from the ring). Safe for
// concurrent use.
type Hub struct {
	mu        sync.Mutex
	next      int64
	ring      []Frame // oldest first
	ringBytes int
	subs      map[*Sub]struct{}
	closed    bool
	opt       HubOptions
}

// NewHub returns an empty hub.
func NewHub(opt HubOptions) *Hub {
	if opt.FirstID <= 0 {
		opt.FirstID = 1
	}
	if opt.RingFrames <= 0 {
		opt.RingFrames = 2048
	}
	if opt.RingBytes <= 0 {
		opt.RingBytes = 8 << 20
	}
	if opt.QueueFrames <= 0 {
		opt.QueueFrames = 512
	}
	if opt.Sheddable == nil {
		opt.Sheddable = DefaultSheddable
	}
	return &Hub{next: opt.FirstID, subs: map[*Sub]struct{}{}, opt: opt}
}

// Publish appends a frame to the ring and queues it for every subscriber; it returns the frame's
// id, or 0 after [Hub.Close].
func (h *Hub) Publish(eventType string, data []byte) int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return 0
	}
	f := Frame{ID: h.next, Type: eventType, Data: data}
	h.next++
	h.ring = append(h.ring, f)
	h.ringBytes += len(data)
	for len(h.ring) > h.opt.RingFrames || (h.ringBytes > h.opt.RingBytes && len(h.ring) > 1) {
		h.ringBytes -= len(h.ring[0].Data)
		h.ring[0] = Frame{}
		h.ring = h.ring[1:]
	}
	for s := range h.subs {
		s.push(f, h.opt.Sheddable(eventType))
	}
	return f.ID
}

// Subscribers is how many readers are attached.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// LastID is the id of the newest published frame (FirstID-1 before any).
func (h *Hub) LastID() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.next - 1
}

// Subscribe attaches a reader. With hasAfter, and afterID naming a frame the ring still holds (or
// the newest frame, or the one just before the oldest kept), every kept frame after it is queued
// first and replayed is true. Otherwise the reader starts at the next published frame and
// replayed is false: the caller then sends whatever snapshot stands in for the missed history.
// The subscription is registered under the hub's lock, so no frame published after Subscribe
// returns can be missed.
func (h *Hub) Subscribe(afterID int64, hasAfter bool) (s *Sub, replayed bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s = newSub(h.opt.QueueFrames)
	if h.closed {
		s.close(false)
		return s, false
	}
	if hasAfter {
		oldest := h.next // no frames kept: only the newest id is a valid position
		if len(h.ring) > 0 {
			oldest = h.ring[0].ID
		}
		if afterID >= oldest-1 && afterID <= h.next-1 {
			replayed = true
			// Replayed frames bypass the queue bound: a reconnect gets the whole gap it can.
			for _, f := range h.ring {
				if f.ID > afterID {
					s.queue = append(s.queue, item{Frame: f, shed: h.opt.Sheddable(f.Type)})
				}
			}
			s.signal()
		}
	}
	h.subs[s] = struct{}{}
	return s, replayed
}

// Unsubscribe detaches s and ends it.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	delete(h.subs, s)
	h.mu.Unlock()
	s.close(false)
}

// Close ends every subscription and refuses later publishes.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		s.close(false)
		delete(h.subs, s)
	}
}

// item is a queued frame and whether it may be shed.
type item struct {
	Frame
	shed bool
}

// Sub is one reader's queue.
type Sub struct {
	mu      sync.Mutex
	queue   []item
	limit   int
	ready   chan struct{} // cap 1: something is queued or the sub ended
	ended   bool
	cut     bool // ended because it fell too far behind
	dropped int64
}

func newSub(limit int) *Sub {
	return &Sub{limit: limit, ready: make(chan struct{}, 1)}
}

// Ready is signalled when frames are queued or the subscription ended.
func (s *Sub) Ready() <-chan struct{} { return s.ready }

// Deliver queues a frame for this reader alone (presence, snapshot); it is never shed.
func (s *Sub) Deliver(f Frame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.queue = append(s.queue, item{Frame: f})
	s.signal()
}

// Take moves every queued frame into dst and returns it, with ended reporting that the
// subscription is over (after these frames) and cut that it ended because the reader fell behind.
func (s *Sub) Take(dst []Frame) (frames []Frame, ended, cut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, it := range s.queue {
		dst = append(dst, it.Frame)
	}
	clear(s.queue)
	s.queue = s.queue[:0]
	return dst, s.ended, s.cut
}

// Dropped counts the sheddable frames this reader lost.
func (s *Sub) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

func (s *Sub) push(f Frame, sheddable bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	if len(s.queue) >= s.limit {
		victim := -1
		for i, q := range s.queue {
			if q.shed {
				victim = i
				break
			}
		}
		switch {
		case victim >= 0:
			copy(s.queue[victim:], s.queue[victim+1:])
			s.queue[len(s.queue)-1] = item{}
			s.queue = s.queue[:len(s.queue)-1]
			s.dropped++
		case sheddable:
			s.dropped++
			return
		default:
			// Nothing to give up and a frame that carries structure: cut the reader off rather than
			// lose it silently. Its reconnect replays from the ring.
			s.ended, s.cut = true, true
			s.queue = s.queue[:0]
			s.signal()
			return
		}
	}
	s.queue = append(s.queue, item{Frame: f, shed: sheddable})
	s.signal()
}

func (s *Sub) signal() {
	select {
	case s.ready <- struct{}{}:
	default:
	}
}

func (s *Sub) close(cut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		return
	}
	s.ended, s.cut = true, cut
	s.signal()
}
