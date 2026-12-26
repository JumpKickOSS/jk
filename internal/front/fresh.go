package front

import (
	"bytes"
	"context"
	"fmt"
	"jumpkick.build/jk/internal/callform"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/graphask"
	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/internal/mcp/tools"
)

// freshBudget is the least a question waits for the compile that brings its stale facts up to
// date before it answers from the facts it has (freshWait says how long beyond it). On jk's tree a one-file body edit compiles and its facts land in 0.4–0.9 s
// (e2e/BENCH.md, "Fresh facts on ask"); commons-lang's StringUtils, whose dependents recompile
// with it, in 1.8-2.2 s on a 32-thread host (JK-WD1MD): 3 s leaves room for a busier machine,
// as the wait for an exact pass does, and stays well under an agent's patience for one call.
const freshBudget = 3 * time.Second

// freshLonger is the most a question waits on a compile: when no earlier compile of its members
// says how long one takes, or theirs took longer than freshBudget (that wall and a margin). A
// member whose one-file edit recompiles its dependents (commons-lang's StringUtils) takes several
// seconds, and an answer that came back from the facts before it sent the agent to grep
// (JK-WD1MD).
const freshLonger = 8 * time.Second

// freshener is the step every graph question goes through before it is answered (graphs.view):
// when files of members a build gave exact facts changed since that build, and the question's
// scope touches them (graphask.Ask: the files spell a name the question is about), it builds
// those members (compile only: no tests run, test sources compiled only where a changed file is
// one) and waits at most the budget. Inside it the answer is exact and says in one line what was
// built; past it the answer is the mixed one, says so, and the build goes on (the next question
// waits on the same job instead of starting another); a build that fails gives the answer its
// errors, and the same content is not built again until a file changes. A question that says
// graphask.Ask.Off skips the step, as does one whose scope no change touches (a map lookup: no
// latency when nothing is stale).
type freshener struct {
	// envOf is the environment a workspace's graph runs its passes in (graphsvc.Service.Env):
	// the compile runs in it. nil: jkd's minimal one.
	envOf     func(root string) map[string]string
	jobs      tools.Jobs
	journal   tools.Journal
	testKinds func() []string
	log       *slog.Logger
	budget    time.Duration
	longer    time.Duration // freshLonger

	mu   sync.Mutex
	runs map[string]*freshRun // by workspace root: the last one
	// walls are the last passing compile's wall, by workspace root and members.
	walls map[string]time.Duration
}

type freshRun struct {
	root    string
	key     string // the files and their stats it was started for
	members []string
	files   int
	job     int64
	started time.Time
	done    chan struct{} // closed when the job settled
	// After done:
	passed bool
	told   bool   // an answer said it built them (later answers say nothing)
	text   string // a failed build's verdict
	build  int64
	wall   time.Duration
}

// forget drops what is remembered of root, whose graph is gone; a build of it still running ends
// unasked.
func (f *freshener) forget(root string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.runs, root)
	for k := range f.walls {
		if strings.HasPrefix(k, root+"\x00") {
			delete(f.walls, k)
		}
	}
}

func newFreshener(jobs tools.Jobs, journal tools.Journal, testKinds func() []string, log *slog.Logger) *freshener {
	return &freshener{jobs: jobs, journal: journal, testKinds: testKinds, log: log, budget: freshBudget, longer: freshLonger,
		runs: map[string]*freshRun{}, walls: map[string]time.Duration{}}
}

