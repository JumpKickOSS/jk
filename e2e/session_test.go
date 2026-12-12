//go:build bench

package e2e

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// The scoreboard as a session series (docs/scoreboard.md, "Session series"; ticket JK-1MQH5):
// per scoreboard project, the total cost of a working session for two arms, the Go jk (with the
// Java pack) and the project's own tool (Maven; the Gradle wrapper with its daemon and build cache
// on, and the configuration cache where the build runs with it; the go command). A session is
// seven steps, in order, each timed (wall; CPU summed over the process tree, daemons included;
// the tree's peak resident set) and checked:
//
//	cold-build            a fresh copy, dependencies already downloaded, no build cache, no daemon
//	build-again           nothing changed
//	body-edit-build       a method body edited (sessionEditsByProject), then build
//	signature-edit-build  a public method added to a class with dependants, then build
//	test                  the suite (guava: a bounded selection, the same in both arms)
//	test-again            nothing changed
//	body-edit-test        another body edit, then test (the inner loop)
//
// Before the steps, outside the session: a warm-up in another copy of the project from the same
// private home (the arm's build and test commands), so every dependency is downloaded; then the
// daemons are stopped and the build caches emptied (jk: its action records; Gradle: its local
// build cache; go: its build cache). jk's `jk import` of the session's copy (of the file the
// project names, jkImport) is timed apart: a project is imported once, not every session. Daemons (jkd, the Gradle and Kotlin daemons) stay
// up between steps; after the last, what is still running is the arm's memory at rest.
//
//	JK_E2E_SESSION=<work dir> JK_E2E_NETWORK=1 go test -tags bench ./e2e -count=1 -timeout 0 -v \
//	    -run 'TestSessionSeries$'            (or 'TestSessionSeries/(commons-text|gson)$')
//	JK_E2E_SESSION_ARMS=jk|ref     one arm only (default both, alternating which goes first per project)
//	JK_E2E_SESSION_REDO=1          run again the arms the results already hold for this tip
//	JK_E2E_SESSION_TIP=<commit>    the tip the results are recorded for (default: git rev-parse HEAD)
//	JK_E2E_SESSION_LOCK=<file>     held (flock) for each arm: one heavy run at a time on a shared box
//	JK_E2E_SESSION_IDLE_LOAD=<n>   each arm waits up to two minutes for the one-minute load to fall
//	                               below n (default 1.5) and records what it started at
//	JK_E2E_MAVEN, JK_E2E_JDKS, JK_E2E_SCOREBOARD_REF_MIRROR as for TestRealProjects
//	JK_E2E_SESSION_JK_ENV="A=1;B=2" variables for every command of the jk arm (jkd and its hosts inherit them)
//	JK_E2E_SCOREBOARD_TRACE=1      every step's process tree over time, <logs>/<arm>-<step>.trace (as TestRealProjects)
//	JK_E2E_SESSION=<work dir> go test -tags bench ./e2e -run 'TestSessionSeriesTable$' -v   (the tables, from the results)
//
// Results: <work>/session/results/<project>.json (per arm: every step's exit, wall, CPU, peak,
// what held the peak, test counts, what ran, the load), logs under <work>/session/logs/<project>/.
// An arm whose results are recorded for the current tip is not run again (resumable per project
// and arm). A step that fails is recorded as failed and its arm's total marked incomplete.
func TestSessionSeries(t *testing.T) {
	work := os.Getenv("JK_E2E_SESSION")
	if work == "" {
		t.Skip("JK_E2E_SESSION=<work dir> JK_E2E_NETWORK=1 runs the session series (docs/scoreboard.md)")
	}
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("the session series clones projects and fetches their dependencies: JK_E2E_NETWORK=1")
	}
	if runtime.GOOS != "linux" {
		t.Skip("the session series samples the process tree from /proc (Linux)")
	}
	work, err := filepath.Abs(work)
	if err != nil {
		t.Fatal(err)
	}
	alone(t) // one project at a time: its walls are the figures
	tip := sessionTip()
	for i, p := range realProjects {
		t.Run(p.name, func(t *testing.T) { sessionProject(t, work, tip, i, p) })
	}
}

// sessionPlan is what a project's session runs where the scoreboard's commands are not the same
// work in both arms, or too long to run three times.
type sessionPlan struct {
	refBuild, refTest, jkTest []string
	bounded                   string
}

var sessionPlans = map[string]sessionPlan{
	// 1.7 million cases: the same package of guava-tests in both arms.
	"guava": {refTest: []string{"-pl", "!guava-gwt", "test", "-Dtest=com/google/common/base/*Test.java", "-Dsurefire.failIfNoSpecifiedTests=false"},
		jkTest:  []string{"-m", "guava,guava-testlib,guava-tests", "-S", "com.google.common.base"},
		bounded: "tests bounded to com.google.common.base's *Test classes (Surefire -Dtest=com/google/common/base/*Test.java; jk test -S com.google.common.base, the package's own top-level classes)"},
	// The scoreboard's Gradle build is every project's assemble; jk builds the members it tests.
	"mockito": {refBuild: []string{":mockito-core:assemble"}},
	"hoplite": {refBuild: []string{":hoplite-core:assemble", ":hoplite-yaml:assemble", ":hoplite-json:assemble", ":hoplite-toml:assemble"}},
}

// sessionSteps are the seven steps, in order: name, whether it tests, and which edit comes first.
var sessionSteps = []struct {
	name string
	test bool
	edit func(sessionEdits) sessionEdit
}{
	{"cold-build", false, nil},
	{"build-again", false, nil},
	{"body-edit-build", false, func(e sessionEdits) sessionEdit { return e.Body }},
	{"signature-edit-build", false, func(e sessionEdits) sessionEdit { return e.Sig }},
	{"test", true, nil},
	{"test-again", true, nil},
	{"body-edit-test", true, func(e sessionEdits) sessionEdit { return e.Body2 }},
}

// sessStep is one timed command of an arm.
type sessStep struct {
	Name    string  `json:"name"`
	OK      bool    `json:"ok"`
	Exit    int     `json:"exit"`
	WallS   float64 `json:"wallS"`
	CPUS    float64 `json:"cpuS"`
	PeakMiB int64   `json:"peakMiB"`
	AtPeak  string  `json:"atPeak,omitempty"`
	Load    float64 `json:"load"`
	Passed  int     `json:"passed,omitempty"`
	Failed  int     `json:"failed,omitempty"`
	Skipped int     `json:"skipped,omitempty"`
	// Work is what the step did, from its output: jk's steps that ran and were cached, Maven's
	// compiled files, Gradle's executed and up-to-date tasks, go's packages tested and cached.
	Work string `json:"work,omitempty"`
	// Suspect names an outcome that is not the step's (a cold build restored from a cache, an
	// edit that compiled nothing): a harness bug or a finding, read before the numbers.
	Suspect string `json:"suspect,omitempty"`
	Error   string `json:"error,omitempty"`
	Note    string `json:"note,omitempty"`
	// Network is the Go jk's registry traffic for the step, by host.
	Network []protocol.HostTraffic `json:"network,omitempty"`
}

