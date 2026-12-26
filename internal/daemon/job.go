package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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
	Dir    string // by its real path
	Given  string // Dir as the client spelled it
	// Request is the submit's params as received (Build, Args and Env included).
	Request protocol.SubmitParams

	d       *Daemon
	owner   *session // the submitting connection, for env/ask; nil once it has gone
	start   time.Time
	rec     Recording    // the job's record, teed every event; nil when not recorded
	secrets *secrets.Set // masked in every event; nil masks nothing

	ctx       context.Context // the runner's; ended once the job is cancelled
	cancel    context.CancelCauseFunc
	controlMu sync.Mutex // serialises suspend and resume

	// mu guards what follows. It is held for memory work only, never across a write to a client
	// or the settling of the job's record (finish), and no other lock of the daemon or of a
	// session is taken under it (Daemon's lock order).
	mu          sync.Mutex
	log         eventLog
	transient   []int64       // seqs of the output events still held, oldest first
	passed      []int64       // seqs of the quiet events still held (passed cases, quiet nested containers), oldest first
	outBytes    int64         // their bytes
	outPeak     int64         // the most outBytes reached (logged when the job settles)
	logBytes    atomic.Int64  // bytes of every event still in log; written under mu
	changed     chan struct{} // closed and replaced on every append and stream advance someone waits for
	watched     bool          // someone took changed to wait on since it was made
	stalledAt   int64         // the streams\' lowest sent seq when an emitter last stopped waiting for them
	settling    bool          // job-finished is being recorded: nothing more is appended but it
	finished    bool          // job-finished is appended
	waits       bool          // it waits its turn and has read nothing of its project (Waits)
	outcome     protocol.JobOutcome
	done        chan struct{}
	lastEventAt time.Time
	suspendedAt time.Time     // zero while running
	runnable    chan struct{} // closed while not suspended
	control     func(suspend bool) error
	subs        map[*stream]struct{}
	// updatesOff is the submitting client's off switch for the background update: it holds the
	// update off until the job ends, connected or not.
	updatesOff string
}

