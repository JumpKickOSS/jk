package sched

import (
	"sync"
	"time"
)

// EventKind says what happened.
type EventKind int

// Event kinds. A node's events come in this order: Queued, then any Held, then either CacheHit
// (served without running), or Started, any Held and Progress, and one of Finished, CacheHit
// (the runner found its outputs current), Failed or Cancelled. A node that never becomes ready, or
// is withdrawn before it starts, gets one Skipped.
const (
	JobStarted EventKind = iota
	Queued
	Held
	Started
	Progressed
	CacheHit
	Finished
	Failed
	Cancelled
	Skipped
	JobFinished
)

var kindNames = [...]string{"job-started", "queued", "held", "started", "progress", "cache-hit", "finished", "failed", "cancelled", "skipped", "job-finished"}

func (k EventKind) String() string {
	if int(k) < len(kindNames) {
		return kindNames[k]
	}
	return "unknown"
}

// HoldReason says why a ready node does not start, or why a running one does no work of its own.
type HoldReason string

// Hold reasons. A runner may report any other short phrase (a lock another process holds).
const (
	HoldNone   HoldReason = ""
	HoldSlots  HoldReason = "slot"
	HoldMemory HoldReason = "memory"
	HoldLock   HoldReason = "lock"
)

// Hold is a wait and what holds it.
type Hold struct {
	Reason HoldReason
	Detail string
}

// Event is one thing that happened in a job. Events of a job are delivered one at a time, in Seq
// order, from the goroutine that called Run.
type Event struct {
	Seq  uint64
	Job  string
	Kind EventKind
	// Node is the action; nil for JobStarted and JobFinished.
	Node *Node
	At   time.Time
	// Elapsed is how long the node ran (Finished, Failed, Cancelled, CacheHit after a start).
	Elapsed time.Duration
	// Waited is how long it was ready before it started (Started, and CacheHit without a start).
	Waited time.Duration
	// Hold is the wait (Held); a zero Hold says the wait ended.
	Hold Hold
	// Err is the runner's error (Failed, Cancelled).
	Err error
	// Cause says why a node was skipped or cancelled.
	Cause string
	// Done and Total are the runner's own progress units (Progressed).
	Done, Total int64
	// Result is the job's outcome (JobFinished).
	Result *Result
}

// EventSink receives events. It is called from one goroutine at a time per job; a sink shared by
// several jobs must be safe for concurrent use.
type EventSink interface {
	Event(Event)
}

// SinkFunc adapts a function to an EventSink.
type SinkFunc func(Event)

// Event calls f.
func (f SinkFunc) Event(e Event) { f(e) }

// Tee sends every event to each sink in turn.
func Tee(sinks ...EventSink) EventSink {
	return SinkFunc(func(e Event) {
		for _, s := range sinks {
			if s != nil {
				s.Event(e)
			}
		}
	})
}

// Activity records when a job last did something, for a watchdog's silence check.
type Activity struct {
	mu   sync.Mutex
	last time.Time
}

// Event implements EventSink.
func (a *Activity) Event(e Event) {
	a.mu.Lock()
	if e.At.After(a.last) {
		a.last = e.At
	}
	a.mu.Unlock()
}

// Last is the instant of the latest event.
func (a *Activity) Last() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last
}
