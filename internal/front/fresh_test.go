package front

import (
	"context"
	"log/slog"
	"maps"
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
	wait := func(d time.Duration) { f.budget, f.longer = d, d }
	wait(hungAfter) // each compile below ends when the test opens it, never by the clock
	asker := map[string]string{"GOFLAGS": "-tags=a"}
	f.envOf = func(r string) map[string]string {
		if r == root {
			return asker
		}
		return nil
	}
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
		if waitUntilOrError(t, "the submit", func() bool { return len(jobs.submits()) == 1 }) {
			jobs.open(1)
		}
	}()
	v, line := ask(hex, map[string][]string{"a": {"a/A.x", "a/B.x"}})
	if v.Tier != "exact" || line != "jkd compiled member a for this answer (build #41, "+strings.TrimPrefix(line, "jkd compiled member a for this answer (build #41, ") {
		t.Errorf("inside the budget: tier %s, line %q", v.Tier, line)
	}
	if !strings.HasSuffix(line, "; no tests run).") {
		t.Errorf("line %q", line)
	}
	// It runs in the environment the graph's passes run in (its last asker's), so it compiles
	// under the keys the asker's own build uses.
	if s := jobs.submits()[0]; !slices.Equal(s.Members, []string{"a"}) || !s.SkipTests || len(s.SkipKinds) != 0 || s.Dir != root || !maps.Equal(s.Env, asker) || !s.Own {
		t.Errorf("the build: %+v", s)
	}

	// Past the budget: a new edit.
	write(t, filepath.Join(root, "a/A.x"), "hex() // edited\n")
	wait(20 * time.Millisecond)
	v, line = ask(hex, map[string][]string{"a": {"a/A.x"}})
	if v.Tier != "mixed" || line != "" || !strings.HasPrefix(v.Lead, "jkd is compiling member a for exact facts (job 2, ") ||
		!strings.Contains(v.Lead, "the changed files match by name only: ask again in a few seconds, or build(jid=2) waits for it.") {
		t.Errorf("past the budget: tier %s, line %q, lead %q (said before the answer, not after it)", v.Tier, line, v.Lead)
	}
	wait(hungAfter)
	go jobs.open(2)
	v, line = ask(hex, map[string][]string{"a": {"a/A.x"}})
	if n := len(jobs.submits()); n != 2 || v.Tier != "exact" || !strings.Contains(line, "build #42") {
		t.Errorf("asked again: %d submits, tier %s, %q", n, v.Tier, line)
	}

	// A failed compile, and the same content again.
	write(t, filepath.Join(root, "a/A.x"), "hex() // broken\n")
	j.failed[3] = true
	go func() {
		if waitUntilOrError(t, "the third submit", func() bool { return len(jobs.submits()) == 3 }) {
			jobs.open(3)
		}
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
		if waitUntilOrError(t, "the fourth submit", func() bool { return len(jobs.submits()) == 4 }) {
			jobs.open(4)
		}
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

// How long a compile is waited on: as long as f.longer when no compile of its members is known
// (the first after jkd starts), else their last one's wall and a quarter more, between the budget
// and f.longer.
func TestFreshWait(t *testing.T) {
	const budget, longer = 3 * time.Second, 8 * time.Second
	for _, c := range []struct {
		name       string
		last, want time.Duration
	}{
		{"none known: the most", 0, longer},
		{"a quick member: the budget", 800 * time.Millisecond, budget},
		{"commons-lang's StringUtils", 4 * time.Second, 5 * time.Second},
		{"past the most: the most", 20 * time.Second, longer},
	} {
		if got := freshWait(c.last, budget, longer); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	f := newFreshener(nil, nil, nil, slog.New(slog.DiscardHandler))
	r := &freshRun{root: "/w", members: []string{"a"}}
	if w, last := f.waitFor(r); w != freshLonger || last != 0 {
		t.Errorf("nothing known: %v, %v", w, last)
	}
	f.walls[wallKey("/w", []string{"a"})] = 4 * time.Second
	if w, last := f.waitFor(r); w != 5*time.Second || last != 4*time.Second {
		t.Errorf("a wall known: %v, %v", w, last)
	}
	if w, _ := f.waitFor(&freshRun{root: "/w", members: []string{"a", "b"}}); w != freshLonger {
		t.Errorf("another member set: %v", w)
	}
}

// One deadline per question: a compile it started is waited on until freshWait after the question
// was asked, whatever it waited before (the exact pass); one already running, until its own
// deadline but at least the budget.
func TestFreshDeadline(t *testing.T) {
	const budget = 3 * time.Second
	asked := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		started time.Duration // from asked
		wait    time.Duration
		want    time.Duration // from asked
	}{
		{"started by the question at once", 0, 8 * time.Second, 8 * time.Second},
		{"started by the question after its 3 s wait for the pass", 3 * time.Second, 8 * time.Second, 8 * time.Second},
		{"started by the question, a quick member", 2 * time.Second, budget, budget},
		{"running since before: its own deadline", -2 * time.Second, 8 * time.Second, 6 * time.Second},
		{"running long before: the budget", -20 * time.Second, 8 * time.Second, budget},
	} {
		if got := freshDeadline(asked, asked.Add(c.started), c.wait, budget).Sub(asked); got != c.want {
			t.Errorf("%s: %v after the question, want %v", c.name, got, c.want)
		}
	}
}

// A question whose files changed while a build of ours ran for older content: once that build
// ends, what it gave is read first. When it covered the question, the answer is from the refreshed
// facts and nothing more is built; when it did not, the newer content is built inside the same
// wait. Never the view from before the older build, unsaid.
func TestFreshAfterAnOlderBuild(t *testing.T) {
	for _, tt := range []struct {
		name   string
		left   map[string][]string // still changed once the older build landed
		builds int
	}{
		{"it covered the question", nil, 1},
		{"it did not", map[string][]string{"a": {"a/A.x"}}, 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, "a/A.x"), "hex()\n")
			jobs := newGateJobs()
			f := newFreshener(jobs, journalOf{failed: map[int64]bool{}}, nil, slog.New(slog.DiscardHandler))
			f.budget, f.longer = 10*time.Millisecond, 10*time.Millisecond
			changed := map[string][]string{"a": {"a/A.x"}}
			stale := graphsvc.View{Root: root, Tier: "mixed", Changed: changed}
			refreshes := 0
			refresh := func() (graphsvc.View, error) {
				if refreshes++; refreshes == tt.builds {
					return graphsvc.View{Root: root, Tier: "exact"}, nil
				}
				return graphsvc.View{Root: root, Tier: "mixed", Changed: tt.left}, nil
			}
			ctx := graphask.With(context.Background(), graphask.Ask{Names: []string{"hex"}})
			if v, _ := f.bring(ctx, stale, refresh); v.Lead == "" {
				t.Fatal("the first question did not leave its build running")
			}
			f.budget, f.longer = hungAfter, hungAfter
			write(t, filepath.Join(root, "a/A.x"), "hex() // edited since\n")
			go func() {
				time.Sleep(20 * time.Millisecond) // the question is waiting on the older build
				jobs.open(1)
				if tt.builds == 2 && waitUntilOrError(t, "the newer content's build", func() bool { return len(jobs.submits()) == 2 }) {
					jobs.open(2)
				}
			}()
			v, line := f.bring(ctx, stale, refresh)
			if v.Tier != "exact" || v.Lead != "" {
				t.Errorf("tier %s, lead %q, line %q: want the refreshed view", v.Tier, v.Lead, line)
			}
			if n := len(jobs.submits()); n != tt.builds {
				t.Errorf("%d builds, want %d", n, tt.builds)
			}
		})
	}
}
