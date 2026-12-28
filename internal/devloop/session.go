// Package devloop is jk dev's session, run inside jkd as a job of verb "dev": it starts the
// manifest's sidecars, builds, starts the application with the environment the sidecars
// contribute, and on every change rebuilds and restarts the application when the build succeeds
// (a failed build leaves the running application up and says so). Cancelling the session (Ctrl-C
// in the client, the client gone, jkd stopping) stops the application and then every sidecar, in
// reverse order, each with its whole process tree. Nothing here names a language: the program is
// whatever the run build hands back (protocol.RunCommand), the sidecars are commands.
package devloop

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/fswatch"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// Defaults of a Config's zero fields.
const (
	DefaultDebounce = 150 * time.Millisecond
	// MostDebounce bounds a burst of changes that never goes quiet.
	MostDebounce = 2 * time.Second
	// DefaultAppGrace is the application's time between the soft signal and the kill.
	DefaultAppGrace = 3 * time.Second
	// DefaultSidecarGrace is a sidecar's: a container engine's `compose up` stops its containers
	// on the soft signal, which takes a database a few seconds.
	DefaultSidecarGrace = 15 * time.Second
	// MaxRestarts is how many times in a row an `on-exit` sidecar is restarted before jk dev gives
	// up on it; StableRun is how long a run must last (or pass its probe) to start the count over.
	MaxRestarts = 5
	StableRun   = 30 * time.Second
	// keepLines is how many of a process's last lines a failure quotes.
	keepLines = 20
)

// Process is a started child as the session sees it: its whole tree is stopped together.
type Process interface {
	PID() int
	// Done is closed once it has exited and its output is read.
	Done() <-chan struct{}
	// ExitCode is its exit status once Done (-1 when a signal ended it).
	ExitCode() int
	// Stop ends it and everything it started: a soft signal, grace, then a kill. It returns once
	// it is gone.
	Stop(grace time.Duration)
}

// ProcSpec is what to launch.
type ProcSpec struct {
	Argv  []string
	Env   []string
	Dir   string
	Label string
	// Out receives each line of output (stream is stdout or stderr), on the process's own
	// goroutines.
	Out func(stream, line string)
	// Secrets are masked in each line before Out has it (proc.Spec.Secrets).
	Secrets *secrets.Set
}

// BuildResult is one build's answer.
type BuildResult struct {
	// Program is what to run; set when the build succeeded.
	Program *protocol.RunCommand
	// Fingerprint is what the build's outputs are made of (its steps' keys): a build with the
	// fingerprint of the one the running program came from leaves it running (a README edit, or
	// a save that changed nothing). Empty is unknown: the program restarts. A build that ran
	// nothing still restarts the program when its fingerprint moved (an edit undone: the cache
	// lays the earlier outputs down again).
	Fingerprint string
	// Failure says why the build did not succeed; "" when it did.
	Failure string
	// Config says the failure is the project's configuration (nothing to run, a manifest error):
	// on the session's first build it ends the session, as no save of a source would mend it.
	Config bool
}

// Config is one session.
type Config struct {
	Spec       Spec
	NoSidecars bool
	// Env is the environment every process starts from (the caller's, or jkd's minimal one for a
	// session from the agent channel); jk's own secrets are taken out here whatever it holds.
	Env []string
	// AppDotEnv are the .env files beneath the shell's environment for the application, lowest
	// first.
	AppDotEnv []string
	// AppName names the application in JK_DEV_<NAME>_URL.
	AppName string
	// Dir is the application's working directory.
	Dir  string
	Args []string
	// Debounce is the quiet time after a change before the rebuild.
	Debounce time.Duration
	// Build runs one build (changed: the paths that started it; nil for the first).
	Build func(ctx context.Context, changed []string) BuildResult
	// Watch reports changes to the workspace.
	Watch fswatch.Watcher
	// Respec reads the manifests again after a change to any jk.toml: the session reports a
	// [dev] table that changed (it is not applied until the session restarts). Nil: never re-read.
	Respec func() (Spec, error)
	Emit   func(protocol.JobEvent)
	Launch func(ProcSpec) (Process, error)
	// Lease admits a resident process (the application, a sidecar) against jkd's memory ledger:
	// it may wait, and returns watch (charge the started pid's resident set) and release. Nil
	// leases nothing.
	Lease func(ctx context.Context, owner string) (watch func(pid int), release func(), err error)
	// Stopping is closed when jkd begins to stop: the session ends as when cancelled.
	Stopping <-chan struct{}

	AppGrace, SidecarGrace time.Duration
	// Clock hooks for tests.
	after      func(time.Duration) <-chan time.Time
	now        func() time.Time                                // time.Now: a process's start and lines, its readiness
	quiet      time.Duration                                   // QuietReady
	lookup     func(port int, owners bool) ([]listener, error) // listeners
	every      time.Duration                                   // probeEvery
	settle     time.Duration                                   // holderSettle
	loggedTick time.Duration                                   // loggedTick
}

