package pack

import (
	"context"
	"errors"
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
	if !ea.cancelled || j.stopped > 3*time.Second {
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
// compile, which never ends by itself, is cancelled.
func TestCancellingTheJobStopsItsEarlyRuns(t *testing.T) {
	w := newWS(t, []string{"toy"}, earlyEnv())
	lib := w.member("lib", "toy", `{"op":"sleep"}`, map[string]string{"src/a.txt": "pub fn a\n"})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		// Cancel once the early compile runs.
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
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
	if ea == nil || !ea.cancelled || j.stopped > 3*time.Second {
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
				t.Fatalf("early actions %v", sortedKeys(j.early.actions))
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
