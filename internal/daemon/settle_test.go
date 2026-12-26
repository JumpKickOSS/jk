package daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// slowRecord is a job's record whose settling (its consuming of job-finished) waits for release,
// as one on a slow disk, or behind another daemon's lock on the workspace's history, does.
type slowRecord struct {
	settling chan struct{} // closed when the settling began
	release  chan struct{}
}

func (r *slowRecord) NextJob(after int64) (int64, error)      { return after + 1, nil }
func (r *slowRecord) Begin(*Job) (Recording, error)           { return r, nil }
func (*slowRecord) BuildNumber() int64                        { return 1 }
func (*slowRecord) DetailsPath() string                       { return "" }
func (*slowRecord) ResultsPath() string                       { return "" }
func (*slowRecord) Rerun(protocol.JobOutcome) *protocol.Rerun { return nil }
func (*slowRecord) Close() error                              { return nil }
func (r *slowRecord) Consume(e protocol.JobEvent) {
	if e.EventType() == protocol.EvJobFinished {
		close(r.settling)
		<-r.release
	}
}

// While one job's record settles, the daemon answers everyone else: its status (with the job
// still listed), a new connection, another job from submit to end, and a question about the very
// job, which takes no more events. Its end is seen only once the record is written (JK-29D3V).
func TestAJobsSettleStallsNobody(t *testing.T) {
	rec := &slowRecord{settling: make(chan struct{}), release: make(chan struct{})}
	h := startDaemon(t, func(c *Config) {
		c.Journal = rec
		c.Runner = RunnerFunc(func(context.Context, *Job, func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			return protocol.JobOutcome{}, nil
		})
	})
	j, err := h.d.Submit(protocol.SubmitParams{Origin: "t", Verb: "build", Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	recv(t, rec.settling, "settling of the job's record")

	asked := time.Now()
	answered := make(chan protocol.StatusResult, 1)
	go func() { answered <- h.d.Status() }()
	var st protocol.StatusResult
	select {
	case st = <-answered:
	case <-time.After(stallAfter):
		close(rec.release)
		t.Fatalf("daemon/status waited for the settling job")
	}
	t.Logf("daemon/status answered in %s while a job's record settled", time.Since(asked))
	if len(st.Jobs) != 1 || st.Jobs[0].Job != j.ID || st.Jobs[0].State != protocol.JobLive {
		t.Errorf("jobs while one settles: %+v", st.Jobs)
	}
	c := h.dial()
	if out := call[protocol.JobOutcome](t, c, "job/submit", selftest("other", SelftestArgs{Steps: 1}, false)); out.Status != protocol.JobSucceeded {
		t.Errorf("another job: %+v", out)
	}

	last := j.LastSeq()
	j.Emit(&protocol.Note{Text: "late"})
	if applied, _, _ := j.suspend(); applied {
		t.Error("a settling job was suspended")
	}
	if _, done := j.Outcome(); done || j.LastSeq() != last {
		t.Errorf("settled %v, last seq %d after %d, before its record was written", done, j.LastSeq(), last)
	}
	close(rec.release)
	recv(t, j.Done(), "end of the job")
	evs, done := j.Events(last, 0)
	var e struct{ Type string }
	if len(evs) == 1 {
		_ = json.Unmarshal(evs[0], &e)
	}
	if !done || e.Type != protocol.EvJobFinished {
		t.Errorf("after the record was written: %d events, last %q, done %v", len(evs), e.Type, done)
	}
}

// stallAfter ends a wait on a daemon that is stalled for good, as it is without the fix; an
// answer that comes is not timed by it.
const stallAfter = 20 * time.Second
