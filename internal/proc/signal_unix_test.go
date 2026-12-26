//go:build !windows

package proc

import (
	"context"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"
)

// A process a signal ended has the signal's one name on every Unix, the name a pack's
// outOfMemory gives (Node's heap-limit abort is "aborted": on macOS Go calls it "abort trap"); a
// process that exited has none.
func TestSignalNameIsTheSameOnEveryUnix(t *testing.T) {
	for _, tt := range []struct{ script, want string }{
		{"kill -ABRT $$", "aborted"},
		{"kill -KILL $$", "killed"},
		{"kill -TERM $$", "terminated"},
		{"kill -SEGV $$", "segmentation fault"},
		{"kill -TRAP $$", "trace/breakpoint trap"},
		{"exit 3", ""},
	} {
		t.Run(tt.script, func(t *testing.T) {
			cmd := exec.Command("/bin/sh", "-c", tt.script)
			_ = cmd.Run()
			if cmd.ProcessState == nil {
				t.Fatal("the shell did not run")
			}
			if got := signalName(cmd.ProcessState); got != tt.want {
				t.Errorf("signalName = %q, want %q", got, tt.want)
			}
		})
	}
}

// A group signal never reaches this process: 0, 1, a negative id and this process's own group are
// refused (tried with signal 0, so a guard that let one through fails here instead of killing the
// run), and killTree, Pause and Continue of them send nothing.
func TestGroupSignalsRefuseTheirOwnGroup(t *testing.T) {
	for _, pgid := range []int{0, 1, -1, -9, syscall.Getpgrp()} {
		if err := signalGroup(pgid, 0); err == nil {
			t.Errorf("signalGroup(%d) was sent", pgid)
		}
	}
	for _, pid := range []int{0, 1, -1} {
		if err := killTree(pid); err == nil {
			t.Errorf("killTree(%d) was sent", pid)
		}
		if err := Pause(pid); err == nil {
			t.Errorf("Pause(%d) was sent", pid)
		}
	}
	cmd := exec.Command("sleep", "60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := signalGroup(cmd.Process.Pid, 0); err != nil {
		t.Errorf("a group of its own: %v", err)
	}
	if err := killTree(cmd.Process.Pid); err != nil {
		t.Errorf("killTree of a group of its own: %v", err)
	}
	_ = cmd.Wait()
}

// Once a child is reaped its pid and its group's id may name a process of somebody else: a Stop, a
// Kill, or the kill a Stop's grace ends in, then sends nothing, whether its output is still being
// read (a descendant kept holds it) or it ended long ago (JK-CENFW).
func TestNothingIsSignalledOnceTheChildIsReaped(t *testing.T) {
	t.Parallel()
	argv, env := helper("orphan")
	lines := make(chan string, 8)
	p, err := Start(context.Background(), Spec{Argv: argv, Env: env, Stdout: func(l string) { lines <- l }, KeepDescendants: true, DrainGrace: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	var grandchild int
	t.Cleanup(func() { _ = killTree(grandchild) })
	if _, err := fmt.Sscanf(<-lines, "grandchild %d", &grandchild); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); syscall.Kill(p.PID(), 0) == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the child was never reaped")
		}
	}
	var mu sync.Mutex
	var sent []int
	p.sys.mu.Lock()
	p.sys.send = func(pid int, _ syscall.Signal) error {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, pid)
		return nil
	}
	p.sys.mu.Unlock()
	nothing := func(when string) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(sent) != 0 {
			t.Errorf("%s: signals sent to %v", when, sent)
		}
		sent = nil
	}
	select {
	case <-p.Done():
		t.Fatal("the child's output was read to its end while a descendant holds it")
	default:
	}
	p.Kill()
	p.sys.terminate() // what Stop sends first, on a goroutine of its own
	nothing("while its output is read")
	if err := syscall.Kill(grandchild, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	p.Kill()
	p.sys.terminate()
	nothing("after it ended")
}

// What a child left running is killed, and whoever acts on its pid is told to let go of it, while
// the pid is still the child's own.
func TestOnExitRunsBeforeTheReap(t *testing.T) {
	t.Parallel()
	argv, env := helper("echo", "x")
	var told, reaped bool
	p, err := Start(context.Background(), Spec{Argv: argv, Env: env, OnExit: func(pid int) {
		told, reaped = true, syscall.Kill(pid, 0) != nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Wait(); err != nil {
		t.Fatal(err)
	}
	if !told || reaped {
		t.Errorf("told %v, with the child reaped already %v", told, reaped)
	}
}
