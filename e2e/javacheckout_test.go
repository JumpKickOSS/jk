package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A second checkout of a project takes the first one's compile and test results from the cache, and
// every file and message it gets names its own sources, never the first one's.
func TestJavaCachedWarningsNameThePresentCheckout(t *testing.T) {
	e := javaEnv(t)
	project := func(dir string) string {
		writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"raw\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.javac]\nargs = [\"-Xlint:all\"]\n")
		writeAll(t, filepath.Join(dir, "src/main/java/p/Raw.java"), "package p;\n\npublic class Raw {\n    public java.util.List names() {\n        return null;\n    }\n}\n")
		return dir
	}
	first, second := project(filepath.Join(t.TempDir(), "first")), project(filepath.Join(t.TempDir(), "second"))
	if r := firstJavaBuild(t, e, first, "build"); r.code != 0 {
		t.Fatalf("the first checkout: %s", r)
	}
	r := e.jk(second, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("the second checkout: %s", r)
	}
	if strings.Contains(r.stdout, first) {
		t.Errorf("the replay names %s:\n%s", first, r.stdout)
	}
	replayed := false
	for _, ev := range events(t, r.stdout) {
		dg, _ := ev["diagnostic"].(map[string]any)
		loc, _ := dg["location"].(map[string]any)
		if file, _ := loc["file"].(string); file != "" && dg["replayedFrom"] != nil {
			replayed = true
			if !filepath.IsAbs(file) {
				file = filepath.Join(second, file)
			}
			if _, err := os.Stat(file); err != nil || !strings.HasPrefix(file, second) {
				t.Errorf("a warning is at %s (%v), want a file of %s", file, err, second)
			}
		}
	}
	if !replayed {
		t.Errorf("no warning was replayed:\n%s", r.stdout)
	}
	report, err := os.ReadFile(e.out(second, "compile-diagnostics.jsonl"))
	if err != nil || strings.Contains(string(report), first) || !strings.Contains(string(report), filepath.ToSlash(second)) {
		t.Errorf("the report of the second checkout (%v):\n%s", err, report)
	}
}