func newJob(d *Daemon, id int64, p protocol.SubmitParams, owner *session, now time.Time) *Job {
	runnable := make(chan struct{})
	close(runnable)
	off := ""
	if owner != nil {
		owner.mu.Lock()
		off = owner.updatesOff
		owner.mu.Unlock()
	}
	return &Job{
		ID: id, Origin: p.Origin, Verb: p.Verb, Dir: p.Dir, Request: p, updatesOff: off,
		d: d, owner: owner, start: now,
		changed: make(chan struct{}), done: make(chan struct{}), runnable: runnable, stalledAt: -1,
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
	if j.settling {
		return
	}
	j.appendLocked(e)
	if j.outBytes > maxJobOutputBytes && (transient(e) || lingering(j, e)) {
		j.awaitStreamsLocked()
	}
}

// streamStall is how long an emitter waits for a stream that sends nothing (a client stopped,
// or gone without closing) before the job lets its events pile up instead.
var streamStall = 10 * time.Second

// awaitStreamsLocked holds the emitter of a transient event while the job holds more than
// maxJobOutputBytes of them that an attached stream has yet to send: a client slower than the run
// (one printing a million cases, -O jsonl) slows the run, as a pipe would, rather than have the
// job hold every case it has not sent. A stream that makes no progress for streamStall is no
// longer waited for.
func (j *Job) awaitStreamsLocked() {
	low := func() int64 {
		l := j.log.last
		for s := range j.subs {
			l = min(l, s.sent)
		}
		return l
	}
	mark := low()
	if mark == j.stalledAt {
		return // the streams have sent nothing since one was last given up on
	}
	timer := time.NewTimer(streamStall)
	defer timer.Stop()
	for j.outBytes > maxJobOutputBytes && len(j.subs) > 0 && !j.finished {
		ch := j.changedLocked()
		j.mu.Unlock()
		stalled := false
		select {
		case <-ch:
		case <-timer.C:
			stalled = true
		}
		j.mu.Lock()
		if l := low(); l != mark {
			mark = l
			timer.Reset(streamStall) // Go 1.23 timers: no stale tick to drain
		} else if stalled {
			j.stalledAt = mark
			return
		}
	}
}

// appendLocked records e and appends it to the job's stream; it returns its seq.
func (j *Job) appendLocked(e protocol.JobEvent) int64 {
	e, raw := j.nextLocked(e)
	if j.rec != nil {
		j.rec.Consume(e)
	}
	j.publishLocked(e, raw)
	return j.log.last
}

// nextLocked is e as the job's next event, with its encoding. Every event of a job passes here
// before it is recorded or fanned out, so it is where the job's secrets are masked: the replay
// log, the journal's record and transcript, and every observer see the masked event.
func (j *Job) nextLocked(e protocol.JobEvent) (protocol.JobEvent, json.RawMessage) {
	seq := j.log.last + 1
	protocol.Stamp(e, j.ID, seq)
	raw, err := json.Marshal(e)
	if err != nil {
		// A runner bug; say so in the stream rather than lose the slot.
		raw, _ = json.Marshal(protocol.Stamp(&protocol.Note{Text: fmt.Sprintf("unencodable %s event: %v", e.EventType(), err)}, j.ID, seq))
	}
	return j.mask(e, raw)
}

// publishLocked appends e, encoded as raw by nextLocked, to the replay log and fans it out.
func (j *Job) publishLocked(e protocol.JobEvent, raw json.RawMessage) {
	_, isCase := e.(*protocol.TestCase)
	q := quiet(e)
	seq := j.log.append(raw, isCase && q)
	j.logBytes.Add(int64(len(raw)))
	if transient(e) || lingering(j, e) {
		if q {
			j.passed = append(j.passed, seq)
		} else {
			j.transient = append(j.transient, seq)
		}
		j.outBytes += int64(len(raw))
		j.outPeak = max(j.outPeak, j.outBytes)
		j.trimOutputLocked()
	}
	j.lastEventAt = j.d.now()
	j.d.observe(j, e, raw)
	j.broadcastLocked()
}

// maxJobOutputBytes bounds the transient events a job holds in memory (for late attachers and
// for 64 retained jobs after it): its output lines and the cases that passed or were skipped. A
// suite printing ten million lines, or running a million cases, would otherwise pin gigabytes.
// Past it the oldest are let go once every attached stream has sent them, so a live follower
// misses nothing; a late attacher skips them (the run's details transcript keeps the output,
// within its own cap, and its tests.jsonl every case). Structural events, failed cases among
// them, are always kept.
var maxJobOutputBytes int64 = 8 << 20

// transient says whether e is an event a job may let go once sent (see maxJobOutputBytes): an
// output line, a case that passed or was skipped, or a nested container that failed nothing
// (guava's suites of suites report half a million). Outermost containers stay, for a dashboard
// that joins a job in flight.
func transient(e protocol.JobEvent) bool {
	switch e.(type) {
	case *protocol.Output, *protocol.SidecarOutput, *protocol.AppOutput:
		return true
	}
	return quiet(e)
}

// lingering says whether e may be let go in a dev session's job, which runs a build on every
// change for as long as it lives: every event but the session's own (its processes' lifecycle,
// readiness) and the job's first and last. A build's events then cost the session's memory only
// until a late attacher would have had them, as output lines do in any job.
func lingering(j *Job, e protocol.JobEvent) bool {
	if j.Verb != protocol.VerbDev {
		return false
	}
	switch e.(type) {
	case *protocol.JobStarted, *protocol.JobFinished, *protocol.SidecarStarted, *protocol.SidecarReady, *protocol.SidecarExited,
		*protocol.AppStarted, *protocol.AppExited, *protocol.DevReady:
		return false
	}
	return true
}

// quiet says whether e is a passed or skipped case or a quiet nested container: let go as soon as
// every attached stream has sent it.
func quiet(e protocol.JobEvent) bool {
	switch ev := e.(type) {
	case *protocol.TestCase:
		return ev.Result.Outcome != protocol.TestFailed && ev.Result.Outcome != protocol.TestAborted
	case *protocol.TestContainer:
		return len(ev.Result.Container) > 1 && ev.Result.Failed == 0
	}
	return false
}

// trimOutputLocked lets the oldest held transient events go while the job holds more than
// maxJobOutputBytes of them and every stream has sent them; and, while a stream is attached, every
// passed case all of them have sent (a suite of millions keeps none).
func (j *Job) trimOutputLocked() {
	low := j.log.last // every stream has sent up to here
	for s := range j.subs {
		low = min(low, s.sent)
	}
	free := func(seq int64) {
		n := int64(j.log.drop(seq))
		j.outBytes -= n
		j.logBytes.Add(-n)
	}
	np := 0
	if len(j.subs) > 0 {
		for ; np < len(j.passed) && j.passed[np] <= low; np++ {
			free(j.passed[np])
		}
	}
	no := 0
	for j.outBytes > maxJobOutputBytes {
		var seq int64
		out := no < len(j.transient) && (np >= len(j.passed) || j.transient[no] < j.passed[np])
		switch {
		case out:
			seq = j.transient[no]
		case np < len(j.passed):
			seq = j.passed[np]
		}
		if seq == 0 || seq > low {
			break // nothing held, or a stream has yet to send it
		}
		free(seq)
		if out {
			no++
		} else {
			np++
		}
	}
	j.transient = compactPrefix(j.transient, no)
	j.passed = compactPrefix(j.passed, np)
}

// compactPrefix is q without its first n, its array let go once mostly unused.
func compactPrefix(q []int64, n int) []int64 {
	q = q[n:]
	if cap(q) > 1024 && len(q) < cap(q)/4 {
		q = append([]int64(nil), q...)
	}
	return q
}

// broadcastLocked wakes whoever waits for the job to change. Nobody waiting, it does nothing: a
// stream busy writing a suite's million cases is not woken (nor a channel made) for each.
func (j *Job) broadcastLocked() {
	if !j.watched {
		return
	}
	close(j.changed)
	j.changed = make(chan struct{})
	j.watched = false
}

// changedLocked is the channel the next change closes, for a caller about to wait on it.
func (j *Job) changedLocked() chan struct{} {
	j.watched = true
	return j.changed
}

// lastSeq is the seq of the newest event.
func (j *Job) lastSeq() int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.log.last
}

