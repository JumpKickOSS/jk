package e2e

import (
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// Workspaces built one after another keep at most the daemon's bound of idle Java hosts (two by
// default: the last workspace built and the one before), and daemon/status lists every running
// host with the workspace it serves (ticket JK-4FR0Y: 49 builds of 46 examples left 51 idle hosts,
// 7.4 GiB, while status named one). The first workspace's next build starts its host again and
// succeeds. Skips, before building anything, with no assembled pack or no JDK 25 (javaEnv).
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
	hosts := func() []string {
		var ws []string
		for _, p := range e.daemonStatus().Packs {
			if p.Pack == "java" {
				if p.PID == 0 || p.Workspace == "" {
					t.Fatalf("a java host listed with no pid or workspace: %+v", p)
				}
				ws = append(ws, p.Workspace)
			}
		}
		slices.Sort(ws)
		return ws
	}
	want := slices.Sorted(slices.Values(roots[1:]))
	waitHosts := func(want []string, what string) {
		t.Helper()
		var got []string
		for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
			if got = hosts(); slices.Equal(got, want) {
				return
			}
		}
		t.Fatalf("%s: java hosts serve %q, want %q", what, got, want)
	}
	waitHosts(want, "three workspaces built in turn")

	r := e.jk(roots[0], "build")
	if r.code != 0 {
		t.Fatalf("the first workspace again, its host retired: %s", r)
	}
	waitHosts(slices.Sorted(slices.Values([]string{roots[0], roots[2]})), "the first workspace built again")
	if st := e.daemonStatus(); st.Memory.LeasedBytes > st.Memory.BudgetBytes && st.Memory.OverBudget == "" {
		t.Errorf("leased %d of a %d budget, and status says nothing of why", st.Memory.LeasedBytes, st.Memory.BudgetBytes)
	}
}
