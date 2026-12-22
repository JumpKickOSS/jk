package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/transport"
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
