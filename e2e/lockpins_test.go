package e2e

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// jk lock writes every pin jk build demands (JK-XQ25N). The lock's recorded inputs cover the
// manifests only, so a lock missing a row a build needs (deleted by hand, or written by a jk that
// did not pin it yet) used to be read frozen by jk lock too: "up to date", and jk build failed
// with "not pinned by digest … run `jk lock`", a loop. jk lock now resolves in lock mode whatever
// the inputs say, keeping every version and digest the lock holds; -F also skips the plan cache.

// dropLockRow removes the first blank-line separated row of the lock file that starts with header
// and holds needle (a member section's last row keeps the section's closing quotes).
func dropLockRow(t *testing.T, file, header, needle string) {
	t.Helper()
	blocks := strings.Split(read(t, file), "\n\n")
	for i, b := range blocks {
		if !strings.HasPrefix(strings.TrimLeft(b, "\n"), header) || !strings.Contains(b, needle) {
			continue
		}
		if strings.HasSuffix(strings.TrimRight(b, "\n"), "'''") {
			blocks[i] = "'''" + b[len(strings.TrimRight(b, "\n")):]
		} else {
			blocks = append(blocks[:i], blocks[i+1:]...)
		}
		write(t, file, strings.Join(blocks, "\n\n"))
		return
	}
	t.Fatalf("%s has no %s row holding %q", file, header, needle)
}

// lastPlanCache is the reused and asked counts of the last "plan cache" line in a home's jkd log.
func lastPlanCache(t *testing.T, home string) (reused, asked int) {
	t.Helper()
	b, err := os.ReadFile(transport.Paths(home).Log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var l struct {
			Msg    string `json:"msg"`
			Reused *int   `json:"reused"`
			Asked  int    `json:"asked"`
		}
		if json.Unmarshal([]byte(lines[i]), &l) == nil && l.Msg == "plan cache" && l.Reused != nil {
			return *l.Reused, l.Asked
		}
	}
	t.Fatalf("no \"plan cache\" line in jkd's log")
	return 0, 0
}

// TestJavaLockRestoresMissingPins: a Kotlin member with kotlinx.serialization's compiler plugin.
// Each pinned row a build demands (the plugin's [[plugin]] row, the Kotlin compiler's closure row,
// one jar of that closure) is deleted in turn: jk lock (and jk lock -F) writes it back as it was,
// with no version moved, and jk build passes. Before the fix jk lock said "up to date" and the
// build failed naming jk lock.
func TestJavaLockRestoresMissingPins(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langkotlinplugin")
	lock := filepath.Join(dir, "jk-lock.toml")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	complete := read(t, lock)
	if !strings.Contains(complete, "kotlin-serialization-compiler-plugin-embeddable") {
		t.Fatalf("the lock does not pin the serialization plugin:\n%s", complete)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build over the complete lock: %s", r)
	}

	// The demand: without the plugin's row the build refuses, naming jk lock.
	dropLockRow(t, lock, "[[plugin]]", "kotlin-serialization-compiler-plugin-embeddable")
	if r := e.jk(dir, "build", "-S"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "not pinned by digest") ||
		!strings.Contains(r.stdout+r.stderr, "jk lock") {
		t.Fatalf("jk build without the plugin's pin: want a failure naming jk lock, got %s", r)
	}
	write(t, lock, complete)

	for _, c := range []struct {
		name, header, needle string
		args                 []string
	}{
		{"kotlin compiler plugin", "[[plugin]]", "kotlin-serialization-compiler-plugin-embeddable", []string{"lock"}},
		{"kotlin compiler closure", "[[tool]]", "closure = [", []string{"lock", "-F"}},
		{"one jar of the closure", "[[tool]]", `"org.jetbrains.kotlin:kotlin-compiler-embeddable"`, []string{"lock"}},
	} {
		dropLockRow(t, lock, c.header, c.needle)
		r := e.jk(dir, c.args...)
		if r.code != 0 {
			t.Fatalf("%s: jk %s: %s", c.name, strings.Join(c.args, " "), r)
		}
		if strings.Contains(r.stdout+r.stderr, "is up to date") {
			t.Errorf("%s: jk %s called a lock missing the row up to date: %s", c.name, strings.Join(c.args, " "), r)
		}
		if got := read(t, lock); got != complete {
			t.Fatalf("%s: jk %s did not write the lock back as it was:\n%s", c.name, strings.Join(c.args, " "), got)
		}
		if r := e.jk(dir, "build", "-S"); r.code != 0 {
			t.Fatalf("%s: jk build after jk %s: %s", c.name, strings.Join(c.args, " "), r)
		}
	}

	// A complete lock is up to date, from the plan cache; -F asks the pack again.
	if r := e.jk(dir, "lock"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "is up to date") {
		t.Fatalf("jk lock over the complete lock: want up to date, got %s", r)
	}
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock again: %s", r)
	}
	if reused, _ := lastPlanCache(t, e.home); reused == 0 {
		t.Logf("a second jk lock reused nothing from the plan cache")
	}
	if r := e.jk(dir, "lock", "-F"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "is up to date") {
		t.Fatalf("jk lock -F over the complete lock: want up to date, got %s", r)
	}
	if reused, asked := lastPlanCache(t, e.home); reused != 0 || asked == 0 {
		t.Errorf("jk lock -F: the plan cache answered %d calls (asked %d), want every pack asked", reused, asked)
	}
	if got := read(t, lock); got != complete {
		t.Errorf("jk lock -F moved the complete lock:\n%s", got)
	}
}