// sessArm is one arm's session on one project.
type sessArm struct {
	Arm     string `json:"arm"`  // jk, maven, gradle, go
	Tool    string `json:"tool"` // what ran: the jk tip, "Maven 3.9.11 on temurin-17", …
	Tip     string `json:"tip"`
	Machine string `json:"machine"`
	CPUs    int    `json:"cpus"`
	When    string `json:"when"`
	// StartLoad is the one-minute load when the arm began, after waiting up to two minutes for
	// it to fall below JK_E2E_SESSION_IDLE_LOAD (WaitedS).
	StartLoad float64     `json:"startLoad"`
	WaitedS   float64     `json:"waitedS"`
	Notes     []string    `json:"notes,omitempty"`
	Warmup    []*sessStep `json:"warmup,omitempty"`
	Import    *sessStep   `json:"import,omitempty"`
	Steps     []*sessStep `json:"steps"`
	TotalWall float64     `json:"totalWallS"`
	TotalCPU  float64     `json:"totalCpuS"`
	PeakMiB   int64       `json:"peakMiB"`
	Complete  bool        `json:"complete"`
	// AtRestMiB is the resident memory of what the arm left running five seconds after its last
	// step (AtRest: by process name), before it was stopped.
	AtRestMiB int64  `json:"atRestMiB"`
	AtRest    string `json:"atRest,omitempty"`
	Done      bool   `json:"done"`
}

type sessResult struct {
	Project string              `json:"project"`
	Repo    string              `json:"repo"`
	Ref     string              `json:"ref"`
	Commit  string              `json:"commit"`
	Shape   string              `json:"shape"`
	Tool    string              `json:"tool"`
	Arms    map[string]*sessArm `json:"arms"`
}

// sessionTip is the commit the results are recorded for.
func sessionTip() string {
	if v := os.Getenv("JK_E2E_SESSION_TIP"); v != "" {
		return v
	}
	if root, err := repoRoot(); err == nil {
		cmd := exec.Command("git", "rev-parse", "HEAD")
		cmd.Dir = root
		if b, err := cmd.Output(); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return "unknown"
}

func sessionProject(t *testing.T, work, tip string, index int, p realProject) {
	edits, ok := sessionEditsByProject[p.name]
	if !ok {
		t.Fatalf("%s has no session edits (sessionEditsByProject)", p.name)
	}
	src := sbClone(t, work, p)
	// The edits are checked on a scratch copy before any arm runs: each applies exactly once.
	if err := sessionCheckEdits(t, src, edits); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(work, "session", "results", p.name+".json")
	res := &sessResult{Project: p.name, Repo: p.repo, Ref: p.ref, Commit: sbCommit(src), Shape: p.shape, Tool: p.tool, Arms: map[string]*sessArm{}}
	if b, err := os.ReadFile(out); err == nil {
		var old sessResult
		if json.Unmarshal(b, &old) == nil && old.Arms != nil {
			res.Arms = old.Arms
		}
	}
	save := func() {
		b, _ := json.MarshalIndent(res, "", "  ")
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			t.Error(err)
		}
	}
	logs := filepath.Join(work, "session", "logs", p.name)
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	arms := []string{"jk", "ref"}
	if index%2 == 1 {
		arms = []string{"ref", "jk"} // alternate which arm goes first
	}
	if v := os.Getenv("JK_E2E_SESSION_ARMS"); v != "" {
		arms = slices.DeleteFunc(arms, func(a string) bool { return !slices.Contains(strings.Split(v, ","), a) })
	}
	for _, a := range arms {
		key := a
		if a == "ref" {
			key = p.tool
		}
		if old := res.Arms[key]; old != nil && old.Done && old.Tip == tip && os.Getenv("JK_E2E_SESSION_REDO") != "1" {
			t.Logf("%s %s: recorded for %s, not run again", p.name, key, tip)
			continue
		}
		old, _ := filepath.Glob(filepath.Join(logs, key+"-*"))
		for _, f := range old {
			_ = os.RemoveAll(f)
		}
		t.Run(key, func(t *testing.T) {
			arm := sessionArm(t, src, logs, tip, key, p, edits)
			res.Arms[key] = arm
			save()
			t.Logf("%s %s: %s", p.name, key, sessArmLine(arm))
		})
	}
}

// sessionCheckEdits applies the edits in order to a scratch copy of the project's files they name.
func sessionCheckEdits(t *testing.T, src string, e sessionEdits) error {
	t.Helper()
	dir := t.TempDir()
	for _, ed := range []sessionEdit{e.Body, e.Sig, e.Body2} {
		to := filepath.Join(dir, filepath.FromSlash(ed.File))
		if _, err := os.Stat(to); err != nil {
			b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(ed.File)))
			if err != nil {
				return fmt.Errorf("session edit: %v", err)
			}
			_ = os.MkdirAll(filepath.Dir(to), 0o755)
			if err := os.WriteFile(to, b, 0o644); err != nil {
				return err
			}
		}
		if err := sessionApply(dir, ed); err != nil {
			return err
		}
	}
	return nil
}

// sessionApply makes one edit in the project at dir: Old, which must occur exactly once, becomes
// New; an empty Old appends New.
func sessionApply(dir string, ed sessionEdit) error {
	f := filepath.Join(dir, filepath.FromSlash(ed.File))
	b, err := os.ReadFile(f)
	if err != nil {
		return fmt.Errorf("session edit: %v", err)
	}
	s := string(b)
	switch n := strings.Count(s, ed.Old); {
	case ed.Old == "":
		if !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		s += ed.New
	case n != 1:
		return fmt.Errorf("session edit of %s: the text to replace occurs %d times, want once: %q", ed.File, n, ed.Old)
	default:
		s = strings.Replace(s, ed.Old, ed.New, 1)
	}
	return os.WriteFile(f, []byte(s), 0o644)
}

// sessRunner is how an arm runs one command: its environment, the check every child's
// environment passes, the directories that mark its processes.
type sessRunner struct {
	t       *testing.T
	vars    []string
	check   func([]string) error
	markers []string
	limit   time.Duration
	logs    string
	arm     string
}

