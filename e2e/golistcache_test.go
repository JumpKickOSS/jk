package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A package written into a directory that held no Go file (docs, scripts, a suite's output) is in
// the next plan of the same engine, with nothing else touched and nothing importing it: only the
// directory it is written in moves. jk test -S of it runs its tests, and a main package there is
// installed by the next jk build.
func TestGoPackageInGoLessDirectoryIsPlanned(t *testing.T) {
	e := newEnv(t)
	dir := filepath.Join(t.TempDir(), "m")
	for _, d := range []string{"lib/out/deep", "tools/cmd"} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/m\n\ngo 1.25\n")
	write(t, filepath.Join(dir, "lib", "lib.go"), "package lib\n\nfunc F() int { return 1 }\n")
	write(t, filepath.Join(dir, "lib", "lib_test.go"), "package lib\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n")
	write(t, filepath.Join(dir, "lib", "out", "deep", "chart.tgz"), "x\n")
	write(t, filepath.Join(dir, "tools", "cmd", "README"), "x\n")
	for _, verb := range []string{"build", "test"} {
		if r := e.jk(dir, verb); r.code != 0 {
			t.Fatalf("jk %s: %s", verb, r)
		}
	}

	write(t, filepath.Join(dir, "lib", "out", "deep", "deep.go"), "package deep\n")
	write(t, filepath.Join(dir, "lib", "out", "deep", "deep_test.go"),
		"package deep\n\nimport \"testing\"\n\nfunc TestDeepFails(t *testing.T) { t.Fatal(\"deep ran\") }\n")
	r := e.jk(dir, "test", "-S", "example.com/m/lib/out/deep")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "TestDeepFails") {
		t.Errorf("jk test -S of a package new in a Go-less directory did not run its failing test: %s", r)
	}

	// jk build runs the tests too: the failing one has done its work.
	if err := os.Remove(filepath.Join(dir, "lib", "out", "deep", "deep_test.go")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "tools", "cmd", "main.go"), "package main\n\nfunc main() {}\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	bin := "cmd"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if _, err := os.Stat(e.out(dir, "go", "bin", runtime.GOOS+"-"+runtime.GOARCH, bin)); err != nil {
		t.Errorf("jk build did not install the main package new in a Go-less directory: %v", err)
	}
}
