package pack

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// earlyEnv is the toy pack resolving, with early compiles that the resolve waits for: each
// test's early runs end before its resolve answers.
func earlyEnv(extra ...string) wsOpt {
	return withEnv(append([]string{"JK_TOY_RESOLVE=1", "JK_TOY_EARLY=1", "JK_TOY_EARLY_WAIT=1"}, extra...)...)
}

// earlyJob is a job as the pipeline runs one: a plan that may run early, then its schedule.
type earlyJob struct {
	plan    *Plan
	planErr error
	res     *sched.Result
	x       *Executor
	early   *Early
	sched   []sched.Event
	stopped time.Duration // how long Stop took, after a failed plan
}

func (w *ws) earlyJob(ctx context.Context, req PlanRequest, early bool) *earlyJob {
	w.t.Helper()
	j := &earlyJob{}
	if early {
		j.early = w.m.NewEarly(ctx, EarlyOptions{Run: func(ctx context.Context, sj sched.Job) (*sched.Result, error) {
			sj.ID = "early"
			return w.s.Run(ctx, sj)
		}})
		req.Early = j.early
	}
	if req.Verb == "" {
		req.Verb = "build"
	}
	if req.ResolveMode == "" {
		req.ResolveMode = protocol.ResolveLock
	}
	j.plan, j.planErr = w.m.Plan(ctx, req)
	if j.planErr != nil {
		t0 := time.Now()
		j.early.Stop()
		j.stopped = time.Since(t0)
		return j
	}
	j.early.Wait()
	if j.plan.Graph == nil {
		return j // a resolution alone (jk lock)
	}
	j.x = w.m.Executor(j.plan, RunOptions{Sink: w, Early: j.early})
	var mu sync.Mutex
	res, err := w.s.Run(ctx, sched.Job{ID: "job", Graph: j.plan.Graph, Runner: j.x, Cache: j.x, Mode: sched.FailFast,
		Sink: sched.SinkFunc(func(e sched.Event) { mu.Lock(); j.sched = append(j.sched, e); mu.Unlock() })})
	if err != nil {
		w.t.Fatal(err)
	}
	j.res = res
	j.x.Done()
	return j
}

func (w *ws) diagnostics(sub string) []protocol.DiagnosticEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []protocol.DiagnosticEvent
	for _, e := range w.events {
		if d, ok := e.(*protocol.DiagnosticEvent); ok && strings.Contains(d.Diagnostic.Message, sub) {
			out = append(out, *d)
		}
	}
	return out
}

func (j *earlyJob) elapsed(id string) time.Duration {
	for _, e := range j.sched {
		if e.Node != nil && e.Node.ID == id && (e.Kind == sched.Finished || e.Kind == sched.Failed) {
			return e.Elapsed
		}
	}
	return -1
}

// A member's compile, and then its dependent sibling's, run while the resolve still runs (the
// toy's resolve answers only once both are in its log, and the dependent's event came first);
// the real schedule takes them over as run in this job, with their own walls and what they said
// (one warning, once), and runs only what was not early. The early plan's own warning is never
// shown. The stored results are the real plan's keys: a plain build after hits them all.
func TestEarlyCompilesRunDuringTheResolveAndAreTakenOver(t *testing.T) {
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_EARLY_ORDER=reverse"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\nwarn here\n"})
	app := w.member("app", "toy", `{"deps":["lib"],"package":true}`, map[string]string{"src/main.txt": "pub fn main\n"})
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib, app}}, true)
	if j.planErr != nil || !j.res.Success {
		t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
	}
	if got := w.executed(); !slices.Equal(got, []string{"toy lib:toy:compile", "toy app:toy:compile", "toy deps/resolve:answered", "toy exec pkg.txt"}) {
		t.Fatalf("executions %q", got)
	}
	want := map[string]string{"lib:toy:compile": "succeeded", "app:toy:compile": "succeeded", "app:toy:package": "succeeded"}
	if got := statuses(j.res); !mapsEqual(got, want) {
		t.Fatalf("statuses %v", got)
	}
	for _, id := range []string{"lib:toy:compile", "app:toy:compile"} {
		ea := j.early.actions[id]
		if d := j.elapsed(id); ea == nil || d != ea.wall || d <= 0 {
			t.Errorf("%s: step elapsed %v, early wall %v", id, d, ea)
		}
	}
	if got := w.diagnostics("toy warning: warn here"); len(got) != 1 || got[0].Step != "lib:toy:compile" {
		t.Errorf("the compile's warning: %+v", got)
	}
	if got := w.diagnostics("early view"); len(got) != 0 {
		t.Errorf("the early plan's diagnostics were shown: %+v", got)
	}
	for _, d := range j.plan.Diagnostics {
		if strings.Contains(d.Message, "early view") {
			t.Errorf("the early plan's diagnostic is the plan's: %+v", d)
		}
	}
	if got := w.labels("lib:toy:compile"); !slices.Contains(got, "compiling 1 files") {
		t.Errorf("the compile's labels %q", got)
	}
	r := w.run(context.Background(), w.plan(lib, app))
	for id, s := range statuses(r) {
		if s != "cache-hit" {
			t.Errorf("%s: %s on a plain build after the early one", id, s)
		}
	}
}

