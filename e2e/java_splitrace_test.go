package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
)

// A Java suite split over two test JVMs whose classes race on a file in the working directory the
// JVMs share (javatest.RaceClass, as assertj-core's converter tests race): what a person and an
// agent read of it. jk test is green, says which class passed only when run apart, counts it in
// the summary ("passed only on a rerun") and in the run's record; which classes a later run keeps
// together or apart is context, in the agent channel only. How the pack splits, reruns and keeps
// classes together is packs/java's TestJavaSplitRaceRunsApart.
func TestJavaSplitRaceSaidAndCounted(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	// Enough test classes for the cold split's two JVMs (one per 40 test sources) and walls enough
	// (8 s of test time) that later runs split too.
	for i := range 80 {
		name := fmt.Sprintf("Filler%02dTest", i)
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"),
			"package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass "+name+" {\n    @Test\n    void passes() throws Exception {\n        Thread.sleep(100);\n    }\n}\n")
	}
	for _, pair := range [][2]string{{"RaceOneTest", "RaceTwoTest"}, {"RaceTwoTest", "RaceOneTest"}} {
		write(t, filepath.Join(dir, "src/test/java/com/example/"+pair[0]+".java"), javatest.RaceClass(pair[0], pair[1]))
	}
	// The two race; the second writer wins and the loser passes alone, on a rerun.
	r := firstJavaBuild(t, e, dir, "test")
	out := r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	for _, want := range []string{"passed when run apart from the other test JVMs", "com.example.Race", "1 test container passed only on a rerun"} {
		if !strings.Contains(out, want) {
			t.Errorf("jk test output lacks %q:\n%s", want, out)
		}
	}
	if r = e.jk(dir, "-O", "jsonl", "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, `"passedOnRerun":1`) {
		t.Errorf("history show 1 -O jsonl does not count the rerun: %s", r)
	}
	if r = e.jk(dir, "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, "1 passed on a rerun") {
		t.Errorf("history show 1 does not say the rerun: %s", r)
	}

	// Which classes a run keeps together or apart, as an earlier run found, is context (that run
	// warned): the agent channel says it, a person's terminal only under -v.
	r = e.jk(dir, "test", "--rerun")
	out = r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk test --rerun: %s", r)
	}
	for _, context := range []string{"kept together in one test JVM beside the others", "kept apart from the other test JVMs"} {
		if strings.Contains(out, context) {
			t.Errorf("the second run shows a person what an earlier run already warned of (%q):\n%s", context, out)
		}
	}
	if r = e.jk(dir, "-O", "jsonl", "test", "--rerun"); r.code != 0 ||
		!strings.Contains(r.stdout, "kept together in one test JVM beside the others") && !strings.Contains(r.stdout, "kept apart from the other test JVMs") {
		t.Errorf("the third run's -O jsonl does not say which classes it kept together or apart: %s", r)
	}
}
