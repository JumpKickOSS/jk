package pack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack/internal/toypack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

func libApp(w *ws, appPack string) (lib, app Member) {
	lib = w.member("lib", "toy", `{}`, map[string]string{
		"src/a.txt": "pub fn a\nbody a\n",
		"src/b.txt": "pub fn b\nwarn here\n",
	})
	app = w.member("app", appPack, `{"deps":["lib"],"package":true}`, map[string]string{
		"src/main.txt": "pub fn main\ncalls a\n",
	})
	return lib, app
}

func TestPlanExecuteAndCache(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib, app := libApp(w, "toy")
	p := w.plan(lib, app)

	if got := slices.Sorted(maps.Keys(p.Actions)); !reflect.DeepEqual(got, []string{"app:toy:compile", "app:toy:package", "lib:toy:compile"}) {
		t.Fatalf("actions = %v", got)
	}
	if deps := p.Graph.Node("app:toy:compile").Deps; !reflect.DeepEqual(deps, []string{"lib:toy:compile"}) {
		t.Fatalf("app compile deps = %v", deps)
	}

	// First run: everything executes.
	r := w.run(context.Background(), p)
	if !r.Success {
		t.Fatalf("run failed: %+v", r.Nodes)
	}
	if got := w.executed(); len(got) != 3 {
		t.Fatalf("executions = %v", got)
	}
	if got := w.out("lib", "api.txt"); got != "pub fn a\npub fn b\n" {
		t.Fatalf("lib api = %q", got)
	}
	if got := w.out("app", "pkg.txt"); !strings.HasPrefix(got, "pub fn main\ncalls a\ndep ") {
		t.Fatalf("app pkg = %q", got)
	}
	var labels, warnings, outputs int
	for _, e := range w.events {
		switch e := e.(type) {
		case *protocol.StepLabel:
			labels++
		case *protocol.DiagnosticEvent:
			if e.Member == "lib" && e.Step == "lib:toy:compile" && e.Diagnostic.Severity == protocol.SeverityWarning {
				warnings++
			}
		case *protocol.Output:
			outputs++
		}
	}
	if labels < 2 || warnings != 1 || outputs < 3 {
		t.Fatalf("events: %d labels, %d warnings, %d outputs", labels, warnings, outputs)
	}

	// Second run of a fresh plan: every action is a cache hit, nothing executes.
	r = w.run(context.Background(), w.plan(lib, app))
	for id, s := range statuses(r) {
		if s != "cache-hit" {
			t.Errorf("%s: %s on the second run", id, s)
		}
	}
	if got := w.executed(); len(got) != 0 {
		t.Fatalf("second run executed %v", got)
	}

	// Outputs deleted: a hit restores them from the cache.
	if err := os.RemoveAll(filepath.Join(w.root, "ws", "target")); err != nil {
		t.Fatal(err)
	}
	r = w.run(context.Background(), p)
	if !r.Success || len(w.executed()) != 0 {
		t.Fatalf("restore run: %v", statuses(r))
	}
	if got := w.out("app", "pkg.txt"); !strings.HasPrefix(got, "pub fn main") {
		t.Fatalf("restored pkg = %q", got)
	}

	// One input changed: only its action and dependents run.
	w.write("app", "src/main.txt", "pub fn main\ncalls b\n")
	r = w.run(context.Background(), p)
	want := map[string]string{"lib:toy:compile": "cache-hit", "app:toy:compile": "succeeded", "app:toy:package": "succeeded"}
	if got := statuses(r); !reflect.DeepEqual(got, want) {
		t.Fatalf("after app change: %v", got)
	}
	w.executed()
}

// A worker that says its execution read what the key does not hold (ExecuteResult.Uncacheable)
// gets nothing stored: the next run executes it again. The package step, an exec of the same
// inputs, is stored as usual.
func TestUncacheableResultIsNotStored(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_UNCACHEABLE=read a file the key does not hold"))
	lib, app := libApp(w, "toy")
	for run := 1; run <= 2; run++ {
		r := w.run(context.Background(), w.plan(lib, app))
		if !r.Success {
			t.Fatalf("run %d: %v", run, statuses(r))
		}
		got := strings.Join(w.executed(), " ")
		if !strings.Contains(got, "lib:toy:compile") || !strings.Contains(got, "app:toy:compile") {
			t.Fatalf("run %d executed %v, want both worker compiles (neither was stored)", run, got)
		}
	}
}

// An exec action whose report says it must not be stored (CollectResult.Uncacheable) runs again
// next time; its diagnostics still count.
func TestCollectUncacheableIsNotStored(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"lint":"warn w\nnostore the tool did not answer from its own cache"}`, map[string]string{"src/a.txt": "x\n"})
	for run := 1; run <= 2; run++ {
		r := w.run(context.Background(), w.plan(lib))
		if !r.Success {
			t.Fatalf("run %d: %v", run, statuses(r))
		}
		if st := r.Nodes["lib:toy:lint"].Status; st == sched.CachedHit {
			t.Fatalf("run %d: the lint step was stored and replayed", run)
		}
	}
	lib = w.member("lib", "toy", `{"lint":"warn w"}`, map[string]string{"src/a.txt": "x\n"})
	w.run(context.Background(), w.plan(lib))
	if r := w.run(context.Background(), w.plan(lib)); r.Nodes["lib:toy:lint"].Status != sched.CachedHit {
		t.Fatalf("without the report's word the step is not stored: %v", statuses(r))
	}
}

func TestInterfaceDigestAvoidance(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib, app := libApp(w, "toy")
	p := w.plan(lib, app)
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatal("first run failed")
	}
	w.executed()

	// A non-interface change in lib: lib recompiles, its api is unchanged, so app's compile
	// (keyed on lib's interface) is a hit, and so is app's package.
	w.write("lib", "src/a.txt", "pub fn a\nbody a changed\n")
	r := w.run(context.Background(), p)
	want := map[string]string{"lib:toy:compile": "succeeded", "app:toy:compile": "cache-hit", "app:toy:package": "cache-hit"}
	if got := statuses(r); !reflect.DeepEqual(got, want) {
		t.Fatalf("non-interface change: %v", got)
	}
	if got := w.executed(); !reflect.DeepEqual(got, []string{"toy lib:toy:compile"}) {
		t.Fatalf("executed %v", got)
	}

	// An interface change runs the dependents too.
	w.write("lib", "src/a.txt", "pub fn a2\nbody a changed\n")
	r = w.run(context.Background(), p)
	for id, s := range statuses(r) {
		if s != "succeeded" {
			t.Errorf("interface change: %s %s", id, s)
		}
	}
}

func TestCompileErrorFails(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "an error here\n"})
	r := w.run(context.Background(), w.plan(lib))
	n := r.Nodes["lib:toy:compile"]
	if r.Success || n.Err == nil || !strings.Contains(n.Err.Error(), "toy error: an error here") {
		t.Fatalf("result %+v", n)
	}
	// A failed action is not cached and a fix runs it again on the same warm worker.
	w.write("lib", "src/a.txt", "fine\n")
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("after fix: %+v", r.Nodes)
	}
}

func TestWorkerCrash(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"op":"crash"}`, map[string]string{"src/a.txt": "x\n"})
	r := w.run(context.Background(), w.plan(lib))
	n := r.Nodes["lib:toy:compile"]
	var we *WorkerError
	if r.Success || !errors.As(n.Err, &we) {
		t.Fatalf("want a WorkerError, got %+v", n)
	}
	msg := n.Err.Error()
	for _, s := range []string{"worker toy/toyc", "exited with code 3", "crashing on purpose", "lib:toy:compile", "run again on a fresh worker"} {
		if !strings.Contains(msg, s) {
			t.Errorf("error %q lacks %q", msg, s)
		}
	}
	// It ran twice: the death, then once more on a fresh worker, which died too.
	if got := w.replays(); len(got) != 1 {
		t.Errorf("replay warnings: %q, want one", got)
	}
	// The next run starts a fresh worker.
	lib = w.member("lib", "toy", `{}`, nil)
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("after crash: %+v", r.Nodes)
	}
}