// An early compile keyed otherwise than the real plan keys it (here its key material) is a
// wasted run: the real schedule runs the compile again under its own key, and nothing the early
// run stored is hit.
func TestEarlyCompileKeyedOtherwiseIsRunAgainNeverHit(t *testing.T) {
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_EARLY_LEVEL=early"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true)
	if j.planErr != nil || !j.res.Success {
		t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
	}
	if got := w.executed(); !slices.Equal(got, []string{"toy lib:toy:compile", "toy deps/resolve:answered", "toy lib:toy:compile"}) {
		t.Fatalf("executions %q", got)
	}
	if got := statuses(j.res)["lib:toy:compile"]; got != "succeeded" {
		t.Fatalf("status %s", got)
	}
	if ek, rk := j.early.actions["lib:toy:compile"].key, j.x.Key("lib:toy:compile"); ek == rk || ek == "" {
		t.Fatalf("keys %q and %q", ek, rk)
	}
	// The early record is under its own key: a plain build hits the real run's.
	if r := w.run(context.Background(), w.plan(lib)); statuses(r)["lib:toy:compile"] != "cache-hit" {
		t.Fatalf("%v", statuses(r))
	}
}

// A resolve that fails after an early compile started fails the plan exactly as without early
// runs; the early compile (one that never ends by itself) is cancelled, nothing it said reaches
// the job, and nothing of it is kept.
func TestEarlyRunsStopWhenTheResolveFails(t *testing.T) {
	plain := newWS(t, []string{"toy"}, withEnv("JK_TOY_RESOLVE=1", "JK_TOY_RESOLVE_ERROR=lib"))
	lib0 := plain.member("lib", "toy", `{"op":"sleep"}`, map[string]string{"src/a.txt": "pub fn a\nwarn w\n"})
	want := plain.earlyJob(context.Background(), PlanRequest{Members: []Member{lib0}}, false)

	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_RESOLVE_ERROR=lib"))
	lib := w.member("lib", "toy", `{"op":"sleep"}`, map[string]string{"src/a.txt": "pub fn a\nwarn w\n"})
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true)
	var pe, pe0 *PlanError
	if !errors.As(j.planErr, &pe) || !errors.As(want.planErr, &pe0) {
		t.Fatalf("plan errors %v and %v", j.planErr, want.planErr)
	}
	if j.planErr.Error() != want.planErr.Error() || len(pe.Diagnostics) != len(pe0.Diagnostics) || pe.Diagnostics[0].Phase != PhaseResolve {
		t.Fatalf("early: %v\nplain: %v", pe, pe0)
	}
	if got := w.executed(); !slices.Equal(got, []string{"toy lib:toy:compile", "toy deps/resolve:answered"}) {
		t.Fatalf("executions %q", got)
	}
	ea := j.early.actions["lib:toy:compile"]
	if !ea.cancelled || j.stopped > quick {
		t.Fatalf("the early compile: cancelled %v, Stop took %v", ea.cancelled, j.stopped)
	}
	if ea := j.early.take("lib:toy:compile", ea.key); ea != nil {
		t.Fatal("a stopped early run is taken over")
	}
	w.mu.Lock()
	n := len(w.events)
	w.mu.Unlock()
	if n != 0 {
		t.Fatalf("the job heard %d events of the early run", n)
	}
}