// run times argv in dir: wall, CPU (the command's own and its reaped children's, plus what every
// marked process alive at its end or start spent meanwhile: the daemons and their reaped
// children), the marked tree's peak resident set. Output goes to <logs>/<arm>-<name>.log.
func (r *sessRunner) run(name, dir string, argv []string) (*sessStep, string) {
	r.t.Helper()
	if err := r.check(r.vars); err != nil {
		r.t.Fatalf("%v: %v", argv, err)
	}
	log := filepath.Join(r.logs, r.arm+"-"+name+".log")
	f, err := os.Create(log)
	if err != nil {
		r.t.Fatal(err)
	}
	defer f.Close()
	st := &sessStep{Name: name, Load: load1()}
	s := startSessSampler(r.markers, sbTrace(r.logs, r.arm+"-"+name))
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, r.vars, f, f
	t0 := time.Now()
	unlock := dieWithTest(cmd)
	err = cmd.Start()
	var own time.Duration
	if err == nil {
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err = <-done:
		case <-time.After(r.limit):
			_ = cmd.Process.Kill()
			err = <-done
			fmt.Fprintf(f, "\n(killed after %v)\n", r.limit)
		}
		own = rusageCPU(cmd.ProcessState)
	}
	unlock()
	st.WallS = time.Since(t0).Seconds()
	peak, atPeak, resident := s.stop(r.markers)
	st.PeakMiB, st.AtPeak, st.CPUS = peak>>20, atPeak, (own + resident).Seconds()
	switch ee := err.(type) {
	case nil:
	case *exec.ExitError:
		st.Exit = ee.ExitCode()
	default:
		st.Exit = -1
		fmt.Fprintf(f, "\n%v\n", err)
	}
	st.OK = st.Exit == 0
	return st, log
}

// sessionArm runs one arm's warm-up and session.
func sessionArm(t *testing.T, src, logs, tip, arm string, p realProject, edits sessionEdits) *sessArm {
	host, _ := os.Hostname()
	a := &sessArm{Arm: arm, Tip: tip, Machine: host, CPUs: runtime.NumCPU(), When: time.Now().UTC().Format(time.RFC3339)}
	if lock := os.Getenv("JK_E2E_SESSION_LOCK"); lock != "" {
		unlock, err := flockFile(lock)
		if err != nil {
			t.Fatalf("JK_E2E_SESSION_LOCK: %v", err)
		}
		defer unlock()
	}
	a.StartLoad, a.WaitedS = sessWaitIdle()
	limit := p.limit
	if limit == 0 {
		limit = 30 * time.Minute
	}
	plan := sessionPlans[p.name]
	if plan.bounded != "" {
		a.Notes = append(a.Notes, plan.bounded)
	}
	root := t.TempDir()
	warm, sess := filepath.Join(root, "warm"), filepath.Join(root, "sess")
	copyScenario(t, src, warm)
	copyScenario(t, src, sess)
	var r *sessRunner
	var build, test []string
	var stop func()
	if arm == "jk" {
		r, build, test, stop = sessionJK(t, a, root, warm, sess, logs, p, plan, limit)
	} else {
		r, build, test, stop = sessionRef(t, a, root, warm, sess, logs, p, plan, limit)
	}
	defer stop()
	if r == nil {
		a.Done = true
		return a
	}
	for _, s := range sessionSteps {
		if s.edit != nil {
			if err := sessionApply(sess, s.edit(edits)); err != nil {
				t.Fatal(err)
			}
		}
		argv := build
		if s.test {
			argv = test
		}
		st, log := r.run(s.name, sess, argv)
		sessRead(st, log, arm, p, sess, s.test)
		sessJudge(st, arm, s.name)
		a.Steps = append(a.Steps, st)
	}
	a.Complete = true
	for _, st := range a.Steps {
		a.TotalWall += st.WallS
		a.TotalCPU += st.CPUS
		a.PeakMiB = max(a.PeakMiB, st.PeakMiB)
		a.Complete = a.Complete && st.OK
	}
	// What the arm left running, once it settled.
	time.Sleep(5 * time.Second)
	a.AtRestMiB, a.AtRest = sessAtRest(r.markers)
	a.Done = true
	return a
}

// sessImport is jk's import of project p: `jk import`, given the build file p names (jkImport)
// where a bare import is refused.
func sessImport(jk string, p realProject) []string {
	if p.jkImport != "" {
		return []string{jk, "import", p.jkImport}
	}
	return []string{jk, "import"}
}

