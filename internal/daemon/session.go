package daemon

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/rpc"
	"jumpkick.build/jk/protocol"
)

// errClientCancelled is the cancel cause of a job whose submit request was cancelled (Ctrl-C, or
// the client went away).
var errClientCancelled = errors.New("the client cancelled the request")

// errJobCancel is the cancel cause of job/cancel.
var errJobCancel = errors.New("cancelled by job/cancel")

// errStopped ends a stream the caller stopped waiting for.
var errStopped = errors.New("stream stopped")

// session is one client connection.
type session struct {
	d *Daemon

	mu      sync.Mutex
	conn    *rpc.Conn
	purpose string // "" until a hello is accepted
	client  *protocol.ClientInfo
	caps    protocol.ClientCapabilities
	// updatesOff is the client's off switch for the background update (HelloParams.UpdatesOff).
	updatesOff string
}

func (d *Daemon) openSession(c net.Conn) {
	s := &session{d: d}
	s.mu.Lock() // held until conn is set, so a fast first request sees it
	conn := rpc.NewConn(c, c, rpc.Options{
		Handler: s,
		Closer:  c,
		OnProtocolError: func(line []byte, err error) {
			d.log.Warn("protocol error", "err", err, "line", truncate(line, 200))
		},
	})
	s.conn = conn
	s.mu.Unlock()
	d.mu.Lock()
	if d.Draining() {
		d.mu.Unlock()
		_ = conn.Close() // it came as the daemon stopped (beginStop): its client dials the next one
		return
	}
	d.sessions[s] = struct{}{}
	d.busyLocked()
	d.mu.Unlock()
	// A connection that never says hello would keep the daemon from its idle exit for as long as
	// it stays open: it is closed after the deadline.
	hello := time.AfterFunc(d.cfg.HelloTimeout, func() {
		if !s.helloed() {
			d.log.Warn("closing a connection that sent no hello", "afterMs", d.cfg.HelloTimeout.Milliseconds())
			_ = conn.Close()
		}
	})
	go func() {
		conn.Wait()
		hello.Stop()
		// Every request on the connection has returned, and with each submit the job it started
		// (session.submit): the session leaves no job behind.
		d.mu.Lock()
		delete(d.sessions, s)
		d.armIdleLocked()
		d.mu.Unlock()
	}()
}

func (s *session) helloed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.purpose != ""
}

func (s *session) envAsk() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.caps.EnvAsk
}

// probeMethods are what a probe connection may call.
var probeMethods = map[string]bool{"hello": true, "ping": true, "daemon/status": true, "daemon/shutdown": true}

