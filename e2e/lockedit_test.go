package e2e

import (
	"os"
	"path/filepath"
	"slices"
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
	// Over a lock tools' own manifest has left behind, the members that use lib are locked all the same.
	writeAll(t, filepath.Join(dir, "tools", "jk.toml"), "name = \"tools\"\n\n[java.dependencies]\nother = \""+g+":other:1.0.0\"\n")
	if r := e.jk(filepath.Join(dir, "lib"), "add", "--scope", "export", g+":other@1.1.0"); r.code != 0 {
		t.Fatalf("jk add: %s", r)
	}
	if got := lockedVersions(lockSection(t, read(t, filepath.Join(dir, workspace.LockName)), "app"), g+":other"); len(got) != 1 || got[0] != "1.1.0" {
		t.Errorf("jk add in lib leaves app, which uses it, at %v", got)
	}
}

// jk update of one member moves no version of another that uses nothing of it: tools' range has a
// newer release, and its rows stay byte for byte, while the lock stays whole.
func TestJavaUpdateOfOneMemberLeavesTheOthersVersions(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	publish := func(v string) {
		fixtureModule(t, repo, g, "pinned", v, nil, nil)
		fixtureModule(t, repo, g, "ranged", v, nil, nil)
	}
	publish("1.0.0")
	proxied := filepath.Join(root, "proxied") // what else is asked goes to a proxy that holds nothing
	if err := os.MkdirAll(proxied, 0o755); err != nil {
		t.Fatal(err)
	}
	remoteRepository(t, e, proxied)
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\", \"lib\", \"tools\"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	for name, dep := range map[string]string{"app": "lib.workspace = true", "lib": "pinned = \"" + g + ":pinned:1.0.0\"", "tools": "ranged = \"" + g + ":ranged:^1.0.0\""} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	tools := lockSection(t, read(t, lock), "tools")
	for i, c := range []struct {
		in   string
		args []string
	}{{"lib", []string{"update"}}, {".", []string{"update", "-m", "lib"}}, {"lib", []string{"update", "pinned"}}} {
		v := "1." + strconv.Itoa(i+1) + ".0"
		publish(v)
		if r := e.jk(filepath.Join(dir, c.in), c.args...); r.code != 0 {
			t.Fatalf("jk %v in %s: %s", c.args, c.in, r)
		}
		text := read(t, lock)
		if got := lockedVersions(lockSection(t, text, "lib"), g+":pinned"); len(got) != 1 || got[0] != v {
			t.Errorf("jk %v in %s: lib locks pinned at %v, want %s", c.args, c.in, got, v)
		}
		if now := lockSection(t, text, "tools"); now != tools {
			t.Errorf("jk %v in %s moved tools:\n%s\nwas\n%s", c.args, c.in, now, tools)
		}
		if r := e.runEnv(dir, []string{"CI=true"}, "--no-ansi", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "out of date") {
			t.Errorf("a CI's build after jk %v in %s: %s", c.args, c.in, r)
		}
	}
	if r := e.jk(dir, "update"); r.code != 0 {
		t.Fatalf("jk update: %s", r)
	}
	if got := lockedVersions(lockSection(t, read(t, lock), "tools"), g+":ranged"); len(got) != 1 || got[0] != "1.3.0" {
		t.Errorf("jk update of the workspace leaves tools at %v", got)
	}
}