// A worker that dies mid-execution of something other than memory (a crash, a kill jkd did not
// send) costs nothing jkd cannot rebuild: the execution runs again once on a fresh worker, the
// step is green, and one warning says what happened.
func TestWorkerDeathRunsAgainOnceOnAFreshWorker(t *testing.T) {
	w := newWS(t, nil)
	w.extra = append(w.extra, "JK_TOY_CRASH_ONCE="+filepath.Join(w.root, "crashed"))
	w.register("toy", 0)
	lib := w.member("lib", "toy", `{"op":"crash-once"}`, map[string]string{"src/a.txt": "x\n"})
	r := w.run(context.Background(), w.plan(lib))
	if !r.Success {
		t.Fatalf("a worker that died once: %v", statuses(r))
	}
	got := w.replays()
	if len(got) != 1 || !strings.Contains(got[0], "worker toy/toyc exited with code 3") || !strings.Contains(got[0], "lib:toy:compile; ran it again on a fresh worker") {
		t.Fatalf("replay warnings: %q", got)
	}
	if got := w.memoryRetries(); len(got) != 0 {
		t.Errorf("a crash counted as a death of memory: %q", got)
	}
}

// replays are the step warnings of executions run again after their worker died.
func (w *ws) replays() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, e := range w.events {
		if d, ok := e.(*protocol.DiagnosticEvent); ok && d.Diagnostic.Code == CodeWorkerReplay {
			if d.Diagnostic.Severity != protocol.SeverityWarning {
				w.t.Errorf("a replay is a %s, want a warning", d.Diagnostic.Severity)
			}
			out = append(out, d.Diagnostic.Message)
		}
	}
	return out
}

// A host that dies mid-plan (here in plan/actions, after member/read and deps/resolve told it the
// members) is planned on again from the start, once, on a fresh host: the plan succeeds and the
// status keeps how the first one ended.
func TestHostCrashMidPlanIsPlannedAgainOnAFreshHost(t *testing.T) {
	w := newWS(t, nil)
	marker := filepath.Join(w.root, "crashed")
	w.extra = append(w.extra, "JK_TOY_CRASH_PLAN="+marker)
	w.register("toy", 0)
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	p, err := w.m.Plan(context.Background(), PlanRequest{Members: []Member{lib}})
	if err != nil {
		t.Fatalf("a plan whose host died once: %v", err)
	}
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatal("run after the replay failed")
	}
	st := w.m.Status()[0]
	if st.Starts != 2 || !st.Running || !strings.Contains(st.LastGone, "exited with code 7") {
		t.Fatalf("status %+v", st)
	}
}

// A host that dies again planning the same request on the fresh host fails the plan with its
// death: a *HostError naming how it ended, and that it was planned again.
func TestHostCrashTwiceMidPlanIsThePlansError(t *testing.T) {
	w := newWS(t, nil)
	marker := filepath.Join(w.root, "no-such-dir", "crashed") // never written: every plan crashes
	w.extra = append(w.extra, "JK_TOY_CRASH_PLAN="+marker)
	w.register("toy", 0)
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	_, err := w.m.Plan(context.Background(), PlanRequest{Members: []Member{lib}})
	var he *HostError
	if !errors.As(err, &he) || he.Method != "plan/actions" || !strings.Contains(err.Error(), "exited with code 7") ||
		!strings.Contains(err.Error(), "crashing on purpose") || !strings.Contains(err.Error(), "planned again on a fresh host") {
		t.Fatalf("want a HostError naming the exit and the replay, got %v", err)
	}
	if st := w.m.Status()[0]; st.Starts != 2 {
		t.Fatalf("the host started %d times, want twice (the plan and its one replay)", st.Starts)
	}
}

// A cancelled step on a worker that runs several executions at once ends the step, not the
// worker: its other executions go on, so it stays warm. That holds however many slots it was
// offered: a host short of free memory offers the toy worker (64 MiB) one of its two, as a busy
// 16 GiB Mac offered the TypeScript host one of its four, and a cancel there killed the host.
func TestCancelMidAction(t *testing.T) {
	for _, tc := range []struct {
		name  string
		host  proc.HostMemory
		slots string
	}{
		{"roomy host", proc.HostMemory{Total: 64 << 30, Available: 48 << 30}, "2 of 2 slots offered"},
		// 32 MiB free past the host's reserve (2 GiB): room for one slot's worker, not two.
		{"host short of memory", proc.HostMemory{Total: 4 << 30, Available: 2<<30 + 32<<20}, "1 of 1 slots offered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var started []string
			w := newWS(t, []string{"toy"}, withConfig(func(c *Config) {
				c.HostMemory = func() proc.HostMemory { return tc.host }
				logf := c.Logf
				c.Logf = func(f string, a ...any) {
					if line := fmt.Sprintf(f, a...); strings.Contains(line, "slots offered") {
						mu.Lock()
						started = append(started, line)
						mu.Unlock()
					}
					logf(f, a...)
				}
			}))
			lib := w.member("lib", "toy", `{"op":"sleep"}`, map[string]string{"src/a.txt": "x\n"})
			p := w.plan(lib)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sleeping := make(chan struct{})
			var once bool
			sink := EventSinkFunc(func(e protocol.JobEvent) {
				if l, ok := e.(*protocol.StepLabel); ok && l.Text == "sleeping" && !once {
					once = true
					close(sleeping)
				}
			})
			done := make(chan *sched.Result)
			go func() {
				r, _ := w.m.Run(ctx, w.s, "job", p, RunOptions{Sink: sink}, nil, sched.FailFast)
				done <- r
			}()
			waitRecv(t, sleeping, "start of the action's sleep")
			start := time.Now()
			cancel()
			r := waitRecv(t, done, "end of the run after cancel")
			if !r.Cancelled || r.Nodes["lib:toy:compile"].Status != sched.CancelledStatus {
				t.Fatalf("result %+v", r)
			}
			if d := time.Since(start); d > quick {
				t.Fatalf("cancel took %s%s", d, loadNote())
			}
			mu.Lock()
			defer mu.Unlock()
			if len(started) != 1 || !strings.Contains(started[0], tc.slots) {
				t.Fatalf("workers started %q, want one with %q", started, tc.slots)
			}
			if idle, busy := w.m.Workers(); idle != 1 || busy != 0 {
				t.Fatalf("a shared worker is not kept warm after a cancel: idle %d busy %d", idle, busy)
			}
		})
	}
}

