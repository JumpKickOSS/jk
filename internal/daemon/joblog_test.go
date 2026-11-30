package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// A job's output is held in memory only up to maxJobOutputBytes (review C15): a follower
// attached from the start still receives every line, a late reader skips what was let go, and
// a page is never empty while events remain.
func TestJobOutputInMemoryIsBounded(t *testing.T) {
	old := maxJobOutputBytes
	maxJobOutputBytes = 64 << 10
	t.Cleanup(func() { maxJobOutputBytes = old })
	const lines = 2000 // about 300 KiB of output events
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			for i := 0; i < lines; i++ {
				emit(&protocol.Output{Member: ".", Step: "s", Line: strings.Repeat("x", 100)})
			}
			return protocol.JobOutcome{}, nil
		})
	})
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"})
	got := 0
	for _, e := range c.events(out.Job) {
		if _, ok := e.(*protocol.Output); ok {
			got++
		}
	}
	if got != lines {
		t.Fatalf("the follower got %d of %d lines", got, lines)
	}
	j := h.d.job(out.Job)
	j.mu.Lock()
	held := j.outBytes
	j.mu.Unlock()
	if held > maxJobOutputBytes+1024 {
		t.Fatalf("the job holds %d bytes of output, cap %d", held, maxJobOutputBytes)
	}
	page, done := j.Events(0, 10)
	if len(page) != 10 || done {
		t.Fatalf("first page: %d events, done %v", len(page), done)
	}
	var first struct{ Type string }
	_ = json.Unmarshal(page[0], &first)
	if first.Type != protocol.EvJobStarted {
		t.Errorf("first event %q: structural events must be kept", first.Type)
	}
	all, done := j.Events(0, 0)
	if !done || len(all) >= lines || len(all) < 100 {
		t.Fatalf("late reader: %d events, done %v", len(all), done)
	}
}

// A job's passed and skipped cases are transient as its output is (JK-DJ9N1): a follower attached
// from the start receives every one, the job lets them go once sent and keeps no slot for them,
// a failed case is always kept, and a follower that asks for failed cases only gets no frame for
// a passing one.
func TestJobLetsPassedCasesGo(t *testing.T) {
	old := maxJobOutputBytes
	maxJobOutputBytes = 64 << 10
	t.Cleanup(func() { maxJobOutputBytes = old })
	const cases = 20_000
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			for i := 0; i < cases; i++ {
				o := protocol.TestPassed
				switch {
				case i%5000 == 17:
					o = protocol.TestFailed
				case i%100 == 3:
					o = protocol.TestSkipped
				}
				emit(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "test"},
					Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: fmt.Sprint("case", i)}, Outcome: o}})
				if i%10 == 9 { // a suite of suites: a nested container every ten cases
					emit(&protocol.TestContainer{StepRef: protocol.StepRef{Member: ".", Step: "test"},
						Result: protocol.TestContainerResult{Container: []string{"C", fmt.Sprint("nested", i)}, Tests: 10}})
				}
			}
			emit(&protocol.TestContainer{StepRef: protocol.StepRef{Member: ".", Step: "test"},
				Result: protocol.TestContainerResult{Container: []string{"C"}, Tests: cases, Failed: 4}})
			return protocol.JobOutcome{}, nil
		})
	})
	count := func(evs []protocol.JobEvent) (all, failed int) {
		for _, e := range evs {
			if c, ok := e.(*protocol.TestCase); ok {
				all++
				if c.Result.Outcome == protocol.TestFailed {
					failed++
				}
			}
		}
		return all, failed
	}
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"})
	if all, failed := count(c.events(out.Job)); all != cases || failed != 4 {
		t.Fatalf("the follower got %d cases (%d failed), want %d (4)", all, failed, cases)
	}
	j := h.d.job(out.Job)
	j.mu.Lock()
	held, slots, queued := j.outBytes, len(j.log.events), len(j.passed)+len(j.transient)
	j.mu.Unlock()
	if held > 0 || queued > 0 {
		t.Fatalf("the job holds %d bytes of passed cases (%d queued) its follower sent", held, queued)
	}
	if slots > cases/2 {
		t.Fatalf("the job's log keeps %d slots for %d events", slots, cases)
	}
	all, _ := j.Events(0, 0)
	var evs []protocol.JobEvent
	for _, raw := range all {
		if e, err := protocol.DecodeJobEvent(raw); err == nil {
			evs = append(evs, e)
		}
	}
	if n, failed := count(evs); failed != 4 || n >= cases {
		t.Fatalf("a late reader: %d cases, %d failed; want the failures kept and the passes let go", n, failed)
	}
	outer, nested := 0, 0
	for _, e := range evs {
		if c, ok := e.(*protocol.TestContainer); ok {
			if len(c.Result.Container) == 1 {
				outer++
			} else {
				nested++
			}
		}
	}
	if outer != 1 || nested >= cases/10 {
		t.Fatalf("a late reader: %d outermost and %d nested containers; want the outermost kept, the nested let go", outer, nested)
	}

	c2 := h.dial()
	out = call[protocol.JobOutcome](t, c2, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w", FailedCasesOnly: true})
	if all, failed := count(c2.events(out.Job)); all != 4 || failed != 4 {
		t.Fatalf("failed cases only: got %d cases (%d failed)", all, failed)
	}
}

