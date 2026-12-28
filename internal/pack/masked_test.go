package pack

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/osfile/osfiletest"
	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

// holds are the files below dir that hold text, relative to it.
func holds(t *testing.T, dir, text string) (out []string) {
	t.Helper()
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if err == nil && strings.Contains(string(b), text) {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// What a step prints or reports is masked before jk reads, stores or restores it, and is its owner's
// alone; the masked result is replayed as any other.
func TestReportsAreMasked(t *testing.T) {
	const secret = "hunter-22"
	for _, tc := range []struct {
		name, table, step, file string
		want                    sched.Status
	}{
		{"a captured stream", `{"lint":"warn login hunter-22"}`, "lib:toy:lint", "lint.log", sched.Succeeded},
		{"one that names the checkout", `{"lint":"warn login hunter-22 in @WS@/lib"}`, "lib:toy:lint", "lint.log", sched.Succeeded},
		{"of a step that failed", `{"lint":"err login hunter-22"}`, "lib:toy:lint", "lint.log", sched.FailedStatus},
		{"a worker's report", `{"tests":"pass Box/hunter-22"}`, "lib:toy:test", "", sched.Succeeded},
		{"a red worker's report", `{"tests":"pass Box/hunter-22\nfail Other/hunter-22"}`, "lib:toy:test", "", sched.FailedStatus},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWS(t, []string{"toy"})
			osfiletest.Share(t, filepath.Join(w.root, "ws"))
			table := strings.ReplaceAll(tc.table, "@WS@", filepath.ToSlash(filepath.Join(w.root, "ws")))
			lib := w.member("lib", "toy", table, map[string]string{"src/a.txt": "x\n"})
			opts := RunOptions{Secrets: secrets.New(secret)}
			search := func(when string) {
				t.Helper()
				for _, dir := range []string{filepath.Join(w.root, "ws"), filepath.Join(w.root, ".cache")} {
					if in := holds(t, dir, secret); in != nil {
						t.Errorf("%s: the secret is in %s", when, in)
					}
				}
				masked := holds(t, filepath.Join(w.root, "ws", "target"), secrets.Mask)
				if masked == nil {
					t.Errorf("%s: nothing holds the report, masked", when)
				}
				for _, f := range masked {
					if err := osfile.OpenToOthers(filepath.Join(w.root, "ws", "target", f), osfile.ReadAccess|osfile.WriteAccess); err != nil {
						t.Errorf("%s: %s is not its owner's alone: %v", when, f, err)
					}
				}
			}
			r, _ := w.runX(w.plan(lib), opts)
			if got := r.Nodes[tc.step].Status; got != tc.want {
				t.Fatalf("status %v, want %v (%v)", got, tc.want, r.Nodes[tc.step].Err)
			}
			search("after the run")
			if tc.want != sched.Succeeded {
				return
			}
			if r, _ := w.runX(w.plan(lib), opts); r.Nodes[tc.step].Status != sched.CachedHit {
				t.Errorf("again: %v, want a hit", r.Nodes[tc.step].Status)
			}
			if err := os.RemoveAll(filepath.Join(w.root, "ws", "target", "lib")); err != nil {
				t.Fatal(err)
			}
			if r, _ := w.runX(w.plan(lib), opts); r.Nodes[tc.step].Status != sched.CachedHit {
				t.Errorf("restored: %v, want a hit", r.Nodes[tc.step].Status)
			}
			search("restored")
		})
	}
}

// A result kept before a value was a secret, or by someone whose secret it is not, is no answer for one
// whose secret its report holds: the step runs again, and what it keeps then is masked.
func TestAKeptReportHoldingASecretIsRunAgain(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"tests":"pass Box/hunter-22"}`, map[string]string{"src/a.txt": "x\n"})
	const step = "lib:toy:test"
	for _, s := range []struct {
		secret string
		want   sched.Status
	}{{"another-secret", sched.Succeeded}, {"another-secret", sched.CachedHit}, {"hunter-22", sched.Succeeded}, {"hunter-22", sched.CachedHit}, {"another-secret", sched.CachedHit}} {
		w.reset()
		r, _ := w.runX(w.plan(lib), RunOptions{Secrets: secrets.New(s.secret)})
		if got := r.Nodes[step].Status; got != s.want {
			t.Fatalf("with %s: %v, want %v", s.secret, got, s.want)
		}
	}
	if in := holds(t, filepath.Join(w.root, "ws", "target"), "hunter-22"); in != nil {
		t.Errorf("the secret is in %s", in)
	}
}

// What a worker had to shorten before jkd could mask it leaves no part of a secret, in the event and in
// what the step's failure says.
func TestAWorkersCutLeavesNoPartOfASecret(t *testing.T) {
	var got []protocol.JobEvent
	ev := &stepEvents{sink: EventSinkFunc(func(e protocol.JobEvent) { got = append(got, e) }), secrets: secrets.New(`hunter-22&"x`)}
	for _, part := range []string{"h", "hunter", "hunter-22&", `hunter-22\u0026\\\"`} {
		got = nil
		ev.worker(protocol.WorkerEvent{Type: protocol.WevDiagnostic, Diagnostic: &protocol.Diagnostic{Severity: protocol.SeverityError, Message: "login " + part + secrets.Cut + " (12 more chars)"}})
		if want := "login ***" + secrets.Cut + " (12 more chars)"; len(got) != 1 || got[0].(*protocol.DiagnosticEvent).Diagnostic.Message != want || ev.why() != want {
			t.Errorf("%s: %+v, and why: %s", part, got, ev.why())
		}
	}
}