// ErrStopping is the cause a session ends with when jkd stops.
var ErrStopping = errors.New("jkd is stopping")

var errSessionOver = errors.New("the dev session is over")

// Failure is a session that cannot go on (a sidecar that was not ready): Run returns it.
type Failure struct{ Msg string }

func (f *Failure) Error() string { return f.Msg }

type session struct {
	c   Config
	ctx context.Context
	msg chan any

	mu       sync.Mutex
	stopping bool
	cars     []*car
	app      *running
	appGen   int
	leases   sync.WaitGroup // the leases not yet released (launch)
	lastPort int            // the port the app's latest run logged: the next run is checked for a holder there

	exports map[string]string // JK_DEV_<NAME>_URL of every process with a ready URL
}

// car is one sidecar's state across its runs.
type car struct {
	sc      Sidecar
	run     *running // the current run; nil between runs
	ready   bool     // its probe passed once (the session counts it ready from then on)
	stopped chan struct{}
}

// running is one started process: its output's tail and its pattern probe.
type running struct {
	p       Process
	started time.Time
	pattern *regexp.Regexp
	matched chan struct{}
	now     func() time.Time // the session's clock

	mu    sync.Mutex
	lines []string
	last  time.Time // when it last wrote a line
	port  int       // the last port its output named (LoggedPort)
	hit   bool
	ready bool
	held  *Holder // the app's port was another program's when it started
}

func (r *running) line(l string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, l)
	r.last = r.now()
	if p := LoggedPort([]string{l}); p > 0 {
		r.port = p
	}
	if len(r.lines) > keepLines {
		r.lines = r.lines[len(r.lines)-keepLines:]
	}
	if r.pattern != nil && !r.hit && r.pattern.MatchString(l) {
		r.hit = true
		close(r.matched)
	}
}

func (r *running) tail() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == 0 {
		return "(it printed nothing)"
	}
	return strings.Join(r.lines, "\n")
}

// Messages to the session's loop.
type (
	msgBuild     struct{ res BuildResult }
	msgChange    struct{ paths []string }
	msgCarReady  struct{ i int }
	msgCarFailed struct{ err error }
	msgAppReady  struct {
		gen int
		url string
	}
	msgAppFailed struct {
		gen int
		why string
	}
	msgAppExited  struct{ gen, pid, code int }
	msgWatchError struct{ err error }
)