func TestMemoryBudgetReachesWorkerAndExec(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"op":"mem","package":true}`, map[string]string{"src/a.txt": "x\n"})
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	if got := w.out("lib", "out/all.txt"); !strings.Contains(got, "budget env=67108864 mib=64 hello=67108864") {
		t.Fatalf("worker saw %q", got)
	}
	if got := w.out("lib", "pkg.txt"); !strings.Contains(got, "budget env=67108864 mib=64") {
		t.Fatalf("exec saw %q", got)
	}
}

func TestTwoPacksOneGraph(t *testing.T) {
	w := newWS(t, []string{"toy", "toyb"})
	lib, app := libApp(w, "toyb")
	p := w.plan(lib, app)
	in := p.Actions["app:toyb:compile"].Inputs
	if !slices.ContainsFunc(in, func(i protocol.Input) bool { return i.Action == "lib:toy:compile" && i.Interface }) {
		t.Fatalf("app's compile does not take lib's interface across packs: %+v", in)
	}
	r := w.run(context.Background(), p)
	if !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	got := w.executed()
	slices.Sort(got)
	want := []string{"toy lib:toy:compile", "toyb app:toyb:compile", "toyb exec pkg.txt"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("executed %v", got)
	}
	if st := w.m.Status(); len(st) != 2 || !st[0].Running || !st[1].Running {
		t.Fatalf("status %+v", st)
	}
}

func TestHostIdleExitAndDrain(t *testing.T) {
	w := newWS(t, nil)
	w.register("toy", 100)
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("run failed: %+v", r.Nodes)
	}
	waitUntil(t, "exit of the idle host", func() bool { return !w.m.Status()[0].Running })
	if st := w.m.Status()[0]; st.LastGone != "" {
		t.Fatalf("an idle stop is not a crash: %+v", st)
	}
	if idle, _ := w.m.Workers(); idle != 1 {
		t.Fatalf("the warm worker outlives an idle host: idle %d", idle)
	}
	ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
	defer cancel()
	if err := w.m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if idle, busy := w.m.Workers(); idle+busy != 0 {
		t.Fatalf("workers after drain: %d idle %d busy", idle, busy)
	}
	if _, err := w.m.Plan(ctx, PlanRequest{Members: []Member{lib}}); !errors.Is(err, ErrShutDown) {
		t.Fatalf("plan after drain: %v", err)
	}
}

func TestInProcessHostAndWorker(t *testing.T) {
	w := newWS(t, nil)
	opt := toypack.Options{Pack: "toy", Log: w.log, InProcess: true}
	err := w.m.RegisterInProcess(InProcess{
		Pack: "toy",
		Host: func(ctx context.Context, rwc ioRWC) error { return toypack.ServeHost(ctx, rwc, opt) },
		Workers: map[string]Serve{"toyc": func(ctx context.Context, rwc ioRWC) error {
			return toypack.ServeWorker(ctx, rwc, opt)
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub x\n"})
	app := w.member("app", "toy", `{"deps":["lib"]}`, map[string]string{"src/a.txt": "y\n"})
	p := w.plan(lib, app)
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("run: %+v", r.Nodes)
	}
	if st := w.m.Status()[0]; !st.Running || st.PID != 0 {
		t.Fatalf("status %+v", st)
	}
	if r := w.run(context.Background(), p); !r.Success || len(w.executed()) != 2 {
		t.Fatalf("second run should be all hits: %v", statuses(r))
	}
}

func TestPlanRefusesBadActions(t *testing.T) {
	desc := toypack.Descriptor(toypack.Options{Pack: "toy", Exe: "/bin/toy"})
	good := func() protocol.Action {
		return protocol.Action{
			ID: "m:toy:compile", Member: "m", Kind: "toy:compile",
			Inputs:  []protocol.Input{{Role: "source", Glob: "src/**/*.txt"}},
			Outputs: []protocol.OutputDecl{{Name: "out", Path: "out", Kind: "dir"}},
			Key:     protocol.KeyMaterial{Version: "1"},
			Run:     protocol.Run{Worker: &protocol.WorkerRun{Pool: "toyc"}},
		}
	}
	cases := []struct {
		name string
		edit func(a *protocol.Action)
		want string
	}{
		{"good", func(*protocol.Action) {}, ""},
		{"unknown member", func(a *protocol.Action) { a.Member = "x" }, "member"},
		{"bad kind", func(a *protocol.Action) { a.Kind = "Compile" }, "kind"},
		{"undeclared kind", func(a *protocol.Action) { a.Kind = "toy:link" }, "step kinds"},
		{"two sources", func(a *protocol.Action) { a.Inputs[0].Path = "x" }, "exactly one"},
		{"escaping path", func(a *protocol.Action) { a.Inputs[0] = protocol.Input{Role: "r", Path: "../x"} }, "relative"},
		{"unknown action", func(a *protocol.Action) { a.Inputs[0] = protocol.Input{Role: "r", Action: "y", Output: "o"} }, "not planned"},
		{"unknown package", func(a *protocol.Action) { a.Inputs[0] = protocol.Input{Role: "r", Package: "p"} }, "resolution"},
		{"bad output path", func(a *protocol.Action) { a.Outputs[0].Path = "/abs" }, "relative"},
		{"interface to self", func(a *protocol.Action) {
			a.Outputs[0].Interface = &protocol.InterfaceDecl{From: "output", Output: "out"}
		}, "interface"},
		{"unknown pool", func(a *protocol.Action) { a.Run.Worker.Pool = "nope" }, "pool"},
		{"two runs", func(a *protocol.Action) { a.Run.Exec = &protocol.Exec{Argv: []string{"x"}} }, "exactly one of worker and exec"},
		{"exec bad ref", func(a *protocol.Action) {
			a.Run = protocol.Run{Exec: &protocol.Exec{Argv: []string{"cp", "${output:nope}"}}}
		}, "${output:nope}"},
		{"exec toolchain without one", func(a *protocol.Action) {
			a.Run = protocol.Run{Exec: &protocol.Exec{Argv: []string{"${toolchain}/bin/x"}}}
		}, "toolchain"},
		{"bad toolchain", func(a *protocol.Action) { a.Toolchain = "jdk-25" }, "toolchain"},
		{"no key version", func(a *protocol.Action) { a.Key.Version = "" }, "key.version"},
		{"key both", func(a *protocol.Action) {
			v := "x"
			a.Key.Material = []protocol.KeyItem{{Name: "n", Value: &v, Digest: "sha256:0123456789abcdef"}}
		}, "exactly one of value and digest"},
		{"unknown dep", func(a *protocol.Action) { a.Deps = []string{"zz"} }, "dep"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := good()
			c.edit(&a)
			probs := ValidateActions(desc, []string{"m"}, nil, []protocol.Action{a})
			if c.want == "" {
				if len(probs) != 0 {
					t.Fatalf("problems %v", probs)
				}
				return
			}
			if len(probs) == 0 || !strings.Contains(strings.Join(probs, "\n"), c.want) {
				t.Fatalf("problems %v, want one containing %q", probs, c.want)
			}
		})
	}
	t.Run("duplicate id", func(t *testing.T) {
		probs := ValidateActions(desc, []string{"m"}, nil, []protocol.Action{good(), good()})
		if len(probs) != 1 || !strings.Contains(probs[0], "unique") {
			t.Fatalf("problems %v", probs)
		}
	})
	t.Run("overlapping outputs", func(t *testing.T) {
		a, b := good(), good()
		b.ID, b.Outputs = "m:toy:package", []protocol.OutputDecl{{Name: "x", Path: "out/x.txt", Kind: "file"}}
		probs := checkOverlaps(map[string][]*PlannedAction{"m": {{Action: a}, {Action: b}}})
		if len(probs) != 1 || !strings.Contains(probs[0], "overlaps") {
			t.Fatalf("problems %v", probs)
		}
	})
}

func TestPlanCrossPackCycle(t *testing.T) {
	w := newWS(t, []string{"toy", "toyb"})
	a := w.member("a", "toy", `{"deps":["b"]}`, nil)
	b := w.member("b", "toyb", `{"deps":["a"]}`, nil)
	_, err := w.m.Plan(context.Background(), PlanRequest{Members: []Member{a, b}})
	var pe *PlanError
	if !errors.As(err, &pe) || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("want a cycle PlanError, got %v", err)
	}
	c := w.member("c", "toy", `{"deps":["nope"]}`, nil)
	if _, err := w.m.Plan(context.Background(), PlanRequest{Members: []Member{c}}); !errors.As(err, &pe) {
		t.Fatalf("unknown member dep: %v", err)
	}
}

func TestNativeTestReportsCollected(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"tests":"pass adds\nfail subtracts"}`, map[string]string{"src/a.txt": "x\n"})
	r := w.run(context.Background(), w.plan(lib))
	if r.Success || r.Nodes["lib:toy:test"].Status != sched.FailedStatus {
		t.Fatalf("a failing suite fails its action: %v", statuses(r))
	}
	var cases []protocol.TestResult
	var containers []protocol.TestContainerResult
	for _, e := range w.events {
		switch e := e.(type) {
		case *protocol.TestCase:
			cases = append(cases, e.Result)
		case *protocol.TestContainer:
			containers = append(containers, e.Result)
		}
	}
	if len(cases) != 2 || cases[1].Outcome != protocol.TestFailed || cases[1].Test.Case != "subtracts" ||
		len(containers) != 1 || containers[0].Failed != 1 {
		t.Fatalf("collected %+v %+v", cases, containers)
	}
}

