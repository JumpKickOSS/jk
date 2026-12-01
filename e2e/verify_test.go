package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaVerify is jk verify through the real jk and jkd, the cases of the Java engine's
// VerifyBuildCommandTest: before any build there is nothing to compare (exit 66); after jk build
// -S the scratch rebuild (every action redone, from a copy without target/ or .git) makes every
// package-stage output again byte for byte, for each member of a workspace; a source edited since
// the build is a mismatch (exit 1); the scratch copy is gone afterwards.
func TestJavaVerify(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	if r := e.jk(dir, "verify"); r.code != 66 {
		t.Errorf("jk verify before any build: %s", r)
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	r := e.jk(dir, "verify")
	if r.code != 0 || !strings.Contains(r.stdout, "Reproducible") {
		t.Fatalf("jk verify after jk build -S: %s", r)
	}
	t.Logf("jk verify: %v\n%s", r.wall, r.stdout)
	for _, m := range []string{"lib", "service", "app"} {
		if !strings.Contains(r.stdout, "ok        "+m+": java:jar "+m+"-1.0.0-SNAPSHOT.jar") {
			t.Errorf("member %s's jar was not compared:\n%s", m, r.stdout)
		}
	}
	// The rebuild redoes every action: none is a cache hit.
	r = e.jk(dir, "-O", "jsonl", "verify")
	if r.code != 0 || !strings.Contains(r.stdout, `"mismatches":0`) {
		t.Fatalf("jk -O jsonl verify: %s", r)
	}
	st := stepStatuses(t, r.stdout)
	if len(st) == 0 {
		t.Errorf("the rebuild reported no steps:\n%s", r.stdout)
	}
	for step, status := range st {
		if status != "succeeded" {
			t.Errorf("the rebuild's %s was %s, want succeeded (redone)", step, status)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(e.home, "cache", "verify-*")); len(left) != 0 {
		t.Errorf("the scratch copy was left: %v", left)
	}
	// An edit the build has not seen: the rebuild's jar differs.
	var src string
	_ = filepath.Walk(filepath.Join(dir, "lib", "src", "main"), func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && !fi.IsDir() && strings.HasSuffix(p, ".java") && src == "" {
			src = p
		}
		return nil
	})
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, src, string(b)+"\n// changed since the build\nclass VerifyExtra {}\n")
	r = e.jk(dir, "verify")
	if r.code != 1 || !strings.Contains(r.stdout, "MISMATCH  lib: java:jar lib-1.0.0-SNAPSHOT.jar") || !strings.Contains(r.stderr, "not reproducible") {
		t.Errorf("jk verify after an unbuilt edit: %s", r)
	}
	r = e.jk(dir, "-O", "jsonl", "verify")
	if r.code != 1 || !strings.Contains(r.stdout, `"verify-output"`) || !strings.Contains(r.stdout, `"match":false`) {
		t.Errorf("jk -O jsonl verify: %s", r)
	}
}