// sessionJK prepares the Go jk's arm: a fresh private home, the warm-up (import, build, test in
// another copy), the daemon stopped and the action records removed, then `jk import` of the
// session's copy (timed apart). It returns the runner and the build and test commands.
func sessionJK(t *testing.T, a *sessArm, root, warm, sess, logs string, p realProject, plan sessionPlan, limit time.Duration) (*sessRunner, []string, []string, func()) {
	var e *env
	if p.tool == "go" {
		e = newEnv(t)
		e.coldGoCache() // removed after the warm-up (sessRemoveGoCache): never the suite's shared one
		tmp := filepath.Dir(e.home)
		e.vars = append(e.vars, "GOMODCACHE="+filepath.Join(tmp, "gomod"), "GOPATH="+filepath.Join(tmp, "gopath"),
			"GOPROXY=https://proxy.golang.org,direct", "GOSUMDB=sum.golang.org", "GOFLAGS=-modcacherw", "GOWORK=")
	} else {
		e = javaEnvWith(t, func(dir string) javatest.Stores {
			s := javatest.Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
			for _, d := range []string{s.Home, s.Store, s.M2} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			return s
		})
		sbLinkJDKs(t, e.user)
	}
	e.timeout = limit
	// JK_E2E_SESSION_JK_ENV: variables for every command of the jk arm, so jkd and the hosts it
	// starts see them too (a pack host's JVM arguments through JK_PACK_HOST_JVM_ARGS): a
	// measurement's, never a default.
	if v := os.Getenv("JK_E2E_SESSION_JK_ENV"); v != "" {
		for _, kv := range strings.Split(v, ";") {
			// JAVA_TOOL_OPTIONS joins the harness's own (its private user.home).
			if extra, ok := strings.CutPrefix(kv, "JAVA_TOOL_OPTIONS="); ok {
				for i, old := range e.vars {
					if strings.HasPrefix(old, "JAVA_TOOL_OPTIONS=") {
						e.vars[i], kv = old+" "+extra, ""
					}
				}
			}
			if kv != "" {
				e.vars = append(e.vars, kv)
			}
		}
	}
	markers := []string{filepath.Dir(e.home), root}
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_STORE_DIR="); ok {
			markers = append(markers, filepath.Dir(v))
		}
	}
	stop := func() {
		// jkd's log (the ledger's leases, the hosts' trims), kept beside the steps' logs.
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(filepath.Join(logs, "jk-jkd.log"), b, 0o644)
		}
		e.stopDaemon()
		killMarked(markers)
	}
	r := &sessRunner{t: t, vars: e.vars, check: e.checkEnv, markers: markers, limit: limit, logs: logs, arm: "jk"}
	jk := filepath.Join(bin, exe("jk"))
	a.Tool = "jk " + a.Tip
	build := append([]string{jk, "-O", "jsonl", "build", "-S"}, p.jkBuild...)
	test := append([]string{jk, "-O", "jsonl", "test"}, orArgs(plan.jkTest, p.jkTest)...)
	if !slices.Contains(test, "--continue") {
		test = append(test, "--continue")
	}
	// The warm-up: what a user's earlier work on this project left in the home (every dependency,
	// the JDKs, the learned memory), in another copy.
	var fixes []func(string) string
	if p.tool == "go" {
		st, _ := r.run("warmup-go-list", warm, sessGoList(t))
		a.Warmup = append(a.Warmup, st)
	} else {
		st, _ := r.run("warmup-import", warm, sessImport(jk, p))
		a.Warmup = append(a.Warmup, st)
		if !st.OK {
			a.Notes = append(a.Notes, "the warm-up's import failed")
			return nil, nil, nil, stop
		}
		st, log := r.run("warmup-build", warm, build)
		a.Warmup = append(a.Warmup, st)
		out, _ := os.ReadFile(log)
		// The scoreboard's known refusals of an import as written (TestRealProjects): the same fix
		// in the session's copy, said in the notes.
		if !st.OK && (strings.Contains(string(out), "[lint]: no installed plugin reads this table") || lintFailed(string(out))) {
			fix := func(dir string) string {
				return fmt.Sprintf("[java.lint] dropped from %d manifests (the build failed as imported)", dropTable(t, dir, "java.lint"))
			}
			fixes = append(fixes, fix)
			fix(warm)
			st, _ = r.run("warmup-build-fixed", warm, build)
			a.Warmup = append(a.Warmup, st)
		}
		if !st.OK && p.main != "" && strings.Contains(string(out), "no main class for the Boot jar") {
			fix := func(dir string) string {
				f := filepath.Join(dir, "jk.toml")
				b, err := os.ReadFile(f)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(f, append(b, []byte("\n[java.application]\nmain = \""+p.main+"\"\n")...), 0o644); err != nil {
					t.Fatal(err)
				}
				return "[java.application] main declared (no main class for the Boot jar as imported)"
			}
			fixes = append(fixes, fix)
			fix(warm)
			st, _ = r.run("warmup-build-fixed", warm, build)
			a.Warmup = append(a.Warmup, st)
		}
		st, _ = r.run("warmup-test", warm, test)
		a.Warmup = append(a.Warmup, st)
	}
	// Cold: the daemon and its hosts stopped, the action records gone (the CAS's blobs stay: they
	// are reached only through a record; the store keeps the packages fetched).
	stop()
	if err := os.RemoveAll(filepath.Join(e.home, "cache", "actions")); err != nil {
		t.Fatal(err)
	}
	if p.tool == "go" {
		sessRemoveGoCache(t, e.vars)
	} else {
		st, _ := r.run("import", sess, sessImport(jk, p))
		a.Import = st
		if !st.OK {
			a.Notes = append(a.Notes, "the session copy's import failed")
			return nil, nil, nil, stop
		}
		for _, fix := range fixes {
			a.Notes = append(a.Notes, fix(sess))
		}
		keepManifests(sess, filepath.Join(logs, "jk-manifests"))
		// The import may start jkd and the build's own tool (a Gradle import): stopped again,
		// so the cold build starts with no daemon.
		stop()
	}
	return r, build, test, stop
}

// sessGoList is the Go rows' warm-up in both arms: every module the build and tests need,
// downloaded, nothing compiled (the go command's build cache is removed after it anyway).
func sessGoList(t *testing.T) []string {
	g, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	return []string{g, "list", "-deps", "-test", "./..."}
}

