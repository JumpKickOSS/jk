package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
)

// slowTool runs the tool it is given (go's -toolexec) after a pause, so a go command's tools are
// running, each in the go command's working directory, for as long as a test needs.
const slowTool = `package main

import (
	"os"
	"os/exec"
	"time"
)

func main() {
	time.Sleep(time.Minute)
	cmd := exec.Command(os.Args[1], os.Args[2:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
}
`

// A daemon that has stopped leaves nothing running in the tree it served: the graph's exact pass
// that `jk code usages` starts in the background (go/packages' go list in the Go module, whose
// tools run in the module's directory, here each held a minute by a -toolexec) is under way when
// the daemon is told to stop; once the daemon's process has exited, every process it had running
// then is gone and the tree is removed at once, with no retry. On Windows the stop killed the go
// command without its tools, which kept working in the module's directory, and Windows refused to
// remove it.
func TestStoppedDaemonLeavesNothingInTheTree(t *testing.T) {
	e := newEnv(t)
	if rows, _ := processTable(); rows == nil {
		t.Skip("the process table is not read on this platform")
	}
	src := t.TempDir()
	write(t, filepath.Join(src, "go.mod"), "module slowtool\n\ngo 1.22\n")
	write(t, filepath.Join(src, "main.go"), slowTool)
	tool := filepath.Join(t.TempDir(), exe("slowtool"))
	build := exec.Command("go", "build", "-o", tool, ".")
	build.Dir, build.Env = src, e.vars
	if b, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the slow tool: %v\n%s", err, b)
	}
	e.vars = append(e.vars, "GOFLAGS=-toolexec="+tool)
	dir := fixture(t, "routes")
	if r := e.jk(dir, "code", "usages", "route:GET /api/orders/{id}"); r.code != 0 {
		t.Fatalf("jk code usages: %s", r)
	}
	jkd := transport.ReadPID(transport.Paths(e.home))
	if jkd <= 0 {
		t.Fatal("no daemon pid")
	}
	held := func(ps []procEntry) bool {
		for _, p := range ps {
			if strings.TrimSuffix(strings.ToLower(p.comm), ".exe") == "slowtool" {
				return true
			}
		}
		return false
	}
	var below []procEntry
	for deadline := time.Now().Add(30 * time.Second); !held(below); below = descendants(jkd) {
		if time.Now().After(deadline) {
			t.Fatalf("the daemon's exact pass ran no tool (its processes: %v): the test proves nothing", below)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("the daemon's processes at its stop: %v", below)
	// Each as the walk read it, created after the daemon and below it: the cleanup stops only
	// those, and only while their pid still names them.
	running := make([]proc.Owner, len(below))
	for i, p := range below {
		running[i] = p.owner()
	}
	t.Cleanup(func() {
		for _, o := range running {
			if o.StartMillis > 0 && o.Alive() {
				proc.StopOwner(o)
			}
		}
	})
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
