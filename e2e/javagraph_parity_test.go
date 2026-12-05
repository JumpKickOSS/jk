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
	"jumpkick.build/jk/packs/java/manifest"
)

// parityQ is one graph question both systems answer through their MCP tools.
type parityQ struct {
	what string
	tool string
	args map[string]any
}

// parityQuestions are asked of the Java-only jk and of jkd, on jk's own tree.
var parityQuestions = []parityQ{
	{"usages of an overloaded method (every overload)", "usages", map[string]any{"address": "Hashing.sha256Hex"}},
	{"usages of one overload", "usages", map[string]any{"address": "Hashing.sha256Hex(Path)"}},
	{"usages of an implementation, through its interface", "usages", map[string]any{"address": "CodeGraphTool.call"}},
	{"usages of an interface method", "usages", map[string]any{"address": "McpTool.call"}},
	{"an annotation's uses", "usages", map[string]any{"address": "@Guard"}},
	{"declarations annotated", "find", map[string]any{"annotated": "Guard"}},
	{"a type's implementations", "find", map[string]any{"implements": "McpTool"}},
	{"outline of a large file", "read", map[string]any{"address": "ZincJavaCompiler", "view": "structure"}},
	{"impact of a change (transitive usages)", "usages", map[string]any{"address": "ZincJavaCompiler.compileJava", "transitive": true}},
	{"a library symbol's uses", "usages", map[string]any{"address": "org.jspecify.annotations.Nullable"}},
}

// parityAnswer is one system's answer to one question.
type parityAnswer struct {
	wall time.Duration
	text string
	err  bool
}

// TestGraphParityJava asks the Java-only jk's MCP graph tools and jkd's the same questions on a
// copy of jk's tree each system built once (cold), and logs the answers' first lines, their
// latency and each system's memory while answering. The old system runs on a private home made
// as TestRuntimeHostsOldJk makes one (never the owner's). Full answers go to
// JK_E2E_PARITY_OUT/<old|jkd>-<n>.txt when set; JK_E2E_PARITY_BUDGET=<tokens> raises every
// question's token_budget, for whole lists.
//
// Opt-in: JK_E2E_PARITY=1 (the tree as for TestSelfHostJavaTree). Run it under the self-host
// lock. e2e/BENCH.md holds the table.
func TestGraphParityJava(t *testing.T) {
	mode := os.Getenv("JK_E2E_PARITY")
	if mode != "1" && mode != "jkd" {
		t.Skip("measurement: set JK_E2E_PARITY=1 (both systems) or jkd (jkd alone, two rounds)")
	}
	src := rtSource(t)
	if mode == "jkd" {
		parityJkdRounds(t, src)
		return
	}
	out := os.Getenv("JK_E2E_PARITY_OUT")
	t.Logf("load before: %s", loadAvg())
	oldAns, oldMem := parityOld(t, src)
	t.Logf("load between: %s", loadAvg())
	newAns, newMem := parityJkd(t, src)
	t.Logf("load after: %s", loadAvg())
	t.Logf("memory while answering: old %s; jkd %s", oldMem, newMem)
	t.Logf("| question | old: wall | old: answer | jkd: wall | jkd: answer |")
	for i, q := range parityQuestions {
		o, n := oldAns[i], newAns[i]
		t.Logf("| %s | %d ms | %s | %d ms | %s |", q.what, o.wall.Milliseconds(), headline(o), n.wall.Milliseconds(), headline(n))
		if out != "" {
			_ = os.MkdirAll(out, 0o755)
			_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("old-%02d.txt", i)), []byte(q.what+"\n"+o.text), 0o644)
			_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("jkd-%02d.txt", i)), []byte(q.what+"\n"+n.text), 0o644)
		}
	}
}

func headline(a parityAnswer) string {
	lines := strings.Split(strings.TrimSpace(a.text), "\n")
	h := lines[0]
	if a.err {
		h = "error: " + h
	}
	return strings.ReplaceAll(h, "|", "/")
}