// An exec action's streams captured into a declared report: collected as diagnostics after a
// success and after a failure (the failure's message names the report's error), ${pack}
// substituted, captured lines not forwarded as output, and the report replayed on a cache hit.
func TestExecCaptureAndReports(t *testing.T) {
	w := newWS(t, []string{"toy"})
	diags := func() (out []protocol.Diagnostic, lines int) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, e := range w.events {
			switch e := e.(type) {
			case *protocol.DiagnosticEvent:
				if e.Step == "lib:toy:lint" {
					out = append(out, e.Diagnostic)
				}
			case *protocol.Output:
				if e.Step == "lib:toy:lint" {
					lines++
				}
			}
		}
		w.events = nil
		return out, lines
	}
	lib := w.member("lib", "toy", `{"lint":"warn unused thing"}`, map[string]string{"src/a.txt": "x\n"})
	r := w.run(context.Background(), w.plan(lib))
	if !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	ds, lines := diags()
	if len(ds) != 2 || ds[0].Severity != protocol.SeverityWarning || ds[0].Message != "unused thing" ||
		ds[1].Message != "pack "+filepath.Join(w.root, "packs", "toy") || lines != 0 {
		t.Fatalf("diagnostics %+v, %d output lines", ds, lines)
	}
	if got := w.out("lib", "lint.log"); got != "warn unused thing\npack "+filepath.Join(w.root, "packs", "toy")+"\n" {
		t.Errorf("captured %q", got)
	}

	// A cache hit replays the report.
	r = w.run(context.Background(), w.plan(lib))
	if r.Nodes["lib:toy:lint"].Status != sched.CachedHit {
		t.Fatalf("second run: %v", statuses(r))
	}
	if ds, _ := diags(); len(ds) != 2 || ds[0].Message != "unused thing" {
		t.Errorf("replayed %+v", ds)
	}

	// A failing exec: its report is still collected, and its error is the failure's reason.
	lib = w.member("lib", "toy", `{"lint":"warn w\nerr broken rule"}`, map[string]string{"src/a.txt": "y\n"})
	r = w.run(context.Background(), w.plan(lib))
	n := r.Nodes["lib:toy:lint"]
	if n.Status != sched.FailedStatus || n.Err == nil || !strings.Contains(n.Err.Error(), "broken rule") {
		t.Fatalf("failed lint: %v %v", n.Status, n.Err)
	}
	ds, _ = diags()
	found := false
	for _, d := range ds {
		found = found || (d.Severity == protocol.SeverityError && d.Message == "broken rule")
	}
	if !found {
		t.Errorf("diagnostics after a failure %+v", ds)
	}

	// A failing exec whose report says nothing (a tool that did not start): what it wrote to the
	// captured streams is the reason, though none of it is sent as output.
	lib = w.member("lib", "toy", `{"lint":"fatal the helper did not start"}`, map[string]string{"src/a.txt": "z\n"})
	r = w.run(context.Background(), w.plan(lib))
	n = r.Nodes["lib:toy:lint"]
	if n.Status != sched.FailedStatus || n.Err == nil || !strings.Contains(n.Err.Error(), "last output: ") || !strings.Contains(n.Err.Error(), "fatal the helper did not start") {
		t.Fatalf("failed lint with nothing reported: %v %v", n.Status, n.Err)
	}
	if _, lines := diags(); lines != 0 {
		t.Errorf("a captured stream was sent as %d output lines", lines)
	}

	// Stdout and stderr both captured to the report, no error its pack recognises: the failure
	// still ends with what the tool wrote last.
	lib = w.member("lib", "toy", `{"lint":"warn w\nfatal directory . is outside the modules listed"}`, map[string]string{"src/a.txt": "z\n"})
	r = w.run(context.Background(), w.plan(lib))
	n = r.Nodes["lib:toy:lint"]
	if n.Status != sched.FailedStatus || n.Err == nil || !strings.Contains(n.Err.Error(), "last output: ") ||
		!strings.Contains(n.Err.Error(), "fatal directory . is outside the modules listed") {
		t.Fatalf("failed lint without an error diagnostic: %v %v", n.Status, n.Err)
	}
	if _, lines := diags(); lines != 0 {
		t.Errorf("captured lines forwarded as output: %d", lines)
	}
}

