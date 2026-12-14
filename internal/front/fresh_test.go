package front

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// gateJobs is a job registry whose jobs settle when the test says.
type gateJobs struct {
	fakeJobs
	gmu   sync.Mutex
	gates map[int64]chan struct{}
}

func newGateJobs() *gateJobs {
	return &gateJobs{fakeJobs: fakeJobs{live: map[int64]tools.JobSpec{}}, gates: map[int64]chan struct{}{}}
}

func (g *gateJobs) gate(id int64) chan struct{} {
	g.gmu.Lock()
	defer g.gmu.Unlock()
	if g.gates[id] == nil {
		g.gates[id] = make(chan struct{})
	}
	return g.gates[id]
}

func (g *gateJobs) Wait(ctx context.Context, id int64) error {
	select {
	case <-g.gate(id):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (g *gateJobs) open(id int64) { close(g.gate(id)) }

func (g *gateJobs) submits() []tools.JobSpec {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.submitted)
}

// journalOf says job ids in failed failed with a verdict, every other passed.
type journalOf struct {
	tools.Journal
	failed map[int64]bool
}

func (j journalOf) FindJob(_ context.Context, id int64) (tools.Run, bool, error) {
	if j.failed[id] {
		return tools.Run{Job: id, BuildNumber: 40 + id, Status: "failed", Errors: 1}, true, nil
	}
	return tools.Run{Job: id, BuildNumber: 40 + id, Status: "succeeded"}, true, nil
}

func (j journalOf) Verdict(_ context.Context, r tools.Run) (string, error) {
	return "FAIL build a: 1 error\n  E a/A.x:3 cannot find symbol: hexOf\n", nil
}

// The fresh step: nothing stale or out of scope costs nothing; a compile inside the budget
// answers from the refreshed view and says what it built; past the budget the answer is the
// earlier one, the compile goes on, and the next question waits on the same job; a failed
// compile's errors come with the answer and the same content is not compiled again; a changed
// test source compiles the tests without running them.
func TestFreshCompilesWhatAQuestionTouches(t *testing.T) {
	root := t.TempDir()
	for p, text := range map[string]string{"a/A.x": "hex()\n", "a/B.x": "other\n", "a/src/test/AT.x": "hex()\n"} {
		f := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	jobs := newGateJobs()
	j := journalOf{failed: map[int64]bool{}}
	f := newFreshener(jobs, j, func() []string { return []string{"x:test"} }, slog.New(slog.DiscardHandler))
	f.budget = 300 * time.Millisecond
	refreshed := graphsvc.View{Root: root, Tier: "exact"}
	refresh := func() (graphsvc.View, error) { return refreshed, nil }
	ask := func(a graphask.Ask, changed map[string][]string) (graphsvc.View, string) {
		t.Helper()
		v := graphsvc.View{Root: root, Tier: "mixed", Changed: changed}
		return f.bring(graphask.With(context.Background(), a), v, refresh)
	}
	hex := graphask.Ask{Names: []string{"hex"}}

	if v, line := ask(hex, nil); line != "" || v.Tier != "mixed" || len(jobs.submits()) != 0 {
		t.Fatalf("nothing stale: %q, %d submits", line, len(jobs.submits()))
	}
	if _, line := ask(graphask.Ask{Off: true}, map[string][]string{"a": {"a/A.x"}}); line != "" || len(jobs.submits()) != 0 {
		t.Fatalf("fresh=false: %q", line)
	}
	if _, line := ask(hex, map[string][]string{"a": {"a/B.x"}}); line != "" || len(jobs.submits()) != 0 {
		t.Fatalf("a change the question does not touch: %q", line)
	}

	// Inside the budget.
	go func() {
		waitFor(t, "the submit", func() bool { return len(jobs.submits()) == 1 })
		jobs.open(1)
	}()
	v, line := ask(hex, map[string][]string{"a": {"a/A.x", "a/B.x"}})
	if v.Tier != "exact" || line != "jkd compiled member a for this answer (build #41, "+strings.TrimPrefix(line, "jkd compiled member a for this answer (build #41, ") {
		t.Errorf("inside the budget: tier %s, line %q", v.Tier, line)
	}
	if !strings.HasSuffix(line, "; no tests run).") {
		t.Errorf("line %q", line)
	}
	if s := jobs.submits()[0]; !slices.Equal(s.Members, []string{"a"}) || !s.SkipTests || len(s.SkipKinds) != 0 || s.Dir != root {
		t.Errorf("the build: %+v", s)
	}

	// Past the budget: a new edit.
	write(t, filepath.Join(root, "a/A.x"), "hex() // edited\n")
	v, line = ask(hex, map[string][]string{"a": {"a/A.x"}})
	if v.Tier != "mixed" || !strings.HasPrefix(line, "jkd is compiling member a for exact facts (job 2, ") {
		t.Errorf("past the budget: tier %s, %q", v.Tier, line)
	}
	go func() { time.Sleep(50 * time.Millisecond); jobs.open(2) }()
	v, line = ask(hex, map[string][]string{"a": {"a/A.x"}})
	if n := len(jobs.submits()); n != 2 || v.Tier != "exact" || !strings.Contains(line, "build #42") {
		t.Errorf("asked again: %d submits, tier %s, %q", n, v.Tier, line)
	}

	// A failed compile, and the same content again.
	write(t, filepath.Join(root, "a/A.x"), "hex() // broken\n")
	j.failed[3] = true
	go func() {
		waitFor(t, "the third submit", func() bool { return len(jobs.submits()) == 3 })
		jobs.open(3)
	}()
	v, line = ask(hex, map[string][]string{"a": {"a/A.x"}})
	if v.Tier != "mixed" || !strings.Contains(line, "the compile failed") || !strings.Contains(line, "cannot find symbol: hexOf") {
		t.Errorf("a failed compile: tier %s, %q", v.Tier, line)
	}
	if _, line = ask(hex, map[string][]string{"a": {"a/A.x"}}); len(jobs.submits()) != 3 || !strings.Contains(line, "cannot find symbol") {
		t.Errorf("the same broken content: %d submits, %q", len(jobs.submits()), line)
	}

	// A test source: its tests compiled, none run.
	go func() {
		waitFor(t, "the fourth submit", func() bool { return len(jobs.submits()) == 4 })
		jobs.open(4)
	}()
	if _, line = ask(graphask.Ask{Files: []string{filepath.Join(root, "a/src/test/AT.x")}}, map[string][]string{"a": {"a/A.x", "a/src/test/AT.x"}}); !strings.Contains(line, "build #44") {
		t.Errorf("a test source: %q", line)
	}
	if s := jobs.submits()[3]; s.SkipTests || !slices.Equal(s.SkipKinds, []string{"x:test"}) {
		t.Errorf("a test source's build: %+v", s)
	}
}

func write(t *testing.T, p, text string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	// A later mtime than the first write's, whatever the clock's grain.
	later := time.Now().Add(time.Duration(len(text)) * time.Second)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
}

// A member whose last compile took longer than the budget is waited on for that long and a
// margin (at most f.longer); past that the line says how long the last one took and the call that
// waits for it.
func TestFreshWaitsAsLongAsTheLastCompile(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "A.x"), "hex()\n")
	jobs := newGateJobs()
	f := newFreshener(jobs, journalOf{failed: map[int64]bool{}}, nil, slog.New(slog.DiscardHandler))
	f.budget, f.longer = 100*time.Millisecond, 2*time.Second
	refresh := func() (graphsvc.View, error) { return graphsvc.View{Root: root, Tier: "exact"}, nil }
	ask := func() (graphsvc.View, string) {
		v := graphsvc.View{Root: root, Tier: "mixed", Changed: map[string][]string{".": {"A.x"}}}
		return f.bring(graphask.With(context.Background(), graphask.Ask{Names: []string{"hex"}}), v, refresh)
	}
	for i, c := range []struct {
		name  string
		after time.Duration // the job settles this long after its submit; 0: not in the test
		exact bool
		says  string
	}{
		{"no wall known: the budget", 400 * time.Millisecond, false, "ask again in a few seconds, or build(jid=1) waits for it."},
		{"the last took 400ms: waited for", 400 * time.Millisecond, true, "jkd compiled member . for this answer"},
		{"not done within that wait: said", 0, false, "its last compile took 400ms: ask again then, or build(jid=3) waits for it."},
	} {
		id := int64(i + 1)
		write(t, filepath.Join(root, "A.x"), "hex() "+strings.Repeat("/", i+1)+"\n")
		if c.after > 0 {
			go func() {
				waitFor(t, "the submit", func() bool { return len(jobs.submits()) == int(id) })
				time.Sleep(c.after)
				jobs.open(id)
			}()
		}
		v, line := ask()
		if (v.Tier == "exact") != c.exact || !strings.Contains(line, c.says) {
			t.Errorf("%s: tier %s, %q", c.name, v.Tier, line)
		}
		if c.after > 0 && !c.exact {
			waitFor(t, "the job", func() bool { _, l := ask(); return strings.Contains(l, "compiled") || l == "" })
		}
		if c.after == 0 {
			jobs.open(id)
		}
	}
}
