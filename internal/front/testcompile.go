package front

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/mcp/tools"
)

// testCompiles makes the sources a plain build does not compile exact for the graph, without
// slowing any build: when a question finds files of built members that no build ever compiled
// (tests under skip-tests), it starts, once jkd runs no other job, a build of those members that
// compiles their tests and runs none (the test stage's step kinds skipped). Any other job that
// arrives cancels it at once; what it compiled stays in the action cache, and it starts again
// once jkd is idle. Its passing build refreshes the graph as every passing build does, so the
// next question is exact. The answer that started it says so. The members whose files the
// question that started it touches (they spell a name it is about) are compiled first, in a
// build of their own, so its answer is exact in seconds; then the rest.
type testCompiles struct {
	jobs      tools.Jobs
	journal   tools.Journal // nil: outcomes name the job only
	testKinds func() []string
	log       *slog.Logger
	// poll is how often a running compile looks for another job (to yield) and a waiting one
	// for an idle daemon; idleFor how long jkd must have run nothing before one starts.
	poll, idleFor time.Duration

	mu   sync.Mutex
	runs map[string]*testRun // by workspace root
}

type testRun struct {
	key     string // the members and file counts it was started for
	members []string
	what    string   // the members in words ("the tests of 3 members")
	first   []string // the members the question that started it touches, compiled first; nil: none
	files   int
	set     map[string]bool // the files, for telling after a passing run what no build compiles
	passed  bool
	logged  bool      // the files a passing run left were logged
	job     int64     // the running job; 0 while waiting
	yields  int       // times another job cancelled it
	started time.Time // when it was asked for
	ended   time.Time // when it settled (passed, failed or gave up); zero while it runs
	outcome string
}

const (
	testCompileYields = 8                // cancels by other jobs before it stops trying
	testCompileRetry  = 30 * time.Minute // after which the same files may be tried again
	testCompileWait   = 30 * time.Minute // longest wait for an idle daemon
	// testCompileWorkers caps the compile's parallel actions: it runs only while jkd is idle and
	// yields to any job, so it trades wall for memory. jk's tree, 59 members' tests, one shared
	// javac JVM (e2e/BENCH.md, "Branch jvmfacts", load 4-7, beside a graph jkd holds at 530-650
	// MiB): 1 action 63 s, the tree at 2,743 MiB (a cold build -S 2,502); 2 actions 38 s, 2,855
	// MiB; 3 actions 32 s, 3,157 MiB. Two is the knee: 25 s sooner for 112 MiB.
	testCompileWorkers = 2
)

// testCompileWorkersEnv overrides testCompileWorkers (a measurement switch: JK_TEST_COMPILE_WORKERS=4).
const testCompileWorkersEnv = "JK_TEST_COMPILE_WORKERS"

// testWorkers is the background compile's parallel actions: testCompileWorkersEnv, else testCompileWorkers.
func testWorkers() int {
	if n, err := strconv.Atoi(os.Getenv(testCompileWorkersEnv)); err == nil && n > 0 {
		return n
	}
	return testCompileWorkers
}

func newTestCompiles(jobs tools.Jobs, journal tools.Journal, testKinds func() []string, log *slog.Logger) *testCompiles {
	return &testCompiles{jobs: jobs, journal: journal, testKinds: testKinds, log: log, poll: 250 * time.Millisecond, idleFor: time.Second, runs: map[string]*testRun{}}
}

// noBuild reports whether file p of root is one a passing background compile of the tests left
// without facts: no build compiles it.
func (t *testCompiles) noBuild(root, p string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.runs[root]
	return r != nil && r.passed && r.set[p]
}

// settled says how job id ended, and whether it passed.
func (t *testCompiles) settled(id int64) (string, bool) {
	if t.journal == nil {
		return fmt.Sprintf("job %d settled", id), false
	}
	run, ok, err := t.journal.FindJob(context.Background(), id)
	if err != nil || !ok {
		return fmt.Sprintf("job %d settled", id), false
	}
	if run.Success() {
		return fmt.Sprintf("build #%d passed", run.BuildNumber), true
	}
	return fmt.Sprintf("build #%d %s with %d error%s in %s", run.BuildNumber, run.Status, run.Errors, plural(run.Errors), strings.Join(run.FailedMembers, ", ")), false
}