// An early compile that fails is the build's failure, said once: the real schedule takes the
// failure over (its error diagnostic once, the step failed, its dependent skipped) and does not
// compile again.
func TestAFailingEarlyCompileFailsTheBuildOnce(t *testing.T) {
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_EARLY_WAIT=lib"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\nan error here\n"})
	app := w.member("app", "toy", `{"deps":["lib"]}`, map[string]string{"src/main.txt": "pub fn main\n"})
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib, app}}, true)
	if j.planErr != nil {
		t.Fatal(j.planErr)
	}
	if got := statuses(j.res); got["lib:toy:compile"] != "failed" || got["app:toy:compile"] != "skipped" || j.res.Success {
		t.Fatalf("statuses %v", got)
	}
	if got := w.diagnostics("toy error"); len(got) != 1 || got[0].Step != "lib:toy:compile" || got[0].Diagnostic.Severity != protocol.SeverityError {
		t.Fatalf("errors said %+v", got)
	}
	if got := w.executed(); !slices.Equal(got, []string{"toy lib:toy:compile", "toy deps/resolve:answered"}) {
		t.Fatalf("executions %q", got)
	}
}

// Cancelling the job stops its early runs: the plan returns with the job's context, and the early
// compile, which never ends by itself, is cancelled. The resolve waits on a gate nothing opens:
// it answers when it sees the compile in the log, which is also what the cancel waits for, and
// on Windows the answer won that race and the plan ended without an error (CI run 47524307663).
func TestCancellingTheJobStopsItsEarlyRuns(t *testing.T) {
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_EARLY_GATE="+filepath.Join(t.TempDir(), "never")))
	lib := w.member("lib", "toy", `{"op":"sleep"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Cancel once the early compile runs.
		for deadline := time.Now().Add(hungAfter); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if b, _ := os.ReadFile(w.log); strings.Contains(string(b), "lib:toy:compile") {
				break
			}
		}
		cancel()
	}()
	j := w.earlyJob(ctx, PlanRequest{Members: []Member{lib}}, true)
	if j.planErr == nil || ctx.Err() == nil {
		t.Fatalf("plan %v", j.planErr)
	}
	ea := j.early.actions["lib:toy:compile"]
	if ea == nil || !ea.cancelled || j.stopped > quick {
		t.Fatalf("early compile %+v, Stop took %v", ea, j.stopped)
	}
}

// Frozen, update and offline resolves, and a plan that stops at its resolution (jk lock), never
// ask for early resolutions, and nothing is planned early.
func TestNoEarlyRunsOutsideALockModeResolveOnline(t *testing.T) {
	for _, tc := range []struct {
		name string
		req  PlanRequest
	}{
		{"frozen", PlanRequest{ResolveMode: protocol.ResolveFrozen}},
		{"update", PlanRequest{ResolveMode: protocol.ResolveUpdate}},
		{"offline", PlanRequest{Offline: true}},
		{"lock verb", PlanRequest{Verb: "lock", ResolveOnly: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_CALLS="+calls))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
			req := tc.req
			req.Members = []Member{lib}
			j := w.earlyJob(context.Background(), req, true)
			if j.planErr != nil {
				t.Fatal(j.planErr)
			}
			got := strings.Join(hostCalls(t, calls), " ")
			if !strings.Contains(got, "early=false") || strings.Contains(got, "early=true") || strings.Contains(got, "plan/actions:early") {
				t.Fatalf("host calls %s", got)
			}
			if len(j.early.actions) != 0 {
				t.Fatalf("early actions %v", slices.Sorted(maps.Keys(j.early.actions)))
			}
		})
	}
}

// The early flag is not part of the resolve's identity: a lock-mode resolve kept in the plan
// cache by a plan that ran early answers the same request from a plan that does not.
func TestTheEarlyFlagIsOutsideThePlanCacheKey(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_CALLS="+calls, `JK_TOY_PLANCACHE={"files":[{"path":"jk.toml"}]}`))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n", "jk.toml": "\n"})
	if j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true); j.planErr != nil {
		t.Fatal(j.planErr)
	}
	if got := strings.Join(hostCalls(t, calls), " "); !strings.Contains(got, "deps/resolve:lock:offline=false:early=true") {
		t.Fatalf("first plan's calls %s", got)
	}
	if j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, false); j.planErr != nil {
		t.Fatal(j.planErr)
	}
	if got := strings.Join(hostCalls(t, calls), " "); strings.Contains(got, "deps/resolve") {
		t.Fatalf("the second plan resolved again: %s", got)
	}
}

// countingBinder binds slowly and counts its calls per member, and how many ran at once.
type countingBinder struct {
	mu       sync.Mutex
	calls    map[string]int
	inside   atomic.Int32
	overlaps atomic.Int32
}

func (b *countingBinder) Bind(_ context.Context, _ *Host, member string, reqs []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	if b.inside.Add(1) > 1 {
		b.overlaps.Add(1)
	}
	defer b.inside.Add(-1)
	b.mu.Lock()
	b.calls[member]++
	b.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	return []protocol.BoundToolchain{{Member: member, Toolchain: "toolchain:toy:v1", Home: "/toy"}}, nil
}

// An early plan's binding of a member and the plan's own are one: each member is bound once, and
// no two binds run at once, though the plan reaches its toolchains while the early binds are in
// flight (the resolve does not wait for the early compiles here).
func TestEarlyAndRealPlansBindAMemberOnce(t *testing.T) {
	calls := filepath.Join(t.TempDir(), "calls")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_RESOLVE=1", "JK_TOY_EARLY=1", "JK_TOY_CALLS="+calls))
	lib := w.member("lib", "toy", `{"toolchain":"toy"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	app := w.member("app", "toy", `{"toolchain":"toy","deps":["lib"]}`, map[string]string{"src/main.txt": "pub fn main\n"})
	b := &countingBinder{calls: map[string]int{}}
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib, app}, Bind: b}, true)
	if j.planErr != nil || !j.res.Success {
		t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
	}
	if got := b.calls; got["lib"] != 1 || got["app"] != 1 || len(got) != 2 {
		t.Fatalf("binds %v", got)
	}
	// Both members were planned early: their binds are the ones the plan's own pass waited for.
	if got := strings.Count(strings.Join(hostCalls(t, calls), " "), "plan/actions:early"); got != 2 {
		t.Fatalf("%d early plans", got)
	}
	if n := b.overlaps.Load(); n != 0 {
		t.Fatalf("%d binds ran beside another", n)
	}
	if got := j.plan.Members["lib"].Toolchain; len(got) != 1 || got[0].Toolchain != "toolchain:toy:v1" {
		t.Fatalf("lib's toolchain %+v", got)
	}
}

