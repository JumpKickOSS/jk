package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// tsUsagesOfTotal asks for the uses of total() in a tsGraphProject: whether the answer is from
// the exact tier with the namespace use bound, its summary record, and what jk printed.
func tsUsagesOfTotal(t *testing.T, e *env, dir string) (exact bool, sum map[string]any, out string) {
	t.Helper()
	r, recs := jsonlRecords(t, e, dir, 0, "code", "usages", "total")
	const total = "ts . . . `src/shapes`/total()."
	bound := false
	for _, rec := range recs {
		switch rec["type"] {
		case "graph-site":
			if rec["target"] == total && fmt.Sprintf("%v:%v", rec["file"], rec["line"]) == "src/use.ts:8" && rec["grade"] == "bound" {
				bound = true
			}
		case "graph-usages":
			sum = rec
		}
	}
	return sum != nil && sum["tier"] != "syntactic" && bound, sum, r.stdout
}

// tsExactTotal fails t unless the uses of total() are answered from the exact tier.
func tsExactTotal(t *testing.T, e *env, dir, when string) {
	t.Helper()
	if exact, sum, out := tsUsagesOfTotal(t, e, dir); !exact {
		t.Fatalf("%s: the answer is not exact (summary %v):\n%s\n%s", when, sum, out, e.jkdLogTail())
	}
}

// tsExactSoon asks for the uses of total() until the answer is exact, as an agent told to ask
// again does: no answer on the way may say the pass failed. It returns how long the exact
// answer took from the first question.
func tsExactSoon(t *testing.T, e *env, dir, when string) time.Duration {
	t.Helper()
	start := time.Now()
	for {
		exact, sum, out := tsUsagesOfTotal(t, e, dir)
		if note := fmt.Sprint(sum["note"]); strings.Contains(note, "failed") || strings.Contains(note, "not bound") {
			t.Fatalf("%s: the exact pass failed: %s\n%s", when, note, e.jkdLogTail())
		}
		if exact {
			return time.Since(start)
		}
		if time.Since(start) > 2*time.Minute {
			t.Fatalf("%s: no exact answer after 2 minutes:\n%s\n%s", when, out, e.jkdLogTail())
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// npmCI installs dir's node_modules from the seed's cache with npm itself, as a project a person
// cloned and installed is before jk ever ran on it.
func npmCI(t *testing.T, e *env, dir string) {
	t.Helper()
	if r := e.run(dir, nil, "npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"); r.code != 0 {
		t.Fatalf("npm ci: %s", r)
	}
}

// A graph question before any build, on a fresh home and daemon, gets the exact tier of a
// TypeScript package: the pass resolves its Node as a build would (here from PATH), not only
// through what an earlier plan bound, and the first question waits for that pass (the answer's
// bound, graphsvc.DefaultAnswerWait), so its own answer is exact (JK-7Y9NK).
func TestNodeTSGraphExactBeforeAnyBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "first")
	npmCI(t, e, dir)
	start := time.Now()
	tsExactTotal(t, e, dir, "the first question, before any build")
	t.Logf("the first question answered exact in %v", time.Since(start).Round(time.Millisecond))
	tsExactTotal(t, e, dir, "a question after it")
}

// jk code status --refresh before any build, on a fresh home and daemon, starts an exact pass of
// a TypeScript package that lands, as a question does (JK-7Y9NK).
func TestNodeTSGraphStatusRefreshBeforeAnyBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "status")
	npmCI(t, e, dir)
	r := e.jk(dir, "code", "status", "--refresh")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "failed") || strings.Contains(r.stdout+r.stderr, "not bound") {
		t.Fatalf("code status --refresh: %s\n%s", r, e.jkdLogTail())
	}
	tsExactSoon(t, e, dir, "a question after the status refresh")
}

// A build of a workspace that is not graph-active, then a cache hit of its type-check under a new
// daemon, then a question: the exact facts come from the pass, whatever the check's record held
// (JK-7Y9NK).
func TestNodeTSGraphExactAfterCachedBuild(t *testing.T) {
	seed := tsHostSeed(t)
	e := tsHostEnv(t, seed)
	dir := tsGraphProject(t, seed, "cached")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s\n%s", r, e.jkdLogTail())
	}
	e.stopDaemon()
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("second build: %s\n%s", r, e.jkdLogTail())
	}
	tsExactTotal(t, e, dir, "a question after a cached build")
	e.stopDaemon()
	tsExactTotal(t, e, dir, "a question on a fresh daemon after the builds")
}
