//go:build linux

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

	"jumpkick.build/jk/packs/java/javatest"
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
// the installed jk on a private home, its own engine), on the tree TestJavaRenameOnTree renames
// through jkd: after a cold build -S, each rename with check=false, its wall, the engine tree's
// peak, the files and lines it changed (git), and a build -S after both that says whether the
// tree still compiles. Opt-in: JK_E2E_RENAMEBENCH=old; it takes the self-host lock itself.
// JK_E2E_RENAME_ONLY=<n> makes only the nth rename (the Java-only jk refuses a second rename
// until a build compiles the first one's edits).
func TestJavaRenameOldJk(t *testing.T) {
	if os.Getenv("JK_E2E_RENAMEBENCH") != "old" {
		t.Skip("measurement: set JK_E2E_RENAMEBENCH=old")
	}
	src := rtSource(t)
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
	port := 19944 + os.Getpid()%1000
	vars := []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8", "TERM=dumb", "NO_COLOR=1", "TMPDIR=" + os.TempDir(),
		"JK_HOME=" + h, "JK_STORE_DIR=" + filepath.Join(h, "store"), "JK_M2_LOCAL=" + filepath.Join(base, "m2"),
		"JK_JDKS_DIR=" + filepath.Join(base, "jdks"), "JK_HTTP_PORT=" + strconv.Itoa(port),
		"JK_SELF_UPDATE=0", "JK_NONINTERACTIVE=1"}
	vars = append(vars, privateUserEnv(t, filepath.Join(base, "user"))...)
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
	// As TestRuntimeHostsOldJk: no native image, no IntelliJ plugin; the tree since the cutover
	// (packs/java/jvm) asks for neither, and an edit with nothing to change is logged.
	for _, ed := range []struct{ file, from, to string }{
		{"clients/cli/jk.toml", "enabled = \"always\"", "enabled = true"},
		{"jk.toml", "  \"clients/intellij\",\n", ""},
	} {
		p := filepath.Join(tree, ed.file)
		b, err := os.ReadFile(p)
		if err != nil || !strings.Contains(string(b), ed.from) {
			t.Logf("%s holds no %q (%v): nothing to change", ed.file, ed.from, err)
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
			step.address, step.to, wall.Seconds(), cpu.Seconds(), peak>>20, classes, load, isErr, gitShortstat(t, tree, vars))
		t.Logf("answer: %s", firstLines(out, 8))
	}
	_ = cmd.Process.Kill()
	build("build -S after both renames")
}