// refusingBinder finds no toolchain for any member.
type refusingBinder struct{}

func (refusingBinder) Bind(context.Context, *Host, string, []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	return nil, errors.New("toolchain: no toy satisfies 28")
}

// A toolchain nothing satisfies fails the plan in the binder's own words, said once.
func TestARefusedToolchainIsSaidOnce(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"toolchain":"toy"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	for _, early := range []bool{false, true} {
		j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}, Bind: refusingBinder{}}, early)
		if want := "plan: member lib: toolchain: no toy satisfies 28"; j.planErr == nil || j.planErr.Error() != want {
			t.Errorf("early %v: plan failed with %v, want %s", early, j.planErr, want)
		}
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// logged is a manager log that a test reads back.
type logged struct {
	mu    sync.Mutex
	lines []string
}

func (l *logged) opt() wsOpt {
	return withConfig(func(c *Config) {
		logf := c.Logf
		c.Logf = func(f string, a ...any) {
			l.mu.Lock()
			l.lines = append(l.lines, fmt.Sprintf(f, a...))
			l.mu.Unlock()
			logf(f, a...)
		}
	})
}

func (l *logged) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, s := range l.lines {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

// setFault sets earlyFault for one test.
func setFault(t *testing.T, f func(stage, member string)) {
	earlyFault.Store(&f)
	t.Cleanup(func() { earlyFault.Store(nil) })
}

// within runs f and fails the test when it has not returned after hungAfter: a waiter left
// hanging.
func within(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	waitRecv(t, done, "return of a job's plan and run")
}

// panicBinder panics binding the members in panics (each the first n times, n < 0: always) and
// binds every other.
type panicBinder struct {
	mu     sync.Mutex
	panics map[string]int
	calls  map[string]int
}

func (b *panicBinder) Bind(_ context.Context, _ *Host, member string, _ []protocol.ToolchainRequest) ([]protocol.BoundToolchain, error) {
	b.mu.Lock()
	b.calls[member]++
	n, ok := b.panics[member]
	if ok && n != 0 {
		b.panics[member] = n - 1
	}
	b.mu.Unlock()
	if ok && n != 0 {
		panic("a binder bug binding " + member)
	}
	return []protocol.BoundToolchain{{Member: member, Toolchain: "toolchain:toy:v1", Home: "/toy"}}, nil
}

// A panic on an early goroutine (binding, planning, starting or running a member's early
// actions) drops that member's early run and is logged; it never ends the process (the test
// binary would die), never leaves the bind lock held or a waiter hanging (the job and a second
// one end; app, which reads lib's compile, waits on it), and the real schedule compiles the
// member and its dependent itself. The other member's early compile is
// taken over as usual. The resolve answers only once the panic happened (its gate file).
func TestAPanicOnAnEarlyGoroutineDropsThatMembersEarlyRun(t *testing.T) {
	for _, stage := range []string{"bind", "plan", "start", "run"} {
		t.Run(stage, func(t *testing.T) {
			gate := filepath.Join(t.TempDir(), "gate")
			var log logged
			w := newWS(t, []string{"toy"}, log.opt(), withEnv("JK_TOY_RESOLVE=1", "JK_TOY_EARLY=1", "JK_TOY_EARLY_WAIT=other", "JK_TOY_EARLY_GATE="+gate))
			lib := w.member("lib", "toy", `{"toolchain":"toy"}`, map[string]string{"src/a.txt": "pub fn a\n"})
			app := w.member("app", "toy", `{"toolchain":"toy","deps":["lib"]}`, map[string]string{"src/m.txt": "pub fn m\n"})
			other := w.member("other", "toy", `{"toolchain":"toy"}`, map[string]string{"src/o.txt": "pub fn o\n"})
			b := &panicBinder{panics: map[string]int{}, calls: map[string]int{}}
			var fired atomic.Int32
			boom := func(member string) {
				if member == "lib" && fired.Add(1) == 1 {
					_ = os.WriteFile(gate, nil, 0o644)
					panic("an early bug at " + stage)
				}
			}
			if stage == "bind" {
				b.panics["lib"] = 1
				setFault(t, func(s, member string) {
					if s == "plan" && member == "lib" {
						_ = os.WriteFile(gate, nil, 0o644) // the bind after this panics
						fired.Add(1)
					}
				})
			} else {
				setFault(t, func(s, member string) {
					if s == stage {
						boom(member)
					}
				})
			}
			var j *earlyJob
			within(t, func() {
				j = w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib, app, other}, Bind: b}, true)
			})
			if fired.Load() == 0 {
				t.Fatal("the fault never fired")
			}
			if j.planErr != nil || !j.res.Success {
				t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
			}
			got := w.executed()
			answered := slices.Index(got, "toy deps/resolve:answered")
			if answered < 0 || !slices.Equal(got[answered+1:], []string{"toy lib:toy:compile", "toy app:toy:compile"}) || !slices.Equal(got[:answered], []string{"toy other:toy:compile"}) {
				t.Fatalf("executions %q: lib and its dependent app compiled by the schedule, other early", got)
			}
			if j.early.has("lib:toy:compile") || !j.early.has("other:toy:compile") {
				t.Fatalf("early runs: lib %v, other %v", j.early.has("lib:toy:compile"), j.early.has("other:toy:compile"))
			}
			if n := log.count("panicked"); n == 0 {
				t.Fatal("the panic was not logged")
			}
			if stage == "bind" && b.calls["lib"] != 2 {
				t.Fatalf("lib bound %d times: the panicked bind is not remembered, the plan's own binds again", b.calls["lib"])
			}
			// Nothing is left held: a second job plans, binds and runs.
			within(t, func() {
				j = w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib, app, other}, Bind: b}, true)
			})
			if j.planErr != nil || !j.res.Success {
				t.Fatalf("the next job: plan %v, run %v", j.planErr, statuses(j.res))
			}
		})
	}
}

