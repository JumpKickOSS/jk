package pack

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/sched"
	"jumpkick.build/jk/protocol"
)

// A kept report through the executor, with a tool that keeps its own report current (the toy's
// kept role, as a build tool's up-to-date test task): a change the tool finds leaves its tests
// alone, and the run reports the tool's current results, stamped replayed from when the tool
// wrote them; a compile error leaves an earlier run's report, which is never read as the run's and
// is gone after it; the tool then runs its tests again; a forced run or a rerun of the tests
// clears the report first, so the tool runs them again.
func TestKeptReports(t *testing.T) {
	w := newWS(t, []string{"toy"})
	lib := w.member("lib", "toy", `{"kept":true}`, map[string]string{"src/tests.txt": "pass Calc/adds\npass Calc/subtracts\n", "src/main.txt": "one\n"})
	report := filepath.Join(w.root, "ws", "lib", "build", "reports", "report.txt")
	const step = "lib:toy:kept"
	steps := []struct {
		name   string
		main   string // src/main.txt
		opts   RunOptions
		status sched.Status
		ran    bool     // the tool ran its tests ("toy: tests ran")
		cases  []string // the run's cases, "name replayed|fresh"
		report bool     // the report is on disk after the run
	}{
		{"first run", "one\n", RunOptions{}, sched.Succeeded, true, []string{"adds fresh", "subtracts fresh"}, true},
		{"a change the tool finds up to date", "one // a comment\n", RunOptions{}, sched.Succeeded, false, []string{"adds replayed", "subtracts replayed"}, true},
		{"unchanged: a cache hit", "one // a comment\n", RunOptions{}, sched.CachedHit, false, []string{"adds replayed", "subtracts replayed"}, true},
		{"a compile error", "one error\n", RunOptions{}, sched.FailedStatus, false, nil, false},
		{"fixed: the tool runs its tests again", "two\n", RunOptions{}, sched.Succeeded, true, []string{"adds fresh", "subtracts fresh"}, true},
		{"up to date again", "two // b\n", RunOptions{}, sched.Succeeded, false, []string{"adds replayed", "subtracts replayed"}, true},
		{"rerun of the tests", "two // c\n", RunOptions{RerunTests: true}, sched.Succeeded, true, []string{"adds fresh", "subtracts fresh"}, true},
		{"forced", "two // c\n", RunOptions{Force: true}, sched.Succeeded, true, []string{"adds fresh", "subtracts fresh"}, true},
	}
	for _, s := range steps {
		w.write("lib", "src/main.txt", s.main)
		w.reset()
		var before time.Time
		if fi, err := os.Stat(report); err == nil {
			before = fi.ModTime()
		}
		r, _ := w.runX(w.plan(lib), s.opts)
		if got := r.Nodes[step].Status; got != s.status {
			t.Fatalf("%s: status %v, want %v (%v)", s.name, got, s.status, r.Nodes[step].Err)
		}
		ran := false
		var cases []string
		for _, e := range w.eventsOf() {
			switch e := e.(type) {
			case *protocol.Output:
				ran = ran || e.Line == "toy: tests ran"
			case *protocol.TestCase:
				how := "fresh"
				if e.Result.ReplayedFrom != 0 {
					how = "replayed"
					if s.status != sched.CachedHit && e.Result.ReplayedFrom != before.UnixMilli() {
						t.Errorf("%s: %s replayed from %d, want the report's time %d", s.name, e.Result.Test.Case, e.Result.ReplayedFrom, before.UnixMilli())
					}
				}
				cases = append(cases, e.Result.Test.Case+" "+how)
			}
		}
		slices.Sort(cases)
		if ran != s.ran {
			t.Errorf("%s: the tool ran its tests: %v, want %v", s.name, ran, s.ran)
		}
		if !slices.Equal(cases, s.cases) {
			t.Errorf("%s: cases %q, want %q", s.name, cases, s.cases)
		}
		if _, err := os.Stat(report); (err == nil) != s.report {
			t.Errorf("%s: report on disk: %v, want %v", s.name, err == nil, s.report)
		}
	}
}

func (w *ws) eventsOf() []protocol.JobEvent {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.events)
}

// settle keeps of a kept report what the run wrote, or all of it when the tool said it found it
// current; it removes the rest, and stamps a report the tool kept and the run did not write.
func TestKeptReportSettle(t *testing.T) {
	old := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		name    string
		before  []string // files before the run (all at old)
		write   []string // files the run writes (new or rewritten)
		line    string   // a line of the run's output
		keep    []string
		stamped bool
	}{
		{"the run wrote them all", []string{"TEST-A.xml"}, []string{"TEST-A.xml", "TEST-B.xml"}, "", []string{"TEST-A.xml", "TEST-B.xml"}, false},
		{"a run that stopped early left them", []string{"TEST-A.xml", "bin/results.bin"}, nil, "error: does not compile", nil, false},
		{"the tool found them current", []string{"TEST-A.xml", "bin/results.bin"}, nil, "> Task :test UP-TO-DATE", []string{"TEST-A.xml", "bin/results.bin"}, true},
		{"another task's word is not this one's", []string{"TEST-A.xml"}, nil, "> Task :other:test UP-TO-DATE", nil, false},
		{"what the run did not rewrite goes", []string{"TEST-A.xml", "TEST-Old.xml"}, []string{"TEST-A.xml"}, "", []string{"TEST-A.xml"}, false},
		{"current and more written: all kept, not stamped", []string{"TEST-A.xml"}, []string{"TEST-B.xml"}, "> Task :test UP-TO-DATE", []string{"TEST-A.xml", "TEST-B.xml"}, false},
		{"nothing there", nil, nil, "> Task :test UP-TO-DATE", nil, false},
		{"rewritten in place: this run's, not stamped", []string{"TEST-A.xml"}, []string{"TEST-A.xml"}, "> Task :test UP-TO-DATE", []string{"TEST-A.xml"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "test-results")
			put := func(rel string) string {
				p := filepath.Join(dir, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("<testsuite name=\""+rel+"\"/>"), 0o644); err != nil {
					t.Fatal(err)
				}
				return p
			}
			for _, rel := range c.before {
				if err := os.Chtimes(put(rel), old, old); err != nil {
					t.Fatal(err)
				}
			}
			k := &keptReports{outs: []*keptOutput{{name: "r", path: dir, before: stampTree(dir), current: regexp.MustCompile(`^> Task :test UP-TO-DATE$`)}}}
			for _, rel := range c.write {
				put(rel)
			}
			k.line(c.line)
			stamps := k.settle()
			var got []string
			for rel := range stampTree(dir) {
				got = append(got, rel)
			}
			slices.Sort(got)
			if !slices.Equal(got, c.keep) {
				t.Errorf("kept %q, want %q", got, c.keep)
			}
			if st, ok := stamps["r"]; ok != c.stamped || (ok && st != old.UnixMilli()) {
				t.Errorf("stamps %v, want stamped %v at %d", stamps, c.stamped, old.UnixMilli())
			}
			if len(c.keep) == 0 {
				// No empty directory is left under the output.
				ents, _ := os.ReadDir(dir)
				var names []string
				for _, e := range ents {
					names = append(names, e.Name())
				}
				if len(names) > 0 {
					t.Errorf("left %s", strings.Join(names, ", "))
				}
			}
		})
	}
}
