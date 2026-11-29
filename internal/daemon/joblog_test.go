package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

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