// TestJavaFrozenLockMissingRow: a lock whose manifests have not moved is read frozen, so a row
// missing from it (an artifact another row depends on) is not solved again. The plan refuses it at
// once, naming the artifact and jk lock, instead of the compile failing on a class it cannot find;
// jk lock completes it and the build passes.
func TestJavaFrozenLockMissingRow(t *testing.T) {
	e := langEnv(t)
	dir := fixture(t, "langmixed")
	lock := filepath.Join(dir, "jk-lock.toml")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	complete := read(t, lock)
	// An artifact some other row depends on: its name is in another row's deps.
	var name, ga string
	for _, b := range strings.Split(complete, "\n\n") {
		b = strings.TrimLeft(b, "\n")
		if !strings.HasPrefix(b, "[[artifact]]") {
			continue
		}
		for _, line := range strings.Split(b, "\n") {
			if n, ok := strings.CutPrefix(strings.TrimSpace(line), "name"); ok {
				n = strings.Trim(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(n), "=")), `"`)
				if strings.Contains(complete, `"`+n+"@") {
					name = n
				}
			}
		}
		if name != "" {
			break
		}
	}
	if name == "" {
		t.Fatalf("no artifact row of the lock is another's dependency:\n%s", complete)
	}
	parts := strings.Split(name, ":")
	ga = parts[0] + ":" + parts[1]
	dropLockRow(t, lock, "[[artifact]]", `name     = "`+name+`"`)

	r := e.jk(dir, "build", "-S")
	out := r.stdout + r.stderr
	if r.code == 0 || !strings.Contains(out, "jk-lock.toml does not cover") || !strings.Contains(out, "has no row for "+ga) ||
		!strings.Contains(out, "run `jk lock` to complete it") {
		t.Fatalf("jk build over a lock without %s: want the plan to name it and jk lock, got %s", ga, r)
	}
	if strings.Contains(out, "cannot find symbol") || strings.Contains(out, "unresolved reference") {
		t.Errorf("the compile ran over the incomplete lock: %s", r)
	}
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock over the incomplete lock: %s", r)
	}
	if got := read(t, lock); got != complete {
		t.Errorf("jk lock did not write the row back as it was:\n%s", got)
	}
	if r := e.jk(dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build after jk lock: %s", r)
	}
}

// On a CI a build never writes the project's lock by itself: with a pin of jk.toml moved, and with
// no lock at all, it builds with what it resolved, warns once, naming the file and jk lock, and
// leaves the project as it was; the same build again says the same, from the cache. --update-lock
// and jk lock write there, and a build off a CI does.
func TestJavaCIWritesNoLockByItself(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	manifest, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	write(t, manifest, strings.Replace(read(t, manifest), "commons-lang3 = \"3.21.0\"", "commons-lang3 = \"3.21.0\"\njspecify = \"1.0.0\"", 1))
	held := read(t, lock)
	warned := func(name, state string, r result) {
		t.Helper()
		want := "warning: Core:lock: jk-lock.toml is " + state + ", and jk writes no lock by itself on a CI (CI is set)"
		if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "jk-lock.toml") != 1 || !strings.Contains(out, want) || !strings.Contains(out, "run jk lock and commit the file") {
			t.Errorf("%s: want one warning %q: %s", name, want, r)
		}
	}
	onCI := []string{"CI=true"}
	warned("a moved pin", "out of date", e.runEnv(dir, onCI, "--no-ansi", "build"))
	r := e.runEnv(dir, onCI, "--no-ansi", "build")
	warned("a moved pin again", "out of date", r)
	if !strings.Contains(r.stdout, "Built before, same inputs") {
		t.Errorf("the second build ran: %s", r)
	}
	if r := e.runEnv(dir, onCI, "-O", "jsonl", "build"); r.code != 0 || !strings.Contains(r.stdout, `"severity":"warning","message":"jk-lock.toml is out of date`) {
		t.Errorf("the records lack the warning: %s", r)
	}
	if r := e.runEnv(dir, onCI, "--no-ansi", "sync"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "jk-lock.toml is out of date") {
		t.Errorf("jk sync: %s", r)
	}
	if got := read(t, lock); got != held {
		t.Fatalf("a CI's job wrote the lock:\n%s", got)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	warned("no lock", "missing", e.runEnv(dir, onCI, "--no-ansi", "build"))
	if _, err := os.Stat(lock); err == nil {
		t.Fatal("a CI's build wrote a first lock")
	}

	for _, c := range []struct {
		name  string
		extra []string
		args  []string
	}{
		{"--update-lock", onCI, []string{"--no-ansi", "build", "--update-lock"}},
		{"jk lock", onCI, []string{"--no-ansi", "lock"}},
		{"updates off", []string{"JK_AUTO_UPDATE=0"}, []string{"--no-ansi", "build"}},
		{"no CI", nil, []string{"--no-ansi", "build"}},
	} {
		write(t, lock, held)
		if r := e.runEnv(dir, c.extra, c.args...); r.code != 0 || strings.Contains(r.stdout+r.stderr, "writes no lock") {
			t.Errorf("%s: %s", c.name, r)
		}
		if got := read(t, lock); !strings.Contains(got, "jspecify") || got == held {
			t.Errorf("%s left the lock as it was", c.name)
		}
	}
}

