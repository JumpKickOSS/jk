//go:build bench && linux

package e2e

// The JVM tree, the Java-only jk against jkd (e2e/BENCH.md "The JVM tree, old against new"): the
// same cases on both systems, every process of the home's tree sampled five times a second by
// e2e/jvmtree (role, launch line, lifetime, RSS, the Java heap from the JVM's own counters), one
// sample file per step and a report beside it.
//
//	JK_E2E_JVMTREE=jkd JK_JVMTREE_CASE=self JK_JVMTREE_OUT=<dir> go test -tags bench ./e2e -run 'TestJVMTree$' -v -timeout 90m
//	JK_E2E_JVMTREE=old JK_JVMTREE_OLD=<build-home.sh dir> JK_JVMTREE_CASE=self JK_JVMTREE_OUT=<dir> ...
//
// JK_JVMTREE_JDKS=<home>[:<home>...] gives jkd's private user home those JDKs in ~/.jdks, as the
// old jk's home has them (commons-lang's java = 17 binds a 17 then, not PATH's 25).
//
// Cases: self (jk's own Java tree: a cold build, the 5 minutes after it, a test of three
// members, the minute after), two (jk's own tree copied twice, two workspaces of one home at once:
// both cold builds started together, the minute after, both tests of three members together, the
// minute after; one daemon, or one engine, serves both) and cl (JK_JVMTREE_CL: a commons-lang tree whose manifests the
// Java-only jk's import wrote: a cold build, the minute after, the full test, the minute after,
// then the full test again on a cold daemon). The old jk is the released one build-home.sh pins
// (packs/java/jvm/.jk/ci), in its own private home; its store is primed by an unmeasured `jk
// sync`. The jkd side is the scoreboard's gate: a figure over the Java-only jk's recorded one
// (e2e/perf-budgets.toml, the jvmtree.* budgets' reference, with their tolerance) fails the test.
// The whole test runs under /var/tmp/jkd-selfhost.lock (rtLock).

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	toml "github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/packs/java/javatest"
)

// jvmTreeMembers are the members the self case tests: three mid-sized suites that pass on both.
var jvmTreeMembers = []string{"shared/wire", "server/guard", "plugins/java-compiler"}

// jtSystem is one system under test: how to run jk, the environment entry that marks its tree,
// how to stop its daemon.
type jtSystem struct {
	name   string
	home   string
	jk     string
	vars   []string
	marker string
	stop   func()
	// argv for a step, from the common form: build [-m ...], test [-m ...], each system's spelling.
	argv func(step string, members []string) []string
	// prepare makes a second copy of the source at tree, ready as the first (case two).
	prepare func(tree string)
}

