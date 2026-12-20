package front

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

// quick is how long a call that must not wait may take: far over any honest answer on any load,
// far under the wait it must not make (another workspace's job, which never ends here). What such
// a case proves is whether the call waited, not its wall.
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

// waitUntilOrError is waitUntil for a goroutine other than the test's: it reports a hang with
// t.Error and says whether cond came to hold.
func waitUntilOrError(t testing.TB, what string, cond func() bool) bool {
	t.Helper()
	for deadline := time.Now().Add(hungAfter); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Error(hung(what))
			return false
		}
	}
	return true
}
