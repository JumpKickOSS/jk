//go:build bench && linux

package e2e

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// TestLazyFactsSpike measures what docs/spikes/lazy-graph-facts.md reports: after a cold
// `jk build -S` of jk's own tree and of guava (facts on, as today), the bytes the Java graph facts
// take in the action cache, the store and the output tree against the class outputs; then what
// making the facts later would cost on that built tree, alternated:
//
//	rebuild  jk build -S --force: every compile again, facts as a by-product (today's way to get them)
//	full     the build's javac tasks replayed as they ran (classes written), with facts
//	analyze  the same tasks as javac parse, processing, attribute and flow only, plugins kept
//	bare     analyze without javac plugins (Error Prone, NullAway): a facts-only pass
//
// The replay's tasks are those the build's javac worker made, recorded by a Java agent
// (testdata/lazyfacts/agent, given to the worker through JK_PACK_JAVAC_JVM_ARGS and
// JK_PACK_HOST_JVM_ARGS during the cold build only) and run again by
// testdata/lazyfacts/replay (FactsReplay) on JK_E2E_LAZYFACTS_THREADS threads (default 12) in a
// JVM of its own, with the worker's graph-fact listener. Each task reads its siblings' classes
// from the built tree, so the tasks have no order.
//
//	JK_E2E_LAZYFACTS=<work dir> JK_E2E_NETWORK=1 JK_E2E_SELFHOST=1 \
//	    go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestLazyFactsSpike$'
//	JK_E2E_LAZYFACTS_PROJECTS=jk,guava   which projects (default both)
//	JK_E2E_LAZYFACTS_MODES=...           the alternation (default bare,full,rebuild,analyze,full,bare,analyze,rebuild)
//
// A measurement, never part of a gate: run it under flock /var/tmp/jkd-heavy.lock (and the
// self-host lock for jk's tree).
func TestLazyFactsSpike(t *testing.T) {
	work := os.Getenv("JK_E2E_LAZYFACTS")
	if work == "" {
		t.Skip("measurement: JK_E2E_LAZYFACTS=<work dir>")
	}
	if runtime.GOOS != "linux" {
		t.Skip("samples /proc (Linux)")
	}
	work, err := filepath.Abs(work)
	if err != nil {
		t.Fatal(err)
	}
	jdk := jdkHome()
	if jdk == "" {
		t.Skip("no JDK 25+")
	}
	alone(t) // one project at a time: its walls and peaks are the figures
	bench := lazyBenchBuild(t, work, jdk)
	projects := strings.Split(cmpOr(os.Getenv("JK_E2E_LAZYFACTS_PROJECTS"), "jk,guava"), ",")
	for _, p := range projects {
		t.Run(p, func(t *testing.T) { lazyFactsProject(t, work, jdk, bench, p) })
	}
}

type lazyBench struct{ agent, replay string }

