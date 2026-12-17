package e2e

import (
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
	return fileURL(dir), git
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

	// The laid-down tree edited under jk's cache: refused naming the commit, never built; deleted,
	// laid down again and built as committed.
	var co string
	_ = filepath.WalkDir(e.home, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && d.Name() == first && filepath.Base(filepath.Dir(filepath.Dir(p))) == "co" {
			co = p
		}
		return nil
	})
	if co == "" {
		t.Fatalf("no tree of %s under %s", first, e.home)
	}
	libJava := filepath.Join(co, "src/main/java/com/example/lib/Lib.java")
	_ = os.Chmod(libJava, 0o644)
	write(t, libJava, "package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return \"tampered\";\n    }\n}\n")
	if r = e.jk(app, "test"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "commit "+first) || !strings.Contains(r.stdout+r.stderr, "was changed there") {
		t.Fatalf("jk test with the laid-down tree edited: %s", r)
	}
	if err := os.RemoveAll(co); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(app, "test"); r.code != 0 {
		t.Fatalf("jk test with the tree deleted (laid down again): %s", r)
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

// TestJavaGitDependencyRefusesACredential: a git URL with a user and password, an HTTP URL with a
// token as its user, one with a query (a token there) and a path in place of a URL (git would read
// it against jkd's directory) are refused naming the remedy, and the credential reaches no output
// and no file jk writes: not the person's error, not -O jsonl, not the results, details,
// records or problems files, not the lock, not jkd's caches.
func TestJavaGitDependencyRefusesACredential(t *testing.T) {
	e := javaEnv(t)
	for _, c := range []struct{ u, want string }{
		{"https://user:TOKEN-SECRET-1@example.invalid/lib.git", "carries a credential"},
		{"https://TOKEN-SECRET-1@example.invalid/lib.git", "carries a credential"},
		{"https://example.invalid/lib.git?access_token=TOKEN-SECRET-1", "query or fragment"},
		{"../../TOKEN-SECRET-1/lib", "is a path, not a URL"},
	} {
		u := c.u
		app := filepath.Join(t.TempDir(), "app")
		sourceApp(t, app, `{ git = "`+u+`", tag = "v1.0.0" }`)
		for _, args := range [][]string{{"build"}, {"-O", "jsonl", "build"}, {"lock"}} {
			r := e.jk(app, args...)
			if r.code == 0 || !strings.Contains(r.stdout+r.stderr, c.want) {
				t.Fatalf("jk %v with a credential in a git URL: %s", args, r)
			}
			if strings.Contains(r.stdout+r.stderr, "TOKEN-SECRET-1") {
				t.Fatalf("jk %v printed the credential: %s", args, r)
			}
		}
		for _, root := range []string{app, e.home} {
			_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() || p == filepath.Join(app, "jk.toml") {
					return nil
				}
				if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "TOKEN-SECRET-1") {
					t.Errorf("%s holds the credential", p)
				}
				return nil
			})
		}
	}
}

// TestJavaUpdateMovesEveryPin: jk update with no name moves every pin, a git dependency's beside
// the packages it finds newer releases of: a direct dependency with a newer compatible release (x
// 1.0.0, 1.0.1 published) once made the update one of x alone, and the branch's pin stayed (what a
// seeded repository with a newer junit-jupiter did to TestJavaGitDependency).
func TestJavaUpdateMovesEveryPin(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	mavenRepo(t, repo, map[string][]string{"com.example.x:x:1.0.0": nil, "com.example.x:x:1.0.1": nil})
	writeAll(t, filepath.Join(repo, "com/example/x/x/maven-metadata.xml"),
		"<metadata><groupId>com.example.x</groupId><artifactId>x</artifactId><versioning><latest>1.0.1</latest><release>1.0.1</release><versions><version>1.0.0</version><version>1.0.1</version></versions></versioning></metadata>\n")
	lib, app := filepath.Join(root, "lib"), filepath.Join(root, "app")
	sourceLib(t, lib, "1.0.0", "source")
	u, git := gitRepo(t, e, lib, "v1.0.0")
	sourceApp(t, app, `{ git = "`+u+`", branch = "main" }`)
	writeAll(t, filepath.Join(app, "jk.toml"), read(t, filepath.Join(app, "jk.toml"))+
		"\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\"com.example.x\"]\n")
	toml := read(t, filepath.Join(app, "jk.toml"))
	writeAll(t, filepath.Join(app, "jk.toml"), strings.Replace(toml, "[java.dependencies]\n", "[java.dependencies]\nx = \"com.example.x:x:1.0.0\"\n", 1))
	if r := e.jk(app, "build"); r.code != 0 {
		t.Fatalf("jk build: %s", r)
	}
	writeAll(t, filepath.Join(lib, "src/main/java/com/example/lib/Lib.java"),
		"package com.example.lib;\n\npublic final class Lib {\n    public static String name() {\n        return \"edited\";\n    }\n}\n")
	git("commit", "-q", "-am", "edited")
	second := git("rev-parse", "HEAD")
	r := e.jk(app, "update")
	if r.code != 0 {
		t.Fatalf("jk update: %s", r)
	}
	if lock := read(t, filepath.Join(app, "jk-lock.toml")); !strings.Contains(lock, `commit = "`+second+`"`) {
		t.Fatalf("jk update moved x and left the branch's pin: %s\n%s", r, lock)
	}
}
