//go:build bench

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// TestBenchJava measures the Java pack through the real binaries on a generated module. Run with
// JK_E2E_BENCH=1; JK_E2E_BENCH_CLASSES sets the module's size (default 300 classes). The numbers
// go to the test log; e2e/BENCH.md records them.
func TestBenchJava(t *testing.T) {
	if os.Getenv("JK_E2E_BENCH") != "1" {
		t.Skip("set JK_E2E_BENCH=1")
	}
	e := javaEnv(t)
	n := 300
	if s := os.Getenv("JK_E2E_BENCH_CLASSES"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	dir := filepath.Join(t.TempDir(), "bench")
	genModule(t, dir, n)
	other := filepath.Join(t.TempDir(), "bench2")
	genModule(t, other, n)

	must := func(what string, r result) result {
		t.Helper()
		if r.code != 0 {
			t.Fatalf("%s: %s", what, r)
		}
		return r
	}
	cold := must("cold build", firstJavaBuild(t, e, dir, "build"))
	t.Logf("jkd cold (daemon, JVM host and workers start; resolve; compile %d classes; tests; jar): %v", n, cold.wall)
	t.Logf("jkd RSS after the cold build %s", rss(transport.ReadPID(transport.Paths(e.home))))

	var noop []time.Duration
	for range 5 {
		noop = append(noop, must("no-op", e.jk(dir, "build")).wall)
	}
	t.Logf("jkd warm no-op: median %v %v", median(noop), noop)

	newProject := must("new project, warm daemon", e.jk(other, "build"))
	t.Logf("jkd new project with the daemon and Java host warm: %v", newProject.wall)

	edit := func(d string, i int) {
		f := filepath.Join(d, "src/main/java/bench/p0/C0.java")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := nameBody.ReplaceAllString(string(b), fmt.Sprintf(`return "e%d-" + x;`, i))
		if s == string(b) {
			t.Fatalf("edit %d changed nothing", i)
		}
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var inc, full []time.Duration
	var incLabel, fullLabel string
	for i := range 3 {
		edit(dir, i)
		r := must("incremental edit", e.jk(dir, "-O", "jsonl", "build"))
		inc = append(inc, r.wall)
		incLabel = compileLabel(t, r.stdout)
	}
	for i := range 3 {
		if err := os.RemoveAll(filepath.Join(dir, "target", ".state")); err != nil {
			t.Fatal(err)
		}
		edit(dir, 10+i)
		r := must("full edit", e.jk(dir, "-O", "jsonl", "build"))
		full = append(full, r.wall)
		fullLabel = compileLabel(t, r.stdout)
	}
	t.Logf("jkd one-file body edit, incremental (state kept): median %v %v; %q", median(inc), inc, incLabel)
	t.Logf("jkd one-file body edit, full compile (state removed): median %v %v; %q", median(full), full, fullLabel)

	pid := transport.ReadPID(transport.Paths(e.home))
	t.Logf("jkd RSS at the end %s", rss(pid))
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		t.Logf("graph indexing passes in the daemon log: %d", strings.Count(string(b), `"graph: indexed"`))
	}
	if h := javaHost(e.daemonStatus()); h != nil {
		t.Logf("Java pack host RSS %s (pid %d)", rss(h.PID), h.PID)
	}
	for _, c := range childPIDs(pid) {
		if strings.Contains(c.cmd, "PackWorkerMain") {
			t.Logf("Java worker RSS %s (%s)", rss(c.pid), c.cmd[strings.LastIndex(c.cmd, " ")+1:])
		}
	}
}

var nameBody = regexp.MustCompile(`return "[^"]*-" \+ x;`)

func median(ds []time.Duration) time.Duration {
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[len(s)/2].Round(time.Millisecond)
}

// compileLabel is the main compile's last step label ("compiled 1 of 300 files (incremental)").
func compileLabel(t *testing.T, out string) string {
	label := ""
	for _, ev := range events(t, out) {
		if ev["type"] == "step-label" && strings.HasSuffix(fmt.Sprint(ev["step"]), "java:compile") {
			label = fmt.Sprint(ev["text"])
		}
	}
	return label
}

func rss(pid int) string {
	b, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "status"))
	if err != nil {
		return "unknown"
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "VmRSS:") {
			kb, _ := strconv.Atoi(strings.Fields(l)[1])
			return fmt.Sprintf("%d MiB", kb/1024)
		}
	}
	return "unknown"
}

type procInfo struct {
	pid int
	cmd string
}

func childPIDs(pid int) []procInfo {
	var out []procInfo
	ents, _ := os.ReadDir("/proc")
	for _, d := range ents {
		n, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile(filepath.Join("/proc", d.Name(), "stat"))
		if err != nil {
			continue
		}
		s := string(stat)
		i := strings.LastIndexByte(s, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(s[i+1:])
		if len(f) > 1 && f[1] == strconv.Itoa(pid) {
			cmd, _ := os.ReadFile(filepath.Join("/proc", d.Name(), "cmdline"))
			out = append(out, procInfo{pid: n, cmd: strings.ReplaceAll(strings.TrimRight(string(cmd), "\x00"), "\x00", " ")})
		}
	}
	return out
}

// genModule writes a single-module Java project of n classes in packages of 30, each class
// calling the one before it (so the module has a real dependency graph), with one JUnit test per
// package.
func genModule(t *testing.T, dir string, n int) {
	t.Helper()
	w := func(rel, s string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w("jk.toml", "name = \"bench\"\nversion = \"0.1.0\"\n\n[java]\nversion = 25\ngroup = \"com.example\"\n\n[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	const per = 30
	for i := range n {
		p := i / per
		var call string
		if i%per > 0 {
			call = fmt.Sprintf("C%d.value(x) + ", i-1)
		}
		w(fmt.Sprintf("src/main/java/bench/p%d/C%d.java", p, i), fmt.Sprintf(`package bench.p%d;

import org.apache.commons.lang3.StringUtils;

public final class C%d {
    private C%d() {}

    public static String value(String x) {
        return %sStringUtils.upperCase(name(x));
    }

    static String name(String x) {
        return "v%d-" + x;
    }

    public static int size(String x) {
        return value(x).length();
    }
}
`, p, i, i, call, i))
	}
	for p := 0; p*per < n; p++ {
		last := min(n-1, p*per+per-1)
		w(fmt.Sprintf("src/test/java/bench/p%d/P%dTest.java", p, p), fmt.Sprintf(`package bench.p%d;

import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class P%dTest {
    @Test
    void chains() {
        assertTrue(C%d.size("x") > 0);
    }
}
`, p, p, last))
	}
}