func TestJVMTree(t *testing.T) {
	which := os.Getenv("JK_E2E_JVMTREE")
	if which != "jkd" && which != "old" {
		t.Skip("measurement: set JK_E2E_JVMTREE=jkd or old")
	}
	out := os.Getenv("JK_JVMTREE_OUT")
	if out == "" {
		t.Fatal("set JK_JVMTREE_OUT to the directory the sample files go to")
	}
	cs := os.Getenv("JK_JVMTREE_CASE")
	if cs == "" {
		cs = "self"
	}
	dir := filepath.Join(out, which+"-"+cs)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampler := filepath.Join(t.TempDir(), "jvmtree")
	if b, err := exec.Command("go", "build", "-o", sampler, "./jvmtree").CombinedOutput(); err != nil {
		t.Fatalf("building the sampler: %v\n%s", err, b)
	}

	var src string
	switch cs {
	case "self", "two":
		src = selfHostTree(t, "1")
	case "cl":
		src = os.Getenv("JK_JVMTREE_CL")
		if src == "" {
			t.Skip("set JK_JVMTREE_CL to a commons-lang tree with the Java-only jk's manifests")
		}
	default:
		t.Fatalf("JK_JVMTREE_CASE %q: self, two or cl", cs)
	}
	var sys *jtSystem
	tree := filepath.Join(shortTempDir(t), "tree")
	if which == "jkd" {
		sys = jvmTreeJkd(t, src, tree, cs)
	} else {
		sys = jvmTreeOld(t, src, tree)
	}
	defer sys.stop()
	tree2 := ""
	if cs == "two" {
		tree2 = tree + "2"
		sys.prepare(tree2)
	}

	unlock := rtLock(t)
	defer unlock()
	t.Logf("load before: %s", loadAvg())

	var figures []string
	step := func(name string, args []string) jtSummary {
		t.Helper()
		file := filepath.Join(dir, name+".jsonl")
		c := exec.Command(sampler, append([]string{"sample", "-match", sys.marker, "-out", file, "--", sys.jk}, args...)...)
		c.Dir, c.Env = tree, sys.vars
		var o bytes.Buffer
		c.Stdout, c.Stderr = &o, &o
		t0 := time.Now()
		err := c.Run()
		wall := time.Since(t0)
		_ = os.WriteFile(filepath.Join(dir, name+".out"), o.Bytes(), 0o644)
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		s := jtReport(t, sampler, file, 0)
		figures = append(figures, fmt.Sprintf("%s: exit %d, wall %.1f s, tree peak %d MiB, JVMs' peak %d MiB (at most %d JVMs), load %s",
			name, code, wall.Seconds(), s.TreePeakMiB, s.JVMPeakMiB, s.MostJVMs, s.Load))
		t.Log(figures[len(figures)-1])
		if code != 0 && !(strings.HasPrefix(name, "test") && code == 4 || strings.HasPrefix(name, "test") && which == "old" && code == 1) {
			t.Fatalf("%s failed (exit %d):\n%s", name, code, tail(o.String(), 40))
		}
		s.WallS = wall.Seconds()
		return s
	}
	// step2 runs args in tree and in tree2 at once (case two), the whole home sampled as one tree;
	// its wall is the later of the two to end.
	step2 := func(name string, args []string) jtSummary {
		t.Helper()
		file := filepath.Join(dir, name+".jsonl")
		quote := func(a []string) string {
			q := make([]string, len(a))
			for i, x := range a {
				q[i] = "'" + strings.ReplaceAll(x, "'", `'\''`) + "'"
			}
			return strings.Join(q, " ")
		}
		outA, outB, codes := filepath.Join(dir, name+".a.out"), filepath.Join(dir, name+".b.out"), filepath.Join(dir, name+".codes")
		script := fmt.Sprintf("cd %s && %s %s >%s 2>&1 & a=$!\ncd %s && %s %s >%s 2>&1 & b=$!\nwait $a; ra=$?; wait $b; rb=$?\necho $ra $rb >%s\n",
			quote([]string{tree}), quote([]string{sys.jk}), quote(args), quote([]string{outA}),
			quote([]string{tree2}), quote([]string{sys.jk}), quote(args), quote([]string{outB}), quote([]string{codes}))
		c := exec.Command(sampler, "sample", "-match", sys.marker, "-out", file, "--", "/bin/sh", "-c", script)
		c.Dir, c.Env = tree, sys.vars
		t0 := time.Now()
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
		wall := time.Since(t0)
		b, _ := os.ReadFile(codes)
		var ca, cb int
		_, _ = fmt.Sscan(string(b), &ca, &cb)
		s := jtReport(t, sampler, file, 0)
		figures = append(figures, fmt.Sprintf("%s: exit %d and %d, wall %.1f s, tree peak %d MiB, JVMs' peak %d MiB (at most %d JVMs), load %s",
			name, ca, cb, wall.Seconds(), s.TreePeakMiB, s.JVMPeakMiB, s.MostJVMs, s.Load))
		t.Log(figures[len(figures)-1])
		for i, code := range []int{ca, cb} {
			if code != 0 && !(strings.HasPrefix(name, "test") && (code == 4 || which == "old" && code == 1)) {
				o, _ := os.ReadFile([]string{outA, outB}[i])
				t.Fatalf("%s failed in tree %d (exit %d):\n%s", name, i+1, code, tail(string(o), 40))
			}
		}
		s.WallS = wall.Seconds()
		return s
	}
	idle := func(name string, d time.Duration, at ...time.Duration) []jtSummary {
		t.Helper()
		file := filepath.Join(dir, name+".jsonl")
		c := exec.Command(sampler, "sample", "-match", sys.marker, "-hz", "1", "-for", d.String(), "-out", file)
		c.Env = sys.vars
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, b)
		}
		var out []jtSummary
		for _, a := range at {
			s := jtReport(t, sampler, file, a)
			figures = append(figures, fmt.Sprintf("%s, %v after: tree %d MiB, JVMs %d MiB, load %s", name, a, s.TreeAtMiB, s.JVMAtMiB, s.Load))
			t.Log(figures[len(figures)-1])
			out = append(out, s)
		}
		return out
	}

	prefix := "jvmtree." + cs + "."
	if which == "old" {
		prefix = "jvmtree.old." + cs + "."
	}
	recorded := map[string]float64{}
	m := func(name string, v float64, unit string) {
		metric(t, name, v, unit)
		recorded[name] = v
	}
	rec := func(name string, s jtSummary) {
		m(prefix+name+".wall", s.WallS, "s")
		m(prefix+name+".jvm-peak", float64(s.JVMPeakMiB), "MiB")
		m(prefix+name+".tree-peak", float64(s.TreePeakMiB), "MiB")
	}
	recAt := func(name string, s jtSummary) {
		m(prefix+name+".jvms", float64(s.JVMAtMiB), "MiB")
	}
	switch cs {
	case "self":
		rec("cold", step("cold build", sys.argv("build", nil)))
		after := idle("after build", 5*time.Minute+5*time.Second, time.Minute, 5*time.Minute)
		recAt("resident-1m", after[0])
		recAt("resident-5m", after[1])
		rec("test3", step("test three members", sys.argv("test", jvmTreeMembers)))
		after = idle("after test", 65*time.Second, time.Minute)
		recAt("test3-resident-1m", after[0])
	case "two":
		// jk's tree twice, two workspaces at once: one daemon (or engine) serves both.
		rec("cold", step2("cold build, two at once", sys.argv("build", nil)))
		after := idle("after build", 65*time.Second, time.Minute)
		recAt("resident-1m", after[0])
		rec("test3", step2("test three members, two at once", sys.argv("test", jvmTreeMembers)))
		after = idle("after test", 65*time.Second, time.Minute)
		recAt("test3-resident-1m", after[0])
	case "cl":
		rec("cold", step("cold build", sys.argv("build", nil)))
		after := idle("after build", 65*time.Second, time.Minute)
		recAt("resident-1m", after[0])
		rec("test", step("test", sys.argv("test", nil)))
		after = idle("after test", 65*time.Second, time.Minute)
		recAt("test-resident-1m", after[0])
		sys.stop()
		rec("test-cold", step("test on a cold daemon", sys.argv("retest", nil)))
	}
	_ = os.WriteFile(filepath.Join(dir, "figures.txt"), []byte(strings.Join(figures, "\n")+"\n"), 0o644)
	// The test splits the pack recorded (a suite's class walls and the JVM count they give), kept
	// beside the samples: what the next run of the suite will fork.
	for _, root := range []string{tree, sys.home} {
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && (strings.HasSuffix(p, ".class-walls") || strings.HasSuffix(p, ".split")) {
				if b, err := os.ReadFile(p); err == nil {
					rel, _ := filepath.Rel(root, p)
					_ = os.WriteFile(filepath.Join(dir, "walls-"+strings.ReplaceAll(rel, "/", "_")), b, 0o644)
				}
			}
			return nil
		})
	}
	if which == "jkd" {
		jvmTreeGate(t, recorded, filepath.Join(dir, "figures.txt"))
	}
}