// A binder that panics every time fails the plan with its error, as a job whose binder panicked
// failed before early runs: the early plan's panic and the plan's own are both answered, and
// neither waits for the other.
func TestABinderThatAlwaysPanicsFailsThePlan(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_RESOLVE=1", "JK_TOY_EARLY=1"))
	lib := w.member("lib", "toy", `{"toolchain":"toy"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	b := &panicBinder{panics: map[string]int{"lib": -1}, calls: map[string]int{}}
	var j *earlyJob
	within(t, func() {
		j = w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}, Bind: b}, true)
	})
	if j.planErr == nil || !strings.Contains(j.planErr.Error(), "toolchain binder panicked") {
		t.Fatalf("plan error %v", j.planErr)
	}
}

// An early run that saw an input move while it ran stored nothing (core:input-changed), and is
// never taken over, though the input is back to the content its key holds when the schedule keys
// it (A, then B while it ran, then A): the schedule compiles A again, and the outputs are A's.
func TestAnEarlyRunThatSawItsInputMoveIsNotTakenOver(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_HOLD="+hold))
	lib := w.member("lib", "toy", `{"op":"hold"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	src := filepath.Join(lib.Dir, "src", "a.txt")
	go func() {
		// Once the early compile has keyed A and started, the source is B while it reads it.
		for deadline := time.Now().Add(hungAfter); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if b, _ := os.ReadFile(w.log); strings.Contains(string(b), "lib:toy:compile") {
				break
			}
		}
		_ = os.WriteFile(src, []byte("pub fn b, edited while it compiled\n"), 0o644)
		_ = os.WriteFile(hold, nil, 0o644)
	}()
	setFault(t, func(stage, member string) {
		if stage == "ran" && member == "lib" {
			_ = os.WriteFile(src, []byte("pub fn a\n"), 0o644) // back to A before the schedule
		}
	})
	j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true)
	if j.planErr != nil || !j.res.Success {
		t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
	}
	ea := j.early.actions["lib:toy:compile"]
	if ea == nil || !ea.ran || ea.unkept == "" || ea.key != j.x.Key("lib:toy:compile") {
		t.Fatalf("the early run: %+v; the schedule's key %q", ea, j.x.Key("lib:toy:compile"))
	}
	if got := w.executed(); !slices.Equal(got, []string{"toy lib:toy:compile", "toy deps/resolve:answered", "toy lib:toy:compile"}) {
		t.Fatalf("executions %q", got)
	}
	if got := w.out("lib", "out/all.txt"); !strings.HasPrefix(got, "pub fn a\n") || strings.Contains(got, "edited") {
		t.Fatalf("outputs %q", got)
	}
}

