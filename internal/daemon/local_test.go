package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"jumpkick.build/jk/protocol"
)

// The in-process face: a detached submit, the job's events read and awaited, observers in seq
// order, cancel and control by id, and status with a front's endpoints.
func TestLocalFace(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	h := startDaemon(t, func(c *Config) {
		c.StatusExtra = func(r *protocol.StatusResult) {
			r.HTTP = &protocol.Endpoint{URL: "http://127.0.0.1:1/", TokenPath: "/t"}
		}
	})
	h.d.Observe(func(j *Job, typ string, raw json.RawMessage) {
		var e struct{ Seq int64 }
		_ = json.Unmarshal(raw, &e)
		mu.Lock()
		seen = append(seen, typ)
		if int64(len(seen)) != e.Seq {
			t.Errorf("observer out of order: %s at seq %d after %d", typ, e.Seq, len(seen)-1)
		}
		mu.Unlock()
	})
	if st := h.d.Status(); st.HTTP == nil || st.HTTP.TokenPath != "/t" {
		t.Errorf("status endpoints %+v", st.HTTP)
	}
	j, err := h.d.Submit(protocol.SubmitParams{Origin: "t", Verb: VerbSelftest, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if h.d.Job(j.ID) != j {
		t.Fatal("Job does not find the submitted job")
	}
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	var after int64
	done := false
	for !done {
		var evs []json.RawMessage
		var err error
		if evs, done, err = j.NextEvents(ctx, after, 2); err != nil {
			t.Fatal(err)
		}
		after += int64(len(evs))
	}
	if after != j.LastSeq() {
		t.Errorf("read %d events, last seq %d", after, j.LastSeq())
	}
	if s := j.Summary(); s.State != protocol.JobFinishedState {
		t.Errorf("settled summary %+v", s)
	}
	mu.Lock()
	if len(seen) == 0 || seen[0] != "job-started" || seen[len(seen)-1] != "job-finished" {
		t.Errorf("observed %v", seen)
	}
	mu.Unlock()
	if r, err := h.d.Cancel(protocol.CancelParams{Job: j.ID}); err != nil || r.Cancelled {
		t.Errorf("cancel of a settled job: %+v %v", r, err)
	}
	if r := h.d.Control(99, true); r.Applied {
		t.Errorf("control of an unknown job: %+v", r)
	}
	if _, err := h.d.Cancel(protocol.CancelParams{}); err == nil {
		t.Error("cancel with neither job nor dir")
	}
}

// A reader of a job's events that is behind a follower waits for the next event that is held,
// however many were let go meanwhile: it is never told of an empty page (JK-80VVE).
func TestAReaderBehindDroppedEventsWaits(t *testing.T) {
	step, fail := make(chan struct{}), make(chan struct{})
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(_ context.Context, _ *Job, emit func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			emitCase := func(name string, o protocol.TestOutcome) {
				emit(&protocol.TestCase{StepRef: protocol.StepRef{Member: ".", Step: "test"},
					Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"C"}, Case: name}, Outcome: o}})
			}
			<-step
			emitCase("a", protocol.TestPassed)
			emitCase("b", protocol.TestSkipped)
			<-fail
			emitCase("c", protocol.TestFailed)
			return protocol.JobOutcome{}, nil
		})
	})
	c := h.dial()
	go func() {
		_ = c.conn.Call(context.Background(), "job/submit", protocol.SubmitParams{Origin: "cli", Verb: "test", Dir: "/w"}, nil)
	}()
	waitUntil(t, "the job", func() bool { return h.d.Job(1) != nil })
	j := h.d.Job(1)
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	if evs, done, err := j.NextEvents(ctx, 0, 0); len(evs) != 1 || done || err != nil {
		t.Fatalf("first page: %d events, done %v, %v", len(evs), done, err)
	}
	close(step)
	waitUntil(t, "the passed cases let go", func() bool {
		evs, _ := j.Events(1, 0)
		return j.LastSeq() == 3 && len(evs) == 0
	})
	// Behind them, the reader waits: until its own deadline, or the next event held.
	gone, stop := context.WithCancel(ctx)
	stop()
	if evs, done, err := j.NextEvents(gone, 1, 0); err == nil {
		t.Fatalf("a reader with nothing to read was answered %d events, done %v", len(evs), done)
	}
	type page struct {
		n    int
		seq  int64
		done bool
	}
	got := make(chan page, 1)
	go func() {
		evs, done, _ := j.NextEvents(ctx, 1, 1)
		var e struct{ Seq int64 }
		if len(evs) > 0 {
			_ = json.Unmarshal(evs[0], &e)
		}
		got <- page{len(evs), e.Seq, done}
	}()
	close(fail)
	if p := recv(t, got, "page of the failed case"); p != (page{1, 4, false}) {
		t.Fatalf("the next page is %+v, want the failed case at seq 4", p)
	}
	if evs, done, err := j.NextEvents(ctx, 4, 0); len(evs) != 1 || !done || err != nil {
		t.Fatalf("last page: %d events, done %v, %v", len(evs), done, err)
	}
	if evs, done, err := j.NextEvents(ctx, 5, 0); len(evs) != 0 || !done || err != nil {
		t.Fatalf("past the end: %d events, done %v, %v", len(evs), done, err)
	}
}
