package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// flushWait bounds how long a control answer (or an env/ask) waits for this connection's
// streams to write the events that precede it.
const flushWait = 2 * time.Second

// ErrJobFinished is returned by AskEnv on a job that already settled.
var ErrJobFinished = errors.New("job has finished")

// Job is one submitted job: its request, its event log (the replay buffer for late attachers),
// its control state and, once settled, its outcome. A runner reads the request fields and calls
// Emit, AskEnv, SetControl and WaitRunnable; the rest is the daemon's.
type Job struct {
	ID     int64
	Origin string
	Verb   string
	Dir    string
	// Request is the submit's params as received (Build, Args and Env included).
	Request protocol.SubmitParams

	d       *Daemon
	owner   *session // the submitting connection, for env/ask; nil once it has gone
	start   time.Time
	rec     Recording    // the job's record, teed every event; nil when not recorded
	secrets *secrets.Set // masked in every event; nil masks nothing

	cancel    context.CancelCauseFunc
	controlMu sync.Mutex // serialises suspend and resume

	mu          sync.Mutex
	log         []json.RawMessage // log[i] has seq i+1; nil once an output event was let go
	outKept     []int             // indexes in log of the output events still held, oldest first
	outBytes    int64             // their bytes
	logBytes    int64             // bytes of every event still in log
	changed     chan struct{}     // closed and replaced on every append and on every stream advance
	finished    bool
	outcome     protocol.JobOutcome
	done        chan struct{}
	lastEventAt time.Time
	suspendedAt time.Time     // zero while running
	runnable    chan struct{} // closed while not suspended
	control     func(suspend bool) error
	subs        map[*stream]struct{}
}

func newJob(d *Daemon, id int64, p protocol.SubmitParams, owner *session, now time.Time) *Job {
	runnable := make(chan struct{})
	close(runnable)
	return &Job{
		ID: id, Origin: p.Origin, Verb: p.Verb, Dir: p.Dir, Request: p,
		d: d, owner: owner, start: now,
		changed: make(chan struct{}), done: make(chan struct{}), runnable: runnable,
		subs: map[*stream]struct{}{},
	}
}

// Started is when the job was admitted.
func (j *Job) Started() time.Time { return j.start }

// Emit appends an event to the job's stream: it is stamped with the job id, the next seq and its
// type token, and reaches every attached client in order. Events after the job settled are
// dropped. The event must not be reused by the caller.
func (j *Job) Emit(e protocol.JobEvent) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.finished {
		return
	}
	j.appendLocked(e)
}

// appendLocked appends e and returns its seq and the event as recorded. It is the one place a
// job's events are recorded and fanned out, so it is where the job's secrets are masked: the
// replay log, the journal's record and transcript, and every observer see the masked event.
func (j *Job) appendLocked(e protocol.JobEvent) (int64, protocol.JobEvent) {
	seq := int64(len(j.log)) + 1
	protocol.Stamp(e, j.ID, seq)
	raw, err := json.Marshal(e)
	if err != nil {
		// A runner bug; say so in the stream rather than lose the slot.
		raw, _ = json.Marshal(protocol.Stamp(&protocol.Note{Text: fmt.Sprintf("unencodable %s event: %v", e.EventType(), err)}, j.ID, seq))
	}
	e, raw = j.mask(e, raw)
	j.log = append(j.log, raw)
	j.logBytes += int64(len(raw))
	if _, ok := e.(*protocol.Output); ok {
		j.outKept = append(j.outKept, len(j.log)-1)
		j.outBytes += int64(len(raw))
		j.trimOutputLocked()
	}
	j.lastEventAt = j.d.now()
	if j.rec != nil {
		j.rec.Consume(e)
	}
	j.d.observe(j, e, raw)
	j.broadcastLocked()
	return seq, e
}

// maxJobOutputBytes bounds the output events a job holds in memory (for late attachers and for
// 64 retained jobs after it): a suite printing ten million lines would otherwise pin gigabytes.
// Past it the oldest are let go once every attached stream has sent them, so a live follower
// misses nothing; a late attacher skips them (the run's details transcript keeps them, within
// its own cap). Structural events are always kept.
var maxJobOutputBytes int64 = 8 << 20

