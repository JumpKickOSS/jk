package daemon

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// Emitters at once, a follower that takes everything: none of the passed cases is lost.
func TestConcurrentEmittersLoseNoCase(t *testing.T) {
	old := maxJobOutputBytes
	maxJobOutputBytes = 16 << 10
	t.Cleanup(func() { maxJobOutputBytes = old })
	const per, emitters = 5000, 2
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			var wg sync.WaitGroup
			for g := 0; g < emitters; g++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for i := 0; i < per; i++ {
						emit(&protocol.TestCase{StepRef: protocol.StepRef{Member: fmt.Sprint("m", g), Step: "test"},
							Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: fmt.Sprint("case", i)}, Outcome: protocol.TestPassed}})
						if i%500 == 0 {
							emit(&protocol.Output{Member: fmt.Sprint("m", g), Step: "test", Line: "progress"})
						}
					}
				}()
			}
			wg.Wait()
			return protocol.JobOutcome{}, nil
		})
	})
	for round := 0; round < 5; round++ {
		c := h.dial()
		out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"})
		got := 0
		for _, e := range c.events(out.Job) {
			if _, ok := e.(*protocol.TestCase); ok {
				got++
			}
		}
		if got != per*emitters {
			t.Fatalf("round %d: the follower got %d of %d cases", round, got, per*emitters)
		}
	}
}

// The submitting connection follows its job from the first event even when the runner gets ahead
// of it (JK-0KWRS): its stream is subscribed before the runner starts, so the job lets go none of
// the passed cases it has yet to send. The hook holds the submitter back until the runner has
// emitted many times maxJobOutputBytes; before the fix every case past the cap was let go
// unsent, with nobody attached.
func TestSubmitterBehindTheRunnerLosesNoCase(t *testing.T) {
	oldCap, oldStall := maxJobOutputBytes, streamStall
	maxJobOutputBytes, streamStall = 8<<10, 50*time.Millisecond // the runner waits for the held-back stream once, briefly
	t.Cleanup(func() { maxJobOutputBytes, streamStall, testHookSubmitted = oldCap, oldStall, nil })
	const cases = 2000
	emitted := make(chan struct{})
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			defer close(emitted)
			for i := 0; i < cases; i++ {
				emit(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "test"},
					Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: fmt.Sprint("case", i)}, Outcome: protocol.TestPassed}})
			}
			return protocol.JobOutcome{}, nil
		})
	})
	testHookSubmitted = func(*Job) { <-emitted }
	c := h.dial()
	out := call[protocol.JobOutcome](t, c, "job/submit", protocol.SubmitParams{Origin: "o", Verb: "build", Dir: "/w"})
	got := 0
	for _, e := range c.events(out.Job) {
		if _, ok := e.(*protocol.TestCase); ok {
			got++
		}
	}
	if got != cases {
		t.Fatalf("the submitter got %d of %d cases", got, cases)
	}
}
