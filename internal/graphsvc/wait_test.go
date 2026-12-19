package graphsvc

import (
	"os"
	"strings"
	"time"
)

// hungAfter ends a wait whose event never came: a backstop that only ends a hung test, never a
// bound on how long the work may take. Every wait it ends is woken by the event it waits for (a
// pass's end, a background goroutine's end, a call), so on an idle machine it costs nothing; on a
// loaded one the work is slow and the wait is long, and that is not a failure. The merge gates
// ran these tests at a load of 18 to 75 on 24 CPUs, where a merge on its nice-19 thread gets a
// fraction of a percent of a CPU, and the 10 s these waits had was crossed
// (TestDeltaTornOrDamaged waiting for the writes of a 50-file tree, at a load of ~33). A product
// limit on how long something may take belongs in a test that measures it against the same
// machine at the same time, not here.
const hungAfter = 5 * time.Minute

// quick is how long an answer that must not wait may take: far over any honest answer on any
// load, far under the wait it must not make (an hour's AnswerWait or BuildWait, or a gate that
// is never opened). What such a case proves is whether the answer waited, not its wall.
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
