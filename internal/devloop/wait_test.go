package devloop

import (
	"os"
	"strings"
	"time"
)

// hungAfter ends a wait whose event never came: a backstop that only ends a hung test, never a
// bound on how long the work may take. Every wait it ends returns as soon as what it waits for
// happens (a value on a channel, a state, a process's exit, a line of output), so on an idle
// machine it costs nothing; on a loaded one the work is slow and the wait is long, and that is
// not a failure. A product limit on how long something may take belongs in a test that
// measures it, not here.
const hungAfter = 5 * time.Minute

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