// A job that ships, or whose build is a release, never does so from a lock its commit does not
// hold (docs/design/project-form.md, "The lock on a CI"). A clean checkout of the release tag
// whose committed lock is stale, or missing, is refused with nothing scheduled, sent or written:
// jk publish alone, and jk build then jk publish, on a CI; and off one a lone publish (a dry run
// too) and a pushing image. The same checkout with a current lock publishes.
func TestJavaShipsOnlyFromACommittedLock(t *testing.T) {
	e := javaEnv(t)
	repo := newLoopbackRepo(t)
	reg := newOCIRegistry(t)
	reg.seedBase(t, "e2e/base", "25-jre")
	dir := bundleApp(t, "\n[java.publish]\nrepository = \"corp\"\n\n[java.repositories.corp]\nurl = \""+repo.srv.URL+"/maven/\"\ngroups = [\"com.corp.none\"]\n\n[java.image]\nbase = \""+reg.host()+"/e2e/base:25-jre\"\n")
	manifest, lock := filepath.Join(dir, "jk.toml"), filepath.Join(dir, "jk-lock.toml")
	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	releaseGit(t, e, dir, "init", "-q", "-b", "main")
	for k, v := range map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid", "commit.gpgsign": "false", "tag.gpgsign": "false"} {
		releaseGit(t, e, dir, "config", k, v)
	}
	tagged := func(msg string) {
		t.Helper()
		releaseGit(t, e, dir, "add", "-A")
		releaseGit(t, e, dir, "commit", "-q", "-m", msg)
		releaseGit(t, e, dir, "tag", "-f", "v1.2.0")
	}
	tagged("Current lock")
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""

	onCI := []string{"CI=true"}
	publish := []string{"-O", "jsonl", "publish", "-S"}
	with := func(flag string) []string { return append(slices.Clone(publish), flag) }
	why := "a release is made only from the lock its commit holds: run jk lock, commit the file, move the tag v1.2.0 there and run this again"
	refused := func(name, state string, extra []string, args ...string) {
		t.Helper()
		why := why
		if strings.Contains(why, "the tag v1.2.0") && !slices.Contains(args, "publish") {
			why += "; to make a snapshot instead, run jk lock and run this again"
		}
		held, _ := os.ReadFile(lock)
		r := e.runEnv(dir, extra, args...)
		if r.code != protocol.ExitConfig || !strings.Contains(r.stdout, `"severity":"error"`) ||
			!strings.Contains(r.stdout, "jk-lock.toml is "+state+", and "+why+`"`) {
			t.Errorf("%s: want the refusal, got %s", name, r)
		}
		if st := stepStatuses(t, r.stdout); len(st) > 0 {
			t.Errorf("%s: steps ran: %v", name, st)
		}
		if got := repo.paths(); len(got) > 0 {
			t.Errorf("%s: the repository holds %v", name, got)
		}
		if got, _ := os.ReadFile(lock); string(got) != string(held) {
			t.Errorf("%s: the lock was written:\n%s", name, got)
		}
		if st := releaseGit(t, e, dir, "status", "--porcelain"); st != "" {
			t.Errorf("%s: the checkout is dirty: %s", name, st)
		}
	}
	cases := func(state string) {
		t.Helper()
		refused("a lone publish on a CI, "+state, state, onCI, publish...)
		refused("a dry run on a CI, "+state, state, onCI, with("--dry-run")...)
		refused("a build of the tag on a CI, "+state, state, onCI, "-O", "jsonl", "build", "-S")
		refused("a build of the tag with --update-lock on a CI, "+state, state, onCI, "-O", "jsonl", "build", "-S", "--update-lock")
		refused("a build of the tag, "+state, state, nil, "-O", "jsonl", "build", "-S")
		refused("a publish after it, "+state, state, onCI, publish...)
		refused("a pushing image on a CI, "+state, state, onCI, "-O", "jsonl", "image", "--registry", reg.host())
		refused("a lone publish, "+state, state, nil, publish...)
		refused("a lone dry run, "+state, state, nil, with("--dry-run")...)
		refused("a lone publish with --update-lock, "+state, state, nil, with("--update-lock")...)
		refused("a pushing image, "+state, state, nil, "-O", "jsonl", "image", "--registry", reg.host())
	}

	// Stale: a dependency the committed lock does not hold.
	current := read(t, manifest)
	write(t, manifest, strings.Replace(current, "commons-lang3 = \"3.21.0\"", "commons-lang3 = \"3.21.0\"\njspecify = \"1.0.0\"", 1))
	tagged("Stale lock")
	cases("out of date")
	// As the refusal says, off a CI: jk lock, then the build again, is a snapshot.
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	if r := e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != 0 || !strings.Contains(r.stdout, "so this build is a snapshot") {
		t.Errorf("the build again after jk lock: %s", r)
	}
	releaseGit(t, e, dir, "checkout", "-q", "--", ".")
	// Off the tag nothing is a release: a CI's build and its local image warn, and a push is refused.
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	if r := e.runEnv(dir, onCI, "--no-ansi", "build", "-S"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "jk writes no lock by itself on a CI") {
		t.Errorf("a snapshot build on a CI: %s", r)
	}
	// So a push is refused in words of its own, and with the lock asked for it goes.
	why = "jk writes no lock by itself on a CI (CI is set) nor uploads what it made from another: run jk lock and commit the file, or pass --update-lock"
	refused("a pushed snapshot image on a CI", "out of date", onCI, "-O", "jsonl", "image", "--registry", reg.host())
	why = "a release is made only from the lock its commit holds: run jk lock, commit the file, move the tag v1.2.0 there and run this again"
	if r := e.runEnv(dir, onCI, "--no-ansi", "image", "--update-lock", "--registry", reg.host()); r.code != 0 || !strings.Contains(read(t, lock), "jspecify") {
		t.Errorf("a pushed snapshot image with --update-lock on a CI: %s", r)
	} else if _, ok := reg.manifest("hello", "1.2.0-SNAPSHOT"); !ok {
		t.Error("the registry holds no hello:1.2.0-SNAPSHOT")
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	tagged("No lock")
	cases("missing")

	// As the refusal says: jk lock, commit, tag.
	if r := e.runEnv(dir, onCI, "lock"); r.code != 0 {
		t.Fatalf("jk lock on a CI: %s", r)
	}
	tagged("Lock")
	if r := e.runEnv(dir, onCI, "-O", "jsonl", "build", "-S"); r.code != 0 {
		t.Fatalf("a build of the tag with a current lock: %s", r)
	}
	if r := e.runEnv(dir, onCI, with("--dry-run")...); r.code != 0 {
		t.Fatalf("a dry run with a current lock: %s", r)
	}
	if r := e.runEnv(dir, onCI, publish...); r.code != 0 || len(repo.paths()) == 0 {
		t.Fatalf("a publish with a current lock: %s\nrepository %v", r, repo.paths())
	}
}