// jtSummary is the sampler's report -json line.
type jtSummary struct {
	WallS       float64 `json:"wallS"`
	TreePeakMiB int64   `json:"treePeakMiB"`
	JVMPeakMiB  int64   `json:"jvmPeakMiB"`
	TreeAtMiB   int64   `json:"treeAtMiB"`
	JVMAtMiB    int64   `json:"jvmAtMiB"`
	MostJVMs    int     `json:"mostJVMsAtOnce"`
	Load        string  `json:"load"`
}

// jtReport writes the file's report beside it (.md) and returns its summary as of at (0: the end).
func jtReport(t *testing.T, sampler, file string, at time.Duration) jtSummary {
	t.Helper()
	args := []string{"report"}
	if at > 0 {
		args = append(args, "-at", at.String())
	}
	md, err := exec.Command(sampler, append(args, file)...).Output()
	if err != nil {
		t.Fatalf("report %s: %v", file, err)
	}
	name := strings.TrimSuffix(file, ".jsonl")
	if at > 0 {
		name += "-at-" + at.String()
	}
	_ = os.WriteFile(name+".md", md, 0o644)
	js, err := exec.Command(sampler, append(append(args, "-json"), file)...).Output()
	if err != nil {
		t.Fatalf("report -json %s: %v", file, err)
	}
	var s jtSummary
	if err := json.Unmarshal(js, &s); err != nil {
		t.Fatalf("report -json %s: %v", file, err)
	}
	f := strings.Fields(s.Load)
	if len(f) > 0 {
		s.Load = f[0]
	}
	return s
}