// askAll asks every question over c, the first one twice (the first ask indexes), sampling the
// memory of the tree under root meanwhile.
func askAll(t *testing.T, c *mcpClient, root func() int, classify func(pid, root int, argv []string) string) ([]parityAnswer, string) {
	t.Helper()
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	s := newRTSampler(root, classify)
	t0 := time.Now()
	text, _ := c.tool("usages", map[string]any{"address": "Hashing"})
	t.Logf("first question (index): %v; %s", time.Since(t0).Round(time.Millisecond), firstLines(text, 2))
	var out []parityAnswer
	budget, _ := strconv.Atoi(os.Getenv("JK_E2E_PARITY_BUDGET"))
	for _, q := range parityQuestions {
		args := q.args
		if budget > 0 { // whole lists, to compare them item by item
			args = map[string]any{"token_budget": budget}
			for k, v := range q.args {
				args[k] = v
			}
		}
		t0 := time.Now()
		text, isErr := c.tool(q.tool, args)
		out = append(out, parityAnswer{wall: time.Since(t0), text: text, err: isErr})
	}
	peak, cpu, _, classes := s.done()
	return out, fmt.Sprintf("tree peak %d MiB, CPU %.0f s (%s)", peak>>20, cpu.Seconds(), classes)
}

// parityJkd builds the tree through jkd and asks its MCP tools.
func parityJkd(t *testing.T, src string) ([]parityAnswer, string) {
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(tree, "build", "-S"); r.code != 0 {
		t.Fatalf("jkd cold build: %s", tail(r.stdout+r.stderr, 30))
	}
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	ans, mem := askAll(t, e.mcp(tree), root, classify)
	stopAndWait(t, e)
	return ans, mem
}

// oldJk is the installed Java jk on a private home over its own copy of a jk tree: the client
// and engine copied, the store, Maven repository and JDKs reflinked (nothing the owner's processes
// read is written), the engine stopped when the test ends.
type oldJk struct {
	tree, home string
	vars       []string
	root       func() int // the private engine's pid, 0 when none runs
	stop       func()
}

func newOldJk(t *testing.T, src string) *oldJk {
	t.Helper()
	u, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	owner := filepath.Join(u, ".jk")
	if _, err := os.Stat(filepath.Join(owner, "bin", "jk")); err != nil {
		t.Skip("no installed Java jk")
	}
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
	user := filepath.Join(base, "user")
	port := 19944 + os.Getpid()%1000
	vars := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1", "TMPDIR=" + os.TempDir(),
		"JK_HOME=" + h, "JK_STORE_DIR=" + filepath.Join(h, "store"), "JK_M2_LOCAL=" + filepath.Join(base, "m2"),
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
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", base).Run() })
	tree := filepath.Join(base, "jk")
	copySource(t, src, tree)
	for _, ed := range []struct{ file, from, to string }{
		{"clients/cli/jk.toml", "enabled = \"always\"", "enabled = true"},
		{"jk.toml", "  \"clients/intellij\",\n", ""},
	} {
		p := filepath.Join(tree, ed.file)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), ed.from) {
			// The tree no longer holds it (the client's native image is built by jk native only
			// since the cutover; clients/intellij left the workspace): nothing to undo.
			t.Logf("%s holds no %q: left as it is", ed.file, ed.from)
			continue
		}
		write(t, p, strings.Replace(string(b), ed.from, ed.to, 1))
	}
	rtGitInit(t, tree, vars)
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
		c.Dir, c.Env = tree, vars
		_ = c.Run()
		for i := 0; i < 300 && root() == pid; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if root() == pid {
			t.Logf("private engine %d still up after stop; killing it", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	t.Cleanup(stopEngine)
	return &oldJk{tree: tree, home: h, vars: vars, root: root, stop: stopEngine}
}

// jk runs the old client in o's tree with o's environment.
func (o *oldJk) jk(ctx context.Context, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, filepath.Join(o.home, "bin", "jk"), args...)
	c.Dir, c.Env = o.tree, o.vars
	return c
}

// parityOld builds the tree with the installed Java jk on a private home and asks its MCP tools.
func parityOld(t *testing.T, src string) ([]parityAnswer, string) {
	o := newOldJk(t, src)
	root, stopEngine := o.root, o.stop
	ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
	defer cancel()
	c := o.jk(ctx, "-x", "-u", "build", "-S")
	t0 := time.Now()
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("old jk cold build: %v\n%s", err, tail(string(b), 30))
	}
	t.Logf("old jk cold build: %v", time.Since(t0).Round(time.Second))
	m := o.jk(context.Background(), "mcp")
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "engine"
		}
		return javaMain(argv)
	}
	ans, mem := askAll(t, startMCP(t, m), root, classify)
	stopEngine()
	return ans, mem
}