// releaseApp is bundleApp with [java.publish] to a repository on the loopback and extra files,
// its lock current and committed at the tag of its version, v1.2.0. commit commits everything and
// moves the tag there.
func releaseApp(t *testing.T, e *env, files map[string]string) (dir string, commit func(msg string), repo *loopbackRepo) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo = newLoopbackRepo(t)
	dir = bundleApp(t, "\n[java.publish]\nrepository = \"corp\"\n\n[java.repositories.corp]\nurl = \""+repo.srv.URL+"/maven/\"\ngroups = [\"com.corp.none\"]\n")
	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	for f, text := range files {
		writeFile(t, filepath.Join(dir, f), text)
	}
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	releaseGit(t, e, dir, "init", "-q", "-b", "main")
	for k, v := range map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid", "commit.gpgsign": "false", "tag.gpgsign": "false"} {
		releaseGit(t, e, dir, "config", k, v)
	}
	commit = func(msg string) {
		t.Helper()
		releaseGit(t, e, dir, "add", "-A")
		releaseGit(t, e, dir, "commit", "-q", "-m", msg)
		releaseGit(t, e, dir, "tag", "-f", "v1.2.0")
	}
	commit("Start")
	e.stdin = shipPass
	if r := e.jk(dir, "repo", "login", "corp", "--url", repo.srv.URL+"/maven", "-s", shipUser); r.code != 0 {
		t.Fatalf("jk repo login: %s", r)
	}
	e.stdin = ""
	return dir, commit, repo
}

// A checkout with CRLF line ends (Git for Windows' autocrlf) of a commit whose lock is current
// ships: the files the lock is produced from are the ones it names, whatever their line ends.
func TestJavaShipsFromACRLFCheckout(t *testing.T) {
	e := javaEnv(t)
	dir, _, repo := releaseApp(t, e, map[string]string{
		"jk-guards.toml": "[guards.no-soft-reference]\nkind = \"forbid\"\nsignatures = [\"java.lang.ref.SoftReference\"]\ninstead = \"a bounded cache\"\nwhy = \"unbounded\"\n"})
	crlf := filepath.Join(t.TempDir(), "crlf")
	releaseGit(t, e, filepath.Dir(crlf), "clone", "-q", "-c", "core.autocrlf=true", dir, crlf)
	for _, f := range []string{"jk-guards.toml", "jk-lock.toml", "jk.toml"} {
		if !strings.Contains(read(t, filepath.Join(crlf, f)), "\r\n") {
			t.Fatalf("%s has no CRLF: the checkout tests nothing", f)
		}
	}
	for _, args := range [][]string{{"build", "-S"}, {"publish", "-S", "--dry-run"}, {"publish", "-S"}} {
		if r := e.runEnv(crlf, []string{"CI=true"}, append([]string{"--no-ansi"}, args...)...); r.code != 0 || strings.Contains(r.stdout+r.stderr, "out of date") {
			t.Fatalf("jk %v in a CRLF checkout: %s", args, r)
		}
	}
	if got := repo.paths(); !slices.ContainsFunc(got, func(p string) bool { return strings.HasSuffix(p, "/hello-1.2.0.jar") }) {
		t.Errorf("published %v", got)
	}
}