func TestValidateCaptureAndReports(t *testing.T) {
	desc := toypack.Descriptor(toypack.Options{Pack: "toy", Exe: "/bin/toy"})
	base := func() protocol.Action {
		return protocol.Action{
			ID: "m:toy:lint", Member: "m", Kind: "toy:lint",
			Outputs: []protocol.OutputDecl{{Name: "log", Path: "lint.log", Kind: "file"}, {Name: "dir", Path: "d", Kind: "dir"}},
			Key:     protocol.KeyMaterial{Version: "1"},
			Run:     protocol.Run{Exec: &protocol.Exec{Argv: []string{"${pack}/lint"}, Stdout: "log"}},
			Reports: []protocol.Report{{Output: "log", Format: "toy-log"}},
		}
	}
	cases := []struct {
		name string
		edit func(a *protocol.Action)
		want string
	}{
		{"good", func(*protocol.Action) {}, ""},
		{"stdout to an unknown output", func(a *protocol.Action) { a.Run.Exec.Stdout = "nope" }, "stdout"},
		{"stderr to a directory", func(a *protocol.Action) { a.Run.Exec.Stderr = "dir" }, "stderr"},
		{"report of an unknown output", func(a *protocol.Action) { a.Reports[0].Output = "nope" }, "report"},
		{"report without a format", func(a *protocol.Action) { a.Reports[0].Format = "" }, "format"},
		{"state without asking", func(a *protocol.Action) { a.Run.Exec.Argv = append(a.Run.Exec.Argv, "${state}") }, "${state}"},
		{"state asked", func(a *protocol.Action) { a.Run.Exec.Argv = append(a.Run.Exec.Argv, "${state}"); a.State = true }, ""},
		{"native tests without reports", func(a *protocol.Action) {
			a.Reports = nil
			a.Tests = &protocol.TestReporting{Results: "native"}
		}, "no reports"},
		{"a selection's whole suite", func(a *protocol.Action) {
			w := *a
			w.Tests = &protocol.TestReporting{Results: "native"}
			a.Tests = &protocol.TestReporting{Results: "native", Whole: &w}
		}, ""},
		{"a whole suite of another action", func(a *protocol.Action) {
			w := *a
			w.ID = "m:toy:other"
			w.Tests = &protocol.TestReporting{Results: "native"}
			a.Tests = &protocol.TestReporting{Results: "native", Whole: &w}
		}, "tests.whole is another action"},
		{"a whole suite that selects", func(a *protocol.Action) {
			w, inner := *a, *a
			inner.Tests = &protocol.TestReporting{Results: "native"}
			w.Tests = &protocol.TestReporting{Results: "native", Whole: &inner}
			a.Tests = &protocol.TestReporting{Results: "native", Whole: &w}
		}, "select none"},
		{"a whole suite that does not validate", func(a *protocol.Action) {
			w := *a
			w.Reports = nil
			w.Tests = &protocol.TestReporting{Results: "native"}
			a.Tests = &protocol.TestReporting{Results: "native", Whole: &w}
		}, "no reports"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := base()
			c.edit(&a)
			probs := ValidateActions(desc, []string{"m"}, nil, []protocol.Action{a})
			if c.want == "" && len(probs) != 0 || c.want != "" && !strings.Contains(strings.Join(probs, "\n"), c.want) {
				t.Fatalf("problems %v, want %q", probs, c.want)
			}
		})
	}
}

// An action that asks for state gets the same directory on every run: it survives runs and cache
// hits, is never keyed (removing it keeps the hit) and never restored.
func TestActionState(t *testing.T) {
	w := newWS(t, []string{"toy"})
	files := map[string]string{"src/a.txt": "x\n"}
	lib := w.member("lib", "toy", `{"count":true}`, files)
	run := func(want string) {
		t.Helper()
		r := w.run(context.Background(), w.plan(lib))
		if !r.Success {
			t.Fatalf("run: %v", statuses(r))
		}
		if got := strings.TrimSpace(w.out("lib", "count.txt")); got != want {
			t.Errorf("count %s, want %s (%v)", got, want, statuses(r))
		}
	}
	run("1")
	run("1") // a cache hit: the action did not run, its state did not move
	w.write("lib", "src/a.txt", "y\n")
	run("2") // ran again with the state the first run left
	state := filepath.Join(w.root, "ws", "target", ".state")
	ents, err := os.ReadDir(state)
	if err != nil || len(ents) != 1 || !strings.HasPrefix(ents[0].Name(), "lib_toy_count-") {
		t.Fatalf("state root %v %v", ents, err)
	}
	if err := os.RemoveAll(state); err != nil {
		t.Fatal(err)
	}
	if r := w.run(context.Background(), w.plan(lib)); r.Nodes["lib:toy:count"].Status != sched.CachedHit {
		t.Errorf("removing the state changed the key: %v", statuses(r))
	}
	w.write("lib", "src/a.txt", "z\n")
	run("1") // an empty state starts over
}

func TestStateName(t *testing.T) {
	a, b := stateName("app:java:compile"), stateName("app/java:compile")
	if a == b || !strings.HasPrefix(a, "app_java_compile-") || strings.ContainsAny(a+b, `:/\`) {
		t.Errorf("stateName: %q %q", a, b)
	}
}

func TestAnIdleWorkerIsTrimmedOncePerIdleSpell(t *testing.T) {
	var mu sync.Mutex
	trims := 0
	w := newWS(t, []string{"toy"}, func(_ *ws, c *Config) {
		c.TrimAfter = 50 * time.Millisecond
		c.Tap = func(peer string, fromJkd bool, line []byte) {
			if fromJkd && strings.HasPrefix(peer, "worker ") && bytes.Contains(line, []byte(`"worker/trim"`)) {
				mu.Lock()
				trims++
				mu.Unlock()
			}
		}
	})
	// One action per run: a worker idle between two actions of one run is a spell of its own
	// on a loaded machine.
	lib, _ := libApp(w, "toy")
	count := func() int { mu.Lock(); defer mu.Unlock(); return trims }
	waitFor := func(n int) {
		t.Helper()
		waitUntil(t, fmt.Sprintf("trim %d", n), func() bool { return count() >= n })
		time.Sleep(150 * time.Millisecond) // and no second one for the same spell: three more trim waits
		if got := count(); got != n {
			t.Fatalf("%d trims, want %d", got, n)
		}
	}
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("run failed: %+v", r.Nodes)
	}
	waitFor(1)
	w.write("lib", "src/a.txt", "pub fn a\npub fn c\n")
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("second run failed: %+v", r.Nodes)
	}
	waitFor(2)
}

// A state input (Input.State) hands an action its producer's state directory as it is, unkeyed:
// the dependent sees what the producer's last run left there, and a change made only to that
// state runs nothing again.
func TestStateInputIsAnUnkeyedHint(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"stateHint":true}`, map[string]string{"src/a.txt": "pub fn a\nbody a\n"})
	app := w.member("app", "toy", `{"deps":["lib"],"stateHint":true}`, map[string]string{"src/main.txt": "pub fn main\n"})
	p := w.plan(lib, app)
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("first run: %v", statuses(r))
	}
	if got := w.out("app", "out/hint.txt"); !strings.HasPrefix(got, "lib:toy:compile lib_toy_compile-") || !strings.Contains(got, "runs=1") {
		t.Fatalf("app saw %q, want lib's state directory after its first run", got)
	}
	w.executed()

	// The producer's state is not part of the dependent's key.
	dir, err := w.m.stateDirOf("lib:toy:compile")
	if err != nil || dir == "" {
		t.Fatalf("lib's state: %q %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "runs"), []byte("41"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := w.run(context.Background(), p)
	if got := w.executed(); len(got) != 0 {
		t.Fatalf("a state-only change executed %v (%v)", got, statuses(r))
	}

	// A body edit reruns lib (its state counts on); app, keyed on lib's interface, stays a hit.
	w.write("lib", "src/a.txt", "pub fn a\nbody b\n")
	r = w.run(context.Background(), p)
	if got := statuses(r); got["lib:toy:compile"] != "succeeded" || got["app:toy:compile"] != "cache-hit" {
		t.Fatalf("body edit: %v", got)
	}
	// An interface edit reruns app, which reads lib's state as lib's latest run left it.
	w.write("lib", "src/a.txt", "pub fn a2\nbody b\n")
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("interface edit: %v", statuses(r))
	}
	if got := w.out("app", "out/hint.txt"); !strings.Contains(got, "runs=43") {
		t.Fatalf("app saw %q, want runs=43", got)
	}
}