// parityJkdRounds builds the tree through jkd, asks the first question, then every question
// twice: at once (the background test compile the first answer started runs beside them) and
// after that compile settled. With JKD_PPROF and JK_E2E_PARITY_OUT set, each round's CPU profile
// is written there (cpu-<round>.pb.gz).
func parityJkdRounds(t *testing.T, src string) {
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		s, missing := javatest.SeedLock(t, dir, filepath.Join(src, "jk-lock.toml"))
		if len(missing) > 0 && os.Getenv("JK_E2E_NETWORK") != "1" {
			t.Skipf("%d packages the tree's lock names are not on this machine", len(missing))
		}
		return s
	})
	tree := filepath.Join(t.TempDir(), "jk")
	copySource(t, src, tree)
	if _, err := manifest.RewriteWorkspace(tree, true); err != nil {
		t.Fatal(err)
	}
	t.Logf("load before: %s", loadAvg())
	if r := e.jk(tree, "build", "-S"); r.code != 0 {
		t.Fatalf("jkd cold build: %s", tail(r.stdout+r.stderr, 30))
	}
	root := func() int { return transport.ReadPID(transport.Paths(e.home)) }
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "jkd"
		}
		return javaMain(argv)
	}
	c := e.mcp(tree)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	out := os.Getenv("JK_E2E_PARITY_OUT")
	s := newRTSampler(root, classify)
	// JK_E2E_PARITY_FIRST=1 profiles the first question instead of the rounds (one CPU profile
	// at a time), and waits for its 30 s before the first round.
	first := os.Getenv("JK_E2E_PARITY_FIRST") == "1"
	stop := func() {}
	if first {
		stop = cpuProfile(t, e.home, out, "first")
	}
	t0 := time.Now()
	text, _ := c.tool("usages", map[string]any{"address": "Hashing"})
	peak, _, _, classes := s.done()
	t.Logf("first question (index): %v at load %s; tree peak %d MiB (%s); %s", time.Since(t0).Round(time.Millisecond), loadAvg(), peak>>20, classes, firstLines(text, 3))
	round := func(name string) {
		stop := func() {}
		if !first {
			stop = cpuProfile(t, e.home, out, name)
		}
		s := newRTSampler(root, classify)
		t.Logf("round %s, load %s", name, loadAvg())
		for _, q := range parityQuestions {
			t0 := time.Now()
			text, isErr := c.tool(q.tool, q.args)
			h := headline(parityAnswer{text: text, err: isErr})
			t.Logf("| %s | %d ms | %s |", q.what, time.Since(t0).Milliseconds(), h)
		}
		peak, cpu, _, classes := s.done()
		stop()
		t.Logf("round %s: tree peak %d MiB, CPU %.0f s (%s)", name, peak>>20, cpu.Seconds(), classes)
	}
	stop()
	round("during")
	s = newRTSampler(root, classify)
	t1 := time.Now()
	for time.Since(t1) < 10*time.Minute {
		if len(e.daemonStatus().Jobs) == 0 && time.Since(t1) > 3*time.Second {
			break
		}
		time.Sleep(time.Second)
	}
	settled := time.Since(t1).Round(time.Second)
	time.Sleep(20 * time.Second) // the passing build's graph refresh and its snapshot write
	peak, cpu, _, classes := s.done()
	t.Logf("background compile settled after %v more (sampled 20 s past it, its graph refresh included): tree peak %d MiB, CPU %.0f s (%s)", settled, peak>>20, cpu.Seconds(), classes)
	round("after")
	t.Logf("load after: %s", loadAvg())
	stopAndWait(t, e)
	if out != "" {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(filepath.Join(out, "jkd.log"), b, 0o644)
		}
	}
}

// cpuProfile fetches a CPU profile of jkd (JKD_PPROF) into dir/cpu-<name>.pb.gz until the
// returned stop is called (profiles of 30 s: stop waits for the rest); a no-op without both.
func cpuProfile(t *testing.T, home, dir, name string) (stop func()) {
	addr := os.Getenv("JKD_PPROF")
	if addr == "" || dir == "" {
		return func() {}
	}
	_ = os.MkdirAll(dir, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		b, err := pprofGet(ctx, home, addr, "/debug/pprof/profile?seconds=30")
		if err == nil {
			err = os.WriteFile(filepath.Join(dir, "cpu-"+name+".pb.gz"), b, 0o644)
		}
		if err != nil {
			t.Logf("cpu profile: %v", err)
		}
	}()
	return func() { <-done; cancel() }
}