// inScope is the changed files (by member) the question's scope touches.
func inScope(root string, changed map[string][]string, a graphask.Ask) map[string][]string {
	if len(changed) == 0 {
		return nil
	}
	out := map[string][]string{}
	for d, ps := range changed {
		for _, p := range ps {
			if len(a.Files) > 0 && !slices.ContainsFunc(a.Files, func(f string) bool {
				f = filepath.ToSlash(f)
				return f == p || strings.TrimPrefix(f, "./") == p || strings.HasSuffix(f, "/"+p)
			}) {
				continue
			}
			if len(a.Names) > 0 && !spells(filepath.Join(root, filepath.FromSlash(p)), a.Names) {
				continue
			}
			out[d] = append(out[d], p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// spells reports whether the file at p holds one of names (unreadable: true, so it is built).
func spells(p string, names []string) bool {
	b, err := os.ReadFile(p)
	if err != nil {
		return true
	}
	for _, n := range names {
		if n == "" || bytes.Contains(b, []byte(n)) {
			return true
		}
	}
	return false
}

// keyOf names the files' contents as far as their stats tell.
func keyOf(root string, scope map[string][]string) (string, []string, int) {
	var members, files []string
	for d, ps := range scope {
		members = append(members, d)
		files = append(files, ps...)
	}
	slices.Sort(members)
	slices.Sort(files)
	var b strings.Builder
	for _, p := range files {
		fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(p)))
		if err == nil {
			fmt.Fprintf(&b, "%s %d %d\n", p, fi.Size(), fi.ModTime().UnixNano())
		} else {
			fmt.Fprintf(&b, "%s -\n", p)
		}
	}
	return b.String(), members, len(files)
}

// bring runs the step for view v of a question asked with ctx; refresh answers the question again
// (graphsvc.Answer) once a build landed. It returns the view to answer from and the line the
// answer adds ("" for none).
func (f *freshener) bring(ctx context.Context, v graphsvc.View, refresh func() (graphsvc.View, error)) (graphsvc.View, string) {
	a := graphask.Of(ctx)
	if f == nil || a.Off {
		return v, ""
	}
	var r *freshRun
	for {
		scope := inScope(v.Root, v.Changed, a)
		if len(scope) == 0 {
			return v, ""
		}
		key, members, files := keyOf(v.Root, scope)
		f.mu.Lock()
		r = f.runs[v.Root]
		switch {
		case r != nil && r.key == key:
			// The same content: wait on that build, or say how it ended.
		case r != nil && !settled(r):
			// Another build of ours runs for older content: let it end first (one at a time).
		default:
			r = f.start(v.Root, key, members, files, scope)
		}
		wait, last := f.waitFor(r)
		f.mu.Unlock()
		// Each question waits at most the budget, on a build it started or one already running; up
		// to longer when the members' last compile took more than the budget.
		t := time.NewTimer(time.Until(freshDeadline(graphsvc.AskedOf(ctx), r.started, wait, f.budget)))
		select {
		case <-r.done:
		case <-t.C:
		case <-ctx.Done():
		}
		t.Stop()
		if !settled(r) {
			again := "ask again in a few seconds"
			if last > f.budget {
				again = fmt.Sprintf("its last compile took %s: ask again then", last.Round(100*time.Millisecond))
			}
			if call := callform.Of(ctx).Await(r.job); call != "" {
				again += ", or " + call + " waits for it"
			}
			v.Lead = fmt.Sprintf("jkd is compiling %s for exact facts (job %d, %s so far; no tests run); this answer is from the facts before it, so the changed files match by name only: %s.",
				memberList(r.members), r.job, time.Since(r.started).Round(100*time.Millisecond), again)
			return v, "" // said where the answer starts (View.Lead), not after its rows
		}
		if r.key == key {
			break
		}
		// A build for older content ended: what it gave is read, and what it did not cover is
		// built now, inside the same deadline.
		nv, err := refresh()
		if err != nil || ctx.Err() != nil {
			return v, ""
		}
		v = nv
	}
	if !r.passed {
		return v, fmt.Sprintf("jkd compiled %s for this answer and the compile failed, so the files it could not compile answer from their last good facts:\n%s",
			memberList(r.members), r.text)
	}
	nv, err := refresh()
	if err != nil {
		return v, ""
	}
	f.mu.Lock()
	told := r.told
	r.told = true
	f.mu.Unlock()
	if told && time.Since(r.started) > f.budget+r.wall {
		return nv, "" // built for an earlier question
	}
	line := fmt.Sprintf("jkd compiled %s for this answer (build #%d, %s; no tests run).", memberList(r.members), r.build, r.wall.Round(10*time.Millisecond))
	return nv, line
}

// waitFor is how long from its start run r is waited on, with the members' last passing compile's
// wall (0 when none is known). Caller holds f.mu.
func (f *freshener) waitFor(r *freshRun) (time.Duration, time.Duration) {
	last := f.walls[wallKey(r.root, r.members)]
	return freshWait(last, f.budget, f.longer), last
}

// freshWait is how long a compile is waited on from its start, given the members' last passing
// compile's wall: that and a quarter more, at least budget and at most longer; longer when no
// compile of theirs is known (the first after jkd starts: commons-lang's took 4.3-5.0 s, and an
// answer from the facts before it costs the agent another request, more than the wait). A question
// asked while the compile runs waits at least budget whatever this says.
func freshWait(last, budget, longer time.Duration) time.Duration {
	if last <= 0 {
		return longer
	}
	return max(budget, min(last+last/4, longer))
}

// freshDeadline is when a question asked at asked stops waiting on a compile started at started
// that is waited on for wait from its start (freshWait): the question's one deadline, counted from
// when it was asked, so what it waited before (the exact pass) is part of it. A compile already
// running when the question came is waited on until its own deadline, but at least budget.
func freshDeadline(asked, started time.Time, wait, budget time.Duration) time.Time {
	if started.Before(asked) {
		return maxTime(asked.Add(budget), started.Add(wait))
	}
	return asked.Add(max(budget, wait))
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func wallKey(root string, members []string) string {
	return root + "\x00" + strings.Join(members, "\x00")
}

func settled(r *freshRun) bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

func memberList(ms []string) string {
	if len(ms) <= 3 {
		return "member" + plural(len(ms)) + " " + strings.Join(ms, ", ")
	}
	return fmt.Sprintf("%d members (%s, …)", len(ms), strings.Join(ms[:3], ", "))
}

// start submits the build of scope's members and watches it. Caller holds f.mu.
func (f *freshener) start(root, key string, members []string, files int, scope map[string][]string) *freshRun {
	spec := tools.JobSpec{Kind: "build", Dir: root, Members: members, Session: "jkd graph", Goal: "compile what a graph question needs", Own: true}
	if f.envOf != nil {
		spec.Env = f.envOf(root)
	}
	// Compile only. Test sources are compiled where a changed file is one (their stage's steps
	// skipped, so nothing runs); else the build skips the tests altogether.
	tests := false
	for _, ps := range scope {
		tests = tests || slices.ContainsFunc(ps, query.TestPath)
	}
	if tests && f.testKinds != nil && len(f.testKinds()) > 0 {
		spec.SkipKinds = f.testKinds()
	} else {
		spec.SkipTests = true
	}
	r := &freshRun{root: root, key: key, members: members, files: files, started: time.Now(), done: make(chan struct{})}
	id, err := f.jobs.Submit(context.Background(), spec)
	if err != nil {
		r.text = "not started: " + err.Error()
		close(r.done)
		f.runs[root] = r
		return r
	}
	r.job = id
	f.runs[root] = r
	go f.watch(r)
	return r
}

func (f *freshener) watch(r *freshRun) {
	ctx := context.Background()
	err := f.jobs.Wait(ctx, r.job)
	r.wall = time.Since(r.started)
	switch {
	case err != nil:
		r.text = err.Error()
	case f.journal == nil:
		r.passed = true
	default:
		run, ok, err := f.journal.FindJob(ctx, r.job)
		switch {
		case err != nil || !ok:
			r.text = fmt.Sprintf("job %d has no record", r.job)
		case run.Success():
			r.passed, r.build = true, run.BuildNumber
		default:
			r.build = run.BuildNumber
			r.text = fmt.Sprintf("build #%d %s", run.BuildNumber, run.Status)
			if t, err := f.journal.Verdict(ctx, run); err == nil && t != "" {
				r.text = strings.TrimRight(t, "\n")
			}
		}
	}
	if r.passed {
		f.mu.Lock()
		f.walls[wallKey(r.root, r.members)] = r.wall
		f.mu.Unlock()
	}
	f.log.Info("graph: fresh compile", "root", r.root, "members", len(r.members), "files", r.files, "job", r.job, "passed", r.passed, "wall", r.wall)
	close(r.done)
}
