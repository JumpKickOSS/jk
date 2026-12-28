package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/phases"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// Shutdown modes (daemon/shutdown.mode).
const (
	ModeDrain = "drain"
	ModeNow   = "now"
)

const (
	defaultRetain      = 64
	defaultRetainBytes = 32 << 20
	forcedExitGrace    = 5 * time.Second
	sessionCloseGrace  = 2 * time.Second
	// sessionEndGrace is how long a stop waits past that for a closed connection's handlers,
	// their contexts cancelled, before it goes on without them.
	sessionEndGrace = 5 * time.Second
	// jobCancelGrace is how long a cancelled submit waits for its job to settle before answering.
	jobCancelGrace = 10 * time.Second
	// defaultHelloTimeout is how long a new connection may take to say hello.
	defaultHelloTimeout = 10 * time.Second
	// defaultMaintainAfter is the quiet after the last job that makes an idle boundary.
	defaultMaintainAfter = 10 * time.Second
	// maintainYields is how many housekeeping passes in a row may yield to a job before the next
	// runs to the end: an agent looping short builds would otherwise keep every pass from
	// finishing (the reference engine's rule).
	maintainYields = 3
)

// Config configures a Daemon.
type Config struct {
	Listener transport.Listener // required: the won election and bound endpoint
	Version  string             // this jkd's version; a connect hello must match it
	BuildID  string             // optional build identity (e.g. the commit)
	Packs    []string           // pack names this daemon serves, for hello and status
	// Runner runs every verb but VerbSelftest. Nil: such submits are answered unsupported.
	Runner JobRunner
	// Project answers project/info. Nil: answered unsupported.
	Project ProjectReader
	// Deps answers the deps/* family (tree, why, outdated, edit). Nil: answered unsupported.
	Deps DepsService
	// Ops answers the housekeeping family (clean, storage, toolchains, explain, affected). Nil:
	// answered unsupported.
	Ops OpsService
	// Projects answers project/templates, project/new, project/lint and project/import. Nil:
	// answered unsupported.
	Projects ProjectService
	// Ide answers ide/model and deps/sync. Nil: answered unsupported.
	Ide IdeService
	// Journal records every job but VerbSelftest; nil records none.
	Journal JobJournal
	// Secrets is the secret values of a job, asked once at submit: every event the job appends
	// (and so its record, its transcript and every client stream) has them masked. Nil masks
	// nothing.
	Secrets func(*Job) *secrets.Set
	// History answers history/*, tests/flaky, tests/slowest and steps/slowest. Nil: answered
	// unsupported ("this jkd keeps no history").
	History HistoryReader
	// StatusExtra, when set, adds what only the build pipeline knows to daemon/status (memory
	// budget and leases, pack hosts, workers).
	StatusExtra func(*protocol.StatusResult)
	// IdleTimeout stops the daemon after this long with no client connected, no job running and
	// nothing held (Holds). Zero never stops it.
	IdleTimeout time.Duration
	// Holds, when set, names what the daemon still keeps that a successor could not read back
	// from disk: a running pack host or worker, a graph in memory, an open HTTP request. While
	// it names anything the idle countdown starts over instead of stopping the daemon.
	Holds func() []string
	// Maintain, when set, runs housekeeping (the cache's retention) at an idle boundary:
	// MaintainAfter after the last job settled, and once after start. A job that arrives cancels
	// its ctx; after maintainYields passes in a row yielded, the next one runs to the end.
	Maintain func(ctx context.Context)
	// MaintainAfter is the quiet that makes an idle boundary; zero means 10 seconds.
	MaintainAfter time.Duration
	// AtIdle, when set, runs at an idle boundary (the quiet after the last job, the idle timeout
	// before the daemon stops, and whenever RunAtIdle is called) while no job runs and none can
	// start. True asks the daemon to stop (drain) when no client holds a session; one that does is
	// taken over by its next client of another version.
	AtIdle func() bool
	// UpdateNow answers daemon/update: a client's ask that jk be updated now for a project of a
	// newer form, swapped in through RunAtIdle as the background update's is. Nil: this daemon
	// does not update jk (UpdateOff says why).
	UpdateNow func(ctx context.Context, p protocol.UpdateParams) protocol.UpdateResult
	// UpdateOff is why this daemon does not update jk, when UpdateNow is nil.
	UpdateOff string
	// Retain is how many settled jobs are kept for late attachers; zero means 64.
	Retain int
	// RetainBytes bounds the events the settled jobs kept hold together (the newest is always
	// kept); zero means 32 MiB. Their runs stay in the journal.
	RetainBytes int64
	// HelloTimeout closes a connection that has not said hello by then; zero means 10 seconds.
	HelloTimeout time.Duration
	// Logger receives the daemon's structured log; nil discards it.
	Logger *slog.Logger
	// LogPath is reported by daemon/status.
	LogPath string
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	// afterFunc starts the idle countdown, a drain's deadline and the graces the sessions have to
	// close; nil means time.AfterFunc.
	// Tests pass a clock they drive.
	afterFunc func(time.Duration, func()) stopper
}