func sessRemoveGoCache(t *testing.T, vars []string) {
	for _, kv := range vars {
		if v, ok := strings.CutPrefix(kv, "GOCACHE="); ok && v != "" {
			_ = exec.Command("chmod", "-R", "u+w", v).Run()
			if err := os.RemoveAll(v); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// sessionRef prepares the project's own tool's arm: a private home, the warm-up in another copy
// (the arm's build and test commands), the daemons stopped and the build cache emptied.
func sessionRef(t *testing.T, a *sessArm, root, warm, sess, logs string, p realProject, plan sessionPlan, limit time.Duration) (*sessRunner, []string, []string, func()) {
	user := filepath.Join(root, "user")
	vars := append(sbBaseEnv(t, root, user, p.java), "JK_HOME="+filepath.Join(root, "jkhome"))
	markers := []string{root}
	stop := func() { killMarked(markers) }
	jdk := jdkRelease(p.java)
	if jdk == "" {
		jdk = jdkHome()
	}
	var build, test []string
	gradleHome := filepath.Join(user, ".gradle")
	switch p.tool {
	case "maven":
		mvn := "mvn"
		if h := os.Getenv("JK_E2E_MAVEN"); h != "" {
			mvn = filepath.Join(h, "bin", "mvn")
		}
		repo := "-Dmaven.repo.local=" + filepath.Join(root, "m2")
		quiet := []string{"-Dscan=false", "-Dquarkus.analytics.disabled=true"}
		if sbRefMirror() {
			quiet = append(quiet, "-s", sbMavenMirrorSettings(t, root))
			a.Notes = append(a.Notes, "Maven Central through Google's mirror (a private settings.xml)")
		}
		build = append(append([]string{mvn, "-B", "-ntp", repo}, quiet...), orArgs(plan.refBuild, orArgs(p.refBuild, []string{"-DskipTests", "package"}))...)
		test = append(append([]string{mvn, "-B", "-ntp", "-fae", repo}, quiet...), orArgs(plan.refTest, orArgs(p.refTest, []string{"test"}))...)
		a.Tool = "Maven " + sessMavenVersion(mvn) + " on " + filepath.Base(jdk)
	case "gradle":
		vars = append(vars, "GRADLE_USER_HOME="+gradleHome)
		if sbRefMirror() {
			sbGradleMirrorInit(t, gradleHome)
			a.Notes = append(a.Notes, "Maven Central through Google's mirror (an init script)")
		}
		a.Tool = "the Gradle wrapper on " + filepath.Base(jdk)
	case "go":
		vars = append(vars, "GOMODCACHE="+filepath.Join(root, "gomod"), "GOPATH="+filepath.Join(root, "gopath"),
			"GOCACHE="+filepath.Join(root, "gocache"), "GOFLAGS=-modcacherw", "GOTOOLCHAIN=local")
		build = []string{"go", "build", "./..."}
		test = []string{"go", "test", "-json", "./..."}
		if g, err := exec.LookPath("go"); err == nil {
			build[0], test[0] = g, g
		}
		a.Tool = "go " + strings.TrimPrefix(runtime.Version(), "go")
	}
	r := &sessRunner{t: t, vars: vars, markers: markers, limit: limit, logs: logs, arm: p.tool,
		check: func(v []string) error {
			if err := javatest.Check(v); err != nil {
				return err
			}
			return checkUserHome(v, user)
		}}
	switch p.tool {
	case "maven":
		for _, s := range []struct {
			name string
			argv []string
		}{{"warmup-build", build}, {"warmup-test", test}} {
			st, _ := r.run(s.name, warm, s.argv)
			a.Warmup = append(a.Warmup, st)
		}
	case "gradle":
		// The daemon on, the build cache on, the configuration cache where the build runs with it
		// (tried in the warm-up; the build that fails with it runs without, said in the notes).
		gw := func(cc bool, tasks []string) []string {
			c := "--configuration-cache"
			if !cc {
				c = "--no-configuration-cache"
			}
			return append([]string{"./gradlew", "--console=plain", "--no-scan", "--daemon", "--build-cache", c}, tasks...)
		}
		buildTasks := orArgs(plan.refBuild, orArgs(p.refBuild, []string{"assemble"}))
		testTasks := orArgs(plan.refTest, orArgs(p.refTest, []string{"test", "--continue"}))
		cc := true
		st, _ := r.run("warmup-build", warm, gw(true, buildTasks))
		a.Warmup = append(a.Warmup, st)
		if !st.OK {
			cc = false
			st, _ = r.run("warmup-build-no-cc", warm, gw(false, buildTasks))
			a.Warmup = append(a.Warmup, st)
		}
		st, _ = r.run("warmup-test", warm, gw(cc, testTasks))
		a.Warmup = append(a.Warmup, st)
		if cc {
			a.Notes = append(a.Notes, "Gradle: daemon, build cache and configuration cache on")
		} else {
			a.Notes = append(a.Notes, "Gradle: daemon and build cache on; configuration cache off (the warm-up build failed with it)")
		}
		build, test = gw(cc, buildTasks), gw(cc, testTasks)
		// Cold: the daemons stopped (Gradle's, Kotlin's), the local build cache emptied; the
		// configuration cache lives in the project, and the session's copy has none.
		st, _ = r.run("warmup-stop", warm, []string{"./gradlew", "--stop"})
		a.Warmup = append(a.Warmup, st)
		stop()
		if err := os.RemoveAll(filepath.Join(gradleHome, "caches", "build-cache-1")); err != nil {
			t.Fatal(err)
		}
	case "go":
		st, _ := r.run("warmup-go-list", warm, sessGoList(t))
		a.Warmup = append(a.Warmup, st)
		sessRemoveGoCache(t, vars)
	}
	return r, build, test, stop
}

func sessMavenVersion(mvn string) string {
	b, _ := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(mvn)), "lib", "maven-core.version"))
	if v := strings.TrimSpace(string(b)); v != "" {
		return v
	}
	if m := regexp.MustCompile(`apache-maven-([0-9.]+)`).FindStringSubmatch(mvn); m != nil {
		return m[1]
	}
	return "(version unread)"
}

// sessWaitIdle waits up to two minutes for the one-minute load to fall below the idle load;
// the load it started at and how long it waited.
func sessWaitIdle() (float64, float64) {
	idle := 1.5
	if v, err := strconv.ParseFloat(os.Getenv("JK_E2E_SESSION_IDLE_LOAD"), 64); err == nil {
		idle = v
	}
	t0 := time.Now()
	for load1() >= idle && time.Since(t0) < 2*time.Minute {
		time.Sleep(5 * time.Second)
	}
	return load1(), time.Since(t0).Seconds()
}

// sessAtRest is the resident memory of the marked processes, and its holders by name.
func sessAtRest(markers []string) (int64, string) {
	var sum int64
	names := map[string][2]int64{}
	for _, pid := range markedPIDs(markers) {
		rss := pidRSS(pid)
		sum += rss
		n := names[procName(pid)]
		names[procName(pid)] = [2]int64{n[0] + rss, n[1] + 1}
	}
	var parts []string
	for n, v := range names {
		parts = append(parts, fmt.Sprintf("%s %d MiB ×%d", n, v[0]>>20, v[1]))
	}
	sort.Strings(parts)
	return sum >> 20, strings.Join(parts, ", ")
}

// sessSampler samples a step's marked processes every 250 ms: the peak of their summed resident
// sets, and each process's CPU (its own and its reaped children's) at the start and last seen.
type sessSampler struct {
	stopc  chan struct{}
	done   chan struct{}
	peak   int64
	atPeak string
	start  map[int]time.Duration
	last   map[int]time.Duration
}

func startSessSampler(markers []string, trace string) *sessSampler {
	s := &sessSampler{stopc: make(chan struct{}), done: make(chan struct{}), start: map[int]time.Duration{}, last: map[int]time.Duration{}}
	for _, pid := range markedPIDs(markers) {
		s.start[pid] = pidCPUAll(pid)
	}
	go func() {
		defer close(s.done)
		var tw *bufio.Writer
		if trace != "" {
			if f, err := os.Create(trace); err == nil {
				defer f.Close()
				tw = bufio.NewWriter(f)
				defer tw.Flush()
			}
		}
		seen := map[int]bool{}
		t0 := time.Now()
		tk := time.NewTicker(250 * time.Millisecond)
		defer tk.Stop()
		var byName map[string][2]int64
		for {
			var sum int64
			names := map[string][2]int64{}
			ms := time.Since(t0).Milliseconds()
			for _, pid := range markedPIDs(markers) {
				rss := pidRSS(pid)
				sum += rss
				n := names[procName(pid)]
				names[procName(pid)] = [2]int64{n[0] + rss, n[1] + 1}
				c := pidCPUAll(pid)
				if c > 0 {
					s.last[pid] = c
				}
				if tw != nil {
					// JK_E2E_SCOREBOARD_TRACE=1: the scoreboard's trace format (sampleMarked).
					if !seen[pid] {
						seen[pid] = true
						fmt.Fprintf(tw, "# %d %d %s\n", ms, pid, procCmdline(pid))
					}
					fmt.Fprintf(tw, "%d %d %d %d %s %d\n", ms, pid, procPPID(pid), rss>>10, procName(pid), c.Milliseconds())
				}
			}
			if sum > s.peak {
				s.peak, byName = sum, names
			}
			select {
			case <-s.stopc:
				s.atPeak = peakBreakdown(byName)
				return
			case <-tk.C:
			}
		}
	}()
	return s
}