// Run runs the session until ctx ends (the cause is returned), jkd stops (ErrStopping), or a
// sidecar fails (*Failure). Every process it started is gone when it returns.
func Run(ctx context.Context, c Config) error {
	if c.Debounce <= 0 {
		c.Debounce = DefaultDebounce
	}
	if c.AppGrace <= 0 {
		c.AppGrace = DefaultAppGrace
	}
	if c.SidecarGrace <= 0 {
		c.SidecarGrace = DefaultSidecarGrace
	}
	if c.after == nil {
		c.after = time.After
	}
	if c.now == nil {
		c.now = time.Now
	}
	if c.quiet <= 0 {
		c.quiet = QuietReady
	}
	if c.lookup == nil {
		c.lookup = listeners
	}
	if c.every <= 0 {
		c.every = probeEvery
	}
	if c.settle <= 0 {
		c.settle = holderSettle
	}
	if c.loggedTick <= 0 {
		c.loggedTick = loggedTick
	}
	if c.AppName == "" {
		c.AppName = "app"
	}
	c.Env = secrets.WithoutOwn(c.Env, nil)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	s := &session{c: c, ctx: ctx, msg: make(chan any, 64), exports: map[string]string{}}
	if c.NoSidecars {
		s.c.Spec.Sidecars = nil
	}
	defer s.stopAll()
	go func() {
		select {
		case <-c.Stopping:
			cancel(ErrStopping)
		case <-ctx.Done():
		}
	}()
	for _, sc := range s.c.Spec.Sidecars {
		if sc.Probe.URL != "" {
			s.exports[urlKey(sc.Name)] = sc.Probe.URL
		}
	}
	if s.c.Spec.App.URL != "" {
		s.exports[urlKey(s.c.AppName)] = s.c.Spec.App.URL
	}
	return s.loop(ctx, cancel)
}

func (s *session) loop(ctx context.Context, cancel context.CancelCauseFunc) error {
	var builds sync.WaitGroup
	defer func() {
		cancel(errSessionOver)
		builds.Wait() // a cancelled build ends before the session says it has
	}()
	building := false
	var pending []string
	build := func(changed []string) {
		building = true
		builds.Add(1)
		go func() {
			defer builds.Done()
			res := s.c.Build(ctx, changed)
			s.send(msgBuild{res})
		}()
	}
	// Sidecars start first and warm up while the first build runs.
	for i := range s.c.Spec.Sidecars {
		s.cars = append(s.cars, &car{sc: s.c.Spec.Sidecars[i], stopped: make(chan struct{})})
	}
	for i := range s.cars {
		if err := s.launchCar(i, 0); err != nil {
			return &Failure{Msg: err.Error()}
		}
	}
	if len(s.cars) > 0 {
		s.c.Emit(&protocol.Note{Text: fmt.Sprintf("jk dev: started %d sidecar(s): %s", len(s.cars), strings.Join(s.carNames(), ", "))})
	}
	build(nil)
	if s.c.Watch != nil {
		go s.watch(ctx)
	}
	var program *protocol.RunCommand
	built := false                 // the first build has answered
	var runningFP, wantedFP string // the running app's build's fingerprint; the one to start
	appWanted := false
	front := s.frontDoors()
	readyOnce := false // dev-ready said once (a front-door sidecar's session says it once)
	appReady := false
	appURL := "" // the app's own address: its [dev] ready URL, else the port it logs
	for {
		var m any
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case m = <-s.msg:
		}
		switch m := m.(type) {
		case msgBuild:
			building = false
			first := !built
			built = true
			switch {
			case ctx.Err() != nil:
			case first && m.res.Failure != "" && m.res.Config:
				return &Failure{Msg: "jk dev cannot start: " + m.res.Failure}
			case m.res.Failure != "":
				if a := s.current(); a != nil {
					s.note(fmt.Sprintf("build failed: %s; the app keeps running (pid %d)", m.res.Failure, a.p.PID()))
				} else {
					s.note("build failed: " + m.res.Failure + "; nothing runs until a build succeeds (save a change to retry)")
				}
			case m.res.Fingerprint != "" && m.res.Fingerprint == runningFP && s.current() != nil:
				s.note("nothing the app runs changed; it keeps running")
			default:
				program, wantedFP = m.res.Program, m.res.Fingerprint
				appWanted = true
			}
			if len(pending) > 0 && ctx.Err() == nil {
				s.note(fmt.Sprintf("%s changed during the build: building again", fswatch.Describe(pending)))
				build(pending)
				pending = nil
			}
		case msgChange:
			if s.c.Respec != nil && manifestChanged(m.paths) {
				if spec, err := s.c.Respec(); err != nil {
					s.warn("jk.toml: " + err.Error())
				} else if !sameSidecars(spec, s.c.Spec) || spec.App.String() != s.c.Spec.App.String() || spec.App.Timeout != s.c.Spec.App.Timeout {
					s.warn("[dev] changed: restart jk dev to apply it (this session keeps the tables it started with)")
				}
			}
			if building {
				pending = append(pending, m.paths...)
				continue
			}
			s.note(fswatch.Describe(m.paths) + " changed: building")
			build(m.paths)
		case msgCarReady:
			c := s.cars[m.i]
			s.c.Emit(&protocol.SidecarReady{Name: c.sc.Name, URL: c.sc.Probe.URL, FrontDoor: c.sc.Front})
		case msgCarFailed:
			return &Failure{Msg: m.err.Error()}
		case msgAppReady:
			// An app that has exited is never ready, whatever answered its probe.
			if a := s.current(); m.gen == s.gen() && a != nil && !exitedNow(a) {
				appReady, appURL = true, m.url
				a.mu.Lock()
				a.ready = true
				a.mu.Unlock()
			}
		case msgAppFailed:
			if m.gen == s.gen() {
				s.warn(m.why)
			}
		case msgAppExited:
			if m.gen == s.gen() {
				s.c.Emit(&protocol.AppExited{Module: module(program), Pid: m.pid, Exit: m.code})
				s.mu.Lock()
				a := s.app
				s.app = nil
				s.mu.Unlock()
				s.warn(exitNote(a, m.code))
				if a != nil {
					s.remember(a)
				}
				appReady = false
			}
		case msgWatchError:
			s.warn("watching stopped: " + m.err.Error() + "; restart jk dev to have it build again on a change")
		}
		if appWanted && program != nil && s.beforeReady() {
			appWanted = false
			appReady = false
			if err := s.startApp(ctx, program); err != nil {
				s.warn(err.Error())
				runningFP = ""
			} else {
				runningFP = wantedFP
			}
		}
		if appReady && s.current() != nil && s.allReady() && (!readyOnce || len(front) == 0) {
			readyOnce = true
			appReady = len(front) > 0 // with the app as the front door, the next restart says it again
			urls := front
			if len(urls) == 0 && appURL != "" {
				urls = []string{appURL}
			}
			ev := &protocol.DevReady{URLs: urls, App: display(program)}
			if len(urls) > 0 {
				ev.URL = urls[0]
			}
			s.c.Emit(ev)
			if len(urls) > 0 {
				s.note("ready · " + strings.Join(urls, " · "))
			} else {
				s.note("ready")
			}
		}
	}
}