// jvmTreeGate fails the test when a jvmtree metric this run recorded is over the Java-only jk's
// figure (the budget's reference) by more than the budget's tolerance: the JVM tree may not use
// more memory than the Java-only jk's for the same work.
func jvmTreeGate(t *testing.T, recorded map[string]float64, figures string) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(root, "e2e", "perf-budgets.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Budget []struct {
			Metric    string  `toml:"metric"`
			Reference float64 `toml:"reference"`
			Tolerance float64 `toml:"tolerance"`
		} `toml:"budget"`
	}
	if err := toml.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for _, bu := range f.Budget {
		if !strings.HasPrefix(bu.Metric, "jvmtree.") || bu.Tolerance <= 0 || bu.Reference <= 0 {
			continue
		}
		v, ok := recorded[bu.Metric]
		if !ok {
			continue
		}
		if limit := bu.Reference * (1 + bu.Tolerance); v > limit {
			t.Errorf("%s = %.0f, over the Java-only jk's %.0f by more than %.0f%% (%s)", bu.Metric, v, bu.Reference, 100*bu.Tolerance, figures)
		}
	}
}

func jvmTreeJkd(t *testing.T, src, tree, cs string) *jtSystem {
	t.Helper()
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		lock := filepath.Join(src, "jk-lock.toml")
		if _, err := os.Stat(lock); err != nil {
			return javatest.Seed(t, dir, []string{})
		}
		s, missing := javatest.SeedLock(t, dir, lock)
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine; set JK_E2E_NETWORK=1", len(missing))
		}
		return s
	})
	for _, kv := range os.Environ() { // the pack's own switches reach its JVMs
		if strings.HasPrefix(kv, "JK_PACK_") {
			e.vars = append(e.vars, kv)
		}
	}
	e.timeout = time.Hour
	// JK_JVMTREE_JDKS (a path list of JDK homes) are linked into the private user home's ~/.jdks,
	// where jkd's discovery finds them: the JDKs the Java-only jk's home holds (a java = 17
	// tree's tests run on a 17 there), which jkd's home otherwise lacks (it sees PATH's 25 alone).
	for _, h := range filepath.SplitList(os.Getenv("JK_JVMTREE_JDKS")) {
		if h == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Join(e.user, ".jdks"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(h, filepath.Join(e.user, ".jdks", filepath.Base(h))); err != nil {
			t.Fatal(err)
		}
	}
	prepare := func(tree string) {
		copySource(t, src, tree)
		jkdForm(t, tree)
		lockTree(t, e, tree)
		if cs == "self" || cs == "two" {
			rtGitInit(t, tree, e.vars)
		}
	}
	prepare(tree)
	if e.jk(tree, "version").code != 0 {
		t.Fatal("jk version failed")
	}
	stopAndWait(t, e)
	return &jtSystem{
		name: "jkd", home: e.home, jk: filepath.Join(bin, exe("jk")), vars: e.vars, marker: "JK_HOME=" + e.home,
		stop:    func() { stopAndWait(t, e) },
		prepare: func(tree string) { prepare(tree); stopAndWait(t, e) },
		argv: func(step string, members []string) []string {
			switch step {
			case "build": // -r: nothing from the action cache, as on a fresh home
				return []string{"-O", "jsonl", "-r", "build", "-S"}
			case "retest":
				return []string{"-O", "jsonl", "-r", "test", "--continue"}
			}
			a := []string{"-O", "jsonl", "test", "--continue"}
			if len(members) > 0 {
				a = append(a, "-X", "-m", strings.Join(members, ","))
			}
			return a
		},
	}
}

// jvmTreeOld is the Java-only jk in a fresh private home per run, copied from the template
// build-home.sh made (JK_JVMTREE_OLD): its client, engine and store, and the AOT caches an
// installed jk keeps (state/aot, state/engine-aot), but no action cache, test ledger, learned heaps
// or recorded walls, as jkd's home is fresh for every run (a home kept across runs replayed the
// test classes of the run before). Its store is primed by an unmeasured `jk sync`.
func jvmTreeOld(t *testing.T, src, tree string) *jtSystem {
	t.Helper()
	return jvmTreeOldWith(t, src, tree, nil)
}