func subset(a, b map[string]bool) bool {
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func sample(set map[string]bool, n int) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	if len(out) > n {
		// Spread over the list, so the kinds of file show.
		step := len(out) / n
		picked := make([]string, 0, n)
		for i := 0; i < n; i++ {
			picked = append(picked, out[i*step])
		}
		return picked
	}
	return out
}

// ensure starts (or reports on) the background compile of uncompiled's members for root; the
// line an answer adds, "" for none. touched, when not nil, says which members of those files the
// question touches (asked only when a compile starts): it builds them first.
func (t *testCompiles) ensure(root string, uncompiled map[string][]string, touched func() []string) string {
	return t.ensureFor(root, uncompiled, nil, touched)
}

// ensureFor is ensure for the files of built members no build compiled (uncompiled) and those of
// members no build planned yet (unplanned, graphsvc.View.Unplanned): one background build of all
// their members, which compiles the unplanned members' main sources too.
func (t *testCompiles) ensureFor(root string, uncompiled, unplanned map[string][]string, touched func() []string) string {
	if t == nil || len(uncompiled)+len(unplanned) == 0 || len(t.testKinds()) == 0 {
		return ""
	}
	members := make([]string, 0, len(uncompiled)+len(unplanned))
	files := 0
	set := map[string]bool{}
	for _, m := range []map[string][]string{uncompiled, unplanned} {
		for d, ps := range m {
			if !slices.Contains(members, d) {
				members = append(members, d)
			}
			files += len(ps)
			for _, p := range ps {
				set[p] = true
			}
		}
	}
	slices.Sort(members)
	what := fmt.Sprintf("the tests of %d member%s", len(members), plural(len(members)))
	if len(unplanned) > 0 {
		what = fmt.Sprintf("%d member%s no build here compiled yet", len(unplanned), plural(len(unplanned)))
		if n := len(members) - len(unplanned); n > 0 {
			what += fmt.Sprintf(" and the tests of %d more", n)
		}
	}
	key := fmt.Sprintf("%v %d", members, files)
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.runs[root]
	if r != nil && r.passed && subset(set, r.set) {
		// A build of these members passed and left them without facts: no build compiles them
		// (sources of a tool other than the compiler, or files the compiler gives no facts).
		if !r.logged {
			r.logged = true
			t.log.Info("graph: files of built members no build compiles", "root", root, "files", files, "sample", sample(set, 8))
		}
		return ""
	}
	switch {
	case r != nil && r.ended.IsZero():
		state := "waiting for jkd to be idle"
		if r.job != 0 {
			state = fmt.Sprintf("job %d, %s so far", r.job, time.Since(r.started).Round(time.Second))
		}
		return fmt.Sprintf("jkd is compiling %s in the background (%s, no tests run, it yields to any build) to make %d file%s exact; ask again after it.",
			r.what, state, r.files, plural(r.files))
	case r != nil && r.key == key && time.Since(r.ended) < testCompileRetry:
		if len(unplanned) > 0 {
			return fmt.Sprintf("jkd's background compile of %s did not make them exact (%s): their files answer from syntactic facts until a build of them passes (jk build -m %s).", what, r.outcome, strings.Join(slices.Sorted(maps.Keys(unplanned)), ","))
		}
		return fmt.Sprintf("jkd's background compile of these tests did not make them exact (%s); a build that compiles the tests (jk build without -S) does.", r.outcome)
	}
	r = &testRun{key: key, members: members, what: what, files: files, set: set, started: time.Now()}
	if touched != nil {
		if first := touched(); len(first) < len(members) {
			r.first = slices.Sorted(slices.Values(first))
		}
	}
	t.runs[root] = r
	go t.run(root, r)
	return fmt.Sprintf("jkd started compiling %s in the background (no tests run; it yields to any build) to make %d file%s exact; ask again in a minute.",
		what, files, plural(files))
}

