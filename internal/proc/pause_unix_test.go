//go:build !windows

package proc

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// Pause stops a child's whole group (here a shell and the sleeps it starts); Continue resumes it.
func TestPauseAndContinue(t *testing.T) {
	var lines atomic.Int64
	p, err := Start(context.Background(), Spec{Argv: []string{"sh", "-c", "while :; do echo tick; sleep 0.02; done"},
		Stdout: func(string) { lines.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Kill()
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("output", func() bool { return lines.Load() > 2 })
	if err := Pause(p.PID()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond) // lines already in the pipe drain
	n := lines.Load()
	time.Sleep(300 * time.Millisecond)
	if got := lines.Load(); got != n {
		t.Errorf("paused child wrote %d lines", got-n)
	}
	if err := Continue(p.PID()); err != nil {
		t.Fatal(err)
	}
	waitFor("output after Continue", func() bool { return lines.Load() > n+2 })
	if Pause(0) == nil {
		t.Error("Pause(0) succeeded")
	}
}
