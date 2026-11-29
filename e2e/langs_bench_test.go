//go:build linux

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
)

// The JVM languages beside Java measured against the Java-only jk on one generated member of some
// size: langBenchFiles classes in the language (each calling the one before, so an interface edit
// reaches every later file), Java classes that call them and that they call, and tests in the
// language. Opt-in: JK_E2E_LANGBENCH=jkd or old, JK_E2E_LANGBENCH_LANG=kotlin|scala|groovy (default
// all three, one after another). Each system: a cold build (daemon or engine started by it), a
// no-op, a body edit of one file, an interface edit of the same file, then the tree's resident
// memory a minute after. Walls on a shared machine: the load average is logged beside each.

const langBenchFiles = 150

// langBench writes the member: flat is jk's own manifest format, else jkd's.
func langBench(t *testing.T, dir, lang string, flat bool) (edited string) {
	t.Helper()
	version := map[string]string{"kotlin": "2.4.21", "scala": "3.10.0", "groovy": "6.0.0"}[lang]
	ext := map[string]string{"kotlin": ".kt", "scala": ".scala", "groovy": ".groovy"}[lang]
	if flat {
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf("name = \"bench\"\ngroup = \"com.example\"\nversion = \"0.1.0\"\njava = 25\n%s = %q\n\n[test-dependencies]\njunit-jupiter = \"6.1.3\"\n", lang, version))
	} else {
		writeAll(t, filepath.Join(dir, "jk.toml"), fmt.Sprintf("name = \"bench\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n%s = %q\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n", lang, version))
	}
	pkg := func(i int) string { return fmt.Sprintf("bench.p%d", i/30) }
	for i := 0; i < langBenchFiles; i++ {
		prev := ""
		if i > 0 {
			prev = fmt.Sprintf("%s.C%d", pkg(i-1), i-1)
		}
		var b strings.Builder
		switch lang {
		case "kotlin":
			fmt.Fprintf(&b, "package %s\n\n", pkg(i))
			if prev != "" {
				fmt.Fprintf(&b, "import %s\n", prev)
			}
			fmt.Fprintf(&b, "import bench.j.J%d\n\n", i%10)
			fmt.Fprintf(&b, "data class Item%d(val name: String, val n: Int)\n\n", i)
			fmt.Fprintf(&b, "class C%d {\n", i)
			if prev != "" {
				fmt.Fprintf(&b, "    fun v(x: Int): Int = C%d().v(x) + %d\n", i-1, i)
			} else {
				b.WriteString("    fun v(x: Int): Int = x\n")
			}
			fmt.Fprintf(&b, "    fun items(): List<Item%d> = (1..5).map { Item%d(\"i$it\", it * %d) }\n", i, i, i)
			fmt.Fprintf(&b, "    fun total(): Int = items().filter { it.n %% 2 == 0 }.sumOf { it.n }\n")
			fmt.Fprintf(&b, "    fun label(): String = J%d.tag(\"c%d\")\n", i%10, i)
			b.WriteString("    fun describe(): String = when {\n        total() > 100 -> \"big\"\n        else -> \"small\"\n    }\n}\n")
		case "scala":
			fmt.Fprintf(&b, "package %s\n\n", pkg(i))
			if prev != "" {
				fmt.Fprintf(&b, "import %s\n", prev)
			}
			fmt.Fprintf(&b, "import bench.j.J%d\n\n", i%10)
			fmt.Fprintf(&b, "case class Item%d(name: String, n: Int)\n\n", i)
			fmt.Fprintf(&b, "class C%d:\n", i)
			if prev != "" {
				fmt.Fprintf(&b, "  def v(x: Int): Int = C%d().v(x) + %d\n", i-1, i)
			} else {
				b.WriteString("  def v(x: Int): Int = x\n")
			}
			fmt.Fprintf(&b, "  def items(): List[Item%d] = (1 to 5).toList.map(k => Item%d(s\"i$k\", k * %d))\n", i, i, i)
			b.WriteString("  def total(): Int = items().filter(_.n % 2 == 0).map(_.n).sum\n")
			fmt.Fprintf(&b, "  def label(): String = J%d.tag(\"c%d\")\n", i%10, i)
			b.WriteString("  def describe(): String = if total() > 100 then \"big\" else \"small\"\n")
		case "groovy":
			fmt.Fprintf(&b, "package %s\n\n", pkg(i))
			if prev != "" {
				fmt.Fprintf(&b, "import %s\n", prev)
			}
			fmt.Fprintf(&b, "import bench.j.J%d\nimport groovy.transform.CompileStatic\n\n", i%10)
			fmt.Fprintf(&b, "@CompileStatic\nclass C%d {\n", i)
			if prev != "" {
				fmt.Fprintf(&b, "    int v(int x) { new C%d().v(x) + %d }\n", i-1, i)
			} else {
				b.WriteString("    int v(int x) { x }\n")
			}
			fmt.Fprintf(&b, "    List<Integer> items() { (1..5).collect { int k -> k * %d } }\n", i)
			b.WriteString("    int total() { (int) items().findAll { it % 2 == 0 }.sum(0) }\n")
			fmt.Fprintf(&b, "    String label() { J%d.tag(\"c%d\") }\n", i%10, i)
			b.WriteString("    String describe() { total() > 100 ? 'big' : 'small' }\n}\n")
		}
		path := filepath.Join(dir, "src/main", lang, strings.ReplaceAll(pkg(i), ".", "/"), fmt.Sprintf("C%d%s", i, ext))
		writeAll(t, path, b.String())
		if i == langBenchFiles/2 {
			edited = path
		}
	}
	// Java the language calls, and Java that calls the language.
	for j := 0; j < 10; j++ {
		writeAll(t, filepath.Join(dir, fmt.Sprintf("src/main/java/bench/j/J%d.java", j)),
			fmt.Sprintf("package bench.j;\n\npublic final class J%d {\n    private J%d() {}\n\n    public static String tag(String s) {\n        return \"j%d:\" + s;\n    }\n}\n", j, j, j))
	}
	last := langBenchFiles - 1
	writeAll(t, filepath.Join(dir, "src/main/java/bench/j/Use.java"),
		fmt.Sprintf("package bench.j;\n\npublic final class Use {\n    private Use() {}\n\n    public static int value() {\n        return new %s.C%d().v(1);\n    }\n}\n", pkg(last), last))
	for k := 0; k < 10; k++ {
		i := k * (langBenchFiles / 10)
		var b strings.Builder
		switch lang {
		case "kotlin":
			fmt.Fprintf(&b, "package %s\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass C%dTest {\n    @Test\n    fun labels() {\n        assertEquals(\"j%d:c%d\", C%d().label())\n    }\n}\n", pkg(i), i, i%10, i, i)
		case "scala":
			fmt.Fprintf(&b, "package %s\n\nimport org.junit.jupiter.api.Assertions.assertEquals\nimport org.junit.jupiter.api.Test\n\nclass C%dTest:\n  @Test\n  def labels(): Unit =\n    assertEquals(\"j%d:c%d\", C%d().label())\n", pkg(i), i, i%10, i, i)
		case "groovy":
			fmt.Fprintf(&b, "package %s\n\nimport static org.junit.jupiter.api.Assertions.assertEquals\n\nimport org.junit.jupiter.api.Test\n\nclass C%dTest {\n    @Test\n    void labels() {\n        assertEquals('j%d:c%d', new C%d().label())\n    }\n}\n", pkg(i), i, i%10, i, i)
		}
		writeAll(t, filepath.Join(dir, "src/test", lang, strings.ReplaceAll(pkg(i), ".", "/"), fmt.Sprintf("C%dTest%s", i, ext)), b.String())
	}
	return edited
}