// lazyBenchBuild compiles the agent and the replay from testdata into work/bench.
func lazyBenchBuild(t *testing.T, work, jdk string) lazyBench {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("testdata", "lazyfacts"))
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(work, "bench")
	_ = os.RemoveAll(out)
	javac := filepath.Join(jdk, "bin", "javac")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + out}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, b)
		}
	}
	javaFiles := func(dir string) []string {
		var fs []string
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err == nil && strings.HasSuffix(p, ".java") {
				fs = append(fs, p)
			}
			return nil
		})
		return fs
	}
	if err := os.MkdirAll(filepath.Join(out, "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	run(javac, append([]string{"-d", filepath.Join(out, "agent")}, javaFiles(filepath.Join(src, "agent"))...)...)
	manifest := filepath.Join(out, "manifest.txt")
	write(t, manifest, "Premain-Class: jkbench.Agent\nBoot-Class-Path: agent.jar\nCan-Retransform-Classes: true\nCan-Redefine-Classes: true\n")
	agent := filepath.Join(out, "agent.jar")
	run(filepath.Join(jdk, "bin", "jar"), "cfm", agent, manifest, "-C", filepath.Join(out, "agent"), ".")
	lib := filepath.Join(javaPacks(t), "java", "lib")
	replay := filepath.Join(out, "replay")
	run(javac, append([]string{"-d", replay, "-cp", lib + "/*", "--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED"}, javaFiles(filepath.Join(src, "replay"))...)...)
	return lazyBench{agent: agent, replay: replay}
}

func lazyFactsProject(t *testing.T, work, jdk string, bench lazyBench, name string) {
	pw := filepath.Join(work, name)
	_ = os.RemoveAll(pw)
	if err := os.MkdirAll(pw, 0o755); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(pw, "capture")
	agentVars := []string{
		"JK_PACK_JAVAC_JVM_ARGS=-javaagent:" + bench.agent + "=" + capture,
		"JK_PACK_HOST_JVM_ARGS=-javaagent:" + bench.agent + "=" + capture,
	}
	e, tree, build := lazySetup(t, work, name)
	e.stopDaemon()
	e.vars = append(e.vars, agentVars...)
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, r int, argv []string) string {
		if pid == r {
			return "jkd"
		}
		return javaMain(argv)
	}
	timed := func(label string, args ...string) result {
		t.Helper()
		load := loadAvg()
		s := newRTSampler(root, classify)
		r := e.jk(tree, args...)
		peak, cpu, _, classes := s.done()
		t.Logf("| %s | %s | %.1f s | %.0f s | %d MiB | %s | %s |", name, label, r.wall.Seconds(), cpu.Seconds(), peak>>20, classes, strings.Fields(load)[0])
		return r
	}
	t.Logf("| project | step | wall | tree CPU | tree peak | by class | load |")
	if r := timed("cold build (facts on, capture agent)", build...); r.code != 0 {
		t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
	} else if !strings.Contains(r.stdout, `"ok":true`) && !strings.Contains(r.stdout, `"status":"succeeded"`) {
		t.Logf("cold build output tail: %s", tail(r.stdout, 5))
	}
	e.stopDaemon()
	e.vars = slices.DeleteFunc(e.vars, func(v string) bool { return slices.Contains(agentVars, v) })

	lazySizes(t, e, tree)
	captures := lazyCaptures(t, capture, filepath.Join(pw, "captures.jsonl"))

	modes := strings.Split(cmpOr(os.Getenv("JK_E2E_LAZYFACTS_MODES"), "bare,full,rebuild,analyze,full,bare,analyze,rebuild"), ",")
	threads := cmpOr(os.Getenv("JK_E2E_LAZYFACTS_THREADS"), "12")
	lib := filepath.Join(javaPacks(t), "java", "lib")
	t.Logf("| project | mode | wall | CPU | peak RSS | tasks (failed) | facts | load |")
	for i, m := range modes {
		if m == "rebuild" {
			load := loadAvg()
			s := newRTSampler(root, classify)
			r := e.jk(tree, append(build, "--force")...)
			peak, cpu, _, classes := s.done()
			if r.code != 0 {
				t.Fatalf("rebuild: %s", errorLines(r.stdout+r.stderr))
			}
			t.Logf("| %s | rebuild (jk build -S --force) | %.1f s | %.0f s | %d MiB | %s | | %s |", name, r.wall.Seconds(), cpu.Seconds(), peak>>20, classes, strings.Fields(load)[0])
			e.stopDaemon()
			continue
		}
		scratch := filepath.Join(pw, fmt.Sprintf("replay-%d-%s", i, m))
		load := loadAvg()
		argv := []string{"-Xss8m", "-Xmx6g", "-XX:+UseG1GC", "-XX:+UseCompactObjectHeaders", "-XX:ParallelGCThreads=8", "-XX:ConcGCThreads=2",
			"-XX:CICompilerCount=4", "-Duser.language=en", "-Duser.country=US",
			"--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED", "--add-exports=jdk.compiler/com.sun.tools.javac.code=ALL-UNNAMED",
			"--add-exports=jdk.compiler/com.sun.tools.javac.comp=ALL-UNNAMED", "--add-exports=jdk.compiler/com.sun.tools.javac.file=ALL-UNNAMED",
			"--add-exports=jdk.compiler/com.sun.tools.javac.main=ALL-UNNAMED", "--add-exports=jdk.compiler/com.sun.tools.javac.model=ALL-UNNAMED",
			"--add-exports=jdk.compiler/com.sun.tools.javac.parser=ALL-UNNAMED", "--add-exports=jdk.compiler/com.sun.tools.javac.processing=ALL-UNNAMED",
			"--add-exports=jdk.compiler/com.sun.tools.javac.tree=ALL-UNNAMED", "--add-exports=jdk.compiler/com.sun.tools.javac.util=ALL-UNNAMED",
			"--add-opens=jdk.compiler/com.sun.tools.javac.code=ALL-UNNAMED", "--add-opens=jdk.compiler/com.sun.tools.javac.comp=ALL-UNNAMED",
			"-cp", bench.replay + string(os.PathListSeparator) + lib + "/*",
			"cc.jumpkick.pack.FactsReplay", m, threads, captures, scratch, tree}
		r := e.run(tree, nil, filepath.Join(jdk, "bin", "java"), argv...)
		line := strings.TrimSpace(lastLine(r.stdout))
		if r.code != 0 || !strings.HasPrefix(line, "mode=") {
			t.Fatalf("replay %s: %s", m, r)
		}
		kv := lazyKV(line)
		t.Logf("| %s | %s | %.1f s | %.1f s | %s MiB | %s (%s) | %s MiB | %s |", name, m, ms(kv["wall_ms"]), ms(kv["cpu_ms"]), kv["hwm_mib"], kv["tasks"], kv["failed"],
			strconv.FormatInt(atoi(kv["facts_bytes"])>>20, 10), strings.Fields(load)[0])
		if kv["failed"] != "0" {
			t.Logf("replay %s stderr: %s", m, firstLines(r.stderr, 10))
		}
		if m == "bare" || m == "full" {
			lazyCompareFacts(t, tree, filepath.Join(scratch, "facts"), m)
		}
		// The classes a full replay wrote are not needed again.
		_ = os.RemoveAll(filepath.Join(scratch, "classes"))
	}
}

