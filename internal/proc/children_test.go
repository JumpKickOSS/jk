//go:build unix

package proc

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// startDaemonHelper runs the "daemon" helper (tracking under dir when set) and returns it with
// the pids of the child it started and that child's own child.
func startDaemonHelper(t *testing.T, dir string) (*exec.Cmd, int, int) {
	t.Helper()
	argv, env := helper("daemon", dir)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = env
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var child, grand int
	line, err := bufio.NewReader(out).ReadString('\n')
	if _, serr := fmt.Sscanf(line, "family %d %d", &child, &grand); err != nil || serr != nil {
		cmd.Process.Kill()
		t.Fatalf("helper said %q: %v %v", line, err, serr)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		_ = cmd.Wait()
		_ = syscall.Kill(-child, syscall.SIGKILL)
		_ = syscall.Kill(child, syscall.SIGKILL)
		_ = syscall.Kill(grand, syscall.SIGKILL)
	})
	return cmd, child, grand
}

func gone(pid int, within time.Duration) bool {
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if !ProcessAlive(pid) {
			return true
		}
	}
	return false
}

// A child must not outlive a daemon killed with SIGKILL (review C13): on Linux the kernel's
// parent-death signal ends it.
func TestChildDiesWithAKilledDaemon(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("parent-death signal is Linux only; the registry covers the rest")
	}
	d, child, _ := startDaemonHelper(t, "")
	if !ProcessAlive(child) {
		t.Fatal("child not running")
	}
	d.Process.Kill()
	_ = d.Wait()
	if !gone(child, 3*time.Second) {
		t.Fatalf("child %d outlived its killed daemon", child)
	}
}

// What a killed daemon's children left in their process groups is killed by the next daemon to
// start (review C13); a live daemon's record is left alone.
func TestNextDaemonReapsADeadDaemonsGroups(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "children")
	d, child, grand := startDaemonHelper(t, dir)
	rec := filepath.Join(dir, ownerName(OwnerOf(d.Process.Pid)))
	if b, err := os.ReadFile(rec); err != nil || len(b) == 0 {
		t.Fatalf("daemon's record %s: %q %v", rec, b, err)
	}
	// A live daemon (this test's other helper) with a live group: never reaped.
	live, liveChild, _ := startDaemonHelper(t, filepath.Join(t.TempDir(), "other"))
	liveRec := filepath.Join(dir, ownerName(OwnerOf(live.Process.Pid)))
	if err := os.WriteFile(liveRec, []byte(fmt.Sprintf("%d %d\n", liveChild, OwnerOf(liveChild).StartMillis)), 0o600); err != nil {
		t.Fatal(err)
	}

	d.Process.Kill()
	_ = d.Wait()
	if runtime.GOOS == "linux" && !gone(child, 3*time.Second) {
		t.Fatalf("child %d outlived its daemon", child)
	}
	if !ProcessAlive(grand) {
		t.Fatal("the grandchild is already gone: nothing left to reap")
	}
	n, err := TrackChildren(dir)
	defer StopTracking()
	if err != nil {
		t.Fatal(err)
	}
	if n < 1 || !gone(grand, 3*time.Second) {
		b, _ := os.ReadFile(rec)
		t.Fatalf("reaped %d groups; grandchild %d (child %d, alive %v) alive: %v; record %q", n, grand, child, ProcessAlive(child), ProcessAlive(grand), b)
	}
	if _, err := os.Stat(rec); !os.IsNotExist(err) {
		t.Errorf("dead daemon's record kept: %v", err)
	}
	if !ProcessAlive(liveChild) {
		t.Error("a live daemon's child was reaped")
	}
	if _, err := os.Stat(liveRec); err != nil {
		t.Errorf("live daemon's record removed: %v", err)
	}
}