// jk update of one member locks the others as jk lock does: what nobody publishes for a platform stays
// on record byte for byte, though a newer version lacks nothing, and is said once however many members
// take it. Published since, it is asked for again and its row takes the record's place.
func TestJavaUpdateOfOneMemberKeepsWhatAnotherLacks(t *testing.T) {
	e := javaEnv(t)
	e.vars = append(e.vars, "JK_PACK_JAVA_OFFLINE=0")
	root := t.TempDir()
	repo, native, dir := filepath.Join(root, "repo"), filepath.Join(root, "native"), filepath.Join(root, "ws")
	const g = "com.example.g"
	host, other := hostPlatform(), "windows-arm64"
	if host == other {
		other = "darwin-amd64"
	}
	fixtureModule(t, repo, g, "pinned", "1.0.0", nil, nil)
	nativeModule(t, native)
	jar := func(platform string) string {
		return filepath.Join(native, "org/demo/tcnative/1.0", "tcnative-1.0-"+platformClassifiers[platform]+".jar")
	}
	published := read(t, jar(other))
	for _, platform := range []string{host, other} {
		if err := os.Remove(jar(platform)); err != nil {
			t.Fatal(err)
		}
	}
	remoteRepository(t, e, native)
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"one\", \"two\"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n\n"+
		"[java.repositories.fixtures]\nurl = \"http://repo.example.invalid/\"\nallow-insecure = true\ngroups = [\"org.demo\"]\n")
	const tcnative = "tcnative = \"org.demo:tcnative:^1.0\""
	for name, dep := range map[string]string{"lib": "pinned = \"" + g + ":pinned:1.0.0\"", "one": tcnative, "two": tcnative} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	held := func() string { return lockSection(t, read(t, lock), "one") + lockSection(t, read(t, lock), "two") }
	was := held()
	for _, platform := range []string{host, other} {
		if !strings.Contains(was, "[[pack.java.unpublished]]") || !strings.Contains(was, platformClassifiers[platform]) {
			t.Fatalf("the lock does not record what nobody publishes for %s:\n%s", platform, was)
		}
	}
	nativeRelease(t, native, "")
	ageVersionLists(t, e, "tcnative")
	update := func(v string) {
		t.Helper()
		fixtureModule(t, repo, g, "pinned", v, nil, nil)
		r := e.jk(dir, "update", "-m", "lib", "-O", "jsonl")
		if r.code != 0 {
			t.Fatalf("jk update -m lib: %s", r)
		}
		if got := lockedVersions(lockSection(t, read(t, lock), "lib"), g+":pinned"); len(got) != 1 || got[0] != v {
			t.Errorf("jk update -m lib locks pinned at %v, want %s", got, v)
		}
		here := "holds no row of org.demo:tcnative 1.0 (" + platformClassifiers[host] + ") for " + host + ", this machine's platform"
		if n := strings.Count(r.stdout+r.stderr, here); n != 1 {
			t.Errorf("jk update -m lib says %d times what the others lack here, want once: %s", n, r)
		}
	}
	update("1.1.0")
	if now := held(); now != was {
		t.Errorf("jk update -m lib moved the members it does not name:\n%s\nwas\n%s", now, was)
	}
	writeAll(t, jar(other), published)
	writeAll(t, jar(other)+".sha256", sha256File(t, jar(other)))
	update("1.2.0")
	now := held()
	if v := lockedVersions(now, "org.demo:tcnative"); len(v) == 0 || slices.ContainsFunc(v, func(v string) bool { return v != "1.0" }) {
		t.Errorf("jk update -m lib moved tcnative of the others to %v", v)
	}
	if !slices.ContainsFunc(lockedPlatforms(now), func(row string) bool { return strings.Contains(row, platformClassifiers[other]) }) {
		t.Errorf("jk update -m lib did not take the jar published since for %s:\n%s", other, now)
	}
}

// jk update of one member holds the project another builds from source too, whether or not a job
// before it read that project.
func TestJavaUpdateOfOneMemberHoldsAnIncludeOfAnother(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	ranged := "ranged = \"" + g + ":ranged:^1.0.0\"\n"
	repos := "[java.repositories.local]\nurl = \"" + fileURL(repo) + "/\"\ngroups = [\"" + g + "\"]\n"
	fixtureModule(t, repo, g, "ranged", "1.0.0", nil, nil)
	writeAll(t, filepath.Join(root, "tool", "jk.toml"), "name = \"tool\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example.tool\"\nversion = 25\n\n"+repos+"\n[java.dependencies]\n"+ranged)
	writeAll(t, filepath.Join(root, "tool", "src/main/java/tool/Use.java"), "package tool;\n\npublic final class Use {}\n")
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"tools\"]\n\n"+repos)
	for name, dep := range map[string]string{"lib": ranged, "tools": "tool = { path = \"../../tool\" }\n"} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep)
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	for _, c := range []struct {
		v    string
		warm bool // a job of this daemon read the include
	}{{"1.1.0", true}, {"1.2.0", false}} {
		if c.warm {
			if r := e.jk(dir, "lock"); r.code != 0 {
				t.Fatalf("a second jk lock: %s", r)
			}
		} else {
			e.stopDaemon()
		}
		fixtureModule(t, repo, g, "ranged", c.v, nil, nil)
		if r := e.jk(dir, "update", "-m", "lib"); r.code != 0 {
			t.Fatalf("jk update -m lib: %s", r)
		}
		text := read(t, lock)
		for member, want := range map[string]string{"lib": c.v, "@tool": "1.0.0"} {
			if got := lockedVersions(lockSection(t, text, member), g+":ranged"); len(got) != 1 || got[0] != want {
				t.Errorf("jk update -m lib locks ranged of %s at %v, want %s", member, got, want)
			}
		}
	}
}