func lazyKV(line string) map[string]string {
	out := map[string]string{}
	for _, f := range strings.Fields(line) {
		if k, v, ok := strings.Cut(f, "="); ok {
			out[k] = v
		}
	}
	return out
}

func atoi(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

func ms(s string) float64 { return float64(atoi(s)) / 1000 }

// lazyCaptures joins the agent's per-process files into one, logging what the tasks hold.
func lazyCaptures(t *testing.T, prefix, out string) string {
	t.Helper()
	files, _ := filepath.Glob(prefix + ".*")
	var all []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(string(b), "\n") {
			if strings.TrimSpace(l) != "" {
				all = append(all, l)
			}
		}
	}
	if len(all) == 0 {
		t.Fatalf("the agent recorded no javac task (%d files at %s.*)", len(files), prefix)
	}
	plugins, processors, sources := 0, 0, 0
	for _, l := range all {
		if strings.Contains(l, `"-Xplugin:`) {
			plugins++
		}
		if strings.Contains(l, `"-processorpath"`) {
			processors++
		}
		if i := strings.Index(l, `"sources":[`); i >= 0 {
			sources += strings.Count(l[i:], ".java\"") + strings.Count(l[i:], ".kt\"")
		}
	}
	t.Logf("recorded javac tasks: %d (%d sources) from %d processes; with a javac plugin (Error Prone): %d; with a processor path: %d",
		len(all), sources, len(files), plugins, processors)
	write(t, out, strings.Join(all, "\n")+"\n")
	return out
}

