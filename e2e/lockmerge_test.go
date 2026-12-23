package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Rows are shared by the members that lock them alike, so git can merge two branches' locks without
// a conflict into one no solve made: one branch's jk update moves the version of a row, the other's
// new member is added to the same row, and the member would be built with a version it never
// resolved. Its digest in the lock no longer fits its rows, so every verb refuses, naming the member
// and jk lock, and leaves the lock alone; jk lock warns and writes it. The same for a hand that
// takes a member off a row, or changes its scope. Fixture repository on disk, no network.
func TestJavaLockMergedOrEditedIsRefused(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "guava", "1.0.0", nil, nil)
	fixtureModule(t, repo, g, "other", "1.0.0", nil, nil)
	manifest := func(members string) {
		writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = ["+members+
			"]\n\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	}
	member := func(name, dep, version string) {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+" = \""+g+":"+dep+":"+version+"\"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	jk := func(args ...string) result {
		t.Helper()
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		return r
	}
	manifest(`"app", "mid"`)
	member("app", "guava", "^1.0.0")
	member("mid", "other", "1.0.0")
	writeAll(t, filepath.Join(dir, ".gitignore"), "target/\n")
	jk("lock")
	_, git := gitRepo(t, e, dir, "base")
	lock := filepath.Join(dir, "jk-lock.toml")

	git("checkout", "-q", "-b", "moves")
	fixtureModule(t, repo, g, "guava", "1.1.0", nil, nil)
	jk("update", g+":guava")
	if v := lockedVersions(read(t, lock), g+":guava"); len(v) != 1 || v[0] != "1.1.0" {
		t.Fatalf("jk update left guava at %v", v)
	}
	git("add", ".")
	git("commit", "-q", "-m", "guava moves")

	git("checkout", "-q", "main")
	manifest(`"app", "mid", "zlib"`)
	member("zlib", "guava", "1.0.0")
	jk("lock")
	if v := lockedVersions(read(t, lock), g+":guava"); len(v) != 1 || v[0] != "1.0.0" {
		t.Fatalf("the new member took guava at %v, not the one app holds", v)
	}
	git("add", ".")
	git("commit", "-q", "-m", "zlib is new")
	git("merge", "-q", "--no-edit", "moves") // fails the test on a conflict

	merged := read(t, lock)
	if row := lockRow(merged, "[[pack.java.artifact]]", g+":guava"); !strings.Contains(row, `version = "1.1.0"`) || !strings.Contains(row, "zlib = [") {
		t.Fatalf("the merge did not give zlib the moved row:\n%s", merged)
	}
	refused := func(what, member string, verbs ...[]string) {
		t.Helper()
		held := read(t, lock)
		want := "the rows of " + member + " are not the ones jk wrote: a merge or an edit changed them; run `jk lock`"
		for _, args := range verbs {
			if r := e.jk(dir, args...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, want) {
				t.Errorf("%s: jk %v: want %q: %s", what, args, want, r)
			}
			if r := e.jk(dir, append([]string{"-O", "jsonl"}, args...)...); r.code == 0 || !strings.Contains(r.stdout, want) {
				t.Errorf("%s: jk -O jsonl %v: want %q: %s", what, args, want, r)
			}
		}
		if read(t, lock) != held {
			t.Errorf("%s: a refused verb wrote the lock", what)
		}
	}
	// jk lock repairs the whole lock from anywhere in the workspace, a member's directory too.
	repaired := func(what, member string) string {
		t.Helper()
		if r := e.jk(filepath.Join(dir, "app"), "lock"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "the rows of "+member+" in jk-lock.toml were not the ones jk wrote") {
			t.Errorf("%s: jk lock says nothing of %s: %s", what, member, r)
		}
		jk("build")
		return read(t, lock)
	}
	refused("a merge", "zlib", []string{"build"}, []string{"build", "-m", "app"}, []string{"update", g + ":guava"}, []string{"deps"}, []string{"lock", "-m", "app"})
	// The manifests changed too, so the lock is not read frozen: refused all the same.
	mid := read(t, filepath.Join(dir, "mid", "jk.toml"))
	write(t, filepath.Join(dir, "mid", "jk.toml"), mid+"guava = \""+g+":guava:1.0.0\"\n")
	refused("a merge and a new dependency", "zlib", []string{"build"})
	write(t, filepath.Join(dir, "mid", "jk.toml"), mid)

	whole := repaired("a merge", "zlib")
	if app, zlib := lockSection(t, whole, "app"), lockSection(t, whole, "zlib"); !slices.Equal(lockedVersions(app, g+":guava"), []string{"1.1.0"}) ||
		!slices.Equal(lockedVersions(zlib, g+":guava"), []string{"1.0.0"}) {
		t.Errorf("jk lock did not give app the 1.1.0 its branch moved to and zlib the 1.0.0 it asks for:\n%s", whole)
	}
	const shared = "org.apiguardian:apiguardian-api" // every member's, for its tests
	for _, c := range []struct{ what, row string }{
		{"a member off a row", ""},
		{"another scope", "zlib = [\"main\"]\n"},
	} {
		row := lockRow(whole, "[[pack.java.artifact]]", shared)
		at := strings.Index(row, "zlib = [")
		if at < 0 {
			t.Fatalf("%s: zlib does not hold "+shared+":\n%s", c.what, whole)
		}
		end := at + strings.IndexByte(row[at:], '\n') + 1
		write(t, lock, strings.Replace(whole, row, row[:at]+c.row+row[end:], 1))
		refused(c.what, "zlib", []string{"build"})
		if got := repaired(c.what, "zlib"); got != whole {
			t.Errorf("%s: jk lock did not write the lock back as it was:\n%s", c.what, got)
		}
	}
}

// Two branches each add a member. git puts their two member tables in one conflict, of which the
// person keeps one side, while the rows end up naming both: a holder without a table. jk lock names
// that member and keeps every other member's versions, and those the rows name for it, though newer
// ones are out.
func TestJavaLockMergedWithOneSideKept(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "guava", "1.0.0", nil, nil)
	fixtureModule(t, repo, g, "other", "1.0.0", nil, nil)
	manifest := func(members string) {
		writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = ["+members+
			"]\n\n[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	}
	member := func(name, dep string) {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+" = \""+g+":"+dep+":^1.0.0\"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	jk := func(args ...string) result {
		t.Helper()
		r := e.jk(dir, args...)
		if r.code != 0 {
			t.Fatalf("jk %v: %s", args, r)
		}
		return r
	}
	manifest(`"app"`)
	member("app", "guava")
	writeAll(t, filepath.Join(dir, ".gitignore"), "target/\n")
	jk("lock")
	_, git := gitRepo(t, e, dir, "base")
	lock := filepath.Join(dir, "jk-lock.toml")
	add := func(name string) {
		t.Helper()
		manifest(`"app", "` + name + `"`)
		member(name, "other")
		jk("lock")
		git("add", ".")
		git("commit", "-q", "-m", name+" is new")
	}
	git("checkout", "-q", "-b", "theirs")
	add("yeta")
	git("checkout", "-q", "main")
	add("zeta")

	if r := e.run(dir, []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}, "git", "-c", "user.name=t", "-c", "user.email=t@t", "merge", "-q", "--no-edit", "theirs"); r.code == 0 {
		t.Fatalf("the merge had no conflict: %s", r)
	}
	conflict := regexp.MustCompile(`(?s)<<<<<<<[^\n]*\n(.*?)=======\n(.*?)>>>>>>>[^\n]*\n`)
	tables := 0
	merged := conflict.ReplaceAllStringFunc(read(t, lock), func(hunk string) string {
		m := conflict.FindStringSubmatch(hunk)
		if strings.Contains(hunk, "yeta = [") { // the holders of a row: both lines stay
			return m[1] + m[2]
		}
		if strings.Contains(hunk, "[pack.java.members.") {
			tables++
		}
		return m[1]
	})
	if tables != 1 || strings.Contains(merged, "[pack.java.members.yeta]") || !strings.Contains(merged, "yeta = [") {
		t.Fatalf("the merge is not the one this test is about (%d conflicts of member tables):\n%s", tables, merged)
	}
	write(t, lock, merged)
	manifest(`"app", "yeta", "zeta"`)
	fixtureModule(t, repo, g, "guava", "1.1.0", nil, nil)
	fixtureModule(t, repo, g, "other", "1.1.0", nil, nil)

	if r := e.jk(dir, "build"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "names the member yeta, which is not locked; run `jk lock`") {
		t.Errorf("a build over the merged lock: %s", r)
	}
	r := jk("lock")
	if out := r.stdout + r.stderr; !strings.Contains(out, "the rows of yeta in jk-lock.toml were not the ones jk wrote") || strings.Contains(out, "chosen anew") {
		t.Errorf("jk lock over the merged lock: %s", r)
	}
	whole := read(t, lock)
	for name, dep := range map[string]string{"app": "guava", "yeta": "other", "zeta": "other"} {
		if v := lockedVersions(lockSection(t, whole, name), g+":"+dep); !slices.Equal(v, []string{"1.0.0"}) {
			t.Errorf("jk lock moved %s's %s to %v", name, dep, v)
		}
	}
	jk("build")
}