// stop ends the sampling: the peak, its holders, and the CPU the marked processes alive at the
// end spent since the start (new ones: all of it) plus what those alive only at the start spent
// until last seen. A process that ended during the step is counted by whoever reaped it: the
// command (its rusage), or a daemon (its children's times).
func (s *sessSampler) stop(markers []string) (int64, string, time.Duration) {
	close(s.stopc)
	<-s.done
	end := map[int]time.Duration{}
	for _, pid := range markedPIDs(markers) {
		end[pid] = pidCPUAll(pid)
	}
	var cpu time.Duration
	for pid, c := range end {
		if c0, ok := s.start[pid]; ok && c >= c0 {
			cpu += c - c0
		} else if !ok {
			cpu += c
		}
	}
	for pid, c0 := range s.start {
		if _, alive := end[pid]; !alive && s.last[pid] > c0 {
			cpu += s.last[pid] - c0
		}
	}
	return s.peak, s.atPeak, cpu
}

var (
	mavenCompiling = regexp.MustCompile(`(?m)Compiling (\d+) source files?`)
	mavenNothing   = regexp.MustCompile(`(?m)Nothing to compile`)
	gradleTasks    = regexp.MustCompile(`(?m)^(\d+) actionable tasks?: (.*)$`)
	gradleTask     = regexp.MustCompile(`(?m)^> Task (:\S+)( [A-Z-]+)?\s*$`)
)

// sessRead fills a step's counts, work and error from its log.
func sessRead(st *sessStep, log, arm string, p realProject, dir string, test bool) {
	switch arm {
	case "jk":
		st.Work, st.Network = sessJKWork(log)
		if test {
			st.Passed, st.Failed, st.Skipped, _ = jkCasesFile(log)
		}
		if !st.OK {
			st.Error = firstErrorFile(log, result{})
		}
		return
	}
	b, _ := os.ReadFile(log)
	text := string(b)
	switch arm {
	case "maven":
		files, compiles := 0, 0
		for _, m := range mavenCompiling.FindAllStringSubmatch(text, -1) {
			n, _ := strconv.Atoi(m[1])
			files += n
			compiles++
		}
		st.Work = fmt.Sprintf("compiled %d files in %d compiles, %d with nothing to compile", files, compiles, len(mavenNothing.FindAllString(text, -1)))
		if test {
			st.Passed, st.Failed, st.Skipped = mavenCounts(text)
		}
	case "gradle":
		var ran []string
		for _, m := range gradleTask.FindAllStringSubmatch(text, -1) {
			if m[2] == "" && (strings.Contains(m[1], "compile") || strings.HasSuffix(m[1], ":test")) {
				ran = append(ran, m[1])
			}
		}
		w := "no task summary"
		if m := gradleTasks.FindAllStringSubmatch(text, -1); len(m) > 0 {
			w = m[len(m)-1][1] + " tasks: " + m[len(m)-1][2]
		}
		if len(ran) > 0 {
			w += "; ran " + strings.Join(ran, " ")
		}
		st.Work = w
		if test {
			st.Passed, st.Failed, st.Skipped = junitReports(dir, "test-results")
		}
	case "go":
		if test {
			st.Passed, st.Failed, st.Skipped = goTestCounts(text)
			ran, cached := goTestPackages(text)
			st.Work = fmt.Sprintf("%d packages tested, %d answered from go's cache", ran, cached)
		}
	}
	if !st.OK {
		st.Error = lastErrorLine(text)
	}
}

// goTestPackages counts go test -json's packages that passed or failed, and those of them go
// answered from its cache.
func goTestPackages(out string) (ran, cached int) {
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct{ Action, Test, Output string }
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Test != "" {
			continue
		}
		switch ev.Action {
		case "pass", "fail":
			ran++
		case "output":
			if strings.Contains(ev.Output, "(cached)") {
				cached++
			}
		}
	}
	return
}

// sessJKWork is what a jk -O jsonl run did: its steps that ran (by kind), were cached or skipped,
// and its registry traffic; read line by line.
func sessJKWork(log string) (string, []protocol.HostTraffic) {
	f, err := os.Open(log)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	ran, kinds := 0, map[string]int{}
	cached, restored, skipped, failed := 0, 0, 0, 0
	var net []protocol.HostTraffic
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case strings.Contains(string(line), `"type":"step-finished"`):
			var ev protocol.StepFinished
			if json.Unmarshal(line, &ev) != nil {
				continue
			}
			switch ev.Status {
			case "succeeded", "failed":
				ran++
				if ev.Status == "failed" {
					failed++
				}
				k := ev.Step
				if i := strings.Index(k, ":"); i >= 0 {
					k = k[i+1:]
				}
				kinds[k]++
			case "cached":
				cached++
				if ev.Restored {
					restored++
				}
			case "skipped":
				skipped++
			}
		case strings.Contains(string(line), `"type":"job-finished"`):
			net = append(net, jobNetwork(string(line))...)
		}
	}
	var ks []string
	for k, n := range kinds {
		ks = append(ks, fmt.Sprintf("%s %d", k, n))
	}
	sort.Strings(ks)
	w := fmt.Sprintf("ran %d", ran)
	if len(ks) > 0 {
		w += " (" + strings.Join(ks, ", ") + ")"
	}
	w += fmt.Sprintf(", cached %d (%d restored), skipped %d", cached, restored, skipped)
	if failed > 0 {
		w += fmt.Sprintf(", failed %d", failed)
	}
	return w, net
}