// lazySizes logs the facts' share of the action cache, the store and the output tree.
func lazySizes(t *testing.T, e *env, tree string) {
	t.Helper()
	type tally struct {
		n     int
		bytes int64
	}
	blobs := map[string]int64{}    // digest -> bytes
	blobCat := map[string]string{} // digest -> category
	records := map[string]int{}
	var largestFacts int64
	keys := filepath.Join(e.home, "cache", "actions", "keys")
	_ = filepath.WalkDir(keys, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		kind := ""
		for sc.Scan() {
			l := sc.Text()
			if k, ok := strings.CutPrefix(l, "KIND "); ok {
				kind = k
			}
			rest, ok := strings.CutPrefix(l, "OUTPUT ")
			if !ok {
				continue
			}
			val, path, _ := strings.Cut(rest, " ")
			dig, size, ok := strings.Cut(val, "/")
			if !ok || len(dig) != 64 {
				continue
			}
			n, _ := strconv.ParseInt(size, 10, 64)
			blobs[dig] = n
			cat := "other:" + kind
			switch {
			case strings.HasSuffix(path, "-graph.jsonl"):
				cat = "graph facts"
				largestFacts = max(largestFacts, n)
			case strings.HasPrefix(path, "classes/") || strings.Contains(path, "/classes/") || strings.HasPrefix(path, "packed/classes"):
				cat = "classes"
			}
			if _, seen := blobCat[dig]; !seen || cat == "graph facts" {
				blobCat[dig] = cat
			}
		}
		records[kind]++
		return nil
	})
	byCat := map[string]*tally{}
	var total int64
	for d, n := range blobs {
		c := blobCat[d]
		if byCat[c] == nil {
			byCat[c] = &tally{}
		}
		byCat[c].n++
		byCat[c].bytes += n
		total += n
	}
	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Slice(cats, func(i, j int) bool { return byCat[cats[i]].bytes > byCat[cats[j]].bytes })
	t.Logf("action records by kind: %v; largest facts blob %.1f MiB", records, float64(largestFacts)/(1<<20))
	t.Logf("| action-output blobs | count | MiB | share |")
	for _, c := range cats {
		t.Logf("| %s | %d | %.1f | %.1f %% |", c, byCat[c].n, float64(byCat[c].bytes)/(1<<20), 100*float64(byCat[c].bytes)/float64(max(total, 1)))
	}
	t.Logf("| all action outputs | %d | %.1f | |", len(blobs), float64(total)/(1<<20))
	store := ""
	for _, v := range e.vars {
		if s, ok := strings.CutPrefix(v, "JK_STORE_DIR="); ok {
			store = s
		}
	}
	for _, d := range []struct{ label, dir string }{{"jk home", e.home}, {"store (JK_STORE_DIR)", store}, {"tree", tree}} {
		if d.dir == "" {
			continue
		}
		app, disk := duDir(d.dir)
		t.Logf("du %s: %.1f MiB apparent, %.1f MiB on disk", d.label, float64(app)/(1<<20), float64(disk)/(1<<20))
	}
	// The output tree: reports, the compiles' kept facts (state), classes.
	out := map[string]*tally{}
	add := func(c string, n int64) {
		if out[c] == nil {
			out[c] = &tally{}
		}
		out[c].n++
		out[c].bytes += n
	}
	for _, dir := range []string{tree, filepath.Join(e.home, "out")} {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			switch {
			case strings.HasSuffix(p, "-graph.jsonl"):
				add("report (*-graph.jsonl)", fi.Size())
			case filepath.Base(p) == "graph-facts.jsonl":
				add("state graph-facts.jsonl", fi.Size())
			case strings.HasSuffix(p, ".refs"):
				add("reference index (*.refs)", fi.Size())
			case strings.HasSuffix(p, ".class"):
				add("class files", fi.Size())
			}
			return nil
		})
	}
	t.Logf("| output tree | files | MiB |")
	for _, c := range []string{"report (*-graph.jsonl)", "state graph-facts.jsonl", "reference index (*.refs)", "class files"} {
		if o := out[c]; o != nil {
			t.Logf("| %s | %d | %.1f |", c, o.n, float64(o.bytes)/(1<<20))
		}
	}
}

// duDir is the apparent and on-disk bytes of the files under dir, each inode once.
func duDir(dir string) (apparent, disk int64) {
	seen := map[uint64]bool{}
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil || !fi.Mode().IsRegular() {
			return nil
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			if seen[st.Ino] {
				return nil
			}
			seen[st.Ino] = true
			disk += st.Blocks * 512
		}
		apparent += fi.Size()
		return nil
	})
	return apparent, disk
}

// lazyCompareFacts compares the facts a replay wrote with the build's reports: fragments (one
// per source and line) the same, missing from the replay, or only in it.
func lazyCompareFacts(t *testing.T, tree, dir, mode string) {
	t.Helper()
	lines := func(root string, want func(string) bool) map[string]bool {
		out := map[string]bool{}
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !want(p) {
				return nil
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			for _, l := range strings.Split(string(b), "\n") {
				if l != "" {
					out[l] = true
				}
			}
			return nil
		})
		return out
	}
	built := lines(tree, func(p string) bool { return strings.HasSuffix(p, "-graph.jsonl") })
	replayed := lines(dir, func(p string) bool { return strings.HasSuffix(p, ".jsonl") })
	same, onlyBuilt, onlyReplay := 0, 0, 0
	for l := range built {
		if replayed[l] {
			same++
		} else {
			onlyBuilt++
		}
	}
	for l := range replayed {
		if !built[l] {
			onlyReplay++
		}
	}
	t.Logf("facts of %s against the build's reports: %d fragments identical, %d only in the reports, %d only in the replay", mode, same, onlyBuilt, onlyReplay)
	if onlyBuilt > 0 {
		n := 0
		for l := range built {
			if !replayed[l] && n < 3 {
				t.Logf("  only in the reports: %.160s", l)
				n++
			}
		}
	}
	if onlyReplay > 0 {
		n := 0
		for l := range replayed {
			if !built[l] && n < 3 {
				t.Logf("  only in the replay: %.160s", l)
				n++
			}
		}
	}
}