// stopper is a countdown afterFunc started; *time.Timer is one.
type stopper interface{ Stop() bool }

func realAfterFunc(d time.Duration, f func()) stopper { return time.AfterFunc(d, f) }

// Daemon serves the client contract on one listener.
//
// Lock order: joins, then admit; then mu, a Job's mu or a session's mu, one at a time and never one
// under another. ids is held alone. What needs a job's or a session's state takes the list under mu, lets mu go, and
// asks each one: a job busy with its own lock then holds up whoever asks about that job, never
// the daemon. Under a Job's mu only the observers' and the journal's own locks are taken.
type Daemon struct {
	cfg      Config
	log      *slog.Logger
	started  time.Time
	identity string
	gate     *sched.Gate
	selftest JobRunner

	mu        sync.Mutex
	sessions  map[*session]struct{}
	jobs      map[int64]*Job
	settled   []int64 // settled job ids, oldest first, for retention
	liveJobs  int
	idleTimer stopper
	idleGen   int64

	maintTimer  *time.Timer
	maintCancel context.CancelFunc // the running pass's, nil when none runs
	maintMust   bool               // the running pass does not yield to a job
	maintYields int                // passes in a row a job cancelled
	maintDue    bool               // the countdown ended while a pass still ran: arm again when it ends
	maintWG     sync.WaitGroup

	active atomic.Int64 // requests in flight, all sessions

	// admit is held for reading while a job registers and for writing while AtIdle runs.
	admit sync.RWMutex

	// joins is held while SubmitOrJoin looks for the job and submits it, so two callers of one job
	// at once get one.
	joins sync.Mutex

	// ids is held while a job is numbered (jobID, which may write a file); lastID is under it.
	ids    sync.Mutex
	lastID int64

	stopping  chan struct{} // closed, under mu, when a stop began
	forceOnce sync.Once
	forced    chan struct{} // closed when the stop became forced
	drained   chan struct{} // closed when no job runs any more after a stop began
	done      chan struct{} // closed when Serve has returned
	drainDL   int64         // drain deadline, Unix ms, 0 none
	again     atomic.Bool   // the last stop asked for the service manager's restart (ErrRestart)

	readyOnce sync.Once
	ready     chan struct{}

	observerSet
	graph  atomic.Pointer[GraphReader]
	agents atomic.Pointer[AgentsService]
}

