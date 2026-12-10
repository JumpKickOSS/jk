package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// A machine with a long temp directory and no runtime directory (a container, a CI runner) and a
// home too long for its own socket: jk and jkd agree on a socket under /tmp, the daemon starts and
// the client connects. Before, both put it under TMPDIR, past the OS limit, and jk said
// "connect: invalid argument".
func TestDaemonSocketWithLongTempAndNoRuntimeDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows uses loopback TCP")
	}
	e := newEnv(t)
	long := filepath.Join(filepath.Dir(e.home), strings.Repeat("a-long-temp-directory-", 6))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	e.home = filepath.Join(long, "jkhome")
	reg.addHome(e.home)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "XDG_RUNTIME_DIR" || k == "TMPDIR" || k == "JK_HOME"
	})
	e.vars = append(e.vars, "TMPDIR="+long, "JK_HOME="+e.home)
	if n := len(filepath.Join(e.home, "daemon", "jkd.sock")); n <= 108 || len(long) <= 108 {
		t.Fatalf("the home's socket (%d bytes) and the temp directory (%d) must both be too long", n, len(long))
	}
	dir := t.TempDir()
	if r := e.jk(dir, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	r := e.jk(dir, "daemon", "status")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Daemon is running") {
		t.Fatalf("daemon status: %s", r)
	}
	if r := e.jk(dir, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}
}
