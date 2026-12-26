package front

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/callform"
	"jumpkick.build/jk/internal/devloop"
	"jumpkick.build/jk/internal/mcp"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/minenv"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// The run tool's backend: the app under development, one per project directory. start builds it
// with a run job (the program the project's pack names, as jk run starts it), starts the program
// under jkd (its own process group, stopped with jkd), keeps its last lines, and waits until its
// port answers: the port asked for, else one the app logs. Another program's answer there does not
// count (devloop.PortHolder). logs tails those lines, stop ends it.

const (
	appRing        = 4000             // lines kept per app
	appLogChars    = 16000            // most characters a logs answer carries
	appDefaultWait = 60 * time.Second // start's wait for the port
)

// apps are the apps run start began.
//
// Each project directory has a slot, and the slot's turn is held by whoever starts or stops its
// app, from the stop of the one that ran to the store of the new one: two starts at once follow
// each other, and the second stops what the first started. An app is started and stored under mu,
// so one that runs is in its slot, where stop, logs and stopAll find it.
//
// Lock order: a slot's turn, then mu.
type apps struct {
	// build makes the project's program (program, but for tests).
	build func(ctx context.Context, r tools.AppRequest, env map[string]string) (*protocol.RunCommand, string, error)

	mu     sync.Mutex
	by     map[string]*appSlot // by project directory
	closed bool                // jkd is stopping: nothing starts any more
}

type appSlot struct {
	turn chan struct{} // capacity 1: full while an app is started or stopped
	// Under apps.mu.
	app  *app
	port int // the port its last app was found on: checked for another program before the next starts
}

type app struct {
	p     *proc.Process
	argv  []string
	start time.Time

	mu    sync.Mutex
	lines []string
	seen  int64     // lines ever written
	last  time.Time // when it last wrote a line; zero before the first
}

func (a *app) add(line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seen++
	a.last = time.Now()
	a.lines = append(a.lines, line)
	if len(a.lines) > appRing {
		a.lines = append(a.lines[:0], a.lines[len(a.lines)-appRing:]...)
	}
}

func (a *app) lastLine() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.last
}

func (a *app) tail() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.lines...)
}

func newApps(m *mcpBackends) *apps { return &apps{build: m.program, by: map[string]*appSlot{}} }