// trimOutputLocked lets the oldest held output events go while the job holds more than
// maxJobOutputBytes of them and every stream has sent them.
func (j *Job) trimOutputLocked() {
	for j.outBytes > maxJobOutputBytes && len(j.outKept) > 0 {
		i := j.outKept[0]
		for s := range j.subs {
			if s.sent <= int64(i) {
				return // a stream has yet to send it
			}
		}
		j.outBytes -= int64(len(j.log[i]))
		j.logBytes -= int64(len(j.log[i]))
		j.log[i] = nil
		j.outKept = j.outKept[1:]
	}
}

func (j *Job) broadcastLocked() {
	close(j.changed)
	j.changed = make(chan struct{})
}

// lastSeq is the seq of the newest event.
func (j *Job) lastSeq() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return int64(len(j.log))
}

// finish appends job-finished with the outcome and settles the job. Only the first call counts.
func (j *Job) finish(o protocol.JobOutcome) {
	j.mu.Lock()
	if j.finished {
		j.mu.Unlock()
		return
	}
	_, e := j.appendLocked(&protocol.JobFinished{Outcome: o})
	j.finished = true
	j.outcome = o
	if f, ok := e.(*protocol.JobFinished); ok {
		j.outcome = f.Outcome // masked: the submit's answer and job/wait carry no secret either
	}
	if !j.suspendedAt.IsZero() {
		j.suspendedAt = time.Time{}
		close(j.runnable)
	}
	j.mu.Unlock()
	close(j.done)
}

// Done is closed when the job has settled.
func (j *Job) Done() <-chan struct{} { return j.done }

// Outcome is the settled outcome; ok is false while the job runs.
func (j *Job) Outcome() (protocol.JobOutcome, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.outcome, j.finished
}

// Cancel asks the job to stop: the runner's context ends with cause.
func (j *Job) Cancel(cause error) {
	if j.cancel != nil {
		j.cancel(cause)
	}
}

// SetControl installs the runner's hook for suspend (true) and resume (false), which stops and
// continues its processes; an error refuses the request. It is called without the job's lock and
// may emit. Without a hook, suspension is cooperative: the runner calls WaitRunnable between
// steps.
func (j *Job) SetControl(f func(suspend bool) error) {
	j.mu.Lock()
	j.control = f
	j.mu.Unlock()
}

// WaitRunnable blocks while the job is suspended, or until ctx ends.
func (j *Job) WaitRunnable(ctx context.Context) error {
	j.mu.Lock()
	ch := j.runnable
	j.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Suspended reports whether the job is suspended.
func (j *Job) Suspended() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return !j.suspendedAt.IsZero()
}

// suspend stops the job; the job-suspended event is the seq returned (0 when not applied).
func (j *Job) suspend() (applied bool, seq int64, note string) {
	return j.setSuspended(true)
}

func (j *Job) resume() (applied bool, seq int64, note string) {
	return j.setSuspended(false)
}

// setSuspended runs the control hook outside the job's lock (it may emit), serialised with other
// control requests by controlMu.
func (j *Job) setSuspended(suspend bool) (bool, int64, string) {
	j.controlMu.Lock()
	defer j.controlMu.Unlock()
	j.mu.Lock()
	finished, suspended, control := j.finished, !j.suspendedAt.IsZero(), j.control
	j.mu.Unlock()
	switch {
	case finished:
		return false, 0, "job has finished"
	case suspend && suspended:
		return false, 0, "already suspended"
	case !suspend && !suspended:
		return false, 0, "not suspended"
	}
	if control != nil {
		if err := control(suspend); err != nil {
			return false, 0, err.Error()
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.finished {
		return false, 0, "job has finished"
	}
	if suspend {
		j.suspendedAt = j.d.now()
		j.runnable = make(chan struct{})
		seq, _ := j.appendLocked(&protocol.JobSuspended{})
		return true, seq, ""
	}
	held := j.d.now().Sub(j.suspendedAt)
	j.suspendedAt = time.Time{}
	close(j.runnable)
	seq, _ := j.appendLocked(&protocol.JobResumed{SuspendedMs: held.Milliseconds()})
	return true, seq, ""
}

// AskEnv asks the submitting client for environment variables the request did not carry
// (env/ask). Every event emitted before the call reaches that client first. A name absent from
// the answer is unset.
func (j *Job) AskEnv(ctx context.Context, names []string) (map[string]string, error) {
	j.mu.Lock()
	owner, finished := j.owner, j.finished
	j.mu.Unlock()
	if finished {
		return nil, ErrJobFinished
	}
	if owner == nil || owner.conn == nil {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "the submitting client has gone")
	}
	if !owner.envAsk() {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "the submitting client does not answer env/ask")
	}
	j.waitFlushed(owner.conn, j.lastSeq())
	res, err := rpc.CallResult[protocol.EnvAskResult](ctx, owner.conn, "env/ask", protocol.EnvAskParams{Job: j.ID, Names: names})
	if err != nil {
		return nil, err
	}
	return res.Vars, nil
}

