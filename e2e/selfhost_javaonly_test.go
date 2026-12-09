//go:build bench && linux

package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSelfHostJavaOnly runs TestSelfHostJavaTree's timed steps through the Java-only jk that
// packs/java/build-home.sh pins (the released 0.60.0 that builds the pack), on the same tree and
// the same machine, and records them as the selfhost.*.java-only.wall metrics. The performance
// gate holds jkd's figures to these where they were measured (e2e/perf-budgets.toml, `against`):
// on a CI runner unlike the workstation the budgets were set on, jkd is judged against the
// Java-only jk on that runner, by the same ratio as the workstation budget allows over the
// workstation's Java-only figure.
//
// The steps: a cold build (the store primed, nothing from the action cache); the ABI edit in
// shared/host that TestSelfHostJavaTree makes, on the warm engine; then the engine stopped and a
// body edit, which starts it again. That last one stands in for jkd's body edit after its host
// idled out (the Java-only jk's own compiler idle-out is 15 minutes): it also pays the engine's
// start, so it errs in jkd's favour.
//
//	JK_E2E_SELFHOST_OLD=<build home> go test -tags bench ./e2e -run 'TestSelfHostJavaOnly$' -v -timeout 60m
//
// The build home is copied, never written; CI's selfhost job hands it the one it restored.
func TestSelfHostJavaOnly(t *testing.T) {
	tmpl := os.Getenv("JK_E2E_SELFHOST_OLD")
	if tmpl == "" {
		t.Skip("set JK_E2E_SELFHOST_OLD to a directory packs/java/build-home.sh made")
	}
	src := rtSource(t)
	tree := filepath.Join(shortTempDir(t), "tree")
	sys := jvmTreeOldFrom(t, tmpl, src, tree, nil)
	defer sys.stop()
	unlock := rtLock(t)
	defer unlock()

	run := func(name string, args ...string) time.Duration {
		t.Helper()
		c := exec.Command(sys.jk, args...)
		c.Dir, c.Env = tree, sys.vars
		var o bytes.Buffer
		c.Stdout, c.Stderr = &o, &o
		t0 := time.Now()
		err := c.Run()
		wall := time.Since(t0)
		if err != nil {
			t.Fatalf("Java-only jk, %s: %v\n%s", name, err, tail(o.String(), 40))
		}
		t.Logf("Java-only jk, %s: %v (load %s)", name, wall.Round(time.Millisecond), loadAvg())
		return wall
	}
	incremental := []string{"-x", "-u", "build", "-S"}

	metric(t, "selfhost.cold.java-only.wall", run("cold build", sys.argv("build", nil)...).Seconds(), "s")

	hashing := filepath.Join(tree, filepath.FromSlash(rtHashing))
	b, err := os.ReadFile(hashing)
	if err != nil {
		t.Fatal(err)
	}
	// TestSelfHostJavaTree's ABI edit: a new public method in shared/host.
	i := strings.LastIndex(string(b), "}")
	abi := string(b[:i]) + "    public static int jkdSelfHostProbe() {\n        return 1;\n    }\n}\n"
	write(t, hashing, abi)
	metric(t, "selfhost.abi-edit.java-only.wall", run("ABI edit in shared/host", incremental...).Seconds(), "s")

	sys.stop()
	write(t, hashing, strings.Replace(abi, "return ", "return   ", 1)) // a body edit
	metric(t, "selfhost.body-edit-after-idle.java-only.wall",
		run("body edit, the engine started again", incremental...).Seconds(), "s")
}
