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
