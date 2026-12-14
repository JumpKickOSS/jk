package proc

import (
	"bufio"
	"context"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Pause suspends a child's whole tree, here a grandchild that does all the writing, and Continue
// resumes it: through the job of a child this package started, and by the parent-pid walk for a
// process it did not.
func TestPauseAndContinue(t *testing.T) {
	for _, tc := range []struct {
		name  string
		start func(t *testing.T, lines *atomic.Int64) (pid int, stop func())
	}{
		{"a child in its job", func(t *testing.T, lines *atomic.Int64) (int, func()) {
			argv, env := helper("ticker")
			p, err := Start(context.Background(), Spec{Argv: argv, Env: env, Stdout: func(string) { lines.Add(1) }})
			if err != nil {
				t.Fatal(err)
			}
			if jobOf(p.PID()) == nil {
				t.Fatal("the child holds no job")
			}
			return p.PID(), p.Kill
		}},
		{"a process found by its parent pid", func(t *testing.T, lines *atomic.Int64) (int, func()) {
			argv, env := helper("ticker")
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = env
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			go func() {
				for sc := bufio.NewScanner(out); sc.Scan(); {
					lines.Add(1)
				}
			}()
			pid := cmd.Process.Pid
			// The grandchild is not reached by killing its parent: find it the same way.
			return pid, func() {
				held, _ := walkHandles(pid)
				for p, h := range held {
					_ = killTree(int(p)) // held open, so p is still that process
					windows.CloseHandle(h)
				}
				_ = cmd.Wait()
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lines atomic.Int64
			pid, stop := tc.start(t, &lines)
			defer stop()
			waitFor := func(what string, cond func() bool) {
				t.Helper()
				deadline := time.Now().Add(10 * time.Second)
				for !cond() {
					if time.Now().After(deadline) {
						t.Fatalf("timed out waiting for %s", what)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}
			waitFor("output", func() bool { return lines.Load() > 2 })
			if err := Pause(pid); err != nil {
				t.Fatal(err)
			}
			n := lines.Load()
			for i := 0; ; i++ {
				time.Sleep(50 * time.Millisecond)
				m := lines.Load()
				if m == n {
					break
				}
				if i == 40 {
					t.Fatalf("the paused tree still writes: %d lines in the last 50 ms", m-n)
				}
				n = m
			}
			time.Sleep(200 * time.Millisecond) // ten turns of the grandchild's loop
			if got := lines.Load(); got != n {
				t.Errorf("the paused tree wrote %d lines", got-n)
			}
			if err := Continue(pid); err != nil {
				t.Fatal(err)
			}
			waitFor("output after Continue", func() bool { return lines.Load() > n+2 })
		})
	}
	if Pause(0) == nil {
		t.Error("Pause(0) succeeded")
	}
}