// jvmTreeOldWith is jvmTreeOld with the commands run (unmeasured) in the copied tree before its
// store is primed: `jk update`, for a tree whose pins the Java-only jk's repository no longer has.
func jvmTreeOldWith(t *testing.T, src, tree string, prep [][]string) *jtSystem {
	t.Helper()
	tmpl := os.Getenv("JK_JVMTREE_OLD")
	if tmpl == "" {
		t.Skip("set JK_JVMTREE_OLD to a directory packs/java/build-home.sh made")
	}
	return jvmTreeOldFrom(t, tmpl, src, tree, prep)
}

// jvmTreeOldFrom is the Java-only jk of the build home tmpl (a directory packs/java/build-home.sh
// made), in a private copy of that home, over a copy of src at tree, its store primed.
func jvmTreeOldFrom(t *testing.T, tmpl, src, tree string, prep [][]string) *jtSystem {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	lines, err := exec.Command(filepath.Join(root, "packs", "java", "build-home.sh"), tmpl).Output()
	if err != nil {
		t.Fatalf("build-home.sh: %v", err)
	}
	base := shortTempDir(t)
	cp := func(from, to string) {
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			t.Fatal(err)
		}
		if b, err := exec.Command("cp", "-a", "--reflink=auto", from, to).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", from, err, b)
		}
	}
	for _, rel := range []string{"jkhome/bin", "jkhome/lib", "jkhome/store", "jkhome/config.toml",
		"jkhome/state/aot", "jkhome/state/engine-aot", "jkhome/state/jk-jdks.toml"} {
		if _, err := os.Stat(filepath.Join(tmpl, rel)); err == nil {
			cp(filepath.Join(tmpl, rel), filepath.Join(base, rel))
		}
	}
	for _, d := range []string{"m2/repository", "user", "tmp"} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	vars := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1"}
	home := ""
	for _, l := range strings.Split(strings.TrimSpace(string(lines)), "\n") {
		// The template's JDKs are read in place; everything else is the fresh copy's.
		if !strings.HasPrefix(l, "JK_JDKS_DIR=") {
			l = strings.ReplaceAll(l, tmpl, base)
		}
		vars = append(vars, l)
		if v, ok := strings.CutPrefix(l, "JK_HOME="); ok {
			home = v
		}
	}
	if err := javatest.Check(vars); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", base).Run() })
	jk := filepath.Join(home, "bin", "jk")
	engineDir := filepath.Join(home, "state", "engine")
	pid := func() int {
		m, _ := filepath.Glob(filepath.Join(engineDir, "*.pid"))
		for _, f := range m {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if env, err := os.ReadFile("/proc/" + strconv.Itoa(p) + "/environ"); err == nil && strings.Contains(string(env), "JK_HOME="+home+"\x00") {
				return p
			}
		}
		return 0
	}
	stop := func() {
		p := pid()
		if p <= 0 {
			return
		}
		c := exec.Command(jk, "engine", "stop", "--now")
		c.Dir, c.Env = tree, vars
		_ = c.Run()
		for i := 0; i < 300 && pid() == p; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if pid() == p {
			_ = syscall.Kill(p, syscall.SIGKILL)
		}
	}
	prepare := func(tree string) {
		copySource(t, src, tree)
		if _, err := os.Stat(filepath.Join(tree, ".git")); err != nil {
			rtGitInit(t, tree, vars)
		}
		for _, args := range prep {
			c := exec.Command(jk, args...)
			c.Dir, c.Env = tree, vars
			if b, err := c.CombinedOutput(); err != nil {
				t.Fatalf("jk %s: %v\n%s", strings.Join(args, " "), err, tail(string(b), 30))
			}
		}
		// Prime the store (unmeasured): the dependencies fetched, nothing built.
		c := exec.Command(jk, "-x", "-u", "sync")
		c.Dir, c.Env = tree, vars
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("jk sync: %v\n%s", err, tail(string(b), 30))
		}
		stop()
	}
	prepare(tree)
	return &jtSystem{
		name: "old", home: home, jk: jk, vars: vars, marker: "JK_HOME=" + home, stop: stop, prepare: prepare,
		argv: func(step string, members []string) []string {
			switch step {
			case "build": // -r: nothing from the action cache (the import built the tree once)
				return []string{"-x", "-u", "-r", "build", "-S"}
			case "retest":
				return []string{"-x", "-u", "-r", "test", "--continue", "-b"}
			}
			a := []string{"-x", "-u", "test", "--continue", "-b"}
			if len(members) > 0 {
				a = append(a, "-X")
			}
			for _, m := range members {
				a = append(a, "-m", m)
			}
			return a
		},
	}
}
