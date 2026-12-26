package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// The in-process face of the daemon: what its HTTP surface and MCP server (internal/front) call
// instead of a socket session. Every method answers what the equivalent client-contract method
// would, with the same errors (rpc codes).

// Status answers daemon/status.
func (d *Daemon) Status() protocol.StatusResult { return d.status() }

// Version is this daemon's version.
func (d *Daemon) Version() string { return d.cfg.Version }

// Identity is this daemon process's identity (as daemon/status reports it).
func (d *Daemon) Identity() protocol.DaemonIdentity { return d.status().Identity }

// Started is when this daemon started.
func (d *Daemon) Started() int64 { return d.started.UnixMilli() }

// Submit starts a job with no submitting connection: a detached submit. The job cannot ask for
// environment variables (env/ask is refused unsupported), so callers pass the variables a run
// needs in p.Env.
func (d *Daemon) Submit(p protocol.SubmitParams) (*Job, error) {
	j, _, err := d.submit(nil, p, nil)
	if err != nil {
		return nil, err
	}
	return j, nil
}

// SubmitOrJoin is Submit, unless a job same accepts still waits its turn: that job then, and true.
// One that has begun is not joined: it may have read a file before the caller's last edit of it. The
// new job runs after it (the runner holds jobs of a workspace apart) and takes from the cache what
// still holds.
func (d *Daemon) SubmitOrJoin(p protocol.SubmitParams, same func(live protocol.SubmitParams) bool) (*Job, bool, error) {
	d.joins.Lock()
	defer d.joins.Unlock()
	for _, j := range d.LiveJobs() {
		if same(j.Request) && j.joinable() { // joinable last: it decides
			return j, true, nil
		}
	}
	j, err := d.Submit(p)
	return j, false, err
}

// Job is a live or retained job; nil when unknown or forgotten.
func (d *Daemon) Job(id int64) *Job { return d.job(id) }

// LiveJobs is every job still running, by id.
func (d *Daemon) LiveJobs() []*Job {
	js := d.liveJobList()
	slices.SortFunc(js, func(a, b *Job) int { return int(a.ID - b.ID) })
	return js
}

// Cancel answers job/cancel.
func (d *Daemon) Cancel(p protocol.CancelParams) (protocol.CancelResult, error) {
	r, err := (&session{d: d}).cancel(p)
	if err != nil {
		return protocol.CancelResult{}, err
	}
	return r.(protocol.CancelResult), nil
}

// Control answers job/suspend (suspend true) and job/resume.
func (d *Daemon) Control(job int64, suspend bool) protocol.ControlResult {
	j := d.job(job)
	if j == nil {
		return protocol.ControlResult{Job: job, Applied: false, Note: "unknown or forgotten job"}
	}
	var (
		applied bool
		note    string
	)
	if suspend {
		applied, _, note = j.suspend()
	} else {
		applied, _, note = j.resume()
	}
	return protocol.ControlResult{Job: job, Applied: applied, Note: note}
}

// ProjectInfo answers project/info.
func (d *Daemon) ProjectInfo(ctx context.Context, p protocol.ProjectInfoParams) (protocol.ProjectInfo, error) {
	if d.cfg.Project == nil {
		return protocol.ProjectInfo{}, rpc.Errorf(rpc.CodeUnsupported, "this jkd cannot read projects yet")
	}
	return d.cfg.Project.ProjectInfo(ctx, p)
}

// History is the daemon's history reader; nil when it keeps none.
func (d *Daemon) History() HistoryReader { return d.cfg.History }

// Observe registers f to hear every event of every job as it is appended: the job, the event's
// type and its encoded object (job, seq and type included). f runs under the job's lock, in seq
// order, so it must not block or call back into the job; publishing to a non-blocking hub is
// what it is for. Register observers before Serve.
func (d *Daemon) Observe(f func(job *Job, eventType string, raw json.RawMessage)) {
	d.obsMu.Lock()
	d.observers = append(d.observers, f)
	d.obsMu.Unlock()
}

func (d *Daemon) observe(j *Job, e protocol.JobEvent, raw json.RawMessage) {
	d.obsMu.RLock()
	obs := d.observers
	d.obsMu.RUnlock()
	for _, f := range obs {
		f(j, e.EventType(), raw)
	}
}

// observerSet is embedded in Daemon.
type observerSet struct {
	obsMu     sync.RWMutex
	observers []func(*Job, string, json.RawMessage)
}

// Events returns the job's events with seq > afterSeq, at most max (0: all), and whether the job
// has settled with the returned events reaching its last one. Transient events the job let go
// (maxJobOutputBytes) are skipped and do not count against max, so a page can be empty while the
// job runs although it has emitted past afterSeq; NextEvents waits then.
func (j *Job) Events(afterSeq int64, max int) ([]json.RawMessage, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.eventsLocked(afterSeq, max)
}

func (j *Job) eventsLocked(afterSeq int64, max int) (out []json.RawMessage, done bool) {
	i := j.log.after(afterSeq)
	for ; i < len(j.log.events) && (max <= 0 || len(out) < max); i++ {
		if raw := j.log.events[i].raw; raw != nil {
			out = append(out, raw)
		}
	}
	return out, j.finished && i == len(j.log.events)
}

// NextEvents is Events for a reader that follows the job: it blocks until there is an event to
// return, the job has settled (done), or ctx ends. An event let go before the reader came to it
// is not one: the reader waits for the next that is held.
func (j *Job) NextEvents(ctx context.Context, afterSeq int64, max int) (events []json.RawMessage, done bool, err error) {
	for {
		j.mu.Lock()
		events, done = j.eventsLocked(afterSeq, max)
		if len(events) > 0 || done {
			j.mu.Unlock()
			return events, done, nil
		}
		// Nothing up to the newest event is held for this reader.
		afterSeq = j.log.last
		changed := j.changedLocked()
		j.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

// LastSeq is the seq of the job's newest event.
func (j *Job) LastSeq() int64 { return j.lastSeq() }

// Summary is the job as daemon/status lists it; a settled job is reported with state "finished".
func (j *Job) Summary() protocol.JobSummary {
	if s, live := j.summary(); live {
		return s
	}
	return protocol.JobSummary{Job: j.ID, Verb: j.Verb, Dir: j.Dir, State: protocol.JobFinishedState, Since: j.start.UnixMilli()}
}

// Stopping is closed when the daemon begins to stop: a runner that would otherwise run until
// cancelled (a dev session) ends then, so a drain does not wait for it.
func (j *Job) Stopping() <-chan struct{} { return j.d.stopping }

// Recorded is the job's journal record handle (build number, files); nil when not recorded.
func (j *Job) Recorded() Recording { return j.rec }

// ErrNoJob is returned for a job id the daemon does not know.
var ErrNoJob = errors.New("unknown job")
