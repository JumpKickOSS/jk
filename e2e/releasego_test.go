package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A release of a project whose pack installs nothing builds it and runs its tests, then tags the
// version and moves on; one whose tests fail is not cut. It stopped at "nothing to install".
func TestGoRelease(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	e := newEnv(t)
	dir := fixture(t, "tiny")
	write(t, filepath.Join(dir, "jk.toml"), "name = \"tiny\"\nversion = \"0.1.0\"\n")
	write(t, filepath.Join(dir, "jk_released_test.go"), "package tiny\n\nimport \"testing\"\n\nfunc TestReleased(t *testing.T) { t.Fatal(\"not ready\") }\n")
	releaseGit(t, e, dir, "init", "-q", "-b", "main")
	releaseGit(t, e, dir, "config", "user.name", "Ada")
	releaseGit(t, e, dir, "config", "user.email", "ada@example.invalid")
	releaseGit(t, e, dir, "config", "commit.gpgsign", "false")
	releaseGit(t, e, dir, "config", "tag.gpgsign", "false")
	releaseGit(t, e, dir, "add", "-A")
	releaseGit(t, e, dir, "commit", "-q", "-m", "Start")

	if r := e.jk(dir, "--no-ansi", "release"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "TestReleased") {
		t.Errorf("a release whose tests fail was cut, or its test is not named: %s", r)
	}
	if got := releaseGit(t, e, dir, "tag", "--list"); got != "" {
		t.Fatalf("a release whose tests fail is tagged %s", got)
	}

	write(t, filepath.Join(dir, "jk_released_test.go"), "package tiny\n\nimport \"testing\"\n\nfunc TestReleased(t *testing.T) {}\n")
	releaseGit(t, e, dir, "commit", "-q", "-am", "Ready")
	head := releaseGit(t, e, dir, "rev-parse", "HEAD")
	r := e.jk(dir, "--no-ansi", "release")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Released 0.1.0, tag v0.1.0, next 0.1.1") {
		t.Fatalf("jk release: %s", r)
	}
	if got := releaseGit(t, e, dir, "rev-list", "-n", "1", "v0.1.0"); got != head {
		t.Errorf("the tag is on %s, want %s", got, head)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "jk.toml")); !strings.Contains(string(b), `version = "0.1.1"`) {
		t.Errorf("jk.toml did not move on: %s", b)
	}
}
