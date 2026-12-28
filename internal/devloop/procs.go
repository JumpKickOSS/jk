package devloop

import (
	"context"
	"fmt"
	"slices"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// launch starts one resident process under a lease, which is released once the process has gone,
// however the session came to end it.
func (s *session) launch(owner string, spec ProcSpec, r *running) error {
	var watch func(int)
	release := func() {}
	if s.c.Lease != nil {
		w, done, err := s.c.Lease(s.ctx, owner)
		if err != nil {
			return fmt.Errorf("%s: %w", owner, err)
		}
		watch = w
		if done != nil {
			release = done
		}
	}
	p, err := s.c.Launch(spec)
	if err != nil {
		release()
		return err
	}
	if watch != nil {
		watch(p.PID())
	}
	r.p, r.started = p, s.c.now()
	s.leases.Add(1)
	go func() {
		defer s.leases.Done()
		<-p.Done()
		release()
	}()
	return nil
}

func newRunning(pattern bool, probe Probe, now func() time.Time) *running {
	r := &running{matched: make(chan struct{}), now: now}
	if pattern {
		r.pattern = probe.Pattern
	}
	return r
}

// launchCar starts sidecar i's run number failures+1 and supervises it: its probe, its exit, and
// under restart = "on-exit" its next run.
func (s *session) launchCar(i, failures int) error {
	c := s.cars[i]
	sc := c.sc
	r := newRunning(sc.Probe.Pattern != nil, sc.Probe, s.c.now)
	spec := ProcSpec{
		Argv: sc.Argv, Dir: sc.Dir, Label: "sidecar " + sc.Name,
		Env: env(s.c.Env, sc.DotEnv, mergeEnv(s.exportsFor(sc.Name), sc.Env)),
		Out: func(stream, line string) {
			line = collapse(line)
			s.c.Emit(&protocol.SidecarOutput{Name: sc.Name, Stream: stream, Line: line}) // before it can count as ready
			r.line(line)
		},
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return nil
	}
	err := s.launch("jk dev sidecar "+sc.Name, spec, r)
	if err == nil {
		c.run = r
	}
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("sidecar `%s`: cannot start %s in %s: %v", sc.Name, sc.Argv[0], sc.Dir, err)
	}
	s.c.Emit(&protocol.SidecarStarted{Name: sc.Name, Pid: r.p.PID()})
	go s.superviseCar(i, r, failures)
	return nil
}

func (s *session) superviseCar(i int, r *running, failures int) {
	c := s.cars[i]
	sc := c.sc
	probed := make(chan string, 1)
	go func() { probed <- s.await(r, sc.Probe, NoProbeAlive, "sidecar `"+sc.Name+"`") }()
	var why string
	select {
	case why = <-probed:
	case <-s.ctx.Done():
		return
	}
	if why == "" {
		r.mu.Lock()
		r.ready = true
		r.mu.Unlock()
		s.mu.Lock()
		first := !c.ready
		c.ready = true
		s.mu.Unlock()
		if first {
			s.send(msgCarReady{i})
		}
	} else {
		s.mu.Lock()
		was := c.ready
		s.mu.Unlock()
		if !was {
			// A sidecar that never became ready fails the session: a broken database or dev
			// server is not a warning.
			s.send(msgCarFailed{fmt.Errorf("%s", why)})
			return
		}
	}
	<-r.p.Done()
	s.mu.Lock()
	stopping := s.stopping
	if c.run == r {
		c.run = nil
	}
	s.mu.Unlock()
	if stopping || s.ctx.Err() != nil {
		return
	}
	code := r.p.ExitCode()
	r.mu.Lock()
	stable := r.ready || s.c.now().Sub(r.started) >= StableRun
	r.mu.Unlock()
	if sc.Restart != RestartOnExit {
		s.c.Emit(&protocol.SidecarExited{Name: sc.Name, Pid: r.p.PID(), Exit: code})
		s.warn(fmt.Sprintf("sidecar %s exited (%d); the session goes on without it", sc.Name, code))
		return
	}
	if stable {
		failures = 1
	} else {
		failures++
	}
	if failures > MaxRestarts {
		s.c.Emit(&protocol.SidecarExited{Name: sc.Name, Pid: r.p.PID(), Exit: code, GaveUp: true})
		s.warn(fmt.Sprintf("sidecar %s exited %d times in a row; jk dev gave up on it\n%s", sc.Name, MaxRestarts, r.tail()))
		return
	}
	backoff := min(30*time.Second, 500*time.Millisecond<<(failures-1))
	s.c.Emit(&protocol.SidecarExited{Name: sc.Name, Pid: r.p.PID(), Exit: code, RestartInMs: backoff.Milliseconds()})
	select {
	case <-s.c.after(backoff):
	case <-s.ctx.Done():
		return
	}
	if err := s.launchCar(i, failures); err != nil {
		s.warn(err.Error())
	}
}

