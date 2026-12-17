package e2e

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitRepo makes a git repository of dir with one commit tagged tag, by the system git with no
// configuration of the account's, and answers its file:// URL and a git runner in it.
func gitRepo(t *testing.T, e *env, dir, tag string) (string, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git on PATH")
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+e.user, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "lib")
	git("tag", tag)
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(dir)}).String(), git
}

// TestJavaGitDependency: a member depends on a jk project in a git repository. jk fetches it with
// the system git into its cache, pins the reference to a full commit and its tree in the lock's
// [[source]] rows, and builds that commit's tree as the included member @lib. A frozen build
// builds the locked commit, the repository gone or moved on; jk update moves a branch's pin; a tag
// that names nothing fails naming it.
func TestJavaGitDependency(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
	sourceLib(t, lib, "1.0.0", "source")
	u, git := gitRepo(t, e, lib, "v1.0.0")
	first := git("rev-parse", "HEAD")
	sourceApp(t, app, `{ git = "`+u+`", branch = "main" }`)

	r := e.jk(app, "test")
	if r.code != 0 {
		t.Fatalf("jk test with a git dependency: %s", r)
	}
	lock := read(t, filepath.Join(app, "jk-lock.toml"))
	tree := git("rev-parse", first+"^{tree}")
	if want := "[[source]]\nname = \"lib\"\ngit = \"" + u + "\"\nref = \"branch:main\"\ncommit = \"" + first + "\"\ntree = \"" + tree + "\"\n"; !strings.Contains(lock, want) {
		t.Fatalf("the lock does not pin the branch's commit as\n%s\n%s", want, lock)
	}
	if !strings.Contains(lockSection(t, lock, "@lib"), "commons-lang3") {
		t.Fatalf("the lock has no section of @lib's own:\n%s", lock)
	}

	// The branch moves on: a build keeps the locked commit, jk update moves to the new one.
	write(t, filepath.Join(lib, "src/main/java/com/example/lib/Lib.java"),
		"package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return \"edited\";\n    }\n}\n")
	git("commit", "-q", "-am", "edited")
	second := git("rev-parse", "HEAD")
	if r = e.jk(app, "test"); r.code != 0 {
		t.Fatalf("jk test with the branch moved on (want the locked commit): %s", r)
	}
	if r = e.jk(app, "update"); r.code != 0 {
		t.Fatalf("jk update: %s", r)
	}
	if lock = read(t, filepath.Join(app, "jk-lock.toml")); !strings.Contains(lock, `commit = "`+second+`"`) {
		t.Fatalf("jk update left the branch's pin:\n%s", lock)
	}
	if r = e.jk(app, "test"); r.code != 4 || !strings.Contains(r.stdout+r.stderr, "usesTheSource") {
		t.Fatalf("jk test after jk update (want app's test to fail on the new commit): %s", r)
	}

	// Frozen and fetched: the repository gone, the build needs nothing of it.
	if err := os.Rename(lib, lib+".gone"); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(app, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("a frozen build with the repository gone: %s", r)
	}
	if err := os.Rename(lib+".gone", lib); err != nil {
		t.Fatal(err)
	}

	// A tag that names nothing.
	sourceApp(t, app, `{ git = "`+u+`", tag = "v9.9.9" }`)
	if r = e.jk(app, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "tag:v9.9.9 names no commit there") {
		t.Fatalf("jk build with a tag that names nothing: %s", r)
	}
}
