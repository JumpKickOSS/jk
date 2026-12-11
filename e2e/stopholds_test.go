package e2e

import (
	"os"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
)

// A daemon that has stopped leaves nothing running in the tree it served: the graph's exact pass
// that `jk code usages` starts in the background (a go listing in the Go module, compiling the
// standard library's export data on a cold build cache) is compiling when the daemon is told to
// stop; once the daemon's process has exited, every process it had running then is gone, and the
// tree is removed at once, with no retry. On Windows the stop killed the go command without its
// compiles, which kept working in the module's directory, and Windows refused to remove it.
func TestStoppedDaemonLeavesNothingInTheTree(t *testing.T) {
	e := newEnv(t)
	if processTable() == nil {
		t.Skip("the process table is not read on this platform")
	}
	e.coldGoCache()
	dir := fixture(t, "routes")
	if r := e.jk(dir, "code", "usages", "route:GET /api/orders/{id}"); r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	jkd := transport.ReadPID(transport.Paths(e.home))
	if jkd <= 0 {
		t.Fatal("no daemon pid")
	}
	compiling := func(ps []procEntry) bool {
		for _, p := range ps {
			if strings.TrimSuffix(strings.ToLower(p.comm), ".exe") == "compile" {
				return true
			}
		}
		return false
	}
	var below []procEntry
	for deadline := time.Now().Add(30 * time.Second); !compiling(below); below = descendants(jkd) {
		if time.Now().After(deadline) {
			t.Fatalf("the daemon's exact pass never compiled (its processes: %v): the test proves nothing", below)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("the daemon's processes at its stop: %v", below)
	running := make([]proc.Owner, len(below))
	for i, p := range below {
		running[i] = proc.OwnerOf(p.pid)
	}
	e.stopDaemon()
	for i, o := range running {
		if o.StartMillis > 0 && o.Alive() {
			t.Errorf("%s (pid %d), which the daemon had running at its stop, outlived it", below[i].comm, o.PID)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("the tree is held after the daemon's stop: %v", err)
	}
}