// New returns a daemon over cfg. Serve starts it.
func New(cfg Config) (*Daemon, error) {
	if cfg.Listener == nil {
		return nil, errors.New("daemon: no listener")
	}
	if cfg.Version == "" {
		return nil, errors.New("daemon: no version")
	}
	if cfg.Retain <= 0 {
		cfg.Retain = defaultRetain
	}
	if cfg.RetainBytes <= 0 {
		cfg.RetainBytes = defaultRetainBytes
	}
	if cfg.HelloTimeout <= 0 {
		cfg.HelloTimeout = defaultHelloTimeout
	}
	if cfg.MaintainAfter <= 0 {
		cfg.MaintainAfter = defaultMaintainAfter
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.afterFunc == nil {
		cfg.afterFunc = realAfterFunc
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	d := &Daemon{
		cfg: cfg, log: log, started: cfg.Now(), identity: identityOf(cfg.Listener.Paths()),
		gate: sched.NewGate(), selftest: SelftestRunner{},
		sessions: map[*session]struct{}{}, jobs: map[int64]*Job{},
		stopping: make(chan struct{}), forced: make(chan struct{}), drained: make(chan struct{}),
		done: make(chan struct{}), ready: make(chan struct{}),
	}
	return d, nil
}

func (d *Daemon) now() time.Time { return d.cfg.Now() }

// Ready is closed once Serve accepts connections.
func (d *Daemon) Ready() <-chan struct{} { return d.ready }

// Done is closed when Serve has returned.
func (d *Daemon) Done() <-chan struct{} { return d.done }

// Stopping is closed once a stop (drain, force, idle or ctx) began.
func (d *Daemon) Stopping() <-chan struct{} { return d.stopping }

// Serve accepts clients until the daemon stops: by daemon/shutdown, Shutdown, the idle timeout, or
// ctx (which forces). It returns after running jobs settled (or were forced) and every session
// closed: nil, or ErrRestart.
func (d *Daemon) Serve(ctx context.Context) error {
	defer close(d.done)
	d.log.Info("jkd serving", "version", d.cfg.Version, "pid", os.Getpid(),
		"transport", d.cfg.Listener.Transport(), "addr", d.cfg.Listener.Addr())
	go func() {
		select {
		case <-ctx.Done():
			d.again.Store(false) // whoever signals it starts it again, if anyone does
			d.Shutdown(ModeNow, 0)
		case <-d.done:
		}
	}()
	d.mu.Lock()
	d.armIdleLocked()
	d.armMaintainLocked()
	d.mu.Unlock()
	acceptDone := make(chan struct{})
	go func() {
		defer close(acceptDone)
		d.acceptLoop()
	}()
	d.readyOnce.Do(func() { close(d.ready) })

	<-d.drained
	d.cfg.Listener.Close()
	<-acceptDone
	d.stopMaintain()
	d.closeSessions()
	d.log.Info("jkd stopped")
	if d.again.Load() {
		return ErrRestart
	}
	return nil
}

// ErrRestart is Serve's end after a stop that asked for the service manager's restart
// (protocol.ShutdownParams.Restart): the process exits as a failed one, which systemd, launchd and
// `jk daemon supervise` start again, and a daemon no service runs stays down.
var ErrRestart = errors.New("stopped, to be started again by the service manager")

func (d *Daemon) acceptLoop() {
	for {
		c, err := d.cfg.Listener.Accept()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				d.log.Error("accept failed; stopping", "err", err)
			}
			// No more clients can arrive: a daemon nobody can reach drains and exits.
			if !d.Draining() {
				d.Shutdown(ModeDrain, 0)
			}
			return
		}
		select {
		case <-d.stopping:
			c.Close()
			continue
		default:
		}
		d.openSession(c)
	}
}

// Shutdown begins a stop: the listener closes and the election is released at once (a successor
// may start), new jobs are refused, and the daemon exits when the running ones settle. ModeNow
// cancels them now; a drain with a deadline forces at the deadline. A later ModeNow upgrades a
// drain. It returns the number of jobs still running.
func (d *Daemon) Shutdown(mode string, deadline time.Duration) int {
	first := d.beginStop(mode, deadline, nil)
	if mode == ModeNow {
		d.force()
	} else if !first {
		d.log.Info("stop requested again", "mode", mode)
	}
	return len(d.gate.InFlight())
}

// beginStop begins the stop unless one began already, or unless, when set, says no. unless is
// asked under mu, where the stop is also marked: a client that connects is either seen by it, or
// finds the daemon stopping before it is a session.
func (d *Daemon) beginStop(mode string, deadline time.Duration, unless func() bool) bool {
	d.mu.Lock()
	if d.Draining() || (unless != nil && unless()) {
		d.mu.Unlock()
		return false
	}
	if deadline > 0 {
		d.drainDL = d.now().Add(deadline).UnixMilli()
	}
	close(d.stopping)
	if d.idleTimer != nil {
		d.idleTimer.Stop()
	}
	d.mu.Unlock()
	d.cfg.Listener.Close() // release the election before anything else
	d.log.Info("stop requested", "mode", mode, "deadlineMs", deadline.Milliseconds(), "jobs", len(d.gate.InFlight()))
	go d.drain(deadline)
	return true
}