// lazySetup is a private home with name's tree (jk's own, or guava cloned under work) ready to
// build: jk's tree locked in this jk's form, guava imported with its dependencies fetched by a
// warm-up build in another copy (whose records are then removed).
func lazySetup(t *testing.T, work, name string) (e *env, tree string, build []string) {
	switch name {
	case "jk":
		src := rtSource(t)
		e = javaEnvWith(t, func(dir string) javatest.Stores {
			s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
			if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
				t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
			}
			return s
		})
		tree = filepath.Join(t.TempDir(), "jk")
		copySource(t, src, tree)
		jkdForm(t, tree)
		lockTree(t, e, tree)
		build = []string{"-O", "jsonl", "build", "-S"}
	case "guava":
		if os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skip("guava is cloned and its dependencies fetched: JK_E2E_NETWORK=1")
		}
		var p realProject
		for _, rp := range realProjects {
			if rp.name == "guava" {
				p = rp
			}
		}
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
		e.timeout = p.limit
		src := sbClone(t, work, p)
		tree = sbCopy(t, src, t.TempDir())
		if r := e.jk(tree, "import"); r.code != 0 {
			t.Fatalf("jk import: %s", r)
		}
		build = append([]string{"-O", "jsonl", "build", "-S"}, p.jkBuild...)
		// The dependencies first, so the cold build downloads nothing (as the session series'
		// warm-up leaves them): a build in another copy, then its records removed.
		warm := sbCopy(t, src, t.TempDir())
		if r := e.jk(warm, "import"); r.code != 0 {
			t.Fatalf("jk import (warm-up): %s", r)
		}
		if r := e.jk(warm, build...); r.code != 0 {
			t.Fatalf("warm-up build: %s", errorLines(r.stdout+r.stderr))
		}
		e.stopDaemon()
		if err := os.RemoveAll(filepath.Join(e.home, "cache", "actions")); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(warm)
	default:
		t.Fatalf("unknown project %s", name)
	}
	return e, tree, build
}

// TestLazyFactsRetention measures what a project built once leaves in a private home, and what
// the cache's retention takes of it (docs/spikes/lazy-graph-facts.md, "Retention"): per project
// two arms, "build" (a cold `jk build -S`, nothing asked) and "asked" (the same, then one graph
// question). Each arm logs the home's parts after the build, then after a forced retention pass
// (`jk cache clean`) with every file under <home>/cache and the graph state made 13 hours old
// (past the heavy window), then 2 hours later still on the graph's own blobs only, then 31 days
// old (past every window).
//
//	JK_E2E_LAZYFACTS=<work dir> JK_E2E_NETWORK=1 JK_E2E_SELFHOST=1 \
//	    go test -tags bench ./e2e -count=1 -timeout 0 -v -run 'TestLazyFactsRetention$'
func TestLazyFactsRetention(t *testing.T) {
	work := os.Getenv("JK_E2E_LAZYFACTS")
	if work == "" {
		t.Skip("measurement: JK_E2E_LAZYFACTS=<work dir>")
	}
	if runtime.GOOS != "linux" {
		t.Skip("reads inodes (Linux)")
	}
	work, err := filepath.Abs(work)
	if err != nil {
		t.Fatal(err)
	}
	alone(t) // one arm at a time: its peaks are the figures
	questions := map[string][]string{"jk": {"code", "usages", "Hashing.sha256Hex"}, "guava": {"code", "usages", "ImmutableList.of"}}
	for _, p := range strings.Split(cmpOr(os.Getenv("JK_E2E_LAZYFACTS_PROJECTS"), "jk,guava"), ",") {
		for _, arm := range []string{"build", "asked"} {
			t.Run(p+"/"+arm, func(t *testing.T) {
				e, tree, build := lazySetup(t, work, p)
				e.stopDaemon()
				if r := e.jk(tree, build...); r.code != 0 {
					t.Fatalf("cold build: %s", errorLines(r.stdout+r.stderr))
				}
				if arm == "asked" {
					if r := e.jk(tree, questions[p]...); r.code != 0 {
						t.Fatalf("question: %s", r)
					}
					time.Sleep(15 * time.Second) // the exact tier and the snapshot land
				}
				t.Logf("| project | arm | moment | records (compile) | action blobs MiB (facts MiB, largest facts MiB) | CAS MiB | graph state MiB (fragments marked, present) | output tree MiB (reports, state facts, classes) | home/out MiB |")
				row := func(moment string) { lazyRetentionRow(t, e, tree, p, arm, moment) }
				row("after the build")
				age := func(d time.Duration, dirs ...string) {
					then := time.Now().Add(-d)
					for _, dir := range dirs {
						_ = filepath.WalkDir(dir, func(path string, de fs.DirEntry, err error) error {
							if err == nil {
								_ = os.Chtimes(path, then, then)
							}
							return nil
						})
					}
				}
				clean := func() {
					if r := e.jk(filepath.Dir(tree), "cache", "clean"); r.code != 0 {
						t.Fatalf("jk cache clean: %s", r)
					} else {
						t.Logf("jk cache clean: %s", strings.TrimSpace(firstLines(r.stdout, 6)))
					}
				}
				e.stopDaemon() // nothing reads or touches the cache while it is aged
				age(13*time.Hour, filepath.Join(e.home, "cache"), filepath.Join(e.home, "graph"))
				clean()
				row("13 h unused, retention")
				e.stopDaemon()
				age(31*24*time.Hour, filepath.Join(e.home, "cache"), filepath.Join(e.home, "graph"))
				clean()
				row("31 days unused, retention")
				e.stopDaemon()
				if err := os.RemoveAll(tree); err != nil {
					t.Fatal(err)
				}
				age(31*24*time.Hour, filepath.Join(e.home, "cache"), filepath.Join(e.home, "graph"))
				clean()
				row("root deleted, retention")
			})
		}
	}
}