// A report jk clears before each run is masked wherever the tool puts it (its own output folder),
// readable by its owner alone, and its result replayed as any other.
func TestAReportInAToolsFolderIsMasked(t *testing.T) {
	w := newWS(t, []string{"toy"})
	osfiletest.Share(t, filepath.Join(w.root, "ws"))
	lib := w.member("lib", "toy", `{"cleared":true}`, map[string]string{"src/tests.txt": "pass Calc/hunter-22\n", ".gitignore": ".toolstate\n"})
	report := filepath.Join(w.root, "ws", "lib", "build", "reports", "report.txt")
	for i, want := range []sched.Status{sched.Succeeded, sched.CachedHit, sched.CachedHit} {
		if i == 2 {
			if err := os.RemoveAll(filepath.Dir(report)); err != nil {
				t.Fatal(err)
			}
		}
		r, _ := w.runX(w.plan(lib), RunOptions{Secrets: secrets.New("hunter-22")})
		if got := r.Nodes["lib:toy:cleared"].Status; got != want {
			t.Fatalf("run %d: %v, want %v (%v)", i, got, want, r.Nodes["lib:toy:cleared"].Err)
		}
		b, err := os.ReadFile(report)
		if err != nil || string(b) != "pass Calc/***\n" {
			t.Errorf("run %d: the report is %q (%v)", i, b, err)
		}
		if err := osfile.OpenToOthers(report, osfile.ReadAccess|osfile.WriteAccess); err != nil {
			t.Errorf("run %d: the report is not its owner's alone: %v", i, err)
		}
	}
}

// A report its tool keeps from run to run is the tool's own state: it stays as the tool wrote it, and the
// result that holds a secret in it is not stored.
func TestAToolsOwnReportIsLeftAndNotStored(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"kept":true}`, map[string]string{"src/tests.txt": "pass Calc/hunter-22\n"})
	for range 2 {
		w.reset()
		r, _ := w.runX(w.plan(lib), RunOptions{Secrets: secrets.New("hunter-22")})
		if got := r.Nodes["lib:toy:kept"].Status; got != sched.Succeeded {
			t.Fatalf("%v, want a run: its result is not stored", got)
		}
	}
	if !slices.Contains(w.diagnosticCodes(), CodeTestNotCached) {
		t.Errorf("nothing says why the result is not stored: %v", w.diagnosticCodes())
	}
	if b, _ := os.ReadFile(filepath.Join(w.root, "ws", "lib", "build", "reports", "report.txt")); !strings.Contains(string(b), "hunter-22") {
		t.Errorf("the tool's report was changed: %s", b)
	}
}

// A live report's cases reach the watch as the worker writes them, before the report is masked: the
// ledger's files hold them masked.
func TestTheLedgerIsMasked(t *testing.T) {
	root := t.TempDir()
	var got []protocol.JobEvent
	w := newTestWatch(EventSinkFunc(func(e protocol.JobEvent) { got = append(got, e) }), ledger{}, newCheckout(root, ""), root, "k")
	ev := &stepEvents{sink: w, secrets: secrets.New("hunter-22"), ref: protocol.StepRef{Member: "lib"}}
	ev.worker(protocol.WorkerEvent{Type: protocol.WevTestCase, Case: &protocol.TestResult{Test: protocol.TestID{Container: []string{"Box hunter-22"}, Case: "a"}, Outcome: protocol.TestPassed, Output: "is hunter-22"}})
	ev.worker(protocol.WorkerEvent{Type: protocol.WevTestContainer, Container: &protocol.TestContainerResult{Container: []string{"Box hunter-22"}}})
	if !w.spill.done() {
		t.Fatal(w.spill.err)
	}
	if err := writeLedger(root, "k", w.nextLedger(ledger{}, 1), w.spill.pathOf()); err != nil {
		t.Fatal(err)
	}
	if in := holds(t, root, "hunter-22"); in != nil {
		t.Errorf("the secret is in %s", in)
	}
	if in := holds(t, root, "Box ***"); in == nil {
		t.Errorf("no file holds the container, masked: %s", holds(t, root, ""))
	}
	if len(got) != 2 || got[0].(*protocol.TestCase).Result.Output != "is ***" {
		t.Errorf("passed on: %+v", got)
	}
}
