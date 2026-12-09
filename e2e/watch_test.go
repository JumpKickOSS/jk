package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestWatchBuild runs jk watch build on a Go workspace: the first build, then a build for each
// edit (two edits in a burst make one), not for the lock file or the output tree (written just
// before an edit, the next build names the edit alone), ending on an interrupt. The debounce is a second: the two
// edits of the burst are 50 ms apart, and a test stalled past a 300 ms debounce between them on
// a loaded runner gets two builds, which is the designed answer.
func TestWatchBuild(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sends an interrupt signal")
	}
	e := newEnv(t)
	dir := fixture(t, "duo")
	cmd := exec.Command(filepath.Join(bin, exe("jk")), "watch", "build", "--debounce-ms", "1000")
	cmd.Dir = dir
	cmd.Env = append([]string{}, e.vars...)
	if err := e.checkEnv(cmd.Env); err != nil {
		t.Fatal(err)
	}
	// One writer for both streams: exec gives the child one pipe, so the text is in the order jk
	// wrote it. Two writers are two pipes and two copiers, and the stderr note that follows the
	// settle line can reach the text before the settle line does.
	var mu sync.Mutex
	var out strings.Builder
	w := &lockedWriter{mu: &mu, b: &out}
	cmd.Stdout, cmd.Stderr = w, w
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	text := func() string { mu.Lock(); defer mu.Unlock(); return out.String() }
	waitFor := func(what string, n int) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Minute)
		for strings.Count(text(), what) < n {
			if time.Now().After(deadline) {
				t.Fatalf("no %d× %q:\n%s", n, what, text())
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitFor("watching:", 1)
	if !strings.Contains(text(), "Build successful") {
		t.Fatalf("the first build:\n%s", text())
	}
	lib := filepath.Join(dir, "lib", "lib.go")
	src := readFile(t, lib)
	write(t, lib, strings.Replace(src, "returns a greeting.", "returns a greeting (1).", 1))
	time.Sleep(50 * time.Millisecond)
	write(t, filepath.Join(dir, "app", "main.go"), strings.Replace(readFile(t, filepath.Join(dir, "app", "main.go")), "greets.", "greets (1).", 1))
	waitFor("watching:", 2)
	if n := strings.Count(text(), "changed: running build"); n != 1 {
		t.Fatalf("two edits in a burst ran %d builds:\n%s", n, text())
	}
	if !strings.Contains(text(), "and 1 more changed: running build") {
		t.Fatalf("the change is not named:\n%s", text())
	}
	// The lock and the output tree do not trigger a build: written just before an edit (within
	// one debounce), a watched one would be named with it or run a build of its own.
	write(t, filepath.Join(dir, "jk-lock.toml"), "# x\n")
	write(t, filepath.Join(dir, "target", "junk"), "x")
	write(t, lib, strings.Replace(src, "returns a greeting.", "returns a greeting (2).", 1))
	waitFor("watching:", 3)
	var changed []string
	for _, l := range strings.Split(text(), "\n") {
		if strings.Contains(l, "changed: running build") {
			changed = append(changed, l)
		}
	}
	if len(changed) != 2 || !strings.HasSuffix(changed[1], filepath.Join("lib", "lib.go")+" changed: running build") {
		t.Fatalf("an ignored file was seen (the edit's build, want named \"lib/lib.go changed\" alone):\n%s", text())
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("jk watch did not stop on an interrupt:\n%s", text())
	}
}