// stopUnused begins a stop unless a client is connected, a job runs, or gen, when not zero, is no
// longer the idle countdown's (something used the daemon since). No job is half admitted while it
// looks.
func (d *Daemon) stopUnused(gen int64) bool {
	d.admit.Lock()
	defer d.admit.Unlock()
	return d.beginStop(ModeDrain, 0, func() bool {
		return len(d.sessions) > 0 || d.liveJobs > 0 || (gen != 0 && gen != d.idleGen)
	})
}

func (d *Daemon) force() {
	d.forceOnce.Do(func() {
		d.log.Warn("forcing stop", "jobs", d.gate.InFlight())
		close(d.forced)
		d.gate.Force()
	})
}

func (d *Daemon) drain(deadline time.Duration) {
	defer close(d.drained)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		if deadline > 0 {
			t := d.cfg.afterFunc(deadline, d.force)
			defer t.Stop()
		}
		select {
		case <-d.forced:
		case <-ctx.Done():
			return
		}
		// Forced: give the cancelled jobs a bounded time to settle.
		t := time.NewTimer(forcedExitGrace)
		defer t.Stop()
		select {
		case <-t.C:
			d.log.Error("jobs did not settle after a forced stop; exiting anyway", "jobs", d.gate.InFlight())
			cancel()
		case <-ctx.Done():
		}
	}()
	_ = d.gate.Drain(ctx)
}

// Draining reports whether a stop has begun.
func (d *Daemon) Draining() bool {
	select {
	case <-d.stopping:
		return true
	default:
		return false
	}
}

func (d *Daemon) closeSessions() {
	d.mu.Lock()
	ss := make([]*session, 0, len(d.sessions))
	for s := range d.sessions {
		ss = append(ss, s)
	}
	d.mu.Unlock()
	if len(ss) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer d.cfg.afterFunc(sessionCloseGrace, cancel).Stop()
	var wg sync.WaitGroup
	for _, s := range ss {
		wg.Go(func() {
			s.mu.Lock() // one that is only being opened has no conn yet
			conn := s.conn
			s.mu.Unlock()
			_ = conn.Shutdown(ctx)
			conn.Wait()
		})
	}
	ended := make(chan struct{})
	go func() { wg.Wait(); close(ended) }()
	// A handler that does not heed its context must not keep a stopped daemon alive.
	late, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	defer d.cfg.afterFunc(sessionCloseGrace+sessionEndGrace, giveUp).Stop()
	select {
	case <-ended:
	case <-late.Done():
		d.log.Error("requests did not end after their connections closed; exiting anyway", "requests", d.active.Load())
	}
}

// ---- idle ----

// armIdleLocked starts the idle countdown when nothing is connected or running. When it ends
// with something still held (Config.Holds) it starts over.
func (d *Daemon) armIdleLocked() {
	if d.cfg.IdleTimeout <= 0 || len(d.sessions) > 0 || d.liveJobs > 0 || d.Draining() {
		return
	}
	d.idleGen++
	gen := d.idleGen
	if d.idleTimer != nil {
		d.idleTimer.Stop()
	}
	d.idleTimer = d.cfg.afterFunc(d.cfg.IdleTimeout, func() {
		d.mu.Lock()
		still := gen == d.idleGen && len(d.sessions) == 0 && d.liveJobs == 0
		d.mu.Unlock()
		if !still {
			return
		}
		if d.cfg.Holds != nil {
			if held := d.cfg.Holds(); len(held) > 0 {
				d.log.Debug("idle, but holding", "held", strings.Join(held, "; "))
				d.mu.Lock()
				if gen == d.idleGen {
					d.armIdleLocked()
				}
				d.mu.Unlock()
				return
			}
		}
		d.RunAtIdle()
		// Asking those took a while: a client may have come meanwhile, and the countdown is then
		// its session's to start again.
		if d.stopUnused(gen) {
			d.log.Info("idle timeout; stopping", "idle", d.cfg.IdleTimeout.String())
		}
	})
}

// Touch starts the idle countdown over: something used the daemon without a session or a job
// (a request on a surface beside the socket).
func (d *Daemon) Touch() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.idleTimer != nil {
		d.armIdleLocked()
	}
}