// A lock git ignores, or that git status is told not to show, is in no commit, however current it
// is: nothing is released from it, on a CI or off one, whichever command wrote it, and jk release
// refuses before it tags. So in a workspace below the checkout's top and in a linked worktree;
// committed there, it ships.
func TestJavaShipsNoLockGitDoesNotHold(t *testing.T) {
	e := javaEnv(t)
	dir, commit, repo := releaseApp(t, e, nil)
	refused := func(name, state, at string, extra []string, args ...string) {
		t.Helper()
		r := e.runEnv(at, extra, append([]string{"-O", "jsonl"}, args...)...)
		if r.code != protocol.ExitConfig || !strings.Contains(r.stdout, "jk-lock.toml is "+state+", and a release is made only from the lock its commit holds") {
			t.Errorf("%s: want the refusal, got %s", name, r)
		}
		if st := stepStatuses(t, r.stdout); len(st) > 0 {
			t.Errorf("%s: steps ran: %v", name, st)
		}
		if got := repo.paths(); len(got) > 0 {
			t.Fatalf("%s: the repository holds %v", name, got)
		}
	}
	onCI := []string{"CI=true"}
	publish, dry := []string{"publish", "-S"}, []string{"publish", "-S", "--dry-run"}

	// Ignored: present and current.
	write(t, filepath.Join(dir, ".gitignore"), "target/\njk-lock.toml\n")
	releaseGit(t, e, dir, "rm", "-q", "--cached", "jk-lock.toml")
	commit("Ignore the lock")
	refused("a build off a CI", "not committed", dir, nil, "build", "-S")
	refused("a publish off a CI", "not committed", dir, nil, publish...)
	refused("a dry run", "not committed", dir, nil, dry...)
	if r := e.runEnv(dir, onCI, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	refused("a publish on a CI after jk lock", "not committed", dir, onCI, publish...)
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	refused("jk release", "not committed", dir, nil, "release", "-S", "--no-push")
	if tags, now := releaseGit(t, e, dir, "tag", "--list"), read(t, filepath.Join(dir, "jk.toml")); tags != "" || now != manifest {
		t.Errorf("the refused release left tags %q, jk.toml changed %v", tags, now != manifest)
	}

	// Untracked, with git status told to say nothing of it: the tree differs from the tag.
	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	releaseGit(t, e, dir, "add", ".gitignore")
	releaseGit(t, e, dir, "commit", "-q", "-m", "No ignore")
	releaseGit(t, e, dir, "tag", "v1.2.0")
	releaseGit(t, e, dir, "config", "status.showUntrackedFiles", "no")
	if r := e.jk(dir, "--no-ansi", "publish", "-S"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "the tree differs from it") || len(repo.paths()) > 0 {
		t.Errorf("a publish beside an untracked lock: %s", r)
	}

	// Below the checkout's top, in a linked worktree: held by the commit, it ships.
	top := filepath.Join(t.TempDir(), "top")
	mkdir(t, top)
	releaseGit(t, e, top, "init", "-q", "-b", "main")
	for k, v := range map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid", "commit.gpgsign": "false", "tag.gpgsign": "false"} {
		releaseGit(t, e, top, "config", k, v)
	}
	copyTree(t, filepath.Join(dir, "src"), filepath.Join(top, "ws", "src"))
	for _, f := range []string{"jk.toml", "jk-lock.toml", ".gitignore"} {
		write(t, filepath.Join(top, "ws", f), read(t, filepath.Join(dir, f)))
	}
	releaseGit(t, e, top, "add", "-A")
	releaseGit(t, e, top, "commit", "-q", "-m", "Start")
	releaseGit(t, e, top, "tag", "v1.2.0")
	wt := filepath.Join(t.TempDir(), "wt")
	releaseGit(t, e, top, "worktree", "add", "-q", "--detach", wt, "v1.2.0")
	if r := e.jk(filepath.Join(wt, "ws"), "--no-ansi", "publish", "-S"); r.code != 0 || len(repo.paths()) == 0 {
		t.Errorf("a publish from a workspace below a worktree's top: %s", r)
	}
}

// At a release tag whose commit does not hold the lock, a verb that makes nothing for others still
// runs: jk test, guard and run warn, once, on a CI as anywhere, and are planned as a snapshot, so the jar
// they package on the way never carries the release's name.
func TestJavaChecksRunAtATagWithoutItsLock(t *testing.T) {
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, map[string]string{
		"jk-guards.toml": "[guards.no-fixme]\nkind = \"text\"\npattern = \"FIXME\"\nhit = \"FIXME: say it\"\nfiles = [\"docs/**/*.md\"]\ninstead = \"a ticket\"\nwhy = \"lost\"\n",
		"docs/guide.md":  "# Guide\n"})
	jars := func() (release, snapshot int) {
		_ = filepath.WalkDir(filepath.Join(dir, "target"), func(p string, _ os.DirEntry, err error) error {
			switch {
			case err != nil:
			case strings.HasSuffix(p, "hello-1.2.0.jar"):
				release++
			case strings.HasSuffix(p, "hello-1.2.0-SNAPSHOT.jar"):
				snapshot++
			}
			return nil
		})
		return release, snapshot
	}
	verbs := [][]string{{"test"}, {"guard"}, {"run"}}
	run := func(state, went string, extra []string) {
		t.Helper()
		packaged := 0
		for _, v := range verbs {
			if err := os.RemoveAll(filepath.Join(dir, "target")); err != nil {
				t.Fatal(err)
			}
			r := e.runEnv(dir, extra, append([]string{"-O", "jsonl"}, v...)...)
			if r.code != 0 || strings.Count(r.stdout, "HEAD is v1.2.0 but jk-lock.toml "+state+", so this run "+went+"1.2.0-SNAPSHOT, not the release: ") != 1 || strings.Contains(r.stdout, "jk writes no lock by itself") {
				t.Errorf("jk %v, the lock %s: %s", v, state, r)
			}
			release, snapshot := jars()
			if release > 0 {
				t.Errorf("jk %v, the lock %s: it left %d release-named jars", v, state, release)
			}
			packaged += snapshot
		}
		if packaged == 0 {
			t.Errorf("no verb packaged anything: the test shows nothing")
		}
	}
	manifest := read(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "commons-lang3 = \"3.21.0\"", "commons-lang3 = \"3.21.0\"\njspecify = \"1.0.0\"", 1))
	commit("Stale lock")
	run("is out of date", "went on with what it resolved, as ", []string{"CI=true"})

	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	write(t, filepath.Join(dir, ".gitignore"), "target/\njk-lock.toml\n")
	releaseGit(t, e, dir, "rm", "-q", "--cached", "jk-lock.toml")
	commit("Ignored lock")
	run("is not committed", "is of ", nil)

	write(t, filepath.Join(dir, ".gitignore"), "target/\n")
	commit("Current lock")
	if r := e.runEnv(dir, []string{"CI=true"}, "-O", "jsonl", "test"); r.code != 0 || !strings.Contains(r.stdout, "Release 1.2.0 (tag v1.2.0)") {
		t.Errorf("jk test at the tag, its lock committed: %s", r)
	}
}

