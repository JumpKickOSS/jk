//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
	"testing"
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
