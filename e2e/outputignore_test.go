package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOutputTreeIgnoredByGitAndRipgrep: after a build, a project's target/ ignores itself, so
// git status and ripgrep (an agent's Grep and Glob) skip jk's output with no line in the
// project's .gitignore.
func TestOutputTreeIgnoredByGitAndRipgrep(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "jk.toml"), "[go]\nvet = true\n")
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md")); err != nil || !strings.Contains(string(b), "tiny") {
		t.Fatalf("target/jk-results.md does not name the module, or is missing: %v", err)
	}
	// A clean takes the tree, and the next build marks it again.
	if r := e.jk(dir, "clean"); r.code != 0 {
		t.Fatalf("clean: %s", r)
	}
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build after clean: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, "target", ".gitignore")); err != nil {
		t.Fatalf("no target/.gitignore after clean and build: %v", err)
	}
	env := append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	for _, args := range [][]string{{"init", "-q"}, {"status", "--porcelain", "--untracked-files=all"}} {
		cmd := exec.Command(git, args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		if args[0] == "status" && (strings.Contains(string(out), "target") || !strings.Contains(string(out), "go.mod")) {
			t.Errorf("git status lists jk's output:\n%s", out)
		}
	}
	if rg, err := exec.LookPath("rg"); err == nil {
		// The results file names the module; ripgrep finds it only in the sources.
		cmd := exec.Command(rg, "-l", "--hidden", "-g", "!.git", "tiny")
		cmd.Dir = dir
		out, _ := cmd.Output()
		if strings.Contains(string(out), "target") || !strings.Contains(string(out), "go.mod") {
			t.Errorf("rg -l tiny:\n%s", out)
		}
	} else {
		t.Log("no rg on PATH: git checked alone")
	}
}