// A committed lock that is current but for its form line, beside wiring of an older form, ships as
// it is: neither the dry run, nor the build, nor the test at the tag moves the form, which would
// dirty the checkout the publish after it is held to. The first build off the tag moves it.
func TestJavaReleaseMovesNoForm(t *testing.T) {
	e := javaEnv(t)
	dir, commit, repo := releaseApp(t, e, nil)
	if r := e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	lock, guide := filepath.Join(dir, "jk-lock.toml"), filepath.Join(dir, agents.GuideFile)
	formLine := "form = " + strconv.Itoa(release.Form) + "\n"
	write(t, lock, strings.Replace(read(t, lock), formLine, "", 1))
	write(t, guide, reBegin(read(t, guide), agents.BeginPrefix+" -->"))
	commit("An older form")
	for _, args := range [][]string{{"publish", "-S", "--dry-run"}, {"build", "-S"}, {"test"}, {"publish", "-S"}} {
		r := e.jk(dir, append([]string{"--no-ansi"}, args...)...)
		if r.code != 0 || strings.Contains(r.stdout+r.stderr, "rewrote") {
			t.Fatalf("jk %v at the tag: %s", args, r)
		}
		if st := releaseGit(t, e, dir, "status", "--porcelain"); st != "" {
			t.Fatalf("jk %v at the tag changed the checkout:\n%s", args, st)
		}
	}
	if len(repo.paths()) == 0 {
		t.Error("nothing was published")
	}
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	if r := e.jk(dir, "--no-ansi", "build", "-S"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "rewrote jk-lock.toml") || !strings.Contains(read(t, lock), formLine) {
		t.Errorf("a build off the tag: %s", r)
	}
}

// A test that asserts the version fails where the run is of a snapshot at the release tag: a
// person and an agent see why beside the failure, with the version the run was of.
func TestJavaSnapshotAtATagSaysWhyATestFails(t *testing.T) {
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, map[string]string{"src/test/java/com/example/VersionTest.java": `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class VersionTest {
    @Test
    void released() {
        assertEquals("1.2.0", "1.2.0-SNAPSHOT");
    }
}
`})
	writeFile(t, filepath.Join(dir, "jk.toml"), read(t, filepath.Join(dir, "jk.toml"))+"\n[java.test-dependencies]\njunit-jupiter = \"6.1.3\"\n")
	if err := os.Remove(filepath.Join(dir, "jk-lock.toml")); err != nil {
		t.Fatal(err)
	}
	commit("No lock")
	const why = "HEAD is v1.2.0 but jk-lock.toml is missing, so this run went on with what it resolved, as 1.2.0-SNAPSHOT, not the release"
	for _, c := range [][]string{{"--no-ansi", "test"}, {"-q", "--no-ansi", "test"}, {"--agent", "test"}} {
		r := e.runEnv(dir, []string{"CI=true"}, c...)
		if r.code == 0 || !strings.Contains(strings.Join(strings.Fields(r.stdout+r.stderr), " "), why) {
			t.Errorf("jk %v: %s", c, r)
		}
	}
}

// A lock behind a git filter that turns it into something else in the commit (git-lfs, git-crypt)
// is held by it: the release is made. A clone without the filter is refused with git's reason.
// Git compares the two once a job, and only for a job at a release's checkout.
func TestJavaShipsFromAFilteredLock(t *testing.T) {
	if _, err := exec.LookPath("tac"); err != nil || runtime.GOOS == "windows" {
		t.Skip("wants tac, and a shell script in git's place")
	}
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, nil)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	bin, calls := t.TempDir(), filepath.Join(t.TempDir(), "calls")
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\necho \"$*\" >> '"+calls+"'\nexec '"+git+"' \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.vars = append(e.vars, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	e.jk(dir, "daemon", "stop")
	// The commit holds the lock's lines last to first.
	releaseGit(t, e, dir, "config", "filter.flip.clean", "tac")
	releaseGit(t, e, dir, "config", "filter.flip.smudge", "tac")
	write(t, filepath.Join(dir, ".gitattributes"), "jk-lock.toml filter=flip\n")
	releaseGit(t, e, dir, "rm", "-q", "--cached", "jk-lock.toml")
	commit("A filtered lock")
	if raw := releaseGit(t, e, dir, "cat-file", "blob", "HEAD:jk-lock.toml"); raw == strings.TrimSpace(read(t, filepath.Join(dir, "jk-lock.toml"))) {
		t.Fatal("the filter did not run: the checkout tests nothing")
	}
	compared := func(args ...string) int {
		t.Helper()
		write(t, calls, "")
		if r := e.jk(dir, args...); r.code != 0 {
			t.Errorf("jk %v: %s", args, r)
		}
		return strings.Count(read(t, calls), "cat-file --filters") + strings.Count(read(t, calls), "cat-file blob")
	}
	if n := compared("build", "-S"); n != 1 {
		t.Errorf("a build at the tag asked git for the lock %d times, want 1:\n%s", n, read(t, calls))
	}
	if n := compared("publish", "-S", "--dry-run"); n != 1 {
		t.Errorf("a dry run asked git for the lock %d times, want 1:\n%s", n, read(t, calls))
	}
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	if n := compared("build", "-S"); n != 0 {
		t.Errorf("a build off the tag asked git for the lock %d times", n)
	}
	releaseGit(t, e, dir, "tag", "v1.2.0")
	releaseGit(t, e, dir, "config", "filter.flip.smudge", "false")
	if r := e.jk(dir, "-O", "jsonl", "build", "-S"); r.code != protocol.ExitConfig || !strings.Contains(r.stdout, "cannot be compared with the one HEAD holds (git: ") {
		t.Errorf("a build whose filter fails: %s", r)
	}
}

