package pipeline

import (
	"os"
	"strings"
	"testing"
	"time"
)

// hungAfter ends a wait whose event never came: a backstop that only ends a hung test, never a
// bound on how long the work may take. Every wait it ends returns as soon as what it waits for
// happens (a value on a channel, a state, a process's exit, a line of output), so on an idle
// machine it costs nothing; on a loaded one the work is slow and the wait is long, and that is
// not a failure. A product limit on how long something may take belongs in a test that
// measures it, not here.
const hungAfter = 5 * time.Minute

// quick is how long something that must give up on a stall or a short product limit may take:
// far over any honest run on any load, far under the wait it must not make (a server that never
// answers, held for hungAfter). What such a case proves is whether it gave up, not its wall.
const quick = 30 * time.Second

// loadNote is the machine's load average for a failure message ("load 1.0 2.0 3.0"), empty where
// it is not read (only Linux has /proc/loadavg).
func loadNote() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return ""
	}
	f := strings.Fields(string(b))
	if len(f) < 3 {
		return ""
	}
	return " (load " + strings.Join(f[:3], " ") + ")"
}

// hung is the failure message of a wait for what that hungAfter ended.
func hung(what string) string {
	return "no " + what + " after " + hungAfter.String() + ": hung" + loadNote()
}

// waitRecv is the next value from ch, the test failed (on the test's goroutine) if none comes
// before hungAfter.
func waitRecv[T any](t testing.TB, ch <-chan T, what string) T {
	t.Helper()
	timer := time.NewTimer(hungAfter)
	defer timer.Stop()
	select {
	case v := <-ch:
		return v
	case <-timer.C:
		t.Fatal(hung(what))
		var zero T
		return zero
	}
}

// waitUntil polls cond until it holds, the test failed (on the test's goroutine) if it does not
// before hungAfter.
func waitUntil(t testing.TB, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(hungAfter); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(hung(what))
		}
	}
}