// busyLocked cancels the idle countdown.
func (d *Daemon) busyLocked() {
	d.idleGen++
	if d.idleTimer != nil {
		d.idleTimer.Stop()
		d.idleTimer = nil
	}
}

// jobArrivedLocked cancels the housekeeping countdown, and makes a running pass yield unless it
// must finish. A client that only connects changes nothing.
func (d *Daemon) jobArrivedLocked() {
	if d.maintTimer != nil {
		d.maintTimer.Stop()
		d.maintTimer = nil
	}
	d.maintDue = false
	if d.maintCancel != nil && !d.maintMust {
		d.maintCancel()
	}
}

// ---- housekeeping ----

// armMaintainLocked starts the housekeeping countdown when no job runs.
func (d *Daemon) armMaintainLocked() {
	if d.cfg.Maintain == nil || d.liveJobs > 0 || d.Draining() {
		return
	}
	if d.maintTimer != nil {
		d.maintTimer.Stop()
	}
	var t *time.Timer
	t = time.AfterFunc(d.cfg.MaintainAfter, func() {
		d.mu.Lock()
		if d.maintTimer != t || d.liveJobs > 0 || d.Draining() {
			d.mu.Unlock()
			return
		}
		d.maintTimer = nil
		if d.maintCancel != nil {
			// The pass a job cancelled has not returned yet (its yield took longer than the job and
			// the quiet after it). One pass at a time: a second would run beside it, and the first,
			// ending, cleared the second's cancel, so the second no longer yielded to a job
			// (CI run 47573996695, checks windows-latest: the test waited on that pass for good).
			d.maintDue = true
			d.mu.Unlock()
			return
		}
		ctx, cancel := context.WithCancel(context.Background())
		mustFinish := d.maintYields >= maintainYields
		d.maintCancel, d.maintMust = cancel, mustFinish
		d.maintWG.Add(1)
		d.mu.Unlock()
		go func() {
			defer d.maintWG.Done()
			defer cancel()
			d.RunAtIdle()
			d.cfg.Maintain(ctx)
			d.mu.Lock()
			if ctx.Err() != nil && !mustFinish {
				d.maintYields++
			} else {
				d.maintYields = 0
			}
			d.maintCancel, d.maintMust = nil, false
			if d.maintDue {
				d.maintDue = false
				d.armMaintainLocked()
			}
			d.mu.Unlock()
		}()
	})
	d.maintTimer = t
}

// UpdatesHeldBy is what holds the background update off among the clients: the setting one of
// them said at hello (HelloParams.UpdatesOff), while it is connected or a job it submitted runs;
// a CI first (ci.Cause); "" when none does.
func (d *Daemon) UpdatesHeldBy() string {
	d.mu.Lock()
	ss := make([]*session, 0, len(d.sessions))
	for s := range d.sessions {
		ss = append(ss, s)
	}
	d.mu.Unlock()
	var offs []string
	for _, s := range ss {
		s.mu.Lock()
		offs = append(offs, s.updatesOff)
		s.mu.Unlock()
	}
	for _, j := range d.liveJobList() {
		offs = append(offs, j.updatesOff)
	}
	held := ""
	for _, off := range offs {
		switch {
		case ci.Cause(off):
			return off
		case held == "":
			held = off
		}
	}
	return held
}

// RunAtIdle runs Config.AtIdle now when no job runs, holding the next job off while it runs, and
// stops the daemon when it asks and no client holds a session. It reports whether AtIdle ran.
func (d *Daemon) RunAtIdle() bool {
	if d.cfg.AtIdle == nil || d.Draining() {
		return false
	}
	d.admit.Lock()
	d.mu.Lock()
	idle := d.liveJobs == 0
	d.mu.Unlock()
	stop := false
	if idle {
		stop = d.cfg.AtIdle()
	}
	d.admit.Unlock()
	if stop && d.stopUnused(0) {
		d.log.Info("stopping at an idle boundary, as asked")
	}
	return idle
}

// stopMaintain cancels the countdown and a running pass, and waits for it.
func (d *Daemon) stopMaintain() {
	d.mu.Lock()
	if d.maintTimer != nil {
		d.maintTimer.Stop()
		d.maintTimer = nil
	}
	if d.maintCancel != nil {
		d.maintCancel()
	}
	d.mu.Unlock()
	d.maintWG.Wait()
}

