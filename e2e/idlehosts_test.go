package e2e

import (
	"path/filepath"
	"testing"
)

// Workspaces built one after another are served by one Java host, the daemon's for its identity
// (JK-FWEA7; before it, ticket JK-4FR0Y: 49 builds of 46 examples left 51 idle hosts, 7.4 GiB),
// and daemon/status lists it once, with the workspace it served last. The first workspace's next
// build runs on that same process. Skips, before building anything, with no assembled pack or no
// JDK 25 (javaEnv).
func TestJavaIdleHostsBoundedAcrossWorkspaces(t *testing.T) {
	e := javaEnv(t)
	var roots []string
	for i := range 3 {
		dir := fixture(t, "javaapp")
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, real)
		var r result
		if i == 0 {
			r = firstJavaBuild(t, e, dir, "build")
		} else {
			r = e.jk(dir, "build")
		}
		if r.code != 0 {
			t.Fatalf("build %d: %s", i+1, r)
		}
	}
	type host struct {
		pid int
		ws  string
	}
	hosts := func() []host {
		var hs []host
		for _, p := range e.daemonStatus().Packs {
			if p.Pack == "java" {
				if p.PID == 0 || p.Workspace == "" {
					t.Fatalf("a java host listed with no pid or workspace: %+v", p)
				}
				hs = append(hs, host{p.PID, p.Workspace})
			}
		}
		return hs
	}
	got := hosts()
	if len(got) != 1 || got[0].ws != roots[2] {
		t.Fatalf("three workspaces built in turn: java hosts %+v, want one serving %s last", got, roots[2])
	}
	pid := got[0].pid

	r := e.jk(roots[0], "build")
	if r.code != 0 {
		t.Fatalf("the first workspace again: %s", r)
	}
	if got = hosts(); len(got) != 1 || got[0].pid != pid || got[0].ws != roots[0] {
		t.Fatalf("the first workspace built again: java hosts %+v, want pid %d serving %s last", got, pid, roots[0])
	}
	if st := e.daemonStatus(); st.Memory.LeasedBytes > st.Memory.BudgetBytes && st.Memory.OverBudget == "" {
		t.Errorf("leased %d of a %d budget, and status says nothing of why", st.Memory.LeasedBytes, st.Memory.BudgetBytes)
	}
}