// Handle implements rpc.Handler: the client contract, after hello.
func (s *session) Handle(ctx context.Context, req *rpc.Request) (any, error) {
	if req.IsNotification() {
		return nil, nil // the client sends none but $/cancel, which the runtime handles
	}
	d := s.d
	d.active.Add(1)
	defer d.active.Add(-1)

	if req.Method == "hello" {
		var p protocol.HelloParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.hello(p)
	}
	s.mu.Lock()
	purpose := s.purpose
	s.mu.Unlock()
	if purpose == "" {
		return nil, rpc.Errorf(rpc.CodeInvalidRequest, "%s before hello: say hello first", req.Method)
	}
	if purpose == protocol.PurposeProbe && !probeMethods[req.Method] {
		return nil, rpc.Errorf(rpc.CodeUnsupported, "%s is not served on a probe connection", req.Method)
	}
	if !strings.HasPrefix(req.Method, "job/") {
		// What jkd fetches on a request's behalf (a pack's files on first use, a runtime for a
		// pack's host, a toolchain) reaches the asker as it happens, as a job's downloads reach
		// its stream: one sink for every request, never a message per verb.
		conn := req.Conn()
		ctx = pack.WithProgress(ctx, func(p protocol.ProgressParams) {
			_ = conn.Notify(context.Background(), protocol.MethodProgress, p)
		})
	}

	switch req.Method {
	case "ping":
		return protocol.PingResult{}, nil
	case "daemon/status":
		return d.status(), nil
	case "daemon/shutdown":
		var p protocol.ShutdownParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.shutdown(ctx, p)
	case "daemon/update":
		var p protocol.UpdateParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		if d.cfg.UpdateNow == nil {
			why := d.cfg.UpdateOff
			if why == "" {
				why = "this jkd does not update jk"
			}
			return protocol.UpdateResult{State: "off", Why: why}, nil
		}
		return d.cfg.UpdateNow(ctx, p), nil
	case "job/submit":
		var p protocol.SubmitParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.submit(ctx, req.Conn(), p)
	case "job/attach":
		var p protocol.AttachParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.attach(ctx, req.Conn(), p)
	case "job/cancel":
		var p protocol.CancelParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.cancel(p)
	case "job/suspend", "job/resume":
		var p protocol.ControlParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		return s.control(req.Conn(), p, req.Method == "job/suspend"), nil
	case "history/list", "history/get", "history/details", "history/last", "tests/flaky", "tests/quarantine", "tests/slowest", "steps/slowest":
		return s.history(ctx, req)
	case "agents/setup", "agents/skill", "agents/verdict":
		return s.agentsCall(ctx, req)
	case "graph/usages", "graph/find", "graph/outline", "graph/impact", "graph/status":
		return s.graphCall(ctx, req)
	case "deps/tree", "deps/why", "deps/outdated":
		var p protocol.DepsParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		if d.cfg.Deps == nil {
			return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd cannot read dependencies yet")
		}
		return d.cfg.Deps.Deps(ctx, req.Method, p)
	case "deps/edit":
		var p protocol.DepsEditParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		if d.cfg.Deps == nil {
			return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd cannot edit dependencies yet")
		}
		return d.cfg.Deps.DepsEdit(ctx, p)
	case "workspace/clean", "workspace/group", "storage/usage", "storage/clean", "toolchains/list", "toolchains/install",
		"toolchains/uninstall", "toolchains/verify", "toolchains/pin", "build/explain", "build/affected", "tool/resolve":
		return s.opsCall(ctx, req)
	case "project/templates", "project/new", "project/lint", "project/import", "project/export":
		return s.projectCall(ctx, req)
	case "ide/model", "deps/sync":
		return s.ideCall(ctx, req)
	case "project/info":
		var p protocol.ProjectInfoParams
		if err := req.Decode(&p); err != nil {
			return nil, err
		}
		if d.cfg.Project == nil {
			return nil, rpc.Errorf(rpc.CodeUnsupported, "this jkd cannot read projects yet")
		}
		return d.cfg.Project.ProjectInfo(ctx, p)
	}
	return nil, rpc.Errorf(rpc.CodeMethodNotFound, "method not found: %s", req.Method)
}

// hello applies the version-skew rule: a connect from another version is refused with the
// daemon's version in error.data; a probe is always answered.
func (s *session) hello(p protocol.HelloParams) (any, error) {
	d := s.d
	switch p.Purpose {
	case protocol.PurposeConnect:
		if p.Version != d.cfg.Version {
			return nil, rpc.Errorf(rpc.CodeVersionSkew, "jk %s cannot use jkd %s", p.Version, d.cfg.Version).
				WithData(map[string]string{"daemonVersion": d.cfg.Version})
		}
	case protocol.PurposeProbe:
	default:
		return nil, rpc.Errorf(rpc.CodeInvalidParams, "hello: unknown purpose %q", p.Purpose)
	}
	s.mu.Lock()
	s.purpose = p.Purpose
	s.client = p.Client
	s.updatesOff = p.UpdatesOff
	if p.Capabilities != nil {
		s.caps = *p.Capabilities
	}
	s.mu.Unlock()
	r := protocol.HelloResult{
		Version: d.cfg.Version, PID: pid(), StartedAt: d.started.UnixMilli(), Draining: d.Draining(),
	}
	if p.Purpose == protocol.PurposeConnect {
		r.BuildID, r.Packs = d.cfg.BuildID, d.cfg.Packs
	}
	return r, nil
}

