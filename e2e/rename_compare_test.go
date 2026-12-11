//go:build bench && linux

package e2e

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// renameSteps are the renames both systems make on jk's tree: a public method about 150 files
// call, and a small private overload (Hashing.fileHex(MessageDigest, Path), two calls and a doc
// link).
var renameSteps = []struct{ address, to string }{
	{"Hashing.sha256Hex(Path)", "sha256HexOf"},
	{"Hashing.fileHex(MessageDigest, Path)", "digestFileHex"},
}

// shipSteps are the release verbs both tree benches time after the cold build.
var shipSteps = [][]string{{"install", "-S"}, {"publish", "--dry-run", "-S"}}

// gitShortstat is `git diff --shortstat` of tree, then the change committed, so the next rename's
// count starts from it.
func gitShortstat(t *testing.T, tree string, vars []string) string {
	t.Helper()
	return gitShortstatAs(t, tree, vars, "")
}

// gitShortstatAs is gitShortstat that first, with JK_E2E_RENAME_DIFF=<dir> and a name, writes the
// change's whole `git diff` to <dir>/<name>.diff: the edits one system's rename made, to compare
// file by file with the other's.
func gitShortstatAs(t *testing.T, tree string, vars []string, name string) string {
	t.Helper()
	if dir := os.Getenv("JK_E2E_RENAME_DIFF"); dir != "" && name != "" {
		c := exec.Command("git", "diff")
		c.Dir, c.Env = tree, vars
		b, err := c.Output()
		if err != nil {
			t.Fatalf("git diff: %v", err)
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".diff"), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command("git", "diff", "--shortstat")
	c.Dir, c.Env = tree, vars
	b, err := c.Output()
	if err != nil {
		t.Fatalf("git diff: %v", err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=bench", "-c", "user.email=bench@localhost",
		"-c", "commit.gpgsign=false", "commit", "-q", "--no-verify", "--allow-empty", "-m", "rename"}} {
		c := exec.Command("git", args...)
		c.Dir, c.Env = tree, vars
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return strings.TrimSpace(string(b))
}

// TestJavaRenameOldJk makes renameSteps through the Java-only jk's MCP rename tool (`jk mcp` of
// the released Java-only jk of a build home, JK_JVMTREE_OLD, on a private copy, its own engine), on the tree TestJavaRenameOnTree renames
// through jkd: after a cold build -S, each rename with check=false, its wall, the engine tree's
// peak, the files and lines it changed (git), and a build -S after both that says whether the
// tree still compiles. Opt-in: JK_E2E_RENAMEBENCH=old; it takes the self-host lock itself.
// JK_E2E_RENAME_ONLY=<n> makes only the nth rename (the Java-only jk refuses a second rename
// until a build compiles the first one's edits); JK_E2E_RENAME_DIFF=<dir> keeps each rename's
// edits (gitShortstatAs); JK_E2E_RENAME_LOG=<file> keeps its engine's log (<home>/state/engine/<id>.log),
// and JK_E2E_RENAME_PHASES=1 runs that engine at the log level that adds its timing probes.
func TestJavaRenameOldJk(t *testing.T) {
	if os.Getenv("JK_E2E_RENAMEBENCH") != "old" {
		t.Skip("measurement: set JK_E2E_RENAMEBENCH=old")
	}
	src := rtSource(t)
	// The released Java-only jk the pack's build pins (0.60.0), in a fresh private copy of the
	// build home JK_JVMTREE_OLD names (packs/java/build-home.sh), as TestJVMTree's old arm: its
	// store primed by an unmeasured sync, the tree a git repository.
	tree := filepath.Join(shortTempDir(t), "jk")
	sys := jvmTreeOld(t, src, tree)
	h, vars := sys.home, sys.vars
	if os.Getenv("JK_E2E_RENAME_PHASES") != "" {
		vars = append(vars, "JK_LOG_LEVEL=debug") // its engine's perf probes, in its log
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
	jk := filepath.Join(h, "bin", "jk")
	t.Cleanup(func() {
		pid := root()
		if pid <= 0 {
			return
		}
		c := exec.Command(jk, "engine", "stop", "--now")
		c.Dir, c.Env = tree, vars
		_ = c.Run()
		for i := 0; i < 300 && root() == pid; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if root() == pid {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	unlock := rtLock(t)
	defer unlock()
	build := func(what string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		c := exec.CommandContext(ctx, jk, "build", "-S")
		c.Dir, c.Env = tree, vars
		start := time.Now()
		b, err := c.CombinedOutput()
		t.Logf("%s: %v, exit %v (load %s)", what, time.Since(start).Round(100*time.Millisecond), err, strings.Fields(loadAvg())[0])
		if err != nil {
			t.Errorf("%s failed:\n%s", what, tail(string(b), 30))
		}
	}
	build("cold build -S")
	classify := func(pid, root int, argv []string) string {
		if pid == root {
			return "engine"
		}
		return javaMain(argv)
	}
	// What a release of the tree runs: install, and a publish dry run (Maven Central, as jk.toml
	// names it), each after the cold build.
	for _, args := range shipSteps {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		c := exec.CommandContext(ctx, jk, args...)
		c.Dir, c.Env = tree, vars
		s := newRTSampler(root, classify)
		load := strings.Fields(loadAvg())[0]
		start := time.Now()
		b, err := c.CombinedOutput()
		wall := time.Since(start)
		cancel()
		peak, cpu, _, classes := s.done()
		t.Logf("| Java-only jk: jk %s | %.1f s | %.0f CPU-s | %d MiB | %s | load %s | exit %v |", strings.Join(args, " "), wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, err)
		t.Logf("output: %s", tail(string(b), 6))
	}
	gitShortstat(t, tree, vars)
	cmd := exec.Command(jk, "mcp")
	cmd.Dir, cmd.Env = tree, vars
	c := startMCP(t, cmd)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	steps := renameSteps
	if only := os.Getenv("JK_E2E_RENAME_ONLY"); only != "" { // one step on a fresh tree: 1 or 2
		n, _ := strconv.Atoi(only)
		if n < 1 || n > len(renameSteps) {
			t.Fatalf("JK_E2E_RENAME_ONLY=%s: 1..%d", only, len(renameSteps))
		}
		steps = renameSteps[n-1 : n]
	}
	for _, step := range steps {
		s := newRTSampler(root, classify)
		load := strings.Fields(loadAvg())[0]
		start := time.Now()
		out, isErr := c.tool("rename", map[string]any{"goal": "rename for the bench", "address": step.address, "to": step.to, "check": false})
		wall := time.Since(start)
		peak, cpu, _, classes := s.done()
		t.Logf("| Java-only jk: rename %s → %s | %.1f s | %.0f CPU-s | %d MiB | %s | load %s | error %v | %s |",
			step.address, step.to, wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, isErr, gitShortstatAs(t, tree, vars, "old-"+step.to))
		t.Logf("answer: %s", firstLines(out, 8))
	}
	_ = cmd.Process.Kill()
	build("build -S after both renames")
	if out := os.Getenv("JK_E2E_RENAME_LOG"); out != "" { // its engine's log, for where each rename's wall went
		logs, _ := filepath.Glob(filepath.Join(engineDir, "*.log"))
		var b []byte
		for _, f := range logs {
			if x, err := os.ReadFile(f); err == nil {
				b = append(b, x...)
			}
		}
		_ = os.WriteFile(out, b, 0o644)
	}
}
