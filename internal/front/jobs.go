package front

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"
)

// jobTracker folds each job's events, as they are appended, into what a waiting MCP call reports
// about it: the running steps, the percent, the hold for memory. It reads only the events that
// move those, and drops a job a while after it settles.
type jobTracker struct {
	mu   sync.Mutex
	jobs map[int64]*jobState
}

type jobState struct {
	verb      string
	running   []string // "<member>: <step>" in start order
	members   map[string]bool
	done      int64
	total     int64
	held      bool
	heldSince time.Time
	heldMs    int64 // settled holds
	need      int64
	free      int64
	settled   time.Time
}

// settledKept is how long a settled job's record is kept for the answers about it.
const settledKept = 10 * time.Minute

func newJobTracker() *jobTracker { return &jobTracker{jobs: map[int64]*jobState{}} }

// trackedTypes are the events fold reads; every other event costs a map lookup.
var trackedTypes = map[string]bool{
	"job-started": true, "step-started": true, "step-finished": true, "progress": true,
	"hold-started": true, "hold-ended": true, "job-finished": true,
}

func (t *jobTracker) fold(job int64, verb, eventType string, raw json.RawMessage) {
	if !trackedTypes[eventType] {
		return
	}
	var e struct {
		Member    string `json:"member"`
		Step      string `json:"step"`
		Done      int64  `json:"done"`
		Total     int64  `json:"total"`
		NeedBytes int64  `json:"needBytes"`
		FreeBytes int64  `json:"freeBytes"`
		HeldMs    int64  `json:"heldMs"`
	}
	if eventType != "job-started" && eventType != "job-finished" {
		if json.Unmarshal(raw, &e) != nil {
			return
		}
	}
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.jobs[job]
	if s == nil {
		s = &jobState{verb: verb, members: map[string]bool{}}
		t.jobs[job] = s
		// Forget jobs that settled long ago.
		for id, o := range t.jobs {
			if !o.settled.IsZero() && now.Sub(o.settled) > settledKept {
				delete(t.jobs, id)
			}
		}
	}
	name := e.Member + ": " + e.Step
	switch eventType {
	case "step-started":
		s.members[e.Member] = true
		s.running = append(s.running, name)
	case "step-finished":
		for i, r := range s.running {
			if r == name {
				s.running = append(s.running[:i], s.running[i+1:]...)
				break
			}
		}
	case "progress":
		s.done, s.total = e.Done, e.Total
	case "hold-started":
		s.held, s.heldSince, s.need, s.free = true, now, e.NeedBytes, e.FreeBytes
	case "hold-ended":
		s.held = false
		s.heldMs += e.HeldMs
	case "job-finished":
		s.settled = now
		s.running = nil
	}
}

// progress is the live job's snapshot; false when it is unknown or settled.
func (t *jobTracker) progress(job int64) (verb, step string, percent float64, held bool, heldMs, totalHeld, need, free int64, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.jobs[job]
	if s == nil || !s.settled.IsZero() {
		return "", "", 0, false, 0, 0, 0, 0, false
	}
	if n := len(s.running); n > 0 {
		step = s.running[n-1]
		if len(s.members) <= 1 {
			// One member: its name says nothing the job does not.
			if _, after, found := strings.Cut(step, ": "); found {
				step = after
			}
		}
	}
	percent = math.NaN()
	if s.total > 0 {
		percent = math.Min(100, 100*float64(s.done)/float64(s.total))
	}
	totalHeld = s.heldMs
	if s.held {
		heldMs = time.Since(s.heldSince).Milliseconds()
		totalHeld += heldMs
	}
	return s.verb, step, percent, s.held, heldMs, totalHeld, s.need, s.free, true
}