// An early run whose worker read a file beyond its key is taken over only while that file holds
// what the run read: one edited after the run (the stable key unchanged) makes the schedule
// compile again, as a cache lookup misses on it.
func TestAnEarlyRunWhoseReadsMovedIsNotTakenOver(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprintf("edited=%v", edit), func(t *testing.T) {
			extra := filepath.Join(t.TempDir(), "extra.txt")
			if err := os.WriteFile(extra, []byte("one\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_READS=file:"+extra))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
			setFault(t, func(stage, member string) {
				if edit && stage == "ran" && member == "lib" {
					_ = os.WriteFile(extra, []byte("two, after the early run\n"), 0o644)
				}
			})
			j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true)
			if j.planErr != nil || !j.res.Success {
				t.Fatalf("plan %v, run %v", j.planErr, statuses(j.res))
			}
			ea := j.early.actions["lib:toy:compile"]
			if ea == nil || ea.reads.Empty() || !ea.readsKeyed {
				t.Fatalf("the early run's reads: %+v", ea)
			}
			want := []string{"toy lib:toy:compile", "toy deps/resolve:answered"}
			if edit {
				want = append(want, "toy lib:toy:compile")
			}
			if got := w.executed(); !slices.Equal(got, want) {
				t.Fatalf("executions %q, want %q", got, want)
			}
		})
	}
}