// lazyRetentionRow logs one row of TestLazyFactsRetention's table.
func lazyRetentionRow(t *testing.T, e *env, tree, project, arm, moment string) {
	t.Helper()
	mib := func(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }
	records, compiles := 0, 0
	var blobs, facts, largest int64
	seen := map[string]bool{}
	_ = filepath.WalkDir(filepath.Join(e.home, "cache", "actions", "keys"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		records++
		if strings.Contains(string(b), "\nKIND java:compile") {
			compiles++
		}
		for _, l := range strings.Split(string(b), "\n") {
			rest, ok := strings.CutPrefix(l, "OUTPUT ")
			if !ok {
				continue
			}
			val, path, _ := strings.Cut(rest, " ")
			dig, size, ok := strings.Cut(val, "/")
			if !ok || seen[dig] {
				continue
			}
			seen[dig] = true
			n, _ := strconv.ParseInt(size, 10, 64)
			blobs += n
			if strings.HasSuffix(path, "-graph.jsonl") {
				facts += n
				largest = max(largest, n)
			}
		}
		return nil
	})
	_, cas := duDir(filepath.Join(e.home, "cache", "cas"))
	_, graphState := duDir(filepath.Join(e.home, "graph"))
	marked, present := 0, 0
	_ = filepath.WalkDir(filepath.Join(e.home, "graph", "owned"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		marked++
		h := filepath.Base(filepath.Dir(p)) + d.Name()
		if lazyCASHas(filepath.Join(e.home, "cache", "cas"), h) {
			present++
		}
		return nil
	})
	var reports, state, classes, treeAll int64
	if _, err := os.Stat(tree); err == nil {
		_, treeAll = duDir(filepath.Join(tree, "target"))
		_ = filepath.WalkDir(filepath.Join(tree, "target"), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			switch {
			case strings.HasSuffix(p, "-graph.jsonl"):
				reports += fi.Size()
			case d.Name() == "graph-facts.jsonl":
				state += fi.Size()
			case strings.HasSuffix(p, ".class"):
				classes += fi.Size()
			}
			return nil
		})
	}
	_, out := duDir(filepath.Join(e.home, "out"))
	t.Logf("| %s | %s | %s | %d (%d) | %s (%s, %s) | %s | %s (%d, %d) | %s (%s, %s, %s) | %s |", project, arm, moment, records, compiles,
		mib(blobs), mib(facts), mib(largest), mib(cas), mib(graphState), marked, present, mib(treeAll), mib(reports), mib(state), mib(classes), mib(out))
}

// lazyCASHas reports whether the CAS under dir holds the blob h (a digest as the graph service
// marks it).
func lazyCASHas(dir, h string) bool {
	st, err := cas.Open(dir)
	if err != nil {
		return false
	}
	d, err := cas.ParseDigest(h)
	return err == nil && st.Has(d)
}