// sessJudge names an outcome that is not the step's.
func sessJudge(st *sessStep, arm, step string) {
	compiled := func() bool {
		switch arm {
		case "jk":
			// The Java pack's compile steps, the Go pack's build (a go build of the module).
			return strings.Contains(st.Work, "compile") || strings.Contains(st.Work, "(build ")
		case "maven":
			return !strings.HasPrefix(st.Work, "compiled 0 ")
		case "gradle":
			return strings.Contains(st.Work, "; ran ") && strings.Contains(st.Work, "compile")
		}
		return true // go says nothing of its compiles
	}
	switch step {
	case "cold-build":
		if arm == "jk" && !strings.Contains(st.Work, "cached 0 ") {
			st.Suspect = "a cold build answered steps from the cache"
		}
		if arm == "gradle" && strings.Contains(st.Work, "from cache") {
			st.Suspect = "a cold build answered tasks from the build cache"
		}
		if !compiled() {
			st.Suspect = joinNote(st.Suspect, "a cold build compiled nothing")
		}
	case "body-edit-build", "signature-edit-build":
		if !compiled() {
			st.Suspect = "the edit compiled nothing"
		}
	}
	if st.OK && sbWaiting(st.Network) != "" {
		st.Note = joinNote(st.Note, sbWaiting(st.Network))
	}
}

// sessArmLine is an arm's one-line summary for the log.
func sessArmLine(a *sessArm) string {
	if len(a.Steps) == 0 {
		return "not run: " + strings.Join(a.Notes, "; ")
	}
	var parts []string
	for _, s := range a.Steps {
		mark := ""
		if !s.OK {
			mark = "†"
		}
		parts = append(parts, fmt.Sprintf("%s %.1fs%s", s.Name, s.WallS, mark))
	}
	return fmt.Sprintf("total %.1f s wall, %.1f s CPU, peak %d MiB, at rest %d MiB (%s); %s",
		a.TotalWall, a.TotalCPU, a.PeakMiB, a.AtRestMiB, a.AtRest, strings.Join(parts, ", "))
}

// TestSessionSeriesTable prints docs/scoreboard.md's "Session series" tables from the results a
// TestSessionSeries run left in JK_E2E_SESSION (no build, no network): the session totals per
// project (losses first), then every step of every project; also to <work>/session/tables.md.
func TestSessionSeriesTable(t *testing.T) {
	work := os.Getenv("JK_E2E_SESSION")
	if work == "" {
		t.Skip("JK_E2E_SESSION=<work dir> prints the session series' tables from its results")
	}
	var rs []*sessResult
	for _, p := range realProjects {
		b, err := os.ReadFile(filepath.Join(work, "session", "results", p.name+".json"))
		if err != nil {
			continue
		}
		var r sessResult
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		rs = append(rs, &r)
	}
	tables := sessTables(rs)
	// Also beside the results, as Markdown: what the docs' tables are pasted from.
	if err := os.WriteFile(filepath.Join(work, "session", "tables.md"), []byte(tables), 0o644); err != nil {
		t.Error(err)
	}
	t.Log("\n" + tables)
}

const (
	sessBuildStep    = "cold-build"
	sessTestStep     = "test"
	sessCombinedStep = "cold-build + test"
	sessMavenMark    = " ‡"
)

// sessCombinedCell is the derived row for one arm, from the recorded results of its cold-build
// and test steps: wall and CPU summed, peak the larger of the two (the steps run one after the
// other), † when either step failed. "—" when either step is missing. Nothing is measured again.
func sessCombinedCell(a *sessArm) string {
	var build, test *sessStep
	if a != nil {
		for _, st := range a.Steps {
			switch st.Name {
			case sessBuildStep:
				build = st
			case sessTestStep:
				test = st
			}
		}
	}
	if build == nil || test == nil {
		return "—"
	}
	c := fmt.Sprintf("%.2f / %.1f / %d", build.WallS+test.WallS, build.CPUS+test.CPUS, max(build.PeakMiB, test.PeakMiB))
	if !build.OK || !test.OK {
		c += "†"
	}
	return c
}

// sessRatio is the reference's total over jk's (above 1: jk is faster), 0 when either is missing.
func sessRatio(r *sessResult) float64 {
	j, o := r.Arms["jk"], r.Arms[r.Tool]
	if j == nil || o == nil || j.TotalWall == 0 {
		return 0
	}
	return o.TotalWall / j.TotalWall
}