// exitNote says the app exited on its own. One that never became ready is a failed start: its last
// lines say why (an address already in use), and a port another program held is named.
func exitNote(a *running, code int) string {
	const after = "jk dev restarts it after the next successful build"
	if a == nil {
		return fmt.Sprintf("the app exited (%d); %s", code, after)
	}
	a.mu.Lock()
	ready := a.ready
	a.mu.Unlock()
	if ready {
		return fmt.Sprintf("the app exited (%d); %s", code, after)
	}
	why := ""
	if a.held != nil {
		why = fmt.Sprintf("; port %d was taken by %s when it started", a.held.port, a.held)
	}
	return fmt.Sprintf("the app exited (%d) before it was ready%s; its last lines:\n%s\n%s", code, why, a.tail(), after)
}

// remember keeps the port a's run logged, for the next run's check.
func (s *session) remember(a *running) {
	a.mu.Lock()
	port := a.port
	a.mu.Unlock()
	if port > 0 {
		s.mu.Lock()
		s.lastPort = port
		s.mu.Unlock()
	}
}

func (s *session) send(m any) {
	select {
	case s.msg <- m:
	case <-s.ctx.Done():
	}
}

// note says what the session does, which is what the person ran it for.
func (s *session) note(text string) {
	s.c.Emit(&protocol.Note{Text: "jk dev: " + text, Kind: protocol.NoteResult})
}