// No job at a release's checkout writes into the tree by itself, whichever verb ran: not jk's
// section of AGENTS.md, out of date within this form, which the refresh after a build off the tag
// rewrites; not the lock, for a verb that runs there without a current one. The publish after them would be
// refused as a snapshot.
func TestJavaReleaseCheckoutStaysClean(t *testing.T) {
	e := javaEnv(t)
	dir, commit, repo := releaseApp(t, e, nil)
	if r := e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	guide := filepath.Join(dir, agents.GuideFile)
	const old = "A line an earlier jk of this form wrote.\n"
	write(t, guide, strings.Replace(read(t, guide), agents.End, old+agents.End, 1))
	commit("A section out of date")
	clean := func(args ...string) {
		t.Helper()
		refreshesSettled(t, e)
		if st := releaseGit(t, e, dir, "status", "--porcelain"); st != "" {
			t.Errorf("jk %v at the tag changed the checkout:\n%s", args, st)
			releaseGit(t, e, dir, "checkout", "-q", "--", ".")
		}
	}
	for _, args := range [][]string{{"build", "-S"}, {"test"}, {"publish", "-S"}} {
		if r := e.jk(dir, append([]string{"--no-ansi"}, args...)...); r.code != 0 {
			t.Errorf("jk %v at the tag: %s", args, r)
		}
		clean(args...)
	}
	if len(repo.paths()) == 0 {
		t.Error("nothing was published")
	}

	manifest := read(t, filepath.Join(dir, "jk.toml"))
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(manifest, "commons-lang3 = \"3.21.0\"", "commons-lang3 = \"3.21.0\"\njspecify = \"1.0.0\"", 1))
	commit("Stale lock")
	if r := e.jk(dir, "--no-ansi", "test"); r.code != 0 {
		t.Errorf("jk test at the tag, its lock stale: %s", r)
	}
	clean("test", "with a stale lock")

	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	if r := e.jk(dir, "--no-ansi", "build", "-S"); r.code != 0 {
		t.Errorf("a build off the tag: %s", r)
	}
	refreshesSettled(t, e)
	if strings.Contains(read(t, guide), old) {
		t.Error("a build off the tag left the section out of date: the test shows nothing")
	}
}

// olderForm takes the lock and the wiring of the project at dir back to an older form, which the
// next relock moves; it returns the form line that then is in the lock again.
func olderForm(t *testing.T, dir string) string {
	t.Helper()
	lock, guide := filepath.Join(dir, "jk-lock.toml"), filepath.Join(dir, agents.GuideFile)
	formLine := "form = " + strconv.Itoa(release.Form) + "\n"
	write(t, lock, strings.Replace(read(t, lock), formLine, "", 1))
	write(t, guide, reBegin(read(t, guide), agents.BeginPrefix+" -->"))
	return formLine
}

