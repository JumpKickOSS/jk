package e2e

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
)

// Only jk lock writes over a lock that cannot be used: jk add, jk remove and jk update refuse one a
// merge broke or changed before they touch jk.toml, naming jk lock. With updates off or on a CI jk
// add refuses a lock of an older form the same way, and jk update, whose purpose is to write the
// lock, writes it. An add from a member's directory resolves that member, not the workspace.
// Fixture repository on disk, no network.
func TestJavaEditsRefuseABrokenLock(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "guava", "1.0.0", nil, nil)
	fixtureModule(t, repo, g, "other", "1.0.0", nil, nil)
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\", \"lib\"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	member := func(name, dep, version string) {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+" = \""+g+":"+dep+":"+version+"\"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	member("app", "guava", "1.0.0")
	member("lib", "guava", "1.0.0")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock, lib := filepath.Join(dir, workspace.LockName), filepath.Join(dir, "lib")
	toml := filepath.Join(lib, "jk.toml")

	// The scope: app cannot be resolved now, and an add in lib does not ask for it.
	member("app", "missing", "1.0.0")
	if r := e.jk(lib, "add", g+":other@1.0.0"); r.code != 0 || !strings.Contains(read(t, toml), g+":other:1.0.0") && !strings.Contains(read(t, toml), "other") {
		t.Errorf("jk add in lib resolves the whole workspace: %s", r)
	}
	if v := lockedVersions(lockSection(t, read(t, lock), "lib"), g+":other"); len(v) != 1 {
		t.Errorf("jk add in lib did not lock what it added: %v", v)
	}
	if r := e.jk(lib, "lock"); r.code == 0 {
		t.Errorf("jk lock in lib does not resolve the whole workspace: %s", r)
	}
	member("app", "guava", "1.0.0")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	good, was := read(t, lock), read(t, toml)

	// -m from another member's directory, one that does not depend on it: the member edited is
	// locked, as from its own.
	app := filepath.Join(dir, "app")
	if r := e.jk(app, "remove", "-m", "lib", "other"); r.code != 0 {
		t.Errorf("jk remove -m lib in app: %s", r)
	}
	if v := lockedVersions(lockSection(t, read(t, lock), "lib"), g+":other"); len(v) != 0 {
		t.Errorf("jk remove -m lib in app left the lock with other: %v", v)
	}
	if r := e.jk(app, "add", "-m", "lib", g+":other@1.0.0"); r.code != 0 {
		t.Errorf("jk add -m lib in app: %s", r)
	}
	if v := lockedVersions(lockSection(t, read(t, lock), "lib"), g+":other"); len(v) != 1 {
		t.Errorf("jk add -m lib in app did not lock what it added: %v", v)
	}
	if got := read(t, lock); got != good {
		t.Errorf("removed and added again, the lock is\n%s\nwant\n%s", got, good)
	}
	if r := e.runEnv(dir, []string{"CI=true"}, "--no-ansi", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "out of date") {
		t.Errorf("a CI's build after it: %s", r)
	}

	row := lockRow(good, "[[pack.java.artifact]]", g+":other")
	stale := "form = " + strconv.Itoa(release.ReadsSince-1) + "\n\n[inputs]\njava = \"sha256:" + strings.Repeat("a", 64) + "\"\n\n[pack.java.members]\n\"app\" = '''\nversion = 1\n'''\n"
	edits := [][]string{{"add", g + ":guava@1.0.0"}, {"remove", "other"}, {"-O", "jsonl", "add", g + ":guava@1.0.0"}}
	for _, c := range []struct {
		what, lock string
		env        []string
		update     bool // jk update refuses it too
		want       string
	}{
		{"a conflict", "<<<<<<< HEAD\n" + good, nil, true, "does not parse at line 1"},
		{"a row changed", strings.Replace(good, row, strings.Replace(row, `"main"`, `"test"`, 1), 1), nil, true, "are not the ones jk wrote"},
		{"an older form, updates off", stale, []string{"JK_AUTO_UPDATE=0"}, false, "older than any this jk"},
		{"an older form, on a CI", stale, []string{"CI=true"}, false, "older than any this jk"},
	} {
		if c.lock == good {
			t.Fatalf("%s: the lock is unchanged", c.what)
		}
		verbs := edits
		if c.update {
			verbs = append([][]string{{"update"}, {"update", g + ":guava"}}, edits...)
		}
		if c.what == "a conflict" { // these resolve one member: the file would lose the others
			verbs = append([][]string{{"lock", "-m", "lib"}, {"lock", "--update-lock"}}, verbs...)
		}
		for _, args := range verbs {
			write(t, lock, c.lock)
			r := e.runEnv(lib, c.env, args...)
			if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, c.want) || !strings.Contains(strings.ToLower(out), "run jk lock") && !strings.Contains(out, "run `jk lock`") {
				t.Errorf("%s: jk %v: want %q and jk lock named: %s", c.what, args, c.want, r)
			}
			if read(t, toml) != was || read(t, lock) != c.lock {
				t.Fatalf("%s: jk %v wrote jk.toml or the lock:\n%s\n%s", c.what, args, read(t, toml), read(t, lock))
			}
		}
	}

	for _, env := range [][]string{{"JK_AUTO_UPDATE=0"}, {"CI=true"}} {
		member("app", "guava", "1.0.0")
		write(t, toml, was)
		write(t, lock, stale)
		r := e.runEnv(dir, env, "update")
		form, _, _ := workspace.ReadForm(lock)
		if v := lockedVersions(read(t, lock), g+":guava"); r.code != 0 || form != release.Form || len(v) != 1 {
			t.Errorf("jk update with %v over an older form: the lock at form %d, guava at %v: %s", env, form, v, r)
		}
		if n := strings.Count(r.stdout+r.stderr, "every version was chosen anew"); n != 1 {
			t.Errorf("jk update with %v says %d times what it replaced: %s", env, n, r)
		}
	}
}