func sessTables(rs []*sessResult) string {
	var b strings.Builder
	sorted := slices.Clone(rs)
	sort.SliceStable(sorted, func(i, k int) bool { return sessRatio(sorted[i]) < sessRatio(sorted[k]) })
	total := func(a *sessArm) string {
		if a == nil || len(a.Steps) == 0 {
			return "—"
		}
		s := fmt.Sprintf("%.1f s", a.TotalWall)
		if !a.Complete {
			s += "†"
		}
		return s
	}
	cpu := func(a *sessArm) string {
		if a == nil || len(a.Steps) == 0 {
			return "—"
		}
		return fmt.Sprintf("%.0f s", a.TotalCPU)
	}
	gib := func(m int64) string { return fmt.Sprintf("%.2f", float64(m)/1024) }
	b.WriteString("| project | own tool | session wall: jk / own tool | ratio | CPU: jk / own tool | ratio | peak GiB: jk / own tool | at rest MiB: jk / own tool |\n|---|---|---|---|---|---|---|---|\n")
	for _, r := range sorted {
		j, o := r.Arms["jk"], r.Arms[r.Tool]
		ratio, cratio := "—", "—"
		if x := sessRatio(r); x > 0 {
			ratio = fmt.Sprintf("%.2f×", x)
		}
		if j != nil && o != nil && j.TotalCPU > 0 && len(o.Steps) > 0 {
			cratio = fmt.Sprintf("%.2f×", o.TotalCPU/j.TotalCPU)
		}
		peak, rest := "—", "—"
		if j != nil && o != nil {
			peak = gib(j.PeakMiB) + " / " + gib(o.PeakMiB)
			rest = fmt.Sprintf("%d / %d", j.AtRestMiB, o.AtRestMiB)
		}
		fmt.Fprintf(&b, "| %s | %s | %s / %s | %s | %s / %s | %s | %s | %s |\n", r.Project, r.Tool, total(j), total(o), ratio, cpu(j), cpu(o), cratio, peak, rest)
	}
	b.WriteString("\nRatios are the own tool's over jk's (above 1: jk is faster or uses less). † an arm with a failed step: its total is incomplete.\n")
	for _, r := range rs {
		j, o := r.Arms["jk"], r.Arms[r.Tool]
		fmt.Fprintf(&b, "\n**%s** (%s)", r.Project, r.Shape)
		for _, a := range []*sessArm{j, o} {
			if a != nil {
				fmt.Fprintf(&b, "; %s: %s, start load %.2f", a.Arm, strings.Replace(a.Tool, a.Tip, sbShortTip(a.Tip), 1), a.StartLoad)
				if a.Arm != "jk" {
					fmt.Fprintf(&b, " (tip %s)", sbShortTip(a.Tip))
				}
				if len(a.Notes) > 0 {
					fmt.Fprintf(&b, " (%s)", strings.Join(a.Notes, "; "))
				}
				if a.Import != nil {
					fmt.Fprintf(&b, ", import %.1f s", a.Import.WallS)
				}
				if a.AtRest != "" {
					fmt.Fprintf(&b, ", at rest: %s", a.AtRest)
				}
			}
		}
		b.WriteString("\n\n| step | jk: wall / CPU / peak MiB (load) | own tool: wall / CPU / peak MiB (load) | jk: what ran | own tool: what ran |\n|---|---|---|---|---|\n")
		cell := func(a *sessArm, i int) (string, string) {
			if a == nil || i >= len(a.Steps) {
				return "—", "—"
			}
			s := a.Steps[i]
			c := fmt.Sprintf("%.2f / %.1f / %d (%.1f)", s.WallS, s.CPUS, s.PeakMiB, s.Load)
			if !s.OK {
				c += "† " + strings.ReplaceAll(sbShort(s.Error), "|", "\\|")
			}
			if s.Passed+s.Failed+s.Skipped > 0 {
				c += fmt.Sprintf(" %d/%d/%d", s.Passed, s.Failed, s.Skipped)
			}
			w := strings.ReplaceAll(s.Work, "|", "\\|")
			if s.Suspect != "" {
				w += " **" + s.Suspect + "**"
			}
			return c, w
		}
		mavenRef := r.Tool == "maven"
		for i, s := range sessionSteps {
			jc, jw := cell(j, i)
			oc, ow := cell(o, i)
			name := s.name
			if mavenRef && name == sessTestStep {
				name += sessMavenMark
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", name, jc, oc, jw, ow)
			if s.name == sessTestStep {
				fmt.Fprintf(&b, "| %s | %s | %s | derived | derived |\n", sessCombinedStep, sessCombinedCell(j), sessCombinedCell(o))
			}
		}
		if mavenRef {
			fmt.Fprintf(&b, "\n%s the own tool compiled the tests in its build step; compare `%s`.\n", strings.TrimSpace(sessMavenMark), sessCombinedStep)
		}
	}
	return b.String()
}

// TestSessionSeriesData checks the series' data without a build: every scoreboard project has
// its three edits, each a relative file and a real change, and with JK_E2E_SESSION_SRC=<dir of
// clones> (or a work dir's src/ from an earlier run) each applies once, in order, to its clone.
func TestSessionSeriesData(t *testing.T) {
	for _, p := range realProjects {
		e, ok := sessionEditsByProject[p.name]
		if !ok {
			t.Errorf("%s: no session edits", p.name)
			continue
		}
		for _, ed := range []sessionEdit{e.Body, e.Sig, e.Body2} {
			if ed.File == "" || filepath.IsAbs(ed.File) || ed.Old == ed.New {
				t.Errorf("%s: edit %+v is not a change of a project file", p.name, ed)
			}
		}
	}
	if len(sessionEditsByProject) != len(realProjects) {
		t.Errorf("%d projects have session edits, the scoreboard has %d", len(sessionEditsByProject), len(realProjects))
	}
	// The step judge, on made-up output.
	st := &sessStep{Work: "ran 0, cached 12 (0 restored), skipped 0"}
	sessJudge(st, "jk", "cold-build")
	if st.Suspect == "" {
		t.Errorf("a jk cold build that ran nothing is not suspect")
	}
	srcs := os.Getenv("JK_E2E_SESSION_SRC")
	if srcs == "" {
		return
	}
	for _, p := range realProjects {
		dir := filepath.Join(srcs, p.name, p.sub)
		if _, err := os.Stat(dir); err != nil {
			t.Logf("%s: no clone at %s", p.name, dir)
			continue
		}
		if err := sessionCheckEdits(t, dir, sessionEditsByProject[p.name]); err != nil {
			t.Errorf("%s: %v", p.name, err)
		}
	}
}

// TestSessionSeriesCombinedRow checks the derived `cold-build + test` row and the Maven mark on
// made-up step results.
func TestSessionSeriesCombinedRow(t *testing.T) {
	arm := func(name string, build, test sessStep) *sessArm {
		build.Name, test.Name = sessBuildStep, sessTestStep
		build.OK = true
		return &sessArm{Arm: name, Steps: []*sessStep{&build, {Name: "build-again", OK: true}, &test}, TotalWall: 1}
	}
	mk := func(tool string) *sessResult {
		return &sessResult{Project: "p", Tool: tool, Arms: map[string]*sessArm{
			"jk": arm("jk", sessStep{WallS: 8.28, CPUS: 32.9, PeakMiB: 587}, sessStep{WallS: 14.29, CPUS: 63.5, PeakMiB: 1281, OK: true}),
			tool: arm(tool, sessStep{WallS: 31.43, CPUS: 104.1, PeakMiB: 1213}, sessStep{WallS: 8.62, CPUS: 29.2, PeakMiB: 536}),
		}}
	}
	out := sessTables([]*sessResult{mk("maven")})
	for _, want := range []string{
		"| cold-build + test | 22.57 / 96.4 / 1281 | 40.05 / 133.3 / 1213† | derived | derived |",
		"| test ‡ |",
		"‡ the own tool compiled the tests in its build step; compare `cold-build + test`.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("maven tables lack %q:\n%s", want, out)
		}
	}
	if gr := sessTables([]*sessResult{mk("gradle")}); strings.Contains(gr, "‡") || !strings.Contains(gr, "| cold-build + test |") {
		t.Errorf("gradle tables carry the Maven mark or lack the combined row:\n%s", gr)
	}
	if got := sessCombinedCell(&sessArm{Steps: []*sessStep{{Name: sessBuildStep, OK: true}}}); got != "—" {
		t.Errorf("a missing test step gives %q, want —", got)
	}
}

// sbShortTip is a commit's first eight characters (and a "-dirty" mark).
func sbShortTip(tip string) string {
	if len(tip) >= 8 && !strings.HasPrefix(tip, "unknown") {
		return tip[:8] + strings.TrimPrefix(tip, strings.TrimSuffix(tip, "-dirty"))
	}
	return tip
}