// failedOver is the line an answer adds when the last background compile of root ended without
// passing and built members of unwritten (graphsvc.View.Unwritten: members whose build wrote no
// facts): how it ended. "" otherwise.
func (t *testCompiles) failedOver(root string, unwritten map[string][]string) string {
	if t == nil || len(unwritten) == 0 {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.runs[root]
	if r == nil || r.ended.IsZero() || r.passed {
		return ""
	}
	var hit []string
	for _, d := range r.members {
		if _, ok := unwritten[d]; ok {
			hit = append(hit, d)
		}
	}
	if len(hit) == 0 {
		return ""
	}
	return fmt.Sprintf("jkd's background compile of %s did not pass (%s): a build of %s that passes gives %s files exact facts.",
		strings.Join(hit, ", "), r.outcome, map[bool]string{true: "it", false: "them"}[len(hit) == 1], map[bool]string{true: "its", false: "their"}[len(hit) == 1])
}

// run waits for an idle daemon, starts the compile, and cancels it whenever another job is live,
// starting it again when jkd is idle once more.
func (t *testCompiles) run(root string, r *testRun) {
	ctx := context.Background()
	end := func(outcome string) {
		t.mu.Lock()
		r.job, r.ended, r.outcome = 0, time.Now(), outcome
		t.mu.Unlock()
		t.log.Info("graph: background test compile", "root", root, "members", len(r.members), "outcome", outcome, "yields", r.yields, "wall", time.Since(r.started))
	}
	deadline := time.Now().Add(testCompileWait)
	first := r.first // the question's members, then every one
	for {
		if !t.waitIdle(0, deadline) {
			end("jkd was never idle long enough")
			return
		}
		members, goal := r.members, "compile the tests for exact graph facts"
		if len(first) > 0 {
			members, goal = first, "compile the tests a graph question touches, for exact facts"
		}
		id, err := t.jobs.Submit(ctx, tools.JobSpec{Kind: "build", Dir: root, Members: members, SkipKinds: t.testKinds(), Workers: testWorkers(), Session: "jkd graph", Goal: goal})
		if err != nil {
			end("not started: " + err.Error())
			return
		}
		t.mu.Lock()
		r.job = id
		t.mu.Unlock()
		yielded := t.watch(ctx, id)
		if !yielded && len(first) > 0 {
			outcome, _ := t.settled(id)
			t.log.Info("graph: background test compile of the question's members", "root", root, "members", len(first), "outcome", outcome, "wall", time.Since(r.started))
			first = nil
			continue // the rest: a member that failed fails that build too, which says which
		}
		if !yielded {
			outcome, passed := t.settled(id)
			t.mu.Lock()
			r.passed = passed
			t.mu.Unlock()
			end(outcome)
			return
		}
		t.mu.Lock()
		r.job = 0
		r.yields++
		n := r.yields
		t.mu.Unlock()
		if n >= testCompileYields {
			end(fmt.Sprintf("yielded to other jobs %d times", n))
			return
		}
	}
}

// watch waits for job id to settle, cancelling it as soon as another job is live; whether it did.
func (t *testCompiles) watch(ctx context.Context, id int64) bool {
	tick := time.NewTicker(t.poll)
	defer tick.Stop()
	for range tick.C {
		live := t.jobs.Live()
		if !slices.ContainsFunc(live, func(j tools.JobRow) bool { return j.Job == id }) {
			return false
		}
		if slices.ContainsFunc(live, func(j tools.JobRow) bool { return j.Job != id }) {
			if _, err := t.jobs.Cancel(ctx, id); err != nil {
				t.log.Warn("graph: cancelling the background test compile", "job", id, "err", err)
			}
			_ = t.jobs.Wait(ctx, id)
			return true
		}
	}
	return false
}

// waitIdle waits until no job but except has been live for idleFor; false at the deadline.
func (t *testCompiles) waitIdle(except int64, deadline time.Time) bool {
	quiet := time.Time{}
	for time.Now().Before(deadline) {
		busy := slices.ContainsFunc(t.jobs.Live(), func(j tools.JobRow) bool { return j.Job != except })
		switch {
		case busy:
			quiet = time.Time{}
		case quiet.IsZero():
			quiet = time.Now()
		case time.Since(quiet) >= t.idleFor:
			return true
		}
		time.Sleep(t.poll)
	}
	return false
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
