package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
)

// leakHelperEnv names the file TestLeakHelper writes its jk home to; only a child test binary of
// TestDaemonReapedWhenTestBinaryDies has it.
const leakHelperEnv = "JK_E2E_LEAK_HELPER"

// TestLeakHelper is the child of TestDaemonReapedWhenTestBinaryDies: it has jk spawn the home's
// daemon, says where the home is, and waits to be interrupted.
func TestLeakHelper(t *testing.T) {
	out := os.Getenv(leakHelperEnv)
	if out == "" {
		t.Skip("a helper of TestDaemonReapedWhenTestBinaryDies")
	}
	e := newEnv(t)
	// Everything the helper makes is under its home's directory, which its parent removes.
	if r := e.jk(e.user, "daemon", "start"); r.code != 0 {
		t.Fatalf("jk daemon start: %s", r)
	}
	write(t, out+".tmp", e.home)
	if err := os.Rename(out+".tmp", out); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Minute) // until the parent ends this process
}

// A test binary that dies before its cleanups run (interrupted, terminated, killed, or past its
// -timeout) leaves no daemon behind: jk spawns the daemon detached, in its own session, so only
// the harness can stop it.
func TestDaemonReapedWhenTestBinaryDies(t *testing.T) {
	if bin == "" {
		t.Skip("no go binary on PATH")
	}
	parallel(t, generalSlots) // the child that waits out its own 5 s -timeout runs beside the rest
	type ending struct {
		name    string
		timeout string            // the child's -test.timeout
		end     func(*os.Process) // nil: the child's own -timeout ends it
	}
	endings := []ending{
		{"killed", "10m", func(p *os.Process) { _ = p.Kill() }},
		{"timeout", "5s", nil},
	}
	if runtime.GOOS != "windows" {
		endings = append(endings,
			ending{"interrupted", "10m", func(p *os.Process) { _ = p.Signal(os.Interrupt) }},
			ending{"terminated", "10m", func(p *os.Process) { _ = p.Signal(syscall.SIGTERM) }})
	}
	for _, c := range endings {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			homeFile := filepath.Join(t.TempDir(), "home")
			cmd := exec.Command(os.Args[0], "-test.run", "^TestLeakHelper$", "-test.timeout", c.timeout)
			cmd.Env = append(os.Environ(), leakHelperEnv+"="+homeFile, binEnv+"="+bin)
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			exited := make(chan struct{})
			go func() { _ = cmd.Wait(); close(exited) }()
			defer func() { _ = cmd.Process.Kill(); <-exited }()

			home := ""
			for deadline := time.Now().Add(2 * time.Minute); home == ""; {
				if b, err := os.ReadFile(homeFile); err == nil {
					home = string(b)
					break
				}
				select {
				case <-exited:
					t.Fatalf("the helper exited before its daemon started:\n%s", out.String())
				case <-time.After(50 * time.Millisecond):
				}
				if time.Now().After(deadline) {
					t.Fatalf("the helper started no daemon in 2m:\n%s", out.String())
				}
			}
			// The helper's directory (newEnv's, holding the home) outlives it when it dies; it is
			// this test's to remove, after the daemon (deferred below) stopped writing to it.
			if top := filepath.Dir(home); scratchHome(home) && filepath.Dir(top) == filepath.Clean(os.TempDir()) {
				defer os.RemoveAll(top)
			}
			daemon := proc.OwnerOf(transport.ReadPID(transport.Paths(home)))
			if !daemon.Alive() {
				t.Fatalf("no daemon serves %s", home)
			}
			defer func() {
				if daemon.Alive() {
					proc.StopOwner(daemon) // this test's own leak: the pid its helper's home names
				}
			}()

			if c.end != nil {
				c.end(cmd.Process)
			}
			select {
			case <-exited:
			case <-time.After(time.Minute):
				t.Fatalf("the helper did not exit within 1m:\n%s", out.String())
			}
			for deadline := time.Now().Add(30 * time.Second); daemon.Alive() && time.Now().Before(deadline); {
				time.Sleep(100 * time.Millisecond)
			}
			if daemon.Alive() {
				t.Errorf("jkd (pid %d) for %s outlived its test binary by 30s\n%s", daemon.PID, home, out.String())
			}
		})
	}
}