// ---- jobs ----

// submit registers and starts a job. The job-started event is its first. s is nil for an
// in-process submit (Submit). A follower conn (the submitting connection when it follows the job)
// is subscribed from the first event before the runner starts, so the job lets go none of the
// transient events it has yet to send (JK-0KWRS); the caller writes them with j.stream.
func (d *Daemon) submit(s *session, p protocol.SubmitParams, follower *rpc.Conn) (*Job, *stream, error) {
	runner := d.cfg.Runner
	if p.Verb == VerbSelftest {
		runner = d.selftest
	}
	if runner == nil {
		return nil, nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd has no runner for %q", p.Verb)
	}
	if p.Verb == "" {
		return nil, nil, rpc.Errorf(rpc.CodeInvalidParams, "job/submit: no verb")
	}
	// A job registers under the admission lock: RunAtIdle's work never overlaps one.
	d.admit.RLock()
	defer d.admit.RUnlock()
	if d.Draining() {
		return nil, nil, rpc.Errorf(rpc.CodeShuttingDown, "jkd is stopping and takes no new jobs")
	}
	given := p.Dir
	if p.Dir != "" {
		// The job's directory by its real path, as jkd names a workspace: every record of the
		// job (job-started, the job list, the journal) names one directory one way, however
		// the client's shell spelled it.
		p.Dir = osfile.RealPath(p.Dir)
	}
	id := d.jobID()
	gctx, leave, err := d.gate.Enter(context.Background(), strconv.FormatInt(id, 10))
	if err != nil {
		if errors.Is(err, sched.ErrDraining) {
			return nil, nil, rpc.Errorf(rpc.CodeShuttingDown, "jkd is stopping and takes no new jobs")
		}
		return nil, nil, rpc.Errorf(rpc.CodeRequestFailed, "%v", err)
	}
	j := newJob(d, id, p, s, d.now())
	j.Given = given
	jctx, cancel := context.WithCancelCause(gctx)
	j.ctx, j.cancel = jctx, cancel
	if d.cfg.Secrets != nil {
		j.secrets = d.cfg.Secrets(j)
	}
	started := &protocol.JobStarted{Origin: p.Origin, Verb: p.Verb, Dir: p.Dir}
	if d.cfg.Journal != nil && p.Verb != VerbSelftest {
		rec, err := d.cfg.Journal.Begin(j)
		if err != nil {
			d.log.Warn("job not recorded", "job", id, "err", err)
		} else if rec != nil {
			j.rec = rec
			started.BuildNumber, started.DetailsPath = rec.BuildNumber(), rec.DetailsPath()
		}
	}
	d.mu.Lock()
	d.jobs[id] = j
	d.liveJobs++
	d.busyLocked()
	d.jobArrivedLocked()
	d.mu.Unlock()
	var st *stream
	if follower != nil {
		st = j.subscribe(follower, 1)
	}
	j.Emit(started)
	d.log.Info("job started", "job", id, "verb", p.Verb, "dir", p.Dir, "origin", p.Origin)
	go d.run(jctx, j, runner, func() { cancel(nil); leave() })
	return j, st, nil
}

// jobID numbers a job: the journal's next id, which no other job of the home has, or the next of
// this daemon's own when it keeps no journal or the journal cannot say.
func (d *Daemon) jobID() int64 {
	d.ids.Lock()
	defer d.ids.Unlock()
	id := d.lastID + 1
	if d.cfg.Journal != nil {
		n, err := d.cfg.Journal.NextJob(d.lastID)
		if err != nil {
			d.log.Warn("the journal gives no job id; numbering the job here", "job", id, "err", err)
		} else {
			id = n
		}
	}
	d.lastID = id
	return id
}

