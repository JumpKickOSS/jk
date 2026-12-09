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
	t.Parallel()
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
	// Lines already in the pipe drain: the count stands still for 50 ms.
	n := lines.Load()
	for i := 0; ; i++ {
		time.Sleep(50 * time.Millisecond)
		m := lines.Load()
		if m == n {
			break
		}
		if i == 40 {
			t.Fatalf("the paused child still writes: %d lines in the last 50 ms", m-n)
		}
		n = m
	}
	time.Sleep(100 * time.Millisecond) // five turns of the child's loop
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
