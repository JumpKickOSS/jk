package daemon

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// A job is joined only from its Waits to its Begin, and neither once cancelled nor when it is
// another job.
func TestJoinAJobThatWaits(t *testing.T) {
	step := make(chan string)
	h := startDaemon(t, func(c *Config) {
		c.Runner = RunnerFunc(func(ctx context.Context, j *Job, _ func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			for {
				select {
				case s := <-step:
					switch s {
					case "waits":
						j.Waits()
					case "begin":
						j.Begin()
					case "end":
						return protocol.JobOutcome{}, nil
					}
					step <- "done"
				case <-j.d.stopping:
					return protocol.JobOutcome{}, ctx.Err()
				}
			}
		})
	})
	p := protocol.SubmitParams{Verb: "build", Dir: t.TempDir(), Detach: true}
	job, err := h.d.Submit(p)
	if err != nil {
		t.Fatal(err)
	}
	say := func(s string) {
		step <- s
		<-step
	}
	yes := func(protocol.SubmitParams) bool { return true }
	joinable := func() bool { return job.joinable() }
	if joinable() {
		t.Error("a job whose runner said nothing is joined")
	}
	say("waits")
	if got, joined, err := h.d.SubmitOrJoin(p, yes); err != nil || !joined || got != job {
		t.Errorf("a job that waits: %v %v %v", got, joined, err)
	}
	say("begin")
	if joinable() {
		t.Error("a job that began is joined")
	}
	say("waits")
	job.Cancel(errClientCancelled)
	if joinable() {
		t.Error("a cancelled job is joined")
	}
	step <- "end"
	<-job.Done()
	if joinable() {
		t.Error("a settled job is joined")
	}
}

// Whatever a caller wrote before it asked is what the job it is given reads, however the asking
// falls against the job's begin; jobs run one at a time, as a workspace's do.
func TestAJoinedJobReadsWhatWasThere(t *testing.T) {
	var input atomic.Int64
	var read sync.Map // job id → the input it read
	var turn sync.Mutex
	h := startDaemon(t, func(c *Config) {
		c.Retain = 10000
		c.Runner = RunnerFunc(func(_ context.Context, j *Job, _ func(protocol.JobEvent)) (protocol.JobOutcome, error) {
			j.Waits()
			turn.Lock()
			defer turn.Unlock()
			j.Begin()
			read.Store(j.ID, input.Load())
			time.Sleep(200 * time.Microsecond) // its work, when joining it is too late
			return protocol.JobOutcome{}, nil
		})
	})
	p := protocol.SubmitParams{Verb: "build", Dir: t.TempDir(), Detach: true}
	var joins atomic.Int64
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 200 {
				wrote := input.Add(1)
				j, joined, err := h.d.SubmitOrJoin(p, func(protocol.SubmitParams) bool { return true })
				if err != nil {
					t.Error(err)
					return
				}
				if joined {
					joins.Add(1)
				}
				<-j.Done()
				if got, _ := read.Load(j.ID); got.(int64) < wrote {
					t.Errorf("job %d (joined %v) read %d, written before it was asked for: %d", j.ID, joined, got, wrote)
				}
			}
		})
	}
	wg.Wait()
	if joins.Load() == 0 {
		t.Error("no job was joined: nothing was tried")
	}
}
