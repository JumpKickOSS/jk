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
// build of their own, so the sites it lists bind sooner; then the rest.
//
// A question whose refresh is a first index (jk's Java tree: 8 s) starts it from inside that
// index, once the index has read the fact reports (graphsvc.WithUncompiled: built members with
// code files no report covers), and its build is submitted, without the idle wait, once the
// question has been answered (releaseAfter), so nothing of it runs beside the index or the
// answer. On jk's tree two javac actions beside the index kept the pack host's JVM at 5 cores,
// two thirds of them its JIT compiler threads, and the index on 12 cores took 10.3 s, was 8.3;
// its plan alone beside it cost the index 0.15 s (e2e/BENCH.md, "Branch test-exact"). The view
// the index makes first names the files (ensureFor adopts the run, the question's members first)
// or, naming none, cancels it (drop).
type testCompiles struct {
	// envOf is the environment a workspace's graph runs its passes in (graphsvc.Service.Env):
	// the compile runs in it. nil: jkd's minimal one.
	envOf     func(root string) map[string]string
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
	// early: started before a view named its files (early); the next view adopts it. dropped:
	// that view found nothing to compile and cancelled it.
	early, dropped bool
	// released: an early run's go-ahead, closed by release once the index that started it
	// has answered; nil for other runs.
	released chan struct{}
	held     bool // released is still open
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

// forget drops what is remembered of root, whose graph is gone; a run still going ends by itself.
func (t *testCompiles) forget(root string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.runs[root]; r != nil && !r.ended.IsZero() {
		delete(t.runs, root)
	}
}

// outdated forgets how root's compile ended unless it did after at, when facts another build of their
// pack made were dropped (graphsvc.View.Outdated): what it compiled is to be compiled again.
// Windows' clock gives both one time when they are close: which came first is not known then, and a
// compile too many costs less than an answer from facts that are gone.
func (t *testCompiles) outdated(root string, at time.Time) {
	if t == nil || at.IsZero() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.runs[root]; r != nil && !r.ended.IsZero() && !r.ended.After(at) {
		delete(t.runs, root)
	}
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
	if t == nil || len(t.testKinds()) == 0 {
		return ""
	}
	if len(uncompiled)+len(unplanned) == 0 {
		t.drop(root)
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
		what = fmt.Sprintf("%d member%s this jk has not compiled yet", len(unplanned), plural(len(unplanned)))
		if n := len(members) - len(unplanned); n > 0 {
			what += fmt.Sprintf(" and the tests of %d more", n)
		}
	}
	key := fmt.Sprintf("%v %d", members, files)
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.runs[root]
	if r != nil && r.early {
		if r.ended.IsZero() {
			// The compile this question started before its refresh ended: these are its files,
			// and members it did not know of yet are built after it (run).
			r.early = false
			r.key, r.set, r.files, r.what = key, set, files, what
			for _, d := range members {
				if !slices.Contains(r.members, d) {
					r.members = append(r.members, d)
				}
			}
			slices.Sort(r.members)
			// The question's members first, as a run of its own builds them.
			r.first = firstOf(touched, r.members)
			return startedLine(what, files) // the answer that started it says so, as below
		}
		r = nil // it settled before a view named its files: a run of their own judges them
	}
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
	r.first = firstOf(touched, members)
	t.runs[root] = r
	go t.run(root, r)
	return startedLine(what, files)
}

// firstOf is the members the question touches (touched, asked once), sorted, when they are fewer
// than members: those a run builds first. nil when touched is nil or touches every member.
func firstOf(touched func() []string, members []string) []string {
	if touched == nil {
		return nil
	}
	if first := touched(); len(first) < len(members) {
		return slices.Sorted(slices.Values(first))
	}
	return nil
}

// startedLine is what the answer that started a background compile says of it.
func startedLine(what string, files int) string {
	return fmt.Sprintf("jkd started compiling %s in the background (no tests run; it yields to any build) to make %d file%s exact; ask again in a minute.",
		what, files, plural(files))
}

// early asks for the background compile of members for root before a question's first index
// ends, when none was asked for root yet: members are the index's graphsvc.WithUncompiled
// estimate. Its build is submitted once the index has answered (release); the view the index
// makes adopts it first (ensureFor) or drops it. It runs under the graph service's workspace
// lock and only starts a goroutine.
func (t *testCompiles) early(root string, members []string) {
	if t == nil || len(members) == 0 || len(t.testKinds()) == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.runs[root] != nil {
		return
	}
	r := &testRun{members: slices.Clone(members), what: fmt.Sprintf("the tests of %d member%s", len(members), plural(len(members))),
		started: time.Now(), early: true, released: make(chan struct{}), held: true}
	t.runs[root] = r
	t.log.Info("graph: background test compile started during the first index", "root", root, "members", len(members))
	go t.run(root, r)
}

// releaseAfter releases root's early compile (all of them for root "", an index that failed)
// once ctx, the question's request, ends: the question has been answered then, and the build's
// plan does not run beside the answer's query (on jk's tree it overlapped the answer's last
// 0.3 s). A ctx that never ends, or outlives its answer, releases it at releaseCap.
func (t *testCompiles) releaseAfter(ctx context.Context, root string) {
	if t == nil {
		return
	}
	if ctx.Done() == nil {
		t.release(root)
		return
	}
	stop := context.AfterFunc(ctx, func() { t.release(root) })
	time.AfterFunc(releaseCap, func() { stop(); t.release(root) })
}

// releaseCap bounds the wait for a question's request to end (releaseAfter).
const releaseCap = 2 * time.Second

// release lets root's early compile (every one for root "") submit its build: the question that
// started it has been answered. Idempotent.
func (t *testCompiles) release(root string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for at, r := range t.runs {
		if !r.held || (root != "" && at != root) {
			continue
		}
		r.held = false
		close(r.released)
		t.log.Info("graph: background test compile released: the first index answered", "root", at)
	}
}

// drop cancels root's early compile when the view its question made found nothing to compile
// (the estimate counted files the view knows no build compiles). The run stays, ended
// and dropped, so later questions start no other early one; a view that names files starts a run
// of their own (ensureFor).
func (t *testCompiles) drop(root string) {
	t.mu.Lock()
	r := t.runs[root]
	if r == nil || !r.early || !r.ended.IsZero() {
		t.mu.Unlock()
		return
	}
	r.dropped, r.ended, r.outcome = true, time.Now(), "dropped: nothing to compile"
	job := r.job
	t.mu.Unlock()
	if job != 0 { // else run cancels the job it submits, or submits none
		if _, err := t.jobs.Cancel(context.Background(), job); err != nil {
			t.log.Warn("graph: cancelling the background test compile", "job", job, "err", err)
		}
	}
	t.log.Info("graph: background test compile dropped: the first index found no file to compile", "root", root)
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
	if r == nil || r.ended.IsZero() || r.passed || r.dropped {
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
	idleFor := t.idleFor
	if r.released != nil {
		select { // the index that started it answers first: nothing of the build runs beside it
		case <-r.released:
			idleFor = 0 // jkd ran the index, no job: the build starts at once unless one is live
		case <-time.After(time.Until(deadline)):
			end("its index never answered")
			return
		}
	}
	t.mu.Lock()
	first := r.first // the question's members, then every one (an early run's view sets it before release)
	t.mu.Unlock()
	for {
		ok := t.waitIdle(0, deadline, idleFor)
		idleFor = t.idleFor
		if !ok {
			end("jkd was never idle long enough")
			return
		}
		t.mu.Lock()
		if r.dropped {
			t.mu.Unlock()
			end("dropped: nothing to compile")
			return
		}
		// The question's members alone, of what they need only what they read: their prerequisites'
		// tests come with the rest.
		members, goal := slices.Clone(r.members), "compile the tests for exact graph facts"
		if len(first) > 0 {
			members, goal = first, "compile the tests a graph question touches, for exact facts"
		}
		t.mu.Unlock()
		spec := tools.JobSpec{Kind: "build", Dir: root, Members: members, MembersOnly: len(first) > 0, SkipKinds: t.testKinds(), Workers: testWorkers(), Session: "jkd graph", Goal: goal, Own: true}
		if t.envOf != nil {
			spec.Env = t.envOf(root)
		}
		id, err := t.jobs.Submit(ctx, spec)
		if err != nil {
			end("not started: " + err.Error())
			return
		}
		t.mu.Lock()
		r.job = id
		dropped := r.dropped
		t.mu.Unlock()
		if dropped { // drop saw no job to cancel
			if _, err := t.jobs.Cancel(ctx, id); err != nil {
				t.log.Warn("graph: cancelling the background test compile", "job", id, "err", err)
			}
		}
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
			// A view adopted the early compile with members it was not started with: build them.
			grown := passed && !r.dropped && slices.ContainsFunc(r.members, func(d string) bool { return !slices.Contains(members, d) })
			if !grown {
				r.passed = passed
			}
			t.mu.Unlock()
			if grown {
				continue
			}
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
func (t *testCompiles) waitIdle(except int64, deadline time.Time, idleFor time.Duration) bool {
	quiet := time.Time{}
	for time.Now().Before(deadline) {
		busy := slices.ContainsFunc(t.jobs.Live(), func(j tools.JobRow) bool { return j.Job != except })
		switch {
		case busy:
			quiet = time.Time{}
		case idleFor <= 0:
			return true
		case quiet.IsZero():
			quiet = time.Now()
		case time.Since(quiet) >= idleFor:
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
