//go:build unix

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// jk watch run stops what the program started with it (a wrapper script's server), says when a
// program ends by itself, and passes its output on.
func TestWatchedProgramStopsItsTree(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	var mu sync.Mutex
	var notes []string
	w := &watchedProgram{note: func(s string) { mu.Lock(); notes = append(notes, s); mu.Unlock() }}
	noted := func(sub string) bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(strings.Join(notes, "\n"), sub)
	}
	wait := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("no %s; notes %q", what, notes)
			}
		}
	}
	script := `sleep 300 & echo $! > "` + pidFile + `.new"; mv "` + pidFile + `.new" "` + pidFile + `"; wait`
	if err := w.start("server", []string{"sh", "-c", script}, os.Environ(), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	pid := 0
	wait("child", func() bool {
		b, _ := os.ReadFile(pidFile)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		return pid > 0
	})
	w.stop()
	wait("end of the program's child", func() bool { return syscall.Kill(pid, 0) != nil })
	if noted("exited") {
		t.Errorf("a stop was told as an exit: %q", notes)
	}
	var out, errOut bytes.Buffer
	if err := w.start("tool", []string{"sh", "-c", "echo hello; echo oops >&2; exit 3"}, os.Environ(), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	wait("word of the exit", func() bool { return noted("tool exited (3)") })
	w.stop()
	if out.String() != "hello\n" || errOut.String() != "oops\n" {
		t.Errorf("stdout %q, stderr %q", out.String(), errOut.String())
	}
}
