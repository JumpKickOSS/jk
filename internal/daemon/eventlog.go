package daemon

import (
	"encoding/json"
	"sort"
)

// eventLog is a job's events by seq, as encoded: the replay buffer for late attachers. An event
// the job let go leaves no slot behind (a suite of millions of passing cases would otherwise cost
// a slot each for the job's life): the log is compacted, into a new array, once most of it is gone.
// A follower may go on reading a batch it took from an older array.
type eventLog struct {
	events  []logged // seq ascending
	last    int64    // the newest event's seq
	dropped int      // events let go still in events (raw nil)
}

type logged struct {
	seq int64
	raw json.RawMessage
	// passedCase marks a test case that neither failed nor aborted (a stream may skip it).
	passedCase bool
}

func (l *eventLog) append(raw json.RawMessage, passedCase bool) int64 {
	l.last++
	l.events = append(l.events, logged{seq: l.last, raw: raw, passedCase: passedCase})
	return l.last
}

// after is the index in events of the first event with seq > seq.
func (l *eventLog) after(seq int64) int {
	if n := len(l.events); n == 0 || l.events[n-1].seq <= seq {
		return n
	}
	if first := l.events[0].seq; seq < first {
		return 0
	}
	// Seqs are dense until something is let go: try the direct slot first.
	if i := int(seq - l.events[0].seq + 1); i < len(l.events) && l.events[i].seq == seq+1 && l.events[i-1].seq == seq {
		return i
	}
	return sort.Search(len(l.events), func(i int) bool { return l.events[i].seq > seq })
}

// drop lets the event seq go; it returns the bytes freed.
func (l *eventLog) drop(seq int64) int {
	i := l.after(seq - 1)
	if i >= len(l.events) || l.events[i].seq != seq || l.events[i].raw == nil {
		return 0
	}
	n := len(l.events[i].raw)
	l.events[i].raw = nil
	l.dropped++
	if l.dropped > 1024 && l.dropped > len(l.events)/2 {
		kept := make([]logged, 0, len(l.events)-l.dropped+len(l.events)/8)
		for _, e := range l.events {
			if e.raw != nil {
				kept = append(kept, e)
			}
		}
		l.events, l.dropped = kept, 0
	}
	return n
}
