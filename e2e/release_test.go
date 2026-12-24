package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// releaseGit runs git in dir for the test, with the test's private user home (no global config).
func releaseGit(t *testing.T, e *env, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, e.vars...), "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestJavaRelease is jk release through the real jk and jkd on a Java library in a throwaway git
// repository with a bare remote under the test's temporary directory (nothing real is tagged,
// pushed or published), the cases of the Java engine's ReleaseCommandTest: a dirty tree, an
// existing tag and a snapshot are refused with nothing changed; a dry run changes nothing; a
// release installs the declared version, tags the release commit, moves jk.toml and the [release]
// files to the next version in a commit of its own; --no-push keeps it local; --undo takes it
// back (the version commit, the installed artifacts, the tag); --publish local publishes the tag
// to a loopback repository and pushes; a pushed release cannot be undone.
func TestJavaRelease(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	var stores javatest.Stores
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		stores = javatest.Seed(t, dir, nil)
		return stores
	})
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	releaseGit(t, e, remote, "init", "-q", "--bare", "-b", "main")
	dir := filepath.Join(root, "project")
	copyTree(t, filepath.Join("testdata", "javaapp"), dir)
	toml, err := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := string(toml) + `
[release]
files = [{ path = "FLOOR.txt", pattern = 'floor="([^"]+)"' }]
`
	write(t, filepath.Join(dir, "jk.toml"), manifest)
	write(t, filepath.Join(dir, "FLOOR.txt"), "floor=\"0.1.0\"\n")
	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	releaseGit(t, e, dir, "init", "-q", "-b", "main")
	releaseGit(t, e, dir, "config", "user.name", "Ada")
	releaseGit(t, e, dir, "config", "user.email", "ada@example.invalid")
	releaseGit(t, e, dir, "config", "commit.gpgsign", "false")
	releaseGit(t, e, dir, "config", "tag.gpgsign", "false")
	releaseGit(t, e, dir, "add", "-A")
	releaseGit(t, e, dir, "commit", "-q", "-m", "Start")
	releaseGit(t, e, dir, "remote", "add", "origin", remote)
	releaseGit(t, e, dir, "push", "-q", "-u", "origin", "main")
	slot := filepath.Join(stores.M2, "com", "example", "app")
	jar := filepath.Join(slot, "0.1.0", "app-0.1.0.jar")
	exists := func(p string) bool { _, err := os.Stat(p); return err == nil }

	// Refusals change nothing.
	write(t, filepath.Join(dir, "notes.txt"), "wip")
	if r := e.jk(dir, "release", "-S"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "uncommitted changes") {
		t.Errorf("a dirty tree released: %s", r)
	}
	os.Remove(filepath.Join(dir, "notes.txt"))
	releaseGit(t, e, dir, "tag", "v0.1.0")
	if r := e.jk(dir, "release", "-S"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "tag v0.1.0 already exists") {
		t.Errorf("an existing tag released: %s", r)
	}
	releaseGit(t, e, dir, "tag", "-d", "v0.1.0")
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, `version = "0.1.0"`, `version = "0.1.0-SNAPSHOT"`, 1))
	releaseGit(t, e, dir, "commit", "-q", "-am", "Snapshot")
	if r := e.jk(dir, "release", "-S"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "is a snapshot") {
		t.Errorf("a snapshot released: %s", r)
	}
	releaseGit(t, e, dir, "reset", "-q", "--hard", "HEAD^")
	head := releaseGit(t, e, dir, "rev-parse", "HEAD")
	if r := e.jk(dir, "release", "--dry-run"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "Would release 0.1.0, tag v0.1.0, move jk.toml to 0.1.1, push") {
		t.Errorf("jk release --dry-run: %s", r)
	}
	if got := releaseGit(t, e, dir, "tag", "--list"); got != "" || releaseGit(t, e, dir, "rev-parse", "HEAD") != head || exists(jar) {
		t.Fatalf("a refusal or the dry run changed something: tags %q, installed %v", got, exists(jar))
	}

	// A local release (the tests run first): installed, tagged, moved on, not pushed.
	r := e.jk(dir, "release", "--no-push")
	if r.code != 0 {
		t.Fatalf("jk release --no-push: %s", r)
	}
	if got := releaseGit(t, e, dir, "rev-list", "-n", "1", "v0.1.0"); got != head {
		t.Errorf("the tag is on %s, want the release commit %s", got, head)
	}
	if got := releaseGit(t, e, dir, "log", "-1", "--format=%s"); got != "Start 0.1.1" {
		t.Errorf("HEAD is %q", got)
	}
	if got := releaseGit(t, e, dir, "status", "--porcelain"); got != "" {
		t.Errorf("the bump is not all committed: %q", got)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "jk.toml"))
	if !strings.Contains(string(b), `version = "0.1.1"`) || !strings.Contains(string(b), "[release]") {
		t.Errorf("jk.toml after the release:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "FLOOR.txt")); string(b) != "floor=\"0.1.1\"\n" {
		t.Errorf("FLOOR.txt: %q", b)
	}
	if !strings.Contains(releaseGit(t, e, dir, "show", "--stat", "--format=%s", "HEAD"), "FLOOR.txt") {
		t.Error("the [release] file is not in the version commit")
	}
	if !exists(jar) {
		t.Errorf("the release is not installed at %s", jar)
	}
	if got := releaseGit(t, e, remote, "tag", "--list"); got != "" {
		t.Errorf("--no-push pushed tag %q", got)
	}

	// --undo takes it back.
	if r := e.jk(dir, "release", "--undo"); r.code != 0 {
		t.Fatalf("jk release --undo: %s", r)
	}
	if got := releaseGit(t, e, dir, "tag", "--list"); got != "" {
		t.Errorf("the tag survived the undo: %q", got)
	}
	if got := releaseGit(t, e, dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD is %s after the undo, want %s", got, head)
	}
	if exists(jar) {
		t.Errorf("the installed release survived the undo: %s", jar)
	}
	if r := e.jk(dir, "release", "--undo"); r.code == 0 {
		t.Errorf("a second undo found something to take back: %s", r)
	}

	// --publish local: the tag published from a checkout of it, then pushed; --minor moves on.
	repo := newLoopbackRepo(t)
	keyFile, _ := testKey(t, t.TempDir())
	write(t, filepath.Join(dir, "jk.toml"), manifest+`
[java.publish]
repository = "corp"
url = "https://example.invalid/app"

[[java.publish.licenses]]
name = "Apache-2.0"

[publish]
key-file = "`+filepath.ToSlash(keyFile)+`"

[java.repositories.corp]
url = "`+repo.srv.URL+`/maven/"
groups = ["com.corp.none"]
`)
	releaseGit(t, e, dir, "commit", "-q", "-am", "Publish to corp")
	releaseGit(t, e, dir, "push", "-q")
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""
	jk := filepath.Join(bin, exe("jk"))
	// The manifest moved since the committed lock: refused before the tag, which would carry the
	// stale lock, with nothing written; relocked and committed, it releases.
	r = e.jk(dir, "release", "--minor", "--publish", "local", "-S")
	if r.code != protocol.ExitConfig || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml is out of date") || !strings.Contains(r.stdout+r.stderr, "run jk lock, commit the file") {
		t.Errorf("a release from a stale lock: %s", r)
	}
	if tags, st := releaseGit(t, e, dir, "tag", "--list"), releaseGit(t, e, dir, "status", "--porcelain"); tags != "" || st != "" {
		t.Errorf("the refused release left tags %q, changes %q", tags, st)
	}
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	releaseGit(t, e, dir, "commit", "-q", "-am", "Lock")
	releaseGit(t, e, dir, "push", "-q")
	r = e.run(dir, []string{"JK_GPG_PASSPHRASE=" + shipKey}, jk, "release", "--minor", "--publish", "local", "-S")
	if r.code != 0 {
		t.Fatalf("jk release --minor --publish local: %s\nrepository %v", r, repo.paths())
	}
	if !slices.Contains(repo.paths(), "/maven/com/example/app/0.1.0/app-0.1.0.jar") {
		t.Errorf("the release was not published: %v", repo.paths())
	}
	if got := releaseGit(t, e, remote, "tag", "--list"); got != "v0.1.0" {
		t.Errorf("the remote's tags: %q", got)
	}
	if got := releaseGit(t, e, remote, "log", "-1", "--format=%s", "main"); got != "Start 0.2.0" {
		t.Errorf("the remote's main: %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(e.home, "cache", "release-checkouts", "*")); len(left) != 0 {
		t.Errorf("the publish checkout was left: %v", left)
	}
	if r := e.jk(dir, "release", "--undo"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "is on origin") {
		t.Errorf("a pushed release was undone: %s", r)
	}
	if got := releaseGit(t, e, dir, "tag", "--list"); got != "v0.1.0" {
		t.Errorf("the refused undo changed the tags: %q", got)
	}
}

// With no git here jk release has no checkout to look at, so a lock that does not parse stops it
// first: nothing is installed, published or moved.
func TestJavaReleaseWithoutGitRefusesABrokenLock(t *testing.T) {
	var stores javatest.Stores
	e := javaEnvWith(t, func(dir string) javatest.Stores {
		stores = javatest.Seed(t, dir, nil)
		return stores
	})
	repo := newLoopbackRepo(t)
	dir := bundleApp(t, "\n[java.publish]\nrepository = \"corp\"\n\n[java.repositories.corp]\nurl = \""+repo.srv.URL+"/maven/\"\ngroups = [\"com.corp.none\"]\n")
	manifest, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""
	was, good := read(t, manifest), read(t, lock)
	broken := "<<<<<<< HEAD\n" + good
	write(t, lock, broken)
	for _, mode := range []string{"local", "none"} {
		r := e.jk(dir, "release", "-S", "--publish", mode)
		if r.code != protocol.ExitConfig || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml does not parse at line 1") {
			t.Errorf("--publish %s: want the refusal: %s", mode, r)
		}
		if got := repo.paths(); len(got) > 0 {
			t.Errorf("--publish %s: published %v", mode, got)
		}
		if _, err := os.Stat(filepath.Join(stores.M2, "com", "example", "hello", "1.2.0")); err == nil {
			t.Errorf("--publish %s: installed", mode)
		}
		if read(t, manifest) != was || read(t, lock) != broken {
			t.Errorf("--publish %s: jk.toml or the lock moved", mode)
		}
	}
	write(t, lock, good)
	if r := e.jk(dir, "release", "-S", "--publish", "local"); r.code != 0 || len(repo.paths()) == 0 || !strings.Contains(read(t, manifest), "1.2.1") {
		t.Errorf("a release over a lock that reads: %s\npublished %v", r, repo.paths())
	}
}

// The same lock committed: with git too nothing is installed, published, tagged or moved.
func TestJavaReleaseWithGitRefusesABrokenLock(t *testing.T) {
	e := javaEnv(t)
	dir, _, repo := releaseApp(t, e, nil)
	manifest, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
	was, broken := read(t, manifest), "<<<<<<< HEAD\n"+read(t, lock)
	write(t, lock, broken)
	releaseGit(t, e, dir, "add", "-A")
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	releaseGit(t, e, dir, "commit", "-q", "-m", "a merge left as it was")
	head := releaseGit(t, e, dir, "rev-parse", "HEAD")
	r := e.jk(dir, "release", "-S", "--no-push", "--publish", "local")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml does not parse") {
		t.Errorf("want the refusal: %s", r)
	}
	if got := repo.paths(); len(got) > 0 {
		t.Errorf("published %v", got)
	}
	if tags := releaseGit(t, e, dir, "tag"); strings.TrimSpace(tags) != "" {
		t.Errorf("tagged %q", tags)
	}
	if releaseGit(t, e, dir, "rev-parse", "HEAD") != head || read(t, manifest) != was || read(t, lock) != broken {
		t.Error("the checkout moved")
	}
}