// await runs probe p against r until it passes ("") or fails (why). alive is how long a process
// with no probe must stay up.
func (s *session) await(r *running, p Probe, alive time.Duration, what string) string {
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = DefaultReadyTimeout
	}
	deadline := s.c.after(timeout)
	exited := func() string {
		return fmt.Sprintf("%s exited (%d) before it was ready (%s); its last lines:\n%s", what, r.p.ExitCode(), p, r.tail())
	}
	h := r.held // the app's port, taken before it started: its answers are not the app's
	late := func() string {
		if h != nil {
			return fmt.Sprintf("%s was not ready after %s (%s): port %d is still taken by %s; its last lines:\n%s", what, timeout, p, h.port, h, r.tail())
		}
		return fmt.Sprintf("%s was not ready after %s (%s); its last lines:\n%s", what, timeout, p, r.tail())
	}
	switch {
	case p.Pattern != nil:
		select {
		case <-r.matched:
			return ""
		case <-r.p.Done():
			// The line that matched may be the last one read before the exit.
			select {
			case <-r.matched:
				return ""
			default:
				return exited()
			}
		case <-deadline:
			return late()
		case <-s.ctx.Done():
			return "cancelled"
		}
	case p.URL != "":
		// Briskly at first (an application restarted after a one-line edit is up in well under a
		// second), then every probeEvery (s.c.every).
		start := time.Now()
		for {
			if h != nil && !h.Still() {
				h = nil
			}
			if h == nil && answers(s.ctx, p.URL) && !exitedNow(r) {
				return ""
			}
			every := s.c.every
			if time.Since(start) < 2*time.Second {
				every = s.c.every / 5
			}
			select {
			case <-time.After(every):
			case <-r.p.Done():
				return exited()
			case <-deadline:
				return late()
			case <-s.ctx.Done():
				return "cancelled"
			}
		}
	default:
		select {
		case <-s.c.after(alive):
			return ""
		case <-r.p.Done():
			return exited()
		case <-s.ctx.Done():
			return "cancelled"
		}
	}
}

