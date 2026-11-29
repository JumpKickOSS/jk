package daemon

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var after int64
	done := false
	for !done {
		if err := j.WaitEvents(ctx, after); err != nil {
			t.Fatal(err)
		}
		var evs []json.RawMessage
		evs, done = j.Events(after, 2)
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