// langBenchEdits are the edits measured after the cold build and the no-op: a body edit and an
// interface edit of the same file (a new public function).
func langBenchEdits(lang, text string) (body, abi string) {
	switch lang {
	case "kotlin":
		return strings.Replace(text, "it.n % 2 == 0", "it.n % 2 == 0 && it.n >= 0", 1),
			strings.Replace(text, "    fun total()", "    fun extra(): Int = 7\n    fun total()", 1)
	case "scala":
		return strings.Replace(text, "_.n % 2 == 0", "i => i.n % 2 == 0 && i.n >= 0", 1),
			strings.Replace(text, "  def total()", "  def extra(): Int = 7\n  def total()", 1)
	default:
		return strings.Replace(text, "it % 2 == 0", "it % 2 == 0 && it >= 0", 1),
			strings.Replace(text, "    int total()", "    int extra() { 7 }\n    int total()", 1)
	}
}

func langBenchLangs() []string {
	if l := os.Getenv("JK_E2E_LANGBENCH_LANG"); l != "" {
		return strings.Split(l, ",")
	}
	return []string{"kotlin", "scala", "groovy"}
}

// langBenchSequence runs the measured steps through run, sampling root's tree.
func langBenchSequence(t *testing.T, system, lang, edited string, root func() int, run func(args ...string) (int, time.Duration, string), args func(string) []string) {
	classify := func(pid, r int, argv []string) string {
		if pid == r {
			return system
		}
		return javaMain(argv)
	}
	orig, err := os.ReadFile(edited)
	if err != nil {
		t.Fatal(err)
	}
	body, abi := langBenchEdits(lang, string(orig))
	if body == string(orig) || abi == string(orig) {
		t.Fatalf("the %s edits do not apply to %s", lang, edited)
	}
	var last time.Time
	for _, step := range []struct {
		name string
		edit string
	}{{"cold build", ""}, {"no-op", ""}, {"body edit", body}, {"interface edit", abi}} {
		if step.edit != "" {
			write(t, edited, step.edit)
		}
		load := loadAvg()
		s := newRTSampler(root, classify)
		c0 := childCPU()
		code, wall, out := run(args(step.name)...)
		peak, cpu, procs, classes := s.done()
		last = time.Now()
		t.Logf("%s %s %s: exit %d, wall %.2f s, CPU %.1f s (tree) + %.1f s (client), peak %d MiB in %d processes, load %s; %s",
			system, lang, step.name, code, wall.Seconds(), cpu.Seconds(), (childCPU() - c0).Seconds(), peak>>20, procs, load, classes)
		if code != 0 {
			t.Fatalf("%s %s %s failed:\n%s", system, lang, step.name, tail(out, 40))
		}
	}
	time.Sleep(time.Until(last.Add(time.Minute)))
	if r := root(); r > 0 {
		procs, _ := rtTree(r, classify)
		var tree int64
		var parts []string
		for _, p := range procs {
			tree += p.rss
			parts = append(parts, fmt.Sprintf("%s %d", p.class, p.rss>>20))
		}
		t.Logf("%s %s resident 1 min after: %d MiB in %d processes (%s MiB)", system, lang, tree>>20, len(procs), strings.Join(parts, ", "))
	}
}

