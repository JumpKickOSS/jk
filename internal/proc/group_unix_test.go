//go:build !windows

package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The end of a command's context ends what the command started too, a child that ignores the
// question included, though it holds the command's output open.
func TestRunGroupEndsTheTree(t *testing.T) {
	for _, tt := range []struct{ name, child string }{
		{"a child that stops when asked", `sleep 600`},
		{"a child that does not", `trap "" TERM; sleep 600 & while :; do wait; done`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pids := filepath.Join(t.TempDir(), "pid")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd := CommandContext(ctx, "/bin/sh", "-c", `/bin/sh -c '`+tt.child+`' & echo $! > "$0.tmp" && mv "$0.tmp" "$0"; wait`, pids)
			cmd.WaitDelay = 100 * time.Millisecond
			var out bytes.Buffer
			cmd.Stdout = &out
			done := make(chan error, 1)
			go func() { done <- RunGroup(cmd) }()
			var pid int
			for deadline := time.Now().Add(time.Minute); pid == 0; time.Sleep(time.Millisecond) {
				b, _ := os.ReadFile(pids)
				pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
				if time.Now().After(deadline) {
					t.Fatal("the child did not start")
				}
			}
			cancel()
			select {
			case err := <-done:
				if err == nil {
					t.Error("a cancelled command ended well")
				}
			case <-time.After(time.Minute):
				t.Fatal("RunGroup did not return")
			}
			for deadline := time.Now().Add(time.Minute); running(pid); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatal("the child outlived the cancel")
				}
			}
		})
	}
}

// running is whether pid is a process that has not ended (one ended and not yet reaped has).
func running(pid int) bool {
	if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return false
	}
	st, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && !strings.HasPrefix(strings.TrimSpace(string(st)), "Z")
}

// A command that ended well has ended well, though what it left behind keeps its output open, and
// what it left goes on.
func TestRunGroupLeavesADaemon(t *testing.T) {
	cmd := CommandContext(context.Background(), "/bin/sh", "-c", `sleep 600 & echo $!`)
	cmd.WaitDelay = 50 * time.Millisecond
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := RunGroup(cmd); err != nil {
		t.Fatalf("err %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if !running(pid) {
		t.Error("what it left behind was ended")
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