// finish settles the job: job-finished with the outcome is recorded, which writes the run's
// files, and then appended, so whoever sees it finds the run on disk. The record settles outside
// the job's lock (the disk, and another daemon's lock on the workspace's history, take as long as
// they take); until it has, the job reads as running and takes no other event. Only the first
// call counts.
func (j *Job) finish(o protocol.JobOutcome) {
	j.mu.Lock()
	if j.settling {
		j.mu.Unlock()
		return
	}
	j.settling = true
	e, raw := j.nextLocked(&protocol.JobFinished{Outcome: o})
	j.mu.Unlock()
	if j.rec != nil {
		j.rec.Consume(e)
	}
	j.mu.Lock()
	j.publishLocked(e, raw)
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

// Waits says that the job waits its turn and nothing it read of its project so far is in its
// outcome; until Begin, the same job asked for again is this one (Daemon.SubmitOrJoin). A runner
// that never says so has its jobs joined by nobody.
func (j *Job) Waits() { j.setWaits(true) }

// Begin says that the job's turn has come: it reads its project from here on.
func (j *Job) Begin() { j.setWaits(false) }

func (j *Job) setWaits(on bool) {
	j.mu.Lock()
	j.waits = on
	j.mu.Unlock()
}

// joinable reports whether the job has still to begin. Asked under the lock Begin takes: whatever
// was written before a yes is there when the job reads.
func (j *Job) joinable() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.waits && !j.settling && j.ctx.Err() == nil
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

// WaitRunnable blocks while the job is suspended, or until ctx ends. A job no daemon made (a
// pipeline's test) is never suspended.
func (j *Job) WaitRunnable(ctx context.Context) error {
	j.mu.Lock()
	ch := j.runnable
	j.mu.Unlock()
	if ch == nil {
		return ctx.Err()
	}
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
	settling, suspended, control := j.settling, !j.suspendedAt.IsZero(), j.control
	j.mu.Unlock()
	switch {
	case settling:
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
	if j.settling {
		return false, 0, "job has finished"
	}
	if suspend {
		j.suspendedAt = j.d.now()
		j.runnable = make(chan struct{})
		return true, j.appendLocked(&protocol.JobSuspended{}), ""
	}
	held := j.d.now().Sub(j.suspendedAt)
	j.suspendedAt = time.Time{}
	close(j.runnable)
	return true, j.appendLocked(&protocol.JobResumed{SuspendedMs: held.Milliseconds()}), ""
}

// AskEnv asks the submitting client for environment variables the request did not carry
// (env/ask). Every event emitted before the call reaches that client first. A name absent from
// the answer is unset.
func (j *Job) AskEnv(ctx context.Context, names []string) (map[string]string, error) {
	j.mu.Lock()
	owner, settling := j.owner, j.settling
	j.mu.Unlock()
	if settling {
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

// followBatch and followBatchBytes bound one write of a stream: its events and their bytes.
const (
	followBatch      = 512
	followBatchBytes = 256 << 10
)

// subscribe registers a stream of the job's events from fromSeq to conn: from then on the job
// lets go no transient event the stream has yet to send. stream writes them.
func (j *Job) subscribe(conn *rpc.Conn, fromSeq int64) *stream {
	if fromSeq < 1 {
		fromSeq = 1
	}
	s := &stream{conn: conn, sent: fromSeq - 1}
	j.mu.Lock()
	j.subs[s] = struct{}{}
	j.mu.Unlock()
	return s
}

// follow writes the job's events from fromSeq to conn, in order, until the job settles and its
// last event is written. It returns early when conn closes, a write fails, or stop is closed
// (errStopped).
func (j *Job) follow(conn *rpc.Conn, fromSeq int64, stop <-chan struct{}, failedCasesOnly bool) error {
	return j.stream(j.subscribe(conn, fromSeq), stop, failedCasesOnly)
}

// stream writes the events of s, a stream subscribe registered, as follow does, and unregisters it.
func (j *Job) stream(s *stream, stop <-chan struct{}, failedCasesOnly bool) error {
	conn := s.conn
	var raws []json.RawMessage
	defer func() {
		j.mu.Lock()
		delete(j.subs, s)
		j.broadcastLocked()
		j.mu.Unlock()
	}()
	for {
		// One write's events are picked under the lock, by reference to their bytes, and the
		// lock is not held while they are written. The stream keeps no slice of the log itself:
		// a view of its array, held across a slow client's writes, would keep alive every event
		// the job lets go meanwhile once the log is compacted into a new array (up to the
		// maxJobOutputBytes held again, unaccounted).
		j.mu.Lock()
		evs := j.log.events[j.log.after(s.sent):]
		raws = raws[:0]
		n, size, last := 0, 0, s.sent
		for ; n < len(evs) && n < followBatch && size < followBatchBytes; n++ {
			ev := evs[n]
			// nil: a transient event let go before this stream attached
			if ev.raw != nil && !(failedCasesOnly && ev.passedCase) {
				raws = append(raws, ev.raw)
				size += len(ev.raw)
			}
			last = ev.seq
		}
		finished := j.finished
		var changed chan struct{}
		if n == 0 {
			changed = j.changedLocked()
		}
		j.mu.Unlock()
		if n > 0 {
			// Written in batches: one write per batch, not per event.
			err := conn.NotifyBatch(protocol.MethodJobEvent, raws)
			clear(raws) // the bytes are the log's to let go
			if err != nil {
				return err
			}
			j.mu.Lock()
			s.sent = last
			j.trimOutputLocked()
			j.broadcastLocked()
			j.mu.Unlock()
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
		changed := j.changedLocked()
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

// Secrets is what the job's events have masked: its declared secret values (Config.Secrets). A
// runner that learns of more adds them before the work they belong to says anything.
func (j *Job) Secrets() *secrets.Set { return j.secrets }

// mask is e and its encoding raw with the job's secrets masked: as they came when they hold none,
// else the masked encoding and the event decoded from it.
func (j *Job) mask(e protocol.JobEvent, raw json.RawMessage) (protocol.JobEvent, json.RawMessage) {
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

// heldBytes is the size of the events the job holds. It takes no lock.
func (j *Job) heldBytes() int64 { return j.logBytes.Load() }