// The event log finds events by seq once some were let go, and compacts into a new array.
func TestEventLogAfterAndDrop(t *testing.T) {
	var l eventLog
	for i := 0; i < 5000; i++ {
		l.append(json.RawMessage(`{}`), i%10 != 0)
	}
	old := l.events
	for seq := int64(1); seq <= 5000; seq++ {
		if seq%10 != 1 {
			l.drop(seq)
		}
	}
	if len(l.events) >= 2500 || len(old) != 5000 || old[1].raw == nil && old[2].raw != nil {
		t.Fatalf("compacted to %d events", len(l.events))
	}
	for _, seq := range []int64{0, 1, 2, 10, 11, 4991, 4999, 5000} {
		i := l.after(seq)
		if i < len(l.events) && (l.events[i].seq <= seq || (i > 0 && l.events[i-1].seq > seq)) {
			t.Errorf("after(%d) = %d (seq %d)", seq, i, l.events[i].seq)
		}
	}
	if i := l.after(5000); i != len(l.events) {
		t.Errorf("after the last: %d", i)
	}
}

// A follower slower than the run holds the run back (as a pipe would) rather than have the job
// hold every case it has yet to send; one that stops is waited for streamStall, then not.
func TestSlowFollowerHoldsTheRunBack(t *testing.T) {
	oldCap, oldStall := maxJobOutputBytes, streamStall
	maxJobOutputBytes, streamStall = 32<<10, time.Minute // a slow follower is never taken for a stopped one
	t.Cleanup(func() { maxJobOutputBytes, streamStall = oldCap, oldStall })
	const cases = 3000
	var peak atomic.Int64
	var jobRef atomic.Pointer[Job]
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			jobRef.Store(j)
			for i := 0; i < cases; i++ {
				emit(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "test"},
					Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: fmt.Sprint("case", i)}, Outcome: protocol.TestPassed}})
				j.mu.Lock()
				peak.Store(max(peak.Load(), j.outBytes))
				j.mu.Unlock()
			}
			return protocol.JobOutcome{}, nil
		})
	})
	c := h.dial()
	n := 0
	c.pace = func() {
		if n++; n%100 == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"})
	got := 0
	for _, e := range c.events(out.Job) {
		if _, ok := e.(*protocol.TestCase); ok {
			got++
		}
	}
	if got != cases {
		t.Fatalf("the slow follower got %d of %d cases", got, cases)
	}
	if p := peak.Load(); p > 2*maxJobOutputBytes {
		t.Fatalf("the job held %d bytes of unsent cases, cap %d", p, maxJobOutputBytes)
	}

	// A follower that stops: the run goes on after streamStall.
	streamStall = 300 * time.Millisecond
	stop := make(chan struct{})
	c2 := h.dial()
	var once sync.Once
	c2.pace = func() { once.Do(func() { <-stop }) }
	t0 := time.Now()
	done := make(chan protocol.JobOutcome, 1)
	go func() {
		var o protocol.JobOutcome
		_ = c2.conn.Call(context.Background(), "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"}, &o)
		done <- o
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if j := jobRef.Load(); j != nil && j.ID != out.Job {
			if _, settled := j.Outcome(); settled {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("a stopped follower held the run past its stall")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if took := time.Since(t0); took > 10*time.Second {
		t.Errorf("a stopped follower held the run %v", took)
	}
	close(stop)
	<-done
}
