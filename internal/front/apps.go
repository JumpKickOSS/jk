package front

import (
	"context"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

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
// port answers: the port asked for, else one the app logs. logs tails those lines, stop ends it.

const (
	appRing        = 4000             // lines kept per app
	appLogChars    = 16000            // most characters a logs answer carries
	appDefaultWait = 60 * time.Second // start's wait for the port
)

type apps struct {
	m  *mcpBackends
	mu sync.Mutex
	by map[string]*app // by project directory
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

func newApps(m *mcpBackends) *apps { return &apps{m: m, by: map[string]*app{}} }

var _ tools.Apps = (*apps)(nil)

func (s *apps) Run(ctx context.Context, r tools.AppRequest) (string, bool, error) {
	switch r.Action {
	case "start":
		return s.startApp(ctx, r)
	case "logs":
		s.mu.Lock()
		a := s.by[r.Dir]
		s.mu.Unlock()
		if a == nil {
			return "no app is running for " + r.Dir + ": " + callform.Of(ctx).StartApp(), true, nil
		}
		return s.logs(a, r), false, nil
	case "stop":
		s.mu.Lock()
		a := s.by[r.Dir]
		delete(s.by, r.Dir)
		s.mu.Unlock()
		if a == nil {
			return "no app is running for " + r.Dir, false, nil
		}
		a.p.Stop(2 * time.Second)
		ex, _ := a.p.Wait()
		return "stopped: " + ex.String(), false, nil
	}
	return "", true, tools.Invalid("action is start, logs or stop")
}

func (s *apps) startApp(ctx context.Context, r tools.AppRequest) (string, bool, error) {
	s.mu.Lock()
	old := s.by[r.Dir]
	delete(s.by, r.Dir)
	s.mu.Unlock()
	if old != nil {
		old.p.Stop(2 * time.Second)
		_, _ = old.p.Wait()
	}
	d := s.m.d()
	// The build and the program run in the calling agent's environment, as jk run from its shell
	// would (less jk's own secrets); in jkd's minimal one when the call carried none.
	env := agentEnv(mcp.EnvOf(ctx))
	j, err := d.Submit(protocol.SubmitParams{Origin: "mcp", Verb: "run", Dir: r.Dir, Build: &protocol.BuildRequest{}, Env: env, Trigger: "mcp", Detach: true})
	if err != nil {
		return "", true, opsErr(err)
	}
	select {
	case <-j.Done():
	case <-ctx.Done():
		return "", true, ctx.Err()
	}
	out, _ := j.Outcome()
	if out.Status != protocol.JobSucceeded {
		_ = s.m.Wait(ctx, j.ID)
		text := fmt.Sprintf("FAIL: the build did not succeed (%s)", out.Status)
		if run, ok, _ := s.m.FindJob(ctx, j.ID); ok {
			if v, err := s.m.Verdict(ctx, run); err == nil {
				text += "\n" + v
			}
		}
		return text, true, nil
	}
	if out.Run == nil || len(out.Run.Argv) == 0 {
		return "FAIL: the project builds no program to run", true, nil
	}
	a := &app{argv: append(append([]string(nil), out.Run.Argv...), r.Args...), start: time.Now()}
	p, err := proc.Start(context.Background(), proc.Spec{Argv: a.argv, Env: appEnv(env), Dir: r.Dir, Label: out.Run.Program,
		Stdout: a.add, Stderr: a.add})
	if err != nil {
		return "FAIL: " + err.Error(), true, nil
	}
	a.p = p
	s.mu.Lock()
	s.by[r.Dir] = a
	s.mu.Unlock()
	wait := appDefaultWait
	if r.TimeoutS > 0 {
		wait = time.Duration(r.TimeoutS) * time.Second
	}
	deadline := time.Now().Add(wait)
	port := r.Port
	for {
		select {
		case <-p.Done():
			ex, _ := p.Wait()
			s.mu.Lock()
			if s.by[r.Dir] == a {
				delete(s.by, r.Dir)
			}
			s.mu.Unlock()
			return "FAIL: " + ex.String() + " before it was ready\n" + lastLines(a.tail(), 30), true, nil
		case <-ctx.Done():
			return "", true, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		if port == 0 {
			port = devloop.LoggedPort(a.tail())
		}
		if port > 0 && devloop.PortAnswers(port) {
			return fmt.Sprintf("READY: %s answers on port %d (pid %d, %s)\n%s", out.Run.Program, port, p.PID(),
				time.Since(a.start).Round(10*time.Millisecond), lastLines(a.tail(), 10)), false, nil
		}
		if port == 0 && startedWithoutPort(a.start, a.lastLine(), time.Now(), deadline) {
			return fmt.Sprintf("STARTED: %s is running (pid %d) and named no port; pass port=… to wait for one, action=logs for its output\n%s",
				out.Run.Program, p.PID(), lastLines(a.tail(), 10)), false, nil
		}
		if time.Now().After(deadline) {
			return fmt.Sprintf("FAIL: nothing answered on port %d within %s; the app is still running (action=stop ends it)\n%s",
				port, wait, lastLines(a.tail(), 30)), true, nil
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

// stopAll ends every app: jkd is stopping.
func (s *apps) stopAll() {
	s.mu.Lock()
	all := s.by
	s.by = map[string]*app{}
	s.mu.Unlock()
	for _, a := range all {
		a.p.Stop(time.Second)
	}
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
