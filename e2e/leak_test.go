package e2e

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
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
	write(t, out+".dir", filepath.Dir(t.TempDir())) // this test's own directory, which dies with it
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
			// So does the helper's own test directory, directly under the temporary one.
			if b, err := os.ReadFile(homeFile + ".dir"); err == nil {
				if dir := filepath.Clean(string(b)); filepath.Dir(dir) == filepath.Clean(os.TempDir()) &&
					strings.HasPrefix(filepath.Base(dir), "TestLeakHelper") {
					defer os.RemoveAll(dir)
				}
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

// A sweep judges an earlier run by its lock, never by a pid: a pid read in another PID namespace (a
// sandboxed gate's suites beside a run outside it) names some other process or none, and the live
// run's daemons were all stopped. A registry whose lock is held is left alone; one whose lock is
// free or gone is reaped and removed with its lock.
//
// Each registry's file is closed before the sweep: an ended or killed run holds no handle on it,
// and Windows refuses to delete a file a handle holds open, so a handle left open here would keep
// a dead run's registry whatever the sweep did, and keep a live one's whatever it did wrong. The
// live run is known by its lock alone.
func TestSweepJudgesARunByItsLock(t *testing.T) {
	dir := t.TempDir()
	run := func() (path string, release func()) {
		t.Helper()
		f, path, release, err := createRegistry(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return path, release
	}
	live, release := run()
	defer release()
	gone, releaseGone := run()
	releaseGone() // its lock file removed: a run that ended
	free, releaseFree := run()
	releaseFree()
	write(t, lockOf(free), "") // its lock file kept but free: a run that was killed

	sweep(dir)
	if _, err := os.Stat(live); err != nil {
		t.Errorf("the sweep removed a live run's registry: %v", err)
	}
	if _, err := os.Stat(lockOf(live)); err != nil {
		t.Errorf("the sweep removed a live run's lock: %v", err)
	}
	for _, p := range []string{gone, free, lockOf(free)} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the sweep left %s of a run that is gone (%v)", filepath.Base(p), err)
		}
	}
}

// A subtest's directory under its parent's daemon is removed though a process jkd started still
// holds it open for longer than t.TempDir's own retries last (two seconds): on Windows a directory
// a handle holds open without FILE_SHARE_DELETE (as Go opens every file and directory) cannot be
// deleted, and a background graph pass's go list, reading the project, was caught holding a
// subtest's project when the subtest ended. Here this process holds it for three seconds.
func TestRemoveHeldOutlastsAHolder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to delete a directory a handle holds open")
	}
	parallel(t, generalSlots) // the hold lasts three seconds
	root := t.TempDir()
	project := filepath.Join(root, "tiny")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	h, err := os.Open(project)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() { time.Sleep(3 * time.Second); h.Close(); close(released) }()
	defer func() { <-released }()

	start := time.Now()
	if err := removeHeld(t, root); err != nil {
		t.Fatalf("removing a directory held open for three seconds: %v", err)
	}
	if d := time.Since(start); d < 2*time.Second {
		t.Fatalf("removed in %v, while it was held open: the hold proves nothing", d)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there: %v", root, err)
	}
}

// What a killed run's registry lists is removed by the next run's sweep, and only that: never a live
// run's directory, nor a path the harness would not have made.
func TestSweepRemovesADeadRunsDirectories(t *testing.T) {
	reg := t.TempDir()
	run := func(dirs ...string) (release func()) {
		t.Helper()
		f, path, release, err := createRegistry(reg)
		if err != nil {
			t.Fatal(err)
		}
		r := &registry{path: path, f: f}
		for _, d := range dirs {
			r.addDir(d)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return release
	}
	mk := func(pattern string) string {
		t.Helper()
		d, err := os.MkdirTemp("", pattern)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(d) })
		write(t, filepath.Join(d, "file"), "x")
		return d
	}
	live, dead, deadBin, foreign, nested := mk("e"), mk("e"), mk("jk-e2e-bin-"), mk("other-"), filepath.Join(t.TempDir(), "e1")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	release := run(live)
	defer release()
	run(dead, deadBin, foreign, nested)()

	sweep(reg)
	for d, want := range map[string]bool{live: true, dead: false, deadBin: false, foreign: true, nested: true} {
		if _, err := os.Stat(d); (err == nil) != want {
			t.Errorf("after the sweep %s is there: %v, want %v", d, err == nil, want)
		}
	}
}
