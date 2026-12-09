package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// resultsWholeWhenTheBuildReturns: a build's jk-results.md is whole the moment jk build returns: its stale-anchor section is in
// the file as the run settled, read at once, build after build, and a jk clean straight after a
// build removes the output tree (no writer holds it, none makes it again). In a graph-active
// workspace the section says the check is running and names jk-anchors.md, which then appears
// whole for a build nobody cleaned after (and in jk results), and never in a tree a clean
// removed.
func resultsWholeWhenTheBuildReturns(t *testing.T, e *env, trace traceSince) {
	dir := fixture(t, "anchors")
	results, anchors := e.out(dir, "jk-results.md"), e.out(dir, "jk-anchors.md")
	// A soak: four builds of each kind by default, twenty under -tags slow, or as
	// JK_E2E_WHOLE_RUNS says (even: every second build is cleaned after, the last among them).
	n := 4
	if slowTests {
		n = 20
	}
	if s := os.Getenv("JK_E2E_WHOLE_RUNS"); s != "" {
		n, _ = strconv.Atoi(s)
	}
	clean := func(i int) {
		t.Helper()
		if r := e.jk(dir, "clean"); r.code != 0 {
			t.Fatalf("clean straight after build %d: %s", i, r)
		}
		if _, err := os.Stat(results); !os.IsNotExist(err) {
			t.Fatalf("clean straight after build %d left the results file (%v)", i, err)
		}
	}
	for i := range n {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("build %d: %s", i, r)
		}
		b, err := os.ReadFile(results)
		if err != nil || !strings.Contains(string(b), "## Stale anchors not checked") {
			t.Fatalf("build %d's results, read as jk build returned, lack the section (%v):\n%s", i, err, b)
		}
		if i%2 == 1 {
			clean(i)
		}
	}

	if r := e.jk(dir, "code", "find", "main"); r.code != 0 {
		t.Fatalf("code find: %s", r)
	}
	written := func() int { return trace.count("afterJob.anchors") }
	for i := range n {
		if r := e.jk(dir, "build"); r.code != 0 {
			t.Fatalf("active build %d: %s", i, r)
		}
		b, err := os.ReadFile(results)
		if err != nil || !strings.Contains(string(b), "## Stale anchors being checked") || !strings.Contains(string(b), anchors) {
			t.Fatalf("active build %d's results, read as jk build returned, do not say the check runs and where (%v):\n%s", i, err, b)
		}
		if i%2 == 1 {
			clean(i) // while the check may still run
		}
	}
	// Every active build's check finishes; the last build was cleaned after, so its check found
	// the output tree gone and left it so.
	for deadline := time.Now().Add(2 * time.Minute); written() < n; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d checks finished", written(), n)
		}
	}
	if _, err := os.Stat(filepath.Dir(results)); !os.IsNotExist(err) {
		t.Errorf("the output tree came back after a clean (%v)", err)
	}
	// One more build, nobody cleans: its check's result appears whole.
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("last build: %s", r)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(50 * time.Millisecond) {
		b, _ := os.ReadFile(anchors)
		if strings.Contains(string(b), "# Stale anchors after build") && strings.Contains(string(b), "## No stale anchors") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no anchors file after the last build:\n%s", b)
		}
	}
	// jk results prints the check's result after the results it completes.
	if r := e.jk(dir, "results"); r.code != 0 || !strings.Contains(r.stdout, "## Stale anchors being checked") || !strings.Contains(r.stdout, "## No stale anchors") {
		t.Errorf("jk results after the check: %s", r)
	}
}