func (s *session) shutdown(ctx context.Context, p protocol.ShutdownParams) (any, error) {
	d := s.d
	if p.Mode == "" {
		p.Mode = ModeDrain
	}
	if p.Mode != ModeDrain && p.Mode != ModeNow {
		return nil, rpc.Errorf(rpc.CodeInvalidParams, "daemon/shutdown: mode is drain or now, not %q", p.Mode)
	}
	jobs := d.Shutdown(p.Mode, time.Duration(p.DeadlineMs)*time.Millisecond)
	if p.Wait {
		select {
		case <-d.drained:
			jobs = 0
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return protocol.ShutdownResult{Draining: true, Jobs: jobs}, nil
}

// testHookSubmitted, when set by a test, runs between a job's submit and its submitter's stream.
var testHookSubmitted func(*Job)

// submit starts a job and, unless it is detached, follows it to its end. The request owns the job
// it started: when it returns, for whatever reason, a job not yet settled is cancelled (every
// verb's jobs end with their client this way) and the job lets go of the session. The session
// keeps no list of its jobs, so a connection open for weeks holds none of the settled ones.
func (s *session) submit(ctx context.Context, conn *rpc.Conn, p protocol.SubmitParams) (any, error) {
	var follower *rpc.Conn
	if !p.Detach {
		follower = conn
	}
	j, st, err := s.d.submit(s, p, follower)
	if err != nil {
		return nil, err
	}
	defer j.dropOwner()
	if testHookSubmitted != nil {
		testHookSubmitted(j)
	}
	if p.Detach {
		return protocol.JobOutcome{Job: j.ID, Status: protocol.JobDetached}, nil
	}
	// Cancelling the request cancels the job; its remaining events (the runner's cancelled steps,
	// job-finished) still precede the error response, within a grace.
	stop := make(chan struct{})
	var stopOnce sync.Once
	unhook := context.AfterFunc(ctx, func() {
		s.d.log.Info("submit request ended; cancelling its job", "job", j.ID, "verb", p.Verb, "cause", context.Cause(ctx))
		j.Cancel(errClientCancelled)
		time.AfterFunc(jobCancelGrace, func() { stopOnce.Do(func() { close(stop) }) })
	})
	defer func() {
		// A submit that returns leaves nobody following the job it started: whatever ended it (the
		// connection seen closed before the request's context, a failed write), a job not yet
		// settled is cancelled here, not only by the AfterFunc that unhook stops (JK-AMXFZ).
		if unhook() {
			if _, done := j.Outcome(); !done {
				s.d.log.Info("submit stream ended before its job; cancelling the job", "job", j.ID, "verb", p.Verb, "conn", conn.Err())
				j.Cancel(errClientCancelled)
			}
		}
	}()
	if err := j.stream(st, stop, p.FailedCasesOnly); err != nil {
		if errors.Is(err, errStopped) {
			return nil, ctx.Err()
		}
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out, _ := j.Outcome()
	return out, nil
}

func (s *session) attach(ctx context.Context, conn *rpc.Conn, p protocol.AttachParams) (any, error) {
	j := s.d.job(p.Job)
	if j == nil {
		return nil, rpc.Errorf(rpc.CodeUnknownJob, "no job %d", p.Job)
	}
	if err := j.follow(conn, p.FromSeq, ctx.Done(), p.FailedCasesOnly); err != nil {
		if errors.Is(err, errStopped) {
			return nil, ctx.Err()
		}
		return nil, err
	}
	out, _ := j.Outcome()
	return out, nil
}

func (s *session) cancel(p protocol.CancelParams) (any, error) {
	d := s.d
	switch {
	case p.Job != 0:
		j := d.job(p.Job)
		if j == nil {
			return protocol.CancelResult{Cancelled: false, Note: "unknown or already finished job"}, nil
		}
		if _, done := j.Outcome(); done {
			return protocol.CancelResult{Cancelled: false, Note: "unknown or already finished job"}, nil
		}
		j.Cancel(errJobCancel)
		return protocol.CancelResult{Jobs: []int64{j.ID}, Cancelled: true}, nil
	case p.Dir != "":
		var ids []int64
		for _, j := range d.liveJobList() {
			if under(j.Dir, osfile.RealPath(p.Dir)) {
				j.Cancel(errJobCancel)
				ids = append(ids, j.ID)
			}
		}
		if len(ids) == 0 {
			return protocol.CancelResult{Cancelled: false, Note: "no running jobs for dir"}, nil
		}
		slices.Sort(ids)
		return protocol.CancelResult{Jobs: ids, Cancelled: true}, nil
	}
	return nil, rpc.Errorf(rpc.CodeInvalidParams, "job/cancel: give a job or a dir")
}

func (s *session) control(conn *rpc.Conn, p protocol.ControlParams, suspend bool) protocol.ControlResult {
	j := s.d.job(p.Job)
	if j == nil {
		return protocol.ControlResult{Job: p.Job, Applied: false}
	}
	var (
		applied bool
		seq     int64
		note    string
	)
	if suspend {
		applied, seq, note = j.suspend()
	} else {
		applied, seq, note = j.resume()
	}
	if applied {
		// This connection's streams of the job show the event before the answer.
		j.waitFlushed(conn, seq)
	}
	return protocol.ControlResult{Job: p.Job, Applied: applied, Note: note}
}

// under reports whether dir is root or inside it.
func under(dir, root string) bool {
	dir, root = filepath.Clean(dir), filepath.Clean(root)
	if dir == root {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(dir, strings.TrimSuffix(root, sep)+sep) ||
		strings.HasPrefix(filepath.ToSlash(dir), strings.TrimSuffix(filepath.ToSlash(root), "/")+"/")
}

func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "…"
	}
	return string(b)
}
