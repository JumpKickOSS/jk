package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

// The comparison counts only package-stage steps that came to a result, matches outputs by
// member, step and name, and calls an output missing on either side a mismatch.
func TestCompareOutputs(t *testing.T) {
	run := func(jar, sources string) protocol.ExplainResult {
		return protocol.ExplainResult{Steps: []protocol.ExplainedRun{
			{Member: "app", Step: "app:jar", Stage: "package", Status: "succeeded", Outputs: []protocol.StepOutput{{Name: "jar", Digest: jar}}},
			{Member: "app", Step: "app:sources", Stage: "package", Status: "cached", Outputs: []protocol.StepOutput{{Name: "sources", Digest: sources}}},
			{Member: "app", Step: "app:compile", Stage: "compile", Status: "succeeded", Outputs: []protocol.StepOutput{{Name: "classes", Digest: "c1"}}},
			{Member: "app", Step: "app:dist", Stage: "package", Status: "failed", Outputs: []protocol.StepOutput{{Name: "zip", Digest: "z"}}},
		}}
	}
	rows := compareOutputs(packaged(run("j1", "s1")), packaged(run("j1", "s1")))
	if len(rows) != 2 || !rows[0].Match || !rows[1].Match {
		t.Fatalf("the same run: %+v", rows)
	}
	rows = compareOutputs(packaged(run("j1", "s1")), packaged(run("j2", "s1")))
	if rows[0].Match || rows[0].Existing != "j1" || rows[0].Rebuilt != "j2" || !rows[1].Match {
		t.Errorf("a changed jar: %+v", rows)
	}
	extra := run("j1", "s1")
	extra.Steps = append(extra.Steps, protocol.ExplainedRun{Member: "lib", Step: "lib:jar", Stage: "package", Status: "succeeded", Outputs: []protocol.StepOutput{{Name: "jar", Digest: "l"}}})
	rows = compareOutputs(packaged(run("j1", "s1")), packaged(extra))
	if len(rows) != 3 || rows[2].Match || rows[2].Existing != "" {
		t.Errorf("an output only the rebuild made: %+v", rows)
	}
}

// The run before may be jk run's or some members': the steps both runs had are compared, the
// others named; an output one of the two lost in a step both had is still a mismatch.
func TestComparableSteps(t *testing.T) {
	step := func(member, name, output string) protocol.ExplainedRun {
		return protocol.ExplainedRun{Member: member, Step: name, Stage: "package", Status: "succeeded", Outputs: []protocol.StepOutput{{Name: output, Digest: "d"}}}
	}
	of := func(steps ...protocol.ExplainedRun) map[[3]string]string {
		return packaged(protocol.ExplainResult{Steps: steps})
	}
	jar, launch, lib := step("app", "app:jar", "jar"), step("app", "app:launch", "program"), step("lib", "package", "jar")
	for _, c := range []struct {
		name    string
		was, is map[[3]string]string
		rows    int
		differ  int
		notBoth []string
	}{
		{"after a build", of(jar, lib), of(jar, lib), 2, 0, nil},
		{"after jk run", of(jar, launch), of(jar), 1, 0, []string{"app:launch"}},
		{"after a build of one member", of(jar), of(jar, lib), 1, 0, []string{"lib: package"}},
		{"nothing in common", of(launch), of(jar), 0, 0, []string{"app:jar", "app:launch"}},
		{"an output lost", of(jar, step("app", "app:jar", "sources")), of(jar), 2, 1, nil},
	} {
		was, is, left := comparable(c.was, c.is)
		rows := compareOutputs(was, is)
		differ := 0
		for _, r := range rows {
			if !r.Match {
				differ++
			}
		}
		if len(rows) != c.rows || differ != c.differ || !slices.Equal(left, c.notBoth) {
			t.Errorf("%s: %d rows, %d differ, not compared %v; want %d, %d, %v", c.name, len(rows), differ, left, c.rows, c.differ, c.notBoth)
		}
	}
}

// The scratch copy leaves .git and every manifest's output tree behind, and keeps the rest.
func TestCopySourceTree(t *testing.T) {
	src := t.TempDir()
	for _, f := range []string{"jk.toml", "src/A.java", ".git/HEAD", "target/x.jar", "lib/jk.toml", "lib/target/y.jar", "docs/target/keep.txt", ".jk/scripts/gen.java"} {
		p := filepath.Join(src, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if err := copySourceTree(src, dst); err != nil {
		t.Fatal(err)
	}
	for f, want := range map[string]bool{"jk.toml": true, "src/A.java": true, ".git/HEAD": false, "target/x.jar": false, "lib/jk.toml": true, "lib/target/y.jar": false, "docs/target/keep.txt": true, ".jk/scripts/gen.java": true} {
		_, err := os.Stat(filepath.Join(dst, filepath.FromSlash(f)))
		if (err == nil) != want {
			t.Errorf("%s copied: %v, want %v", f, err == nil, want)
		}
	}
}