// A member jk update leaves as it is runs what it uses with its own older version: said once, in every
// output mode, naming both and the update that moves it. An update that moves nothing says nothing.
func TestJavaUpdateSaysWhoStaysBehind(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	publish := func(v string) { fixtureModule(t, repo, g, "ranged", v, nil, nil) }
	publish("1.0.0")
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\", \"core\", \"lib\", \"other\", \"side\", \"top\"]\n\n"+
		"[java.repositories.local]\nurl = \""+fileURL(repo)+"/\"\ngroups = [\""+g+"\"]\n")
	ranged := "ranged = \"" + g + ":ranged:^1.0.0\""
	for name, dep := range map[string]string{"core": ranged, "lib": ranged + "\ncore.workspace = true", "side": "core.workspace = true", "app": "lib.workspace = true", "top": "app.workspace = true", "other": ranged} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\n"+dep+"\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	behind := func(member, version, uses, moved string) string {
		return member + " keeps " + g + ":ranged " + version + " but uses " + uses + " as now compiled against " + moved
	}
	for _, c := range []struct {
		publish string
		args    []string
		want    []string // what is said, once each
		remedy  string
	}{
		{"1.1.0", []string{"--no-ansi", "update", "-m", "lib"}, []string{behind("app", "1.0.0", "lib", "1.1.0"), behind("top", "1.0.0", "lib", "1.1.0"), behind("side", "1.0.0", "core", "1.1.0")}, "`jk update -m app,side,top`"},
		{"", []string{"update", "-m", "lib"}, nil, ""},
		{"1.2.0", []string{"-O", "jsonl", "update", "-m", "app"}, []string{behind("top", "1.0.0", "app", "1.2.0"), behind("side", "1.0.0", "core", "1.2.0")}, "`jk update -m side,top`"},
		{"1.3.0", []string{"-q", "update", "-m", "lib", "ranged"}, []string{behind("app", "1.2.0", "lib", "1.3.0"), behind("top", "1.0.0", "lib", "1.3.0"), behind("side", "1.0.0", "core", "1.3.0")}, "`jk update -m app,side,top`"},
		{"1.4.0", []string{"update", "-m", "top,side"}, nil, ""},
		{"1.5.0", []string{"update"}, nil, ""},
	} {
		if c.publish != "" {
			publish(c.publish)
		}
		r := e.jk(dir, c.args...)
		out := strings.Join(strings.Fields(r.stdout+r.stderr), " ")
		if r.code != 0 {
			t.Fatalf("jk %v: %s", c.args, r)
		}
		for _, w := range append(c.want, c.remedy) {
			if w != "" && strings.Count(out, w) != 1 {
				t.Errorf("jk %v says %d times, want once: %s\n%s", c.args, strings.Count(out, w), w, r)
			}
		}
		if n := strings.Count(out, "as now compiled against"); n != len(c.want) && c.want == nil {
			t.Errorf("jk %v says a member stays behind: %s", c.args, r)
		}
		if strings.Contains(out, "other keeps") {
			t.Errorf("jk %v names a member that uses nothing the update moved: %s", c.args, r)
		}
	}
}

// jk update moves a version the workspace shares once, in the root's manifest, with every member that
// uses it locked at it, whether it runs at the root or for one member; the next finds nothing to move.
func TestJavaUpdateMovesASharedVersion(t *testing.T) {
	e := javaEnv(t)
	root := t.TempDir()
	repo, dir := filepath.Join(root, "repo"), filepath.Join(root, "ws")
	const g = "com.example.g"
	fixtureModule(t, repo, g, "other", "1.0.0", nil, nil)
	manifest := "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"app\", \"lib\"]\n\n" +
		"[workspace.java.dependencies]\nother = \"" + g + ":other:1.0.0\"\n\n[java.repositories.local]\nurl = \"" + fileURL(repo) + "/\"\ngroups = [\"" + g + "\"]\n"
	writeAll(t, filepath.Join(dir, "jk.toml"), manifest)
	for _, name := range []string{"app", "lib"} {
		writeAll(t, filepath.Join(dir, name, "jk.toml"), "name = \""+name+"\"\n\n[java.dependencies]\nother.workspace = true\n")
		writeAll(t, filepath.Join(dir, name, "src/main/java", name, "Use.java"), "package "+name+";\n\npublic final class Use {}\n")
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	for _, c := range []struct {
		version string
		args    []string
	}{{"1.1.0", []string{"update"}}, {"1.2.0", []string{"update", "-m", "app"}}} {
		fixtureModule(t, repo, g, "other", c.version, nil, nil)
		r := e.jk(dir, c.args...)
		if n := strings.Count(r.stdout+r.stderr, "for every member that uses it"); r.code != 0 || n != 1 {
			t.Errorf("jk %v says the shared version moved %d times: %s", c.args, n, r)
		}
		if got := read(t, filepath.Join(dir, "jk.toml")); got != strings.Replace(manifest, ":1.0.0", ":"+c.version, 1) {
			t.Errorf("jk %v left the root's manifest\n%s", c.args, got)
		}
		for _, name := range []string{"app", "lib"} {
			if v := lockedVersions(lockSection(t, read(t, filepath.Join(dir, workspace.LockName)), name), g+":other"); len(v) != 1 || v[0] != c.version {
				t.Errorf("jk %v: %s is locked at %v, want %s", c.args, name, v, c.version)
			}
		}
	}
	if r := e.jk(dir, "update"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "for every member that uses it") {
		t.Errorf("jk update with nothing to move: %s", r)
	}
}