// jk release in a checkout below another project's: a worktree nested in its own main checkout
// releases by itself, and so does a member that is a repository of its own, whose lock is the
// workspace's around it and is named as changed there.
func TestJavaReleaseInsideAnotherCheckout(t *testing.T) {
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, nil)
	write(t, filepath.Join(dir, "jk.toml"), read(t, filepath.Join(dir, "jk.toml"))+"\n[workspace]\nmembers = [\"own\"]\n")
	own := filepath.Join(dir, "own")
	writeFile(t, filepath.Join(own, "jk.toml"), "name = \"own\"\nversion = \"3.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeFile(t, filepath.Join(own, "src/main/java/own/Own.java"), "package own;\n\npublic final class Own {}\n")
	if r := e.jk(dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	commit("A workspace")
	releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	write(t, filepath.Join(dir, ".git", "info", "exclude"), ".wt/\n")
	side := filepath.Join(dir, ".wt", "side")
	releaseGit(t, e, dir, "worktree", "add", "-q", "-b", "side", side)
	if r := e.jk(side, "--no-ansi", "release", "-S", "--no-push"); r.code != 0 {
		t.Fatalf("jk release in a nested worktree: %s", r)
	}
	if st := releaseGit(t, e, side, "status", "--porcelain") + releaseGit(t, e, dir, "status", "--porcelain"); st != "" {
		t.Errorf("changes left: %s", st)
	}
	if got := releaseGit(t, e, side, "log", "-1", "--format=%s"); got != "Start 1.2.1" {
		t.Errorf("HEAD is %q", got)
	}
	if r := e.jk(side, "--no-ansi", "release", "--undo"); r.code != 0 || releaseGit(t, e, dir, "tag", "--list") != "" {
		t.Errorf("jk release --undo: %s", r)
	}

	releaseGit(t, e, own, "init", "-q", "-b", "main")
	for k, v := range map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid", "commit.gpgsign": "false", "tag.gpgsign": "false"} {
		releaseGit(t, e, own, "config", k, v)
	}
	releaseGit(t, e, own, "add", "-A")
	releaseGit(t, e, own, "commit", "-q", "-m", "Own")
	releaseGit(t, e, dir, "rm", "-r", "-q", "--cached", "own")
	write(t, filepath.Join(dir, ".gitignore"), "target/\nown/\n")
	releaseGit(t, e, dir, "commit", "-q", "-a", "-m", "A repository of its own")
	r := e.jk(own, "--no-ansi", "release", "-S", "--no-push")
	if r.code != 0 {
		t.Fatalf("jk release in a member of its own repository: %s", r)
	}
	if st := releaseGit(t, e, own, "status", "--porcelain"); st != "" {
		t.Errorf("changes left: %s", st)
	}
	lockMoved := releaseGit(t, e, dir, "status", "--porcelain") == "M jk-lock.toml"
	if said := strings.Contains(r.stdout+r.stderr, "changed outside this checkout"); said != lockMoved {
		t.Errorf("the lock around it changed %v, said %v: %s", lockMoved, said, r)
	}
	t.Logf("the lock around the member changed: %v", lockMoved)
}

// jk release leaves a clean tree, whatever happens: what its relock changes (the lock's form line
// and the wiring beside it, of an older form) is in the version commit; and where the version move,
// the relock or the commit fails, the tag and every change are taken back.
func TestJavaReleaseLeavesACleanTree(t *testing.T) {
	e := javaEnv(t)
	dir, commit, _ := releaseApp(t, e, nil)
	if r := e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	refreshesSettled(t, e)
	formLine := olderForm(t, dir)
	lock, guide, manifest := filepath.Join(dir, "jk-lock.toml"), filepath.Join(dir, agents.GuideFile), filepath.Join(dir, "jk.toml")
	good := read(t, manifest)
	const notes = "Unreleased\n"
	write(t, filepath.Join(dir, "NOTES"), notes)
	untagged := func(msg string) {
		t.Helper()
		commit(msg)
		releaseGit(t, e, dir, "tag", "-d", "v1.2.0")
	}

	const back = "the checkout is as it was"
	fails := func(name, says, ends string) {
		t.Helper()
		head := releaseGit(t, e, dir, "rev-parse", "HEAD")
		r := e.jk(dir, "--no-ansi", "release", "-S", "--no-push")
		if r.code == 0 || !strings.Contains(r.stdout+r.stderr, says) || !strings.Contains(r.stdout+r.stderr, ends) {
			t.Errorf("%s: %s", name, r)
		}
		if st, tags, now := releaseGit(t, e, dir, "status", "--porcelain"), releaseGit(t, e, dir, "tag", "--list"), releaseGit(t, e, dir, "rev-parse", "HEAD"); st != "" || tags != "" || now != head {
			t.Errorf("%s left changes %q, tags %q, HEAD moved %v", name, st, tags, now != head)
			releaseGit(t, e, dir, "reset", "-q", "--hard", head)
		}
	}
	lang := `commons-lang3 = \"(3\\.21\\.0)\"`
	write(t, manifest, good+"\n[[release.files]]\npath = \"NOTES\"\npattern = \"version ([0-9.]+)\"\n")
	untagged("A pattern that matches nothing")
	fails("a version move that fails", "could not move jk.toml to 1.2.1", "nothing was tagged or changed")
	write(t, manifest, good+"\n[[release.files]]\npath = \"jk.toml\"\npattern = \""+lang+"\"\n")
	untagged("A dependency no repository has once moved")
	fails("a relock that fails", "relocking failed", back)
	write(t, manifest, good)
	untagged("Good")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	mkdir(t, filepath.Dir(hook))
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho no commits today >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	fails("a commit that fails", "no commits today", back)
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}

	if r := e.jk(dir, "--no-ansi", "release", "-S", "--no-push"); r.code != 0 {
		t.Fatalf("jk release: %s", r)
	}
	if st := releaseGit(t, e, dir, "status", "--porcelain"); st != "" {
		t.Errorf("jk release left changes:\n%s", st)
	}
	files := strings.Fields(releaseGit(t, e, dir, "show", "--name-only", "--format=", "HEAD"))
	for _, f := range []string{"jk.toml", "jk-lock.toml", agents.GuideFile} {
		if !slices.Contains(files, f) {
			t.Errorf("the version commit holds no %s: %v", f, files)
		}
	}
	if !strings.Contains(read(t, lock), formLine) || strings.Contains(read(t, guide), agents.BeginPrefix+" -->") {
		t.Error("the relock moved no form: the test shows nothing")
	}
	if r := e.jk(dir, "--no-ansi", "release", "--undo"); r.code != 0 {
		t.Errorf("jk release --undo: %s", r)
	}
	if st, now := releaseGit(t, e, dir, "status", "--porcelain"), read(t, manifest); st != "" || now != good {
		t.Errorf("the undo left changes %q, jk.toml as released %v", st, now == good)
	}
}