func (d *Daemon) run(ctx context.Context, j *Job, r JobRunner, leave func()) {
	var (
		out protocol.JobOutcome
		err error
	)
	hashedFiles, hashedBytes := phases.Hashed.Files.Load(), phases.Hashed.Bytes.Load()
	func() {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("runner panic: %v", p)
				d.log.Error("runner panic", "job", j.ID, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			}
		}()
		out, err = r.Run(ctx, j, j.Emit)
	}()
	out.Job = j.ID
	if out.DurationMs == 0 {
		out.DurationMs = d.now().Sub(j.start).Milliseconds()
	}
	if err != nil && out.Error == nil {
		code := int64(rpc.CodeRequestFailed)
		var re *rpc.Error
		if errors.As(err, &re) {
			code = int64(re.Code)
		}
		out.Error = &protocol.ErrorObject{Code: code, Message: err.Error()}
	}
	if out.Status == "" {
		switch {
		case err != nil && ctx.Err() == nil:
			out.Status = protocol.JobFailed
		case ctx.Err() != nil:
			out.Status = protocol.JobCancelled
		default:
			out.Status = protocol.JobSucceeded
		}
	}
	// A cancelled job says who cancelled it (job/cancel, its client going away, the daemon's
	// forced stop): the record keeps it, so a caller told the job was cancelled learns why.
	if c := context.Cause(ctx); out.Status == protocol.JobCancelled && c != nil && !errors.Is(c, context.Canceled) &&
		(out.Error == nil || errors.Is(err, context.Canceled)) {
		out.Error = &protocol.ErrorObject{Code: int64(rpc.CodeRequestCancelled), Message: c.Error()}
	}
	// The daemon decides the exit code: a runner may name a more specific one (tests failed,
	// configuration, resolution); otherwise it follows the status.
	if out.Status != protocol.JobFailed || out.ExitCode == 0 {
		out.ExitCode = protocol.ExitFor(out.Status)
	}
	if j.rec != nil {
		if out.BuildNumber == 0 {
			out.BuildNumber = j.rec.BuildNumber()
		}
		if out.DetailsPath == "" {
			out.DetailsPath = j.rec.DetailsPath()
		}
		if out.ResultsPath == "" {
			out.ResultsPath = j.rec.ResultsPath()
		}
		if out.Rerun == nil {
			out.Rerun = j.rec.Rerun(out)
		}
	}
	finishStart := time.Now()
	j.finish(out)
	if phases.On() {
		j.mu.Lock()
		events, bytes := j.log.last, j.heldBytes()
		j.mu.Unlock()
		phases.Mark("job.finish", finishStart)
		phases.Mark("job", j.start, "verb", j.Verb, "events", events, "eventBytes", bytes,
			"hashedFiles", phases.Hashed.Files.Load()-hashedFiles, "hashedBytes", phases.Hashed.Bytes.Load()-hashedBytes)
	}
	if j.rec != nil {
		if err := j.rec.Close(); err != nil {
			d.log.Warn("job record", "job", j.ID, "err", err)
		}
	}
	leave()
	// heldPeakBytes: the most bytes of transient events (output lines, passed cases) the job held
	// at once, which maxJobOutputBytes bounds (one event over) while its clients keep reading.
	j.mu.Lock()
	heldPeak := j.outPeak
	j.mu.Unlock()
	d.log.Info("job finished", "job", j.ID, "status", out.Status, "durationMs", out.DurationMs, "heldPeakBytes", heldPeak)
	d.mu.Lock()
	d.liveJobs--
	d.settled = append(d.settled, j.ID)
	// The oldest settled jobs are forgotten past Retain of them, or once their event logs
	// together pass RetainBytes (a whole-tree test run holds tens of MiB); the newest stays.
	held := int64(0)
	for _, id := range d.settled {
		if s := d.jobs[id]; s != nil {
			held += s.heldBytes()
		}
	}
	for len(d.settled) > d.cfg.Retain || len(d.settled) > 1 && held > d.cfg.RetainBytes {
		if old := d.jobs[d.settled[0]]; old != nil {
			held -= old.heldBytes()
		}
		delete(d.jobs, d.settled[0])
		d.settled = d.settled[1:]
	}
	d.armIdleLocked()
	d.armMaintainLocked()
	d.mu.Unlock()
}

func (d *Daemon) job(id int64) *Job {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.jobs[id]
}

// liveJobList is every job still running, in no order.
func (d *Daemon) liveJobList() []*Job {
	d.mu.Lock()
	all := make([]*Job, 0, len(d.jobs))
	for _, j := range d.jobs {
		all = append(all, j)
	}
	d.mu.Unlock()
	return slices.DeleteFunc(all, func(j *Job) bool {
		_, live := j.summary()
		return !live
	})
}