// A lock no pack put rows in loses nothing when it is replaced, and nothing is said; one that held
// rows is said to be replaced, or not to parse, once a job, of its two passes too (jk guard formats
// first).
func TestLockReplacedIsSaidOnce(t *testing.T) {
	e := newEnv(t)
	dir := fixture(t, "duo")
	toml, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, workspace.LockName)
	write(t, toml, read(t, toml)+"\n[format]\nenforce = true\n")
	bare := "form = " + strconv.Itoa(release.ReadsSince-1) + "\n\n[inputs]\ngo = \"sha256:" + strings.Repeat("a", 64) + "\"\n"
	pinned := bare + "\n[[toolchain]]\nkind = \"go\"\ntoolchain = \"toolchain:go:1.2.3\"\nversion = \"1.2.3\"\n"
	for _, c := range []struct {
		what, lock, says string
		times            int
	}{
		{"a form line and inputs", bare, "was at form", 0},
		{"a pin", pinned, "was at form " + strconv.Itoa(release.ReadsSince-1) + ", which this jk does not read: run jk toolchain pin again for what it pinned", 1},
		{"a conflict", "<<<<<<< HEAD\n" + pinned, "does not parse at line 1", 1},
	} {
		for _, args := range [][]string{{"build"}, {"guard"}} {
			write(t, lock, c.lock)
			r := e.jk(dir, args...)
			if n := strings.Count(r.stdout+r.stderr, c.says); r.code != 0 || n != c.times {
				t.Errorf("%s: jk %v says %q %d times, want %d: %s", c.what, args, c.says, n, c.times, r)
			}
			write(t, lock, c.lock)
			r = e.jk(dir, append([]string{"-O", "jsonl"}, args...)...)
			n := 0
			for _, line := range strings.Split(r.stdout, "\n") {
				if strings.Contains(line, `"type":"diagnostic"`) && strings.Contains(line, c.says) {
					n++
				}
			}
			if r.code != 0 || n != c.times {
				t.Errorf("%s: jk -O jsonl %v has %d diagnostics %q, want %d: %s", c.what, args, n, c.says, c.times, r)
			}
		}
	}
	// The pins of a lock that does not parse are not read, and that is no fault of an install.
	for _, verb := range []string{"list", "verify"} {
		write(t, lock, "<<<<<<< HEAD\n"+pinned)
		if r := e.jk(dir, "toolchain", verb); r.code != 0 || strings.Count(r.stdout+r.stderr, "does not parse, nor are its pins read: run jk lock") != 1 || strings.Contains(r.stdout, "install and pin checks out") {
			t.Errorf("jk toolchain %s beside a lock that does not parse: %s", verb, r)
		}
	}
	write(t, lock, pinned)
	if r := e.jk(dir, "toolchain", "verify"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "is not read, nor its pins") {
		t.Errorf("jk toolchain verify beside an older lock: %s", r)
	}
}

// An edit of a member leaves a lock that was whole whole, the members that use it included: made from
// its own directory, and with -m from another's, it is the lock a whole jk lock writes, and a CI's
// build finds it up to date.
func TestJavaEditRelocksTheMembersThatUseIt(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	for _, v := range []string{"1.0.0", "1.1.0"} {
		fixtureModule(t, repo, g, "other", v, nil, nil)
	}
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\", \"lib\", \"tools\"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	for name, deps := range map[string]string{"app": "lib.workspace = true\n", "lib": "", "tools": ""} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+deps)
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	for _, c := range []struct {
		in   string
		args []string
		want string // the version lib then locks, "" for none
	}{
		{"lib", []string{"add", "--scope", "export", g + ":other@1.0.0"}, "1.0.0"},
		{"lib", []string{"remove", "other"}, ""},
		{"tools", []string{"add", "-m", "lib", "--scope", "export", g + ":other@1.1.0"}, "1.1.0"},
		{"tools", []string{"remove", "-m", "lib", "other"}, ""},
	} {
		if r := e.jk(filepath.Join(dir, c.in), c.args...); r.code != 0 {
			t.Fatalf("jk %v in %s: %s", c.args, c.in, r)
		}
		lock := read(t, filepath.Join(dir, workspace.LockName))
		if v := strings.Join(lockedVersions(lockSection(t, lock, "lib"), g+":other"), " "); v != c.want {
			t.Errorf("jk %v in %s: lib locks other at %q, want %q", c.args, c.in, v, c.want)
		}
		if r := e.runEnv(dir, []string{"CI=true"}, "--no-ansi", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "out of date") {
			t.Errorf("a CI's build after jk %v in %s: %s", c.args, c.in, r)
		}
		if r := e.jk(dir, "lock"); r.code != 0 || read(t, filepath.Join(dir, workspace.LockName)) != lock {
			t.Errorf("jk lock after jk %v in %s has more to write: %s\n%s\nwas\n%s", c.args, c.in, r, read(t, filepath.Join(dir, workspace.LockName)), lock)
		}
	}
}