func TestBenchLangsJkd(t *testing.T) {
	if os.Getenv("JK_E2E_LANGBENCH") != "jkd" {
		t.Skip("set JK_E2E_LANGBENCH=jkd")
	}
	for _, lang := range langBenchLangs() {
		t.Run(lang, func(t *testing.T) {
			e := langEnv(t)
			dir := filepath.Join(t.TempDir(), "bench")
			edited := langBench(t, dir, lang, false)
			root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
			run := func(args ...string) (int, time.Duration, string) {
				r := e.jk(dir, args...)
				out := r.stdout + r.stderr
				if r.code != 0 {
					if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
						out += "\njkd log:\n" + tail(string(b), 80)
					}
				}
				return r.code, r.wall, out
			}
			langBenchSequence(t, "jkd", lang, edited, root, run, func(string) []string { return []string{"-O", "jsonl", "build"} })
			stopAndWait(t, e)
		})
	}
}

func TestBenchLangsOldJk(t *testing.T) {
	if os.Getenv("JK_E2E_LANGBENCH") != "old" {
		t.Skip("set JK_E2E_LANGBENCH=old")
	}
	u, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	owner := filepath.Join(u, ".jk")
	if _, err := os.Stat(filepath.Join(owner, "bin", "jk")); err != nil {
		t.Skip("no installed Java jk")
	}
	// A private home as TestRuntimeHostsOldJk makes it: the client and engine copied, the store,
	// Maven repository and JDKs as reflinked copies; nothing the owner's processes read is written.
	base := shortTempDir(t)
	h := filepath.Join(base, "jkhome")
	if err := os.MkdirAll(h, 0o700); err != nil {
		t.Fatal(err)
	}
	cp := func(from, to string) {
		if b, err := exec.Command("cp", "-a", "--reflink=auto", from, to).CombinedOutput(); err != nil {
			t.Fatalf("cp %s: %v\n%s", from, err, b)
		}
	}
	cp(filepath.Join(owner, "bin"), filepath.Join(h, "bin"))
	cp(filepath.Join(owner, "lib"), filepath.Join(h, "lib"))
	cp(filepath.Join(owner, "store"), filepath.Join(h, "store"))
	cp(filepath.Join(u, ".m2"), filepath.Join(base, "m2"))
	if err := os.MkdirAll(filepath.Join(base, "jdks"), 0o755); err != nil {
		t.Fatal(err)
	}
	jdks, _ := filepath.Glob(filepath.Join(u, ".jdks", "temurin-*"))
	for _, j := range jdks {
		if fi, err := os.Lstat(j); err != nil || !fi.IsDir() {
			continue
		}
		cp(j, filepath.Join(base, "jdks", filepath.Base(j)))
	}
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", base).Run() })
	user := filepath.Join(base, "user")
	port := 18944 + os.Getpid()%1000
	vars := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1", "TMPDIR=" + os.TempDir(),
		"JK_HOME=" + h, "JK_STORE_DIR=" + filepath.Join(h, "store"), "JK_M2_LOCAL=" + filepath.Join(base, "m2", "repository"),
		"JK_JDKS_DIR=" + filepath.Join(base, "jdks"), "JK_HTTP_PORT=" + strconv.Itoa(port),
		"JK_SELF_UPDATE=0", "JK_NONINTERACTIVE=1"}
	vars = append(vars, privateUserEnv(t, user)...)
	if err := javatest.Check(vars); err != nil {
		t.Fatal(err)
	}
	for _, kv := range vars {
		if strings.Contains(kv, owner) || strings.Contains(kv, filepath.Join(u, ".m2")) {
			t.Fatalf("would hand the owner's home to the Java jk: %s", kv)
		}
	}
	engineDir := filepath.Join(h, "state", "engine")
	root := func() int {
		m, _ := filepath.Glob(filepath.Join(engineDir, "*.gen*.pid"))
		for _, f := range m {
			b, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
			if cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline"); err == nil && strings.Contains(string(cmd), h) {
				return pid
			}
		}
		return 0
	}
	stopEngine := func() {
		pid := root()
		if pid <= 0 {
			return
		}
		c := exec.Command(filepath.Join(h, "bin", "jk"), "engine", "stop", "--now")
		c.Dir, c.Env = base, vars
		_ = c.Run()
		for i := 0; i < 300 && root() == pid; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if root() == pid {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	t.Cleanup(stopEngine)
	for _, lang := range langBenchLangs() {
		t.Run(lang, func(t *testing.T) {
			stopEngine() // each language from a cold engine, as jkd's from a cold daemon
			dir := filepath.Join(base, "bench-"+lang)
			edited := langBench(t, dir, lang, true)
			run := func(args ...string) (int, time.Duration, string) {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
				defer cancel()
				c := exec.CommandContext(ctx, filepath.Join(h, "bin", "jk"), args...)
				c.Dir, c.Env = dir, vars
				var buf strings.Builder
				c.Stdout, c.Stderr = &buf, &buf
				t0 := time.Now()
				err := c.Run()
				code := 0
				if ee, ok := err.(*exec.ExitError); ok {
					code = ee.ExitCode()
				} else if err != nil {
					t.Fatalf("jk %v: %v", args, err)
				}
				return code, time.Since(t0), buf.String()
			}
			langBenchSequence(t, "old jk", lang, edited, root, run, func(string) []string { return []string{"-x", "-u", "build"} })
		})
	}
}

// TestBenchLangsFixture writes the bench member of JK_E2E_LANGBENCH_LANG (jkd's format, or jk's
// with JK_E2E_LANGBENCH_FLAT=1) into JK_E2E_LANGBENCH_WRITE, for a run by hand.
func TestBenchLangsFixture(t *testing.T) {
	dir := os.Getenv("JK_E2E_LANGBENCH_WRITE")
	if dir == "" {
		t.Skip("set JK_E2E_LANGBENCH_WRITE=<dir>")
	}
	for _, lang := range langBenchLangs() {
		langBench(t, filepath.Join(dir, lang), lang, os.Getenv("JK_E2E_LANGBENCH_FLAT") == "1")
	}
}