// takeTurn is dir's slot with its turn, which leave gives back.
func (s *apps) takeTurn(ctx context.Context, dir string) (slot *appSlot, leave func(), err error) {
	s.mu.Lock()
	slot = s.by[dir]
	if slot == nil {
		slot = &appSlot{turn: make(chan struct{}, 1)}
		s.by[dir] = slot
	}
	s.mu.Unlock()
	select {
	case slot.turn <- struct{}{}:
		return slot, func() { <-slot.turn }, nil
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// end stops the slot's app, whose turn the caller holds: nil when there was none.
func (s *apps) end(slot *appSlot) *proc.Exit {
	s.mu.Lock()
	a := slot.app
	slot.app = nil
	s.mu.Unlock()
	if a == nil {
		return nil
	}
	a.p.Stop(2 * time.Second)
	ex, _ := a.p.Wait()
	return ex
}

// running are the directories whose app still runs, sorted.
func (s *apps) running() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for dir, slot := range s.by {
		if slot.app != nil && !slot.app.exited() {
			out = append(out, dir)
		}
	}
	slices.Sort(out)
	return out
}

func (a *app) exited() bool {
	select {
	case <-a.p.Done():
		return true
	default:
		return false
	}
}

var _ tools.Apps = (*apps)(nil)

func (s *apps) Run(ctx context.Context, r tools.AppRequest) (string, bool, error) {
	switch r.Action {
	case "start":
		return s.startApp(ctx, r)
	case "logs":
		var a *app
		s.mu.Lock()
		if slot := s.by[r.Dir]; slot != nil {
			a = slot.app
		}
		s.mu.Unlock()
		if a == nil {
			return "no app is running for " + r.Dir + ": " + callform.Of(ctx).StartApp(), true, nil
		}
		return s.logs(a, r), false, nil
	case "stop":
		slot, leave, err := s.takeTurn(ctx, r.Dir) // after a start still building
		if err != nil {
			return "", true, err
		}
		defer leave()
		ex := s.end(slot)
		if ex == nil {
			return "no app is running for " + r.Dir, false, nil
		}
		return "stopped: " + ex.String(), false, nil
	}
	return "", true, tools.Invalid("action is start, logs or stop")
}

// program builds the project with a run job and is how to start what it built, or why there is
// nothing to start.
func (m *mcpBackends) program(ctx context.Context, r tools.AppRequest, env map[string]string) (*protocol.RunCommand, string, error) {
	j, err := m.d().Submit(protocol.SubmitParams{Origin: "mcp", Verb: "run", Dir: r.Dir, Build: &protocol.BuildRequest{}, Env: env, Trigger: "mcp", Detach: true})
	if err != nil {
		return nil, "", opsErr(err)
	}
	select {
	case <-j.Done():
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	out, _ := j.Outcome()
	if out.Status != protocol.JobSucceeded {
		_ = m.Wait(ctx, j.ID)
		text := fmt.Sprintf("the build did not succeed (%s)", out.Status)
		if run, ok, _ := m.FindJob(ctx, j.ID); ok {
			if v, err := m.Verdict(ctx, run); err == nil {
				text += "\n" + v
			}
		}
		return nil, text, nil
	}
	if out.Run == nil || len(out.Run.Argv) == 0 {
		return nil, "the project builds no program to run", nil
	}
	return out.Run, "", nil
}

// started is an app just started, as its readiness is judged.
type started struct {
	*app
	name string
	// port is the port it is to answer on, 0 until one is known, and held who else listened there
	// before it started.
	port int
	held *devloop.Holder
}

var errAppsClosed = errors.New("jkd is stopping and starts no app")

// launch builds the project of r and starts its program in place of the one that runs, in the
// directory's turn.
func (s *apps) launch(ctx context.Context, r tools.AppRequest) (st *started, why string, err error) {
	slot, leave, err := s.takeTurn(ctx, r.Dir)
	if err != nil {
		return nil, "", err
	}
	defer leave()
	s.end(slot)
	// The build and the program run in the calling agent's environment, as jk run from its shell
	// would (less jk's own secrets); in jkd's minimal one when the call carried none.
	env := agentEnv(mcp.EnvOf(ctx))
	run, why, err := s.build(ctx, r, env)
	if err != nil || why != "" {
		return nil, why, err
	}
	s.mu.Lock()
	port := slot.port
	s.mu.Unlock()
	if r.Port > 0 {
		port = r.Port
	}
	a := &app{argv: append(slices.Clone(run.Argv), r.Args...), start: time.Now()}
	st = &started{app: a, name: run.Program, port: r.Port, held: devloop.PortHolder(port)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, "", errAppsClosed
	}
	if a.p, err = proc.Start(context.Background(), proc.Spec{Argv: a.argv, Env: appEnv(env), Dir: r.Dir, Label: run.Program,
		Stdout: a.add, Stderr: a.add}); err != nil {
		return nil, err.Error(), nil
	}
	slot.app = a
	return st, "", nil
}

// found remembers the port dir's app a was found on.
func (s *apps) found(dir string, a *app, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slot := s.by[dir]; slot != nil && slot.app == a {
		slot.port = port
	}
}

func (s *apps) startApp(ctx context.Context, r tools.AppRequest) (string, bool, error) {
	a, why, err := s.launch(ctx, r)
	if err != nil {
		return "", true, err
	}
	if why != "" {
		return "FAIL: " + why, true, nil
	}
	wait := appDefaultWait
	if r.TimeoutS > 0 {
		wait = time.Duration(r.TimeoutS) * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		select {
		case <-a.p.Done():
			ex, _ := a.p.Wait()
			s.mu.Lock()
			if slot := s.by[r.Dir]; slot != nil && slot.app == a.app {
				slot.app = nil
			}
			s.mu.Unlock()
			taken := ""
			if a.held != nil {
				taken = fmt.Sprintf("; port %d was taken by %s when it started", a.held.Port(), a.held)
			}
			return "FAIL: " + ex.String() + " before it was ready" + taken + "\n" + lastLines(a.tail(), 30), true, nil
		case <-ctx.Done():
			return "", true, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if a.port == 0 {
			if a.port = devloop.LoggedPort(a.tail()); a.port > 0 {
				s.found(r.Dir, a.app, a.port)
			}
		}
		// Another port than the one held, or one its holder let go of, is the app's own.
		if a.held != nil && a.port > 0 && (a.held.Port() != a.port || !a.held.Still()) {
			a.held = nil
		}
		if a.port > 0 && a.held == nil && devloop.PortAnswers(a.port) && !a.exited() {
			return fmt.Sprintf("READY: %s answers on port %d (pid %d, %s)\n%s", a.name, a.port, a.p.PID(),
				time.Since(a.start).Round(10*time.Millisecond), lastLines(a.tail(), 10)), false, nil
		}
		if a.port == 0 && startedWithoutPort(a.start, a.lastLine(), time.Now(), deadline) {
			return fmt.Sprintf("STARTED: %s is running (pid %d) and named no port; pass port=… to wait for one, action=logs for its output\n%s",
				a.name, a.p.PID(), lastLines(a.tail(), 10)), false, nil
		}
		if time.Now().After(deadline) {
			why := fmt.Sprintf("nothing answered on port %d within %s", a.port, wait)
			if a.held != nil {
				why = fmt.Sprintf("port %d is still held by %s, which had it before the app started: its answers are not the app's", a.port, a.held)
			}
			return fmt.Sprintf("FAIL: %s; the app is still running (action=stop ends it)\n%s", why, lastLines(a.tail(), 30)), true, nil
		}
	}
}

// startedWithoutPort is devloop's judgment of a program that has named no port, as jk dev makes
// it (quiet since its last line; before its first, five times as long), its silent wait cut at
// start's deadline.
func startedWithoutPort(start, last, now, deadline time.Time) bool {
	if last.IsZero() && start.Add(devloop.SilentFactor*devloop.QuietReady).After(deadline) {
		return !now.Before(deadline)
	}
	return devloop.StartedWithoutPort(start, last, now, devloop.QuietReady)
}

func lastLines(lines []string, n int) string {
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s *apps) logs(a *app, r tools.AppRequest) string {
	lines := a.tail()
	if r.Log != "" {
		if b, err := os.ReadFile(r.Log); err == nil {
			lines = append(lines, strings.Split(strings.TrimRight(string(b), "\n"), "\n")...)
		}
	}
	if q := r.Request; q != "" {
		var keep func(string) bool
		if len(q) > 2 && strings.HasPrefix(q, "/") && strings.HasSuffix(q, "/") {
			if re, err := regexp.Compile(q[1 : len(q)-1]); err == nil {
				keep = re.MatchString
			}
		}
		if keep == nil {
			keep = func(l string) bool { return strings.Contains(l, q) }
		}
		var out []string
		for _, l := range lines {
			if keep(l) {
				out = append(out, l)
			}
		}
		lines = out
	}
	if len(lines) > r.Lines && r.Lines > 0 {
		lines = lines[len(lines)-r.Lines:]
	}
	text := strings.Join(lines, "\n")
	if len(text) > appLogChars {
		text = "…" + text[len(text)-appLogChars:]
	}
	state := "running"
	select {
	case <-a.p.Done():
		ex, _ := a.p.Wait()
		state = ex.String()
	default:
	}
	return fmt.Sprintf("%s (pid %d, %s): %d lines\n%s", strings.Join(a.argv[:1], " "), a.p.PID(), state, len(lines), text)
}

// stopAll ends every app and lets none start after it: jkd is stopping.
func (s *apps) stopAll() {
	s.mu.Lock()
	s.closed = true
	var all []*app
	for _, slot := range s.by {
		if slot.app != nil {
			all = append(all, slot.app)
		}
	}
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, a := range all {
		wg.Go(func() { a.p.Stop(time.Second) })
	}
	wg.Wait()
}

// appEnv is a started app's environment: the daemon's minimal one less every one of jk's own
// secrets (internal/secrets: the remote cache's token, a repository's login). A daemon installed as
// a service holds the installing shell's whole environment, and run start is open to an agent.
func appEnv(env map[string]string) []string {
	if env == nil {
		return secrets.WithoutOwn(minenv.ForChildren(os.Environ()), nil)
	}
	out := make([]string, 0, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return secrets.WithoutOwn(out, nil)
}