// startApp stops the running application (if any) and starts program.
func (s *session) startApp(ctx context.Context, program *protocol.RunCommand) error {
	s.mu.Lock()
	old := s.app
	s.app = nil
	s.appGen++
	gen := s.appGen
	s.mu.Unlock()
	if old != nil {
		s.remember(old)
		old.p.Stop(s.c.AppGrace)
		s.c.Emit(&protocol.AppExited{Module: module(program), Pid: old.p.PID(), Exit: old.p.ExitCode()})
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	mod := module(program)
	probe := s.c.Spec.App
	r := newRunning(probe.Pattern != nil, probe, s.c.now)
	// A port that answers before the app runs is another program's: said, and its answers never
	// make the app ready. The port is the app's ready URL's, else the one its last run logged.
	port := localPort(probe.URL)
	if probe.URL == "" {
		s.mu.Lock()
		port = s.lastPort
		s.mu.Unlock()
	}
	if r.held = takenBy(port, s.c.lookup, s.c.settle, s.c.every); r.held != nil {
		s.warn(r.held.takenNote())
	}
	spec := ProcSpec{
		Argv: append(slices.Clone(program.Argv), s.c.Args...), Dir: s.c.Dir, Label: "the app",
		Env: env(s.c.Env, s.c.AppDotEnv, s.exportsFor(s.c.AppName)),
		Out: func(stream, line string) {
			line = collapse(line)
			s.c.Emit(&protocol.AppOutput{Module: mod, Stream: stream, Line: line})
			r.line(line)
		},
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return ctx.Err()
	}
	err := s.launch("jk dev app "+program.Program, spec, r)
	if err == nil {
		s.app = r
	}
	s.mu.Unlock()
	if err != nil {
		return fmt.Errorf("cannot start the app: %v", err)
	}
	s.c.Emit(&protocol.AppStarted{Module: mod, Pid: r.p.PID()})
	go func() {
		<-r.p.Done()
		s.send(msgAppExited{gen: gen, pid: r.p.PID(), code: r.p.ExitCode()})
	}()
	if probe.Declared() {
		go func() {
			if why := s.await(r, probe, 0, "the app"); why == "" {
				s.send(msgAppReady{gen, probe.URL})
			} else if why != "cancelled" && !exitedNow(r) { // an exit is the loop's to report
				s.send(msgAppFailed{gen, why})
			}
		}()
	} else {
		go s.awaitLogged(gen, r)
	}
	return nil
}

// QuietReady is how long an application with no [dev] probe that has named no port must be quiet
// to count as ready: a program that serves nothing.
const QuietReady = 3 * time.Second

// SilentFactor is how many times quiet a program that has printed nothing yet must run before it
// counts as started without a port: its first line can be seconds late on a loaded machine (a
// freshly linked executable scanned before it runs, a runtime warming up), and quiet since start
// read such a server as one that serves nothing (CI's Windows e2e, 2026-12-02: STARTED, no port,
// no line, three seconds after start).
const SilentFactor = 5

// StartedWithoutPort reports whether a program that has named no port counts as started at now:
// quiet for quiet since its last line, or, before its first, running SilentFactor times as long.
// last is zero before the first line.
func StartedWithoutPort(started, last, now time.Time, quiet time.Duration) bool {
	if last.IsZero() {
		return now.Sub(started) >= SilentFactor*quiet
	}
	return now.Sub(last) >= quiet
}

// loggedTick is how often an application with no [dev] probe is judged (awaitLogged).
const loggedTick = 100 * time.Millisecond

// awaitLogged is the readiness of an application with no [dev] probe, as MCP's run start judges
// it: ready once a port it logs answers (its address, http://localhost:<port>, is the front door
// when no sidecar is), or once it has named no port and StartedWithoutPort says so. A port it names
// that never answers within DefaultReadyTimeout is said, and the app counts as ready without an
// address.
func (s *session) awaitLogged(gen int, r *running) {
	tick := time.NewTicker(s.c.loggedTick)
	defer tick.Stop()
	deadline := s.c.now().Add(DefaultReadyTimeout)
	h := r.held
	for {
		select {
		case <-r.p.Done():
			return
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		r.mu.Lock()
		port, last := r.port, r.last
		r.mu.Unlock()
		if h != nil && port > 0 && (h.port != port || !h.Still()) { // another port it names is its own
			h = nil
		}
		switch {
		case port > 0 && h == nil && PortAnswers(port) && !exitedNow(r):
			s.send(msgAppReady{gen, fmt.Sprintf("http://localhost:%d", port)})
			return
		case port == 0 && StartedWithoutPort(r.started, last, s.c.now(), s.c.quiet):
			s.send(msgAppReady{gen, ""})
			return
		case s.c.now().After(deadline):
			why := fmt.Sprintf("the app named port %d but nothing answered there within %s", port, DefaultReadyTimeout)
			if h != nil {
				why = fmt.Sprintf("the app named port %d, which %s still holds, and jk dev cannot tell the app's answers there within %s", port, h, DefaultReadyTimeout)
			}
			s.send(msgAppFailed{gen, why})
			s.send(msgAppReady{gen, ""})
			return
		}
	}
}

// exitedNow reports whether r's process has exited (and its output is read).
func exitedNow(r *running) bool {
	select {
	case <-r.p.Done():
		return true
	default:
		return false
	}
}

// stopAll stops the application, then every sidecar in reverse start order, each with its tree;
// nothing starts once it has begun.
func (s *session) stopAll() {
	s.mu.Lock()
	s.stopping = true
	app := s.app
	s.app = nil
	cars := slices.Clone(s.cars)
	s.mu.Unlock()
	if app != nil {
		app.p.Stop(s.c.AppGrace)
	}
	for i := len(cars) - 1; i >= 0; i-- {
		s.mu.Lock()
		r := cars[i].run
		s.mu.Unlock()
		if r != nil {
			r.p.Stop(s.c.SidecarGrace)
		}
	}
	s.leases.Wait()
}

func mergeEnv(a, b map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// ProcLauncher launches through internal/proc: its own process group (a job object on Windows),
// a death signal to the direct child where the OS has one, stdin at end of input, and Stop ending
// the whole tree.
func ProcLauncher(spec ProcSpec) (Process, error) {
	p, err := proc.Start(context.Background(), proc.Spec{
		Argv: spec.Argv, Env: spec.Env, Dir: spec.Dir, Label: spec.Label,
		Stdout:     func(l string) { spec.Out("stdout", l) },
		Stderr:     func(l string) { spec.Out("stderr", l) },
		DrainGrace: 2 * time.Second, Secrets: spec.Secrets,
	})
	if err != nil {
		return nil, err
	}
	return procProcess{p}, nil
}

type procProcess struct{ p *proc.Process }

func (p procProcess) PID() int                 { return p.p.PID() }
func (p procProcess) Done() <-chan struct{}    { return p.p.Done() }
func (p procProcess) Stop(grace time.Duration) { p.p.Stop(grace) }
func (p procProcess) ExitCode() int {
	ex, _ := p.p.Wait()
	if ex == nil {
		return -1
	}
	return ex.Code
}