// The workers an early run kept warm are trimmed when the job is done with their pool, as if its
// own schedule had run there: after a job whose every compile was taken over, and after a plan
// that failed (Stop), not after the idle wait (an hour here).
func TestEarlyRunsWorkersAreTrimmedWhenTheJobIsDone(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  []string
	}{
		{"taken over", nil},
		{"plan failed", []string{"JK_TOY_RESOLVE_ERROR=lib"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log logged
			w := newWS(t, []string{"toy"}, log.opt(), earlyEnv(tc.env...), withConfig(func(c *Config) { c.TrimAfter = time.Hour }))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
			j := w.earlyJob(context.Background(), PlanRequest{Members: []Member{lib}}, true)
			if got := w.executed(); tc.env == nil && (j.planErr != nil || !j.res.Success || !slices.Equal(got, []string{"toy lib:toy:compile", "toy deps/resolve:answered"})) {
				t.Fatalf("plan %v, run %v, executions %q", j.planErr, statuses(j.res), got)
			}
			if tc.env != nil && j.planErr == nil {
				t.Fatal("the plan did not fail")
			}
			waitUntil(t, "trim of the early runs' worker", func() bool { return log.count("toyc trimmed") > 0 })
			if n := log.count("toyc trimmed"); n != 1 {
				t.Fatalf("the early runs' worker was trimmed %d times, want once at once", n)
			}
		})
	}
}

// A verb whose plan holds no early kind (the kind names the verbs that plan it) asks for no early
// resolution: the resolve is sent early=false and nothing is planned early; a verb it names asks.
func TestNoEarlyResolutionsForAVerbNoEarlyKindNames(t *testing.T) {
	for _, tc := range []struct {
		verb  string
		early bool
	}{{"format", false}, {"audit", false}, {"build", true}} {
		t.Run(tc.verb, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_CALLS="+calls, "JK_TOY_EARLY_VERBS=build,test"))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
			j := w.earlyJob(context.Background(), PlanRequest{Verb: tc.verb, Members: []Member{lib}}, true)
			if j.planErr != nil {
				t.Fatal(j.planErr)
			}
			got := strings.Join(hostCalls(t, calls), " ")
			if asked := strings.Contains(got, "early=true"); asked != tc.early {
				t.Fatalf("early resolutions asked %v: %s", asked, got)
			}
			if ran := len(j.early.actions) > 0; ran != tc.early {
				t.Fatalf("early actions %v", slices.Sorted(maps.Keys(j.early.actions)))
			}
		})
	}
}

// Unfinished names the early runs the join will wait for (the pipeline says so on screen before
// it waits): a compile still running when the plan ends, and nothing once Wait returns.
func TestUnfinishedNamesWhatTheJoinWaitsFor(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "hold")
	w := newWS(t, []string{"toy"}, earlyEnv("JK_TOY_HOLD="+hold))
	lib := w.member("lib", "toy", `{"op":"hold"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	ctx := context.Background()
	early := w.m.NewEarly(ctx, EarlyOptions{Run: func(ctx context.Context, sj sched.Job) (*sched.Result, error) {
		sj.ID = "early"
		return w.s.Run(ctx, sj)
	}})
	defer early.Stop()
	if _, err := w.m.Plan(ctx, PlanRequest{Verb: "build", ResolveMode: protocol.ResolveLock, Members: []Member{lib}, Early: early}); err != nil {
		t.Fatal(err)
	}
	if got := early.Unfinished(); !slices.Equal(got, []string{"lib:toy:compile"}) {
		t.Fatalf("unfinished after the plan: %q", got)
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	early.Wait()
	if got := early.Unfinished(); len(got) != 0 {
		t.Fatalf("unfinished after Wait: %q", got)
	}
}