func (j *Job) dropOwner() {
	j.mu.Lock()
	j.owner = nil
	j.mu.Unlock()
}

// state is the job's state in a status listing.
func (j *Job) summary() (protocol.JobSummary, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.finished {
		return protocol.JobSummary{}, false
	}
	s := protocol.JobSummary{Job: j.ID, Verb: j.Verb, Dir: j.Dir, State: protocol.JobLive, Since: j.start.UnixMilli()}
	if !j.suspendedAt.IsZero() {
		s.State = protocol.JobSuspendedState
	}
	if !j.lastEventAt.IsZero() {
		s.LastEventAt = j.lastEventAt.UnixMilli()
	}
	return s, true
}

// stream is one connection watching one job.
type stream struct {
	conn *rpc.Conn
	sent int64 // seq of the last event written
}

// follow writes the job's events from fromSeq to conn, in order, until the job settles and its
// last event is written. It returns early when conn closes, a write fails, or stop is closed
// (errStopped).
func (j *Job) follow(conn *rpc.Conn, fromSeq int64, stop <-chan struct{}) error {
	if fromSeq < 1 {
		fromSeq = 1
	}
	s := &stream{conn: conn, sent: fromSeq - 1}
	j.mu.Lock()
	j.subs[s] = struct{}{}
	j.mu.Unlock()
	defer func() {
		j.mu.Lock()
		delete(j.subs, s)
		j.broadcastLocked()
		j.mu.Unlock()
	}()
	for {
		j.mu.Lock()
		var batch []json.RawMessage
		if int(s.sent) < len(j.log) {
			batch = j.log[s.sent:]
		}
		changed, finished := j.changed, j.finished
		j.mu.Unlock()
		for _, raw := range batch {
			if raw != nil { // nil: an output event let go before this stream attached
				if err := conn.Notify(context.Background(), protocol.MethodJobEvent, raw); err != nil {
					return err
				}
			}
			j.mu.Lock()
			s.sent++
			j.trimOutputLocked()
			j.broadcastLocked()
			j.mu.Unlock()
		}
		if len(batch) > 0 {
			continue
		}
		if finished {
			return nil
		}
		select {
		case <-changed:
		case <-conn.Done():
			return conn.Err()
		case <-stop:
			return errStopped
		}
	}
}

// waitFlushed waits (at most flushWait) until every stream of this job on conn has written the
// event seq, so an answer or a call on conn does not overtake the events before it.
func (j *Job) waitFlushed(conn *rpc.Conn, seq int64) {
	timer := time.NewTimer(flushWait)
	defer timer.Stop()
	for {
		j.mu.Lock()
		behind := false
		for s := range j.subs {
			if s.conn == conn && s.sent < seq {
				behind = true
				break
			}
		}
		changed := j.changed
		j.mu.Unlock()
		if !behind {
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			return
		case <-conn.Done():
			return
		}
	}
}

// mask is e and its encoding raw with the job's secrets masked: as they came when they hold none,
// else the masked encoding and the event decoded from it.
func (j *Job) mask(e protocol.JobEvent, raw json.RawMessage) (protocol.JobEvent, json.RawMessage) {
	if j.secrets == nil {
		return e, raw
	}
	masked := j.secrets.JSON(raw)
	if bytes.Equal(masked, raw) {
		return e, raw
	}
	me, err := protocol.DecodeJobEvent(masked)
	if err != nil {
		// Never let the secret through: the stream keeps the masked bytes, the record a note.
		return protocol.Stamp(&protocol.Note{Text: fmt.Sprintf("%s event could not be masked: %v", e.EventType(), err)}, j.ID, e.Header().Seq), masked
	}
	if b, err := json.Marshal(me); err == nil {
		masked = b // the event's own field order
	}
	return me, masked
}

// heldBytes is the size of the events the job holds.
func (j *Job) heldBytes() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.logBytes
}