// WarnCode is the code of the warnings a session gives: what the person must act on to have it all
// running again.
const WarnCode = "core:dev"

func (s *session) warn(text string) {
	s.c.Emit(&protocol.DiagnosticEvent{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: WarnCode, Message: "jk dev: " + text}})
}

func (s *session) carNames() []string {
	var out []string
	for _, c := range s.cars {
		out = append(out, c.sc.Name)
	}
	return out
}

func (s *session) frontDoors() []string {
	var out []string
	for _, sc := range s.c.Spec.Sidecars {
		if sc.Front && sc.Probe.URL != "" {
			out = append(out, sc.Probe.URL)
		}
	}
	return out
}

func (s *session) current() *running {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.app
}

func (s *session) gen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.appGen
}

// beforeReady reports whether every run-before sidecar's probe has passed.
func (s *session) beforeReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cars {
		if c.sc.Before && !c.ready {
			return false
		}
	}
	return true
}

func (s *session) allReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.cars {
		if !c.ready {
			return false
		}
	}
	return true
}

// watch feeds settled changes to the loop until ctx ends.
func (s *session) watch(ctx context.Context) {
	for {
		paths, err := s.c.Watch.Wait(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.send(msgWatchError{err})
			}
			return
		}
		all, err := fswatch.Settle(ctx, s.c.Watch, paths, s.c.Debounce, MostDebounce)
		if err != nil {
			if ctx.Err() == nil {
				s.send(msgWatchError{err})
			}
			return
		}
		s.send(msgChange{all})
	}
}

// env is base with the .env files beneath it (the shell wins over a file) and over laid on top.
func env(base []string, dotEnv []string, over map[string]string) []string {
	m := map[string]string{}
	var order []string
	set := func(k, v string) {
		if _, ok := m[k]; !ok {
			order = append(order, k)
		}
		m[k] = v
	}
	for _, f := range dotEnv {
		for k, v := range secrets.ReadDotEnv(f) {
			if !secrets.Own(k) {
				set(k, v)
			}
		}
	}
	for _, kv := range base {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			set(k, v)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(over)) {
		if !secrets.Own(k) {
			set(k, over[k])
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+m[k])
	}
	return out
}

// urlKey is JK_DEV_<NAME>_URL: the name upper-cased, every other character an underscore.
func urlKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return "JK_DEV_" + b.String() + "_URL"
}

// exportsFor is every exported URL but name's own.
func (s *session) exportsFor(name string) map[string]string {
	out := maps.Clone(s.exports)
	delete(out, urlKey(name))
	return out
}

// collapse keeps a carriage-return repaint's final state (a bundler's percentage, a spinner).
func collapse(line string) string {
	line = strings.TrimRight(line, "\r")
	if i := strings.LastIndexByte(line, '\r'); i >= 0 {
		return line[i+1:]
	}
	return line
}

func module(p *protocol.RunCommand) string {
	if p == nil || p.Member == protocol.RootMember {
		return ""
	}
	return p.Member
}

func display(p *protocol.RunCommand) string {
	if p == nil {
		return ""
	}
	s := strings.Join(p.Argv, " ")
	if len(s) > 160 {
		s = s[:80] + " … " + s[len(s)-60:]
	}
	return s
}

func manifestChanged(paths []string) bool {
	return slices.ContainsFunc(paths, func(p string) bool {
		return p == "jk.toml" || strings.HasSuffix(p, "/jk.toml")
	})
}

func sameSidecars(a, b Spec) bool {
	if len(a.Sidecars) != len(b.Sidecars) {
		return false
	}
	for i := range a.Sidecars {
		x, y := a.Sidecars[i], b.Sidecars[i]
		if x.Name != y.Name || !slices.Equal(x.Argv, y.Argv) || x.Dir != y.Dir || !maps.Equal(x.Env, y.Env) ||
			x.Probe.String() != y.Probe.String() || x.Probe.Timeout != y.Probe.Timeout || x.Front != y.Front || x.Before != y.Before || x.Restart != y.Restart {
			return false
		}
	}
	return true
}
