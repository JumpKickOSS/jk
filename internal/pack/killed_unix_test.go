//go:build !windows

package pack

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// killedWS is a workspace whose toy workers' kills are said to be of cause.
func killedWS(t *testing.T, cause proc.KillCause, book *fakeBook, opts ...wsOpt) *ws {
	w := newWS(t, nil, append(opts, withConfig(func(c *Config) { c.Memory = book }))...)
	w.extra = append(w.extra, "JK_TOY_CRASH_ONCE="+filepath.Join(w.root, "killed"))
	w.register("toy", 0)
	w.m.killOf = func(x *proc.Exit) proc.MemoryKill {
		if x.Signal != "killed" {
			return proc.MemoryKill{}
		}
		return proc.MemoryKill{Cause: cause, CapBytes: 6 * proc.GiB}
	}
	return w
}

// failure is why the run's nodes failed.
func failure(r *sched.Result) string {
	var why []string
	for _, n := range r.Nodes {
		if n.Err != nil {
			why = append(why, n.Err.Error())
		}
	}
	return strings.Join(why, "\n")
}

// A worker the kernel kills at its own cgroup cap is not run again, on more memory or on as much,
// and the failure says what happened (JK-5CYFN).
func TestAWorkerKilledAtItsCapIsNotRetried(t *testing.T) {
	book := &fakeBook{}
	w := killedWS(t, proc.KillAtCap, book)
	lib := w.member("lib", "toy", `{"op":"killed"}`, map[string]string{"src/a.txt": "x\n"})
	r := w.run(context.Background(), w.plan(lib))
	if r.Success {
		t.Fatal("a killed compile passed")
	}
	if a, b := w.memoryRetries(), w.replays(); len(a)+len(b) != 0 {
		t.Errorf("run again: %q %q", a, b)
	}
	if n := len(w.executed()); n != 1 {
		t.Errorf("%d executions, want 1", n)
	}
	if why := failure(r); !strings.Contains(why, proc.CapKillPhrase(6*proc.GiB)) {
		t.Errorf("failure %q does not say it was the cap", why)
	}
	if c := raisedCeiling(book.Recall("toy/toyc")); c != 0 {
		t.Errorf("a ceiling of %d was remembered", c)
	}
}

// A worker killed while within its own memory (the machine's ran out, a person's kill -9) runs
// again once at the same size: no ceiling is doubled, and none is remembered (JK-NMPPS).
func TestAWorkerKilledFromOutsideRunsAgainAtItsSize(t *testing.T) {
	for cause, says := range map[proc.KillCause]string{proc.KillByKernel: "by the kernel", proc.KillOutside: "from outside"} {
		t.Run(says, func(t *testing.T) {
			book := &fakeBook{}
			w := killedWS(t, cause, book)
			lib := w.member("lib", "toy", `{"op":"killed-once"}`, map[string]string{"src/a.txt": "x\n"})
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatalf("run: %v", statuses(r))
			}
			if got := w.memoryRetries(); len(got) != 0 {
				t.Errorf("retried on more memory: %q", got)
			}
			if got := w.replays(); len(got) != 1 || !strings.Contains(got[0], "worker toy/toyc was killed "+says) {
				t.Errorf("replays %q, want one saying it was killed %s", got, says)
			}
			if c := raisedCeiling(book.Recall("toy/toyc")); c != 0 {
				t.Errorf("a ceiling of %d was remembered", c)
			}
		})
	}
}

// The exact pass of a graph reads a killed worker as an execution does.
func TestAnExactPassKilledAtItsCapIsNotRetried(t *testing.T) {
	for _, tt := range []struct {
		op    string
		cause proc.KillCause
		fails bool
		warn  string
	}{
		{"killed", proc.KillAtCap, true, ""},
		{"killed-once", proc.KillByKernel, false, "core:worker-replay: worker toy/toyc was killed by the kernel"},
	} {
		w := killedWS(t, tt.cause, &fakeBook{}, withEnv("JK_TOY_GRAPH_WORKER=1"))
		w.member("lib", "toy", `{}`, nil)
		r, err := w.extract(context.Background(), "lib", tt.op)
		if (err != nil) != tt.fails {
			t.Fatalf("%s: %v", tt.op, err)
		}
		if tt.fails {
			if !strings.Contains(err.Error(), proc.CapKillPhrase(6*proc.GiB)) {
				t.Errorf("failure %q does not say it was the cap", err)
			}
			continue
		}
		if _, warns := extractDiag(t, r); len(warns) != 1 || !strings.HasPrefix(warns[0], tt.warn) {
			t.Errorf("warnings %q, want one %q", warns, tt.warn)
		}
	}
}

// An exec action's process has no cap of its own: killed while within its memory it runs again
// once at the same size, and a second kill is the step's failure.
func TestAnExecActionKilledFromOutsideRunsAgainOnce(t *testing.T) {
	for _, always := range []bool{false, true} {
		book := &fakeBook{}
		w := killedWS(t, proc.KillByKernel, book)
		lib := w.member("lib", "toy", `{"lint":"warn w"}`, map[string]string{"src/a.txt": "x\n"})
		p := w.plan(lib)
		script := `test -e "$0" || { : > "$0"; kill -KILL $$; }`
		if always {
			script = `kill -KILL $$`
		}
		e := p.Actions["lib:toy:lint"].Run.Exec
		e.Argv = []string{"/bin/sh", "-c", script, filepath.Join(w.root, "exec-killed")}
		e.OutOfMemory = &protocol.OutOfMemory{Signals: []string{"killed"}}
		r := w.run(context.Background(), p)
		if r.Success == always {
			t.Fatalf("always killed %v: %v", always, statuses(r))
		}
		if got := w.memoryRetries(); len(got) != 0 {
			t.Errorf("retried on more memory: %q", got)
		}
		if got := w.replays(); len(got) != 1 || !strings.HasPrefix(got[0], "lib:toy:lint was killed by the kernel") {
			t.Errorf("replays %q, want one", got)
		}
		for _, s := range book.Recall("toy/exec/lib:toy:lint") {
			if s.Raised {
				t.Errorf("a raised ceiling was remembered: %+v", s)
			}
		}
	}
}