// A state input must name an action that asks for state, and no output.
func TestStateInputValidation(t *testing.T) {
	d := protocol.Descriptor{Pack: "toy", Workers: []protocol.WorkerLaunch{{Pool: "c"}}}
	run := protocol.Run{Worker: &protocol.WorkerRun{Pool: "c"}}
	up := protocol.Action{ID: "a:toy:compile", Member: "a", Kind: "toy:compile", Run: run, Key: protocol.KeyMaterial{Version: "1"},
		Outputs: []protocol.OutputDecl{{Name: "out", Path: "out", Kind: "dir"}}}
	down := func(in protocol.Input) protocol.Action {
		return protocol.Action{ID: "b:toy:compile", Member: "b", Kind: "toy:compile", Run: run, Key: protocol.KeyMaterial{Version: "1"},
			Inputs: []protocol.Input{in}, Outputs: []protocol.OutputDecl{{Name: "out", Path: "out", Kind: "dir"}}}
	}
	stateful := up
	stateful.State = true
	for _, c := range []struct {
		name string
		up   protocol.Action
		in   protocol.Input
		want string
	}{
		{"ok", stateful, protocol.Input{Role: "s", Action: up.ID, State: true}, ""},
		{"no state", up, protocol.Input{Role: "s", Action: up.ID, State: true}, "asks for no state"},
		{"with output", stateful, protocol.Input{Role: "s", Action: up.ID, Output: "out", State: true}, "not an output"},
		{"no action", stateful, protocol.Input{Role: "s", Path: "x", State: true}, "go with action"},
	} {
		t.Run(c.name, func(t *testing.T) {
			bad := ValidateActions(d, []string{"a", "b"}, nil, []protocol.Action{c.up, down(c.in)})
			got := strings.Join(bad, "\n")
			if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
				t.Fatalf("problems %q, want %q", got, c.want)
			}
		})
	}
}

// An execution's children (cost.childBytes) are leased for it alone, apart from the worker: the
// worker starts at its pool's size, the ledger holds the children's bytes while the execution runs
// and gives them back when it ends, and the worker stays.
func TestChildBytesAreLeasedForTheExecutionNotTheWorker(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "go")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_HOLD="+hold))
	lib := w.member("lib", "toy", `{"op":"hold","childMiB":1024}`, map[string]string{"src/a.txt": "x\n"})
	p := w.plan(lib)
	if n := p.Graph.Node("lib:toy:compile"); n.Needs.Memory != 1<<30 {
		t.Fatalf("the scheduler sees %d bytes, want the children's", n.Needs.Memory)
	}
	done := make(chan bool)
	go func() { done <- w.run(context.Background(), p).Success }()
	charged := func() int64 { return w.m.cfg.Leases.Snapshot().Charged }
	waitUntil(t, "charge of 1 GiB on the ledger", func() bool { return charged() >= 1<<30 })
	if got := charged(); got < 1<<30 || got > 1<<30+256<<20 {
		t.Fatalf("while it runs the ledger charges %s, want the children's 1 GiB and a small worker", proc.FormatBytes(got))
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Fatal("run failed")
	}
	if got := w.out("lib", "out/all.txt"); !strings.Contains(got, "hello=67108864") {
		t.Fatalf("the worker was sized %q, want its pool's 64 MiB", got)
	}
	if got := charged(); got >= 1<<30 {
		t.Fatalf("after the execution the ledger still charges %s", proc.FormatBytes(got))
	}
	if idle, _ := w.m.Workers(); idle != 1 {
		t.Fatalf("idle workers %d, want the warm one", idle)
	}
}

// An execution's children are reserved what the action expects them to hold
// (cost.childReserveBytes) while nothing of them is remembered, under the ceiling childBytes; when
// the worker says its children's own ladder ended needing more than was leased (childCeilingBytes,
// a climb within what it already held), jkd remembers that ceiling raised and leases it to the next
// run (ExecuteParams.childBytes), which starts there.
func TestChildReserveAndALadderEndRemembered(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "go")
	got := filepath.Join(t.TempDir(), "childbytes")
	book := &fakeBook{}
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_HOLD="+hold, "JK_TOY_CHILDBYTES="+got), withConfig(func(c *Config) { c.Memory = book }))
	lib := w.member("lib", "toy", `{"op":"hold","childMiB":1024,"childReserveMiB":256,"childCeilingMiB":1536}`, map[string]string{"src/a.txt": "x\n"})
	p := w.plan(lib)
	done := make(chan bool)
	go func() { done <- w.run(context.Background(), p).Success }()
	charged := func() int64 { return w.m.cfg.Leases.Snapshot().Charged }
	waitUntil(t, "charge of 256 MiB on the ledger", func() bool { return charged() >= 256<<20 })
	if c := charged(); c < 256<<20 || c >= 1<<30 {
		t.Fatalf("while it runs the ledger charges %s, want the children's expected 256 MiB and a small worker, not their 1 GiB ceiling", proc.FormatBytes(c))
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !<-done {
		t.Fatal("run failed")
	}
	if b, _ := os.ReadFile(got); string(b) != strconv.FormatInt(1<<30, 10) {
		t.Fatalf("the first run was leased childBytes %s, want the declared 1 GiB", b)
	}
	s := book.Recall(childMemoryKey("toy", "toyc", "lib:toy:compile"))
	if len(s) == 0 || s[0].Ceiling != 1536<<20 || !s[0].Raised {
		t.Fatalf("remembered %+v, want the 1.5 GiB its ladder ended needing, raised", s)
	}
	w.write("lib", "src/a.txt", "y\n")
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("second run: %v", statuses(r))
	}
	if b, _ := os.ReadFile(got); string(b) != strconv.FormatInt(1536<<20, 10) {
		t.Fatalf("the second run was leased childBytes %s, want the remembered 1.5 GiB", b)
	}
}

// A remembered peak for an execution's children larger than the budget leaves beside its own worker
// (assertj-core-tests on a rerun: 7.1 GiB remembered, 6.7 GiB free of an 8 GiB budget beside the
// host driving them) is clamped to that room and run at once, with a line saying so: the worker
// holds its lease for as long as the execution runs, so waiting for it would last until the
// ledger's give-up (ten minutes, then the step failed). The worker is told the scale the clamped
// reservation pays for (five of the six test JVMs), so it can run narrower.
func TestChildrenRememberedPastTheRoomBesideTheirWorkerAreClamped(t *testing.T) {
	book := &fakeBook{}
	var mu sync.Mutex
	var lines []string
	scale := filepath.Join(t.TempDir(), "scale")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_SCALE="+scale), withConfig(func(c *Config) {
		c.Memory = book
		budget := c.MemoryBudget
		c.Leases = proc.NewLeases(proc.LeaseConfig{
			Capacity: func() int64 { return budget }, Slots: func() int { return 4 },
			WaitAtMost: 2 * quick,
		})
		logf := c.Logf
		c.Logf = func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
			logf(f, a...)
		}
	}))
	budget := w.m.cfg.MemoryBudget
	lib := w.member("lib", "toy", fmt.Sprintf(`{"childMiB":%d,"childReserveMiB":256,"childScale":6}`, budget>>20), map[string]string{"src/a.txt": "x\n"})
	book.Remember(childMemoryKey("toy", "toyc", "lib:toy:compile"), journal.MemorySample{Peak: budget - 64<<20, Ceiling: budget, Scale: 6})
	start := time.Now()
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if d := time.Since(start); d > quick {
		t.Errorf("the run took %s: it waited for room its own worker holds", d)
	}
	if b, _ := os.ReadFile(scale); string(b) != "5" {
		t.Errorf("the worker was told scale %q, want the 5 of 6 the clamped reservation pays for", b)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(lines, func(s string) bool { return strings.Contains(s, "more than the budget leaves beside its worker") }) {
		t.Errorf("no line says the children's lease was clamped:\n%s", strings.Join(lines, "\n"))
	}
}

// Pools that name one process (WorkerLaunch.process) are served by one worker: a compile on toyc
// and one on toyd run in the same process, out of its slots.
func TestPoolsSharingAProcessShareOneWorker(t *testing.T) {
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_SHARED=1"))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	app := w.member("app", "toy", `{"deps":["lib"],"pool":"toyd"}`, map[string]string{"src/m.txt": "pub fn m\n"})
	if r := w.run(context.Background(), w.plan(lib, app)); !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if got := w.executed(); len(got) != 2 {
		t.Fatalf("executed %v", got)
	}
	if idle, busy := w.m.Workers(); idle+busy != 1 {
		t.Fatalf("workers up: idle %d busy %d, want the one both pools share", idle, busy)
	}
}

// TestForceRedoesStatefulActions proves --force (jk build -F / -r) redoes work, as the Java jk's
// --rebuild does: every action runs instead of being restored from the action cache, and an
// action's state (an incremental compiler's analysis) is reset first, once per job, so it runs
// from nothing rather than finding itself up to date. A dependent reading that state as a hint
// sees it as the forced run left it.
func TestForceRedoesStatefulActions(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"stateHint":true}`, map[string]string{"src/a.txt": "pub fn a\nbody a\n"})
	app := w.member("app", "toy", `{"deps":["lib"],"stateHint":true}`, map[string]string{"src/main.txt": "pub fn main\n"})
	p := w.plan(lib, app)
	for i := 0; i < 2; i++ {
		w.write("lib", "src/a.txt", fmt.Sprintf("pub fn a\nbody %d\n", i)) // lib runs on, its state counting
		if r := w.run(context.Background(), p); !r.Success {
			t.Fatalf("run %d: %v", i, statuses(r))
		}
	}
	if got := w.out("app", "out/hint.txt"); !strings.Contains(got, "runs=1") {
		t.Fatalf("app saw %q before the forced run, want lib at runs=1 when app last ran", got)
	}
	w.executed()
	r, err := w.m.Run(context.Background(), w.s, "forced", p, RunOptions{Sink: w, Force: true}, nil, sched.KeepGoing)
	if err != nil || !r.Success {
		t.Fatalf("forced run: %v %v", err, statuses(r))
	}
	if got := statuses(r); got["lib:toy:compile"] != "succeeded" || got["app:toy:compile"] != "succeeded" {
		t.Fatalf("forced run: %v, want every action run", got)
	}
	dir, err := w.m.stateDirOf("lib:toy:compile")
	if err != nil || dir == "" {
		t.Fatalf("lib's state: %q %v", dir, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "runs")); strings.TrimSpace(string(b)) != "1" {
		t.Fatalf("lib's state after the forced run counts %q runs, want 1 (reset, then run once)", b)
	}
	if got := w.out("app", "out/hint.txt"); !strings.Contains(got, "runs=1") {
		t.Fatalf("app saw %q, want lib's state as the forced run left it (runs=1)", got)
	}
}

// TestARedoReplacesWhatTheCacheHeld: an action asked to run again under a key the cache answered
// (jk build -F) stands for the key as it ended. A red one is red again on the next plain build,
// whatever its action read, and a green one is what that build restores.
func TestARedoReplacesWhatTheCacheHeld(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "broken")
	for _, reads := range []string{"JK_TOY_READS=", "JK_TOY_READS=env:TOY_READ"} {
		w := newWS(t, []string{"toy"}, withEnv("JK_TOY_FAIL_IF="+broken, reads))
		lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
		p := w.plan(lib)
		for i, s := range []struct {
			what   string
			broken bool
			force  bool
			want   string
		}{
			{"first", false, false, "succeeded"},
			{"again", false, false, "cache-hit"},
			{"the cache answers though a run would fail", true, false, "cache-hit"},
			{"redone, red", true, true, "failed"},
			{"plain after it", true, false, "failed"},
			{"cured", false, false, "succeeded"},
			{"kept", false, false, "cache-hit"},
			{"redone, green", false, true, "succeeded"},
			{"kept again", false, false, "cache-hit"},
		} {
			if err := os.RemoveAll(broken); err != nil {
				t.Fatal(err)
			}
			if s.broken {
				if err := os.WriteFile(broken, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r, err := w.m.Run(context.Background(), w.s, fmt.Sprintf("job-%d", i), p, RunOptions{Sink: w, Force: s.force, LookupEnv: os.LookupEnv}, nil, sched.KeepGoing)
			if err != nil {
				t.Fatal(err)
			}
			if got := statuses(r)["lib:toy:compile"]; got != s.want {
				t.Fatalf("%q, %s: %s, want %s", reads, s.what, got, s.want)
			}
		}
	}
}

// worker/lease: an execution asks jkd for more memory for the processes it starts (a test JVM to
// run again on a larger heap). jkd leases it under the execution's lease and holds it until the
// execution ends; a demand past the whole budget is refused, and the execution goes on.
func TestWorkerLeaseGrantsUnderTheExecution(t *testing.T) {
	hold := filepath.Join(t.TempDir(), "go")
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_HOLD="+hold))
	lib := w.member("lib", "toy", `{"op":"lease:1073741824"}`, map[string]string{"src/a.txt": "x\n"})
	p := w.plan(lib)
	done := make(chan *sched.Result)
	go func() { done <- w.run(context.Background(), p) }()
	charged := func() int64 { return w.m.cfg.Leases.Snapshot().Charged }
	waitUntil(t, "charge of 1 GiB on the ledger", func() bool { return charged() >= 1<<30 })
	if got := charged(); got < 1<<30 || got > 1<<30+256<<20 {
		t.Fatalf("while the grant is held the ledger charges %s, want the 1 GiB asked for and a small worker", proc.FormatBytes(got))
	}
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if r := <-done; !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if got := charged(); got >= 1<<30 {
		t.Fatalf("after the execution the ledger still charges %s", proc.FormatBytes(got))
	}
	if !slices.Contains(w.labels("lib:toy:compile"), `lease granted=true refused=""`) {
		t.Fatalf("labels %q", w.labels("lib:toy:compile"))
	}

	big := w.member("big", "toy", fmt.Sprintf(`{"op":"lease:%d"}`, w.m.cfg.Leases.CapacityBytes()+1), map[string]string{"src/a.txt": "y\n"})
	if r := w.run(context.Background(), w.plan(big)); !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if l := w.labels("big:toy:compile"); !slices.ContainsFunc(l, func(s string) bool {
		return strings.HasPrefix(s, "lease granted=false") && strings.Contains(s, "more than the whole budget")
	}) {
		t.Fatalf("a demand past the budget: labels %q", l)
	}
}

// worker/lease from an execution that already holds its children's lease (a test JVM that ran out of
// heap, to run again on twice it) never waits for room that lease and its worker hold: both are held
// until the execution ends, which waits for this answer, so the wait could only end refused (after
// growWait) and the ladder failed for a wait, not for memory. The grant is clamped to the room they
// leave, with a line saying so.
func TestWorkerLeaseNeverWaitsForItsOwnExecution(t *testing.T) {
	defer func(d time.Duration) { growWait = d }(growWait)
	growWait = 30 * time.Second // well past what starting the host and the worker takes on a loaded machine
	hold := filepath.Join(t.TempDir(), "go")
	var mu sync.Mutex
	var lines []string
	w := newWS(t, []string{"toy"}, withEnv("JK_TOY_HOLD="+hold), withConfig(func(c *Config) {
		logf := c.Logf
		c.Logf = func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
			logf(f, a...)
		}
	}))
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	budget := w.m.cfg.MemoryBudget
	children := budget * 3 / 4
	lib := w.member("lib", "toy", fmt.Sprintf(`{"op":"lease:%d","childMiB":%d}`, budget/2, children>>20), map[string]string{"src/a.txt": "x\n"})
	start := time.Now()
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	if d := time.Since(start); d > growWait/2 {
		t.Errorf("worker/lease took %s: it waited for room its own execution holds", d)
	}
	if !slices.Contains(w.labels("lib:toy:compile"), `lease granted=true refused=""`) {
		t.Errorf("labels %q, want the lease granted", w.labels("lib:toy:compile"))
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.ContainsFunc(lines, func(s string) bool { return strings.Contains(s, "more than the budget leaves") }) {
		t.Errorf("no line says the grant was clamped:\n%s", strings.Join(lines, "\n"))
	}
}

// When a run has no action left for a worker pool, the pool's idle workers give memory back
// (worker/trim) when the run is over, RunTrimWait after its last action, not after the idle wait:
// a host that had grown its heap kept it through the next minutes. Not sooner, so that the next
// command of a script starts on it; and a worker that ran again in the wait is trimmed once, after
// its later run.
func TestPoolWithNothingLeftIsTrimmedAfterTheRun(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) {
		c.TrimAfter = time.Hour
		logf := c.Logf
		c.Logf = func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
			logf(f, a...)
		}
	}))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "pub fn a\n"})
	app := w.member("app", "toy", `{"deps":["lib"]}`, map[string]string{"src/m.txt": "pub fn m\n"})
	trimmed := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, l := range lines {
			if strings.Contains(l, "toyc trimmed") {
				n++
			}
		}
		return n
	}
	start := time.Now()
	if r := w.run(context.Background(), w.plan(lib, app)); !r.Success {
		t.Fatalf("run: %v", statuses(r))
	}
	w.write("lib", "src/a.txt", "pub fn a2\n") // the second run runs again
	second := w.plan(lib, app)
	if time.Since(start) < RunTrimWait/2 { // else the machine is too slow to tell the wait from the runs
		if n := trimmed(); n != 0 {
			t.Fatalf("the worker was trimmed %d times before RunTrimWait passed", n)
		}
	}
	if r := w.run(context.Background(), second); !r.Success {
		t.Fatalf("second run: %v", statuses(r))
	}
	waitUntil(t, "trim of the pool's worker", func() bool { return trimmed() > 0 })
	time.Sleep(RunTrimWait + 200*time.Millisecond) // the first run's trim, had it not been skipped
	if n := trimmed(); n != 1 {
		t.Fatalf("the pool's worker was trimmed %d times after two runs a moment apart, want once, after the second (the idle wait is an hour)", n)
	}
}

// A run that skips a pool's later actions (a failed dependency, here) never reaches the pool's
// last action, yet its workers are trimmed when the run ends (RunTrimWait after), not after the
// idle wait: a host that had grown its heap kept it through the next minutes.
func TestPoolWithSkippedActionsIsTrimmedWhenTheRunEnds(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	var runEnded atomic.Int32
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) {
		c.TrimAfter = time.Hour
		c.Tap = func(peer string, fromJkd bool, line []byte) {
			if fromJkd && bytes.Contains(line, []byte(`"worker/trim"`)) && bytes.Contains(line, []byte(`"runEnded":true`)) {
				runEnded.Add(1)
			}
		}
		logf := c.Logf
		c.Logf = func(f string, a ...any) {
			mu.Lock()
			lines = append(lines, fmt.Sprintf(f, a...))
			mu.Unlock()
			logf(f, a...)
		}
	}))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "error here\n"})
	app := w.member("app", "toy", `{"deps":["lib"]}`, map[string]string{"src/m.txt": "pub fn m\n"})
	if r := w.run(context.Background(), w.plan(lib, app)); r.Success {
		t.Fatalf("the run with a failing compile succeeded: %v", statuses(r))
	}
	trimmed := func() int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, l := range lines {
			if strings.Contains(l, "toyc trimmed") {
				n++
			}
		}
		return n
	}
	waitUntil(t, "trim of the pool's worker", func() bool { return trimmed() > 0 })
	if n := trimmed(); n != 1 {
		t.Fatalf("the pool's worker was trimmed %d times after a run that skipped its later actions, want once, RunTrimWait after it (the idle wait is an hour)", n)
	}
	if n := runEnded.Load(); n != 1 {
		t.Fatalf("%d trims said the run ended, want 1 (a process serving another job gives nothing back while that job runs)", n)
	}
}

// A held host does not idle out (ticket JK-EW7EM): jk ide planned on the host, laid the packages
// down for longer than the host's idle bound, then asked a fresh host for a model of members it
// had never read. Released, it idles out as before.
func TestHeldHostDoesNotIdleOut(t *testing.T) {
	w := newWS(t, nil)
	w.register("toy", 10)
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	h, err := w.m.Host("toy")
	if err != nil {
		t.Fatal(err)
	}
	// Held first (it starts the host), so no idle-out can come between the plan and the hold.
	release, err := h.Hold(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	w.plan(lib)
	time.Sleep(150 * time.Millisecond) // fifteen idle bounds, several reaper passes
	if st := w.m.Status()[0]; !st.Running || st.Starts != 1 {
		t.Fatalf("a held host: %+v", st)
	}
	release()
	release() // a second release does nothing
	waitUntil(t, "idle-out of the released host", func() bool { return !w.m.Status()[0].Running })
	if st := w.m.Status()[0]; st.Inflight != 0 {
		t.Fatalf("released twice, counted once: %+v", st)
	}
}

// A directory output restored from the cache is what the action wrote and nothing else: files another
// state of the sources, or a hand, left in it are gone with their directories.
func TestARestoredDirectoryHoldsNoStaleFiles(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib, app := libApp(w, "toy")
	p := w.plan(lib, app)
	if r := w.run(context.Background(), p); !r.Success {
		t.Fatalf("first run: %v", statuses(r))
	}
	w.executed()
	out := outputDir(t, p, "lib:toy:compile")
	want := dirFiles(t, out)
	for _, f := range []string{"stale.txt", filepath.Join("deep", "er", "stale.txt")} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(out, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(out, f), []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := w.run(context.Background(), p)
	if got := w.executed(); !r.Success || len(got) != 0 {
		t.Fatalf("restore run: %v, executed %v", statuses(r), got)
	}
	if got := dirFiles(t, out); !reflect.DeepEqual(got, want) {
		t.Errorf("the restored directory holds %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(out, "deep")); err == nil {
		t.Error("a stale file's directory was left")
	}
}

// outputDir is the first directory output of action id.
func outputDir(t *testing.T, p *Plan, id string) string {
	t.Helper()
	for _, pa := range p.Actions {
		if pa.ID != id {
			continue
		}
		for _, o := range pa.Outputs {
			if o.Kind == "dir" {
				return pa.outputPath(o)
			}
		}
	}
	t.Fatalf("%s has no directory output", id)
	return ""
}

// dirFiles are the files under dir, relative to it.
func dirFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, de fs.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
