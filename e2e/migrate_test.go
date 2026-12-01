package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

// A workspace as the Java jk 0.60.0 wrote and locked it (testdata/javamigrate: lib, app, and droid,
// an Android member, listed after the lock was written): a build stops before any work, naming
// jk migrate; jk migrate --dry-run writes nothing; jk migrate rewrites every manifest, translates
// the lock keeping every version and digest it pins (compared row by row), names droid as a build
// would and still writes the others' pins; with droid left out, jk test passes, the lock is this
// jk's, nothing warns, and a second jk migrate changes nothing.
func TestJavaMigrate(t *testing.T) {
	e := javaEnv(t)
	e.vars = slices.DeleteFunc(e.vars, func(kv string) bool { return strings.HasPrefix(kv, "JK_LEGACY_LOCK=") })
	dir := fixture(t, "javamigrate")
	lockFile := filepath.Join(dir, "jk-lock.toml")
	oldLock := read(t, lockFile)
	guide := filepath.Join(dir, "AGENTS.md")
	const guideText = "# mig\n\n<!-- BEGIN:jumpkick -->\nold section\n<!-- END:jumpkick -->\n"
	write(t, guide, guideText)

	r := e.jk(dir, "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "this jk.toml is in the format of jk 0.60 and earlier") || !strings.Contains(r.stdout+r.stderr, "`jk migrate`") {
		t.Fatalf("a build of the old workspace: %s", r)
	}
	r = e.jk(dir, "migrate", "--dry-run")
	if r.code != 0 || !strings.Contains(r.stdout, "would rewrite droid/jk.toml") || !strings.Contains(r.stdout, "would translate jk-lock.toml (jk 0.60.0, 11 rows)") {
		t.Fatalf("dry run: %s", r)
	}
	if read(t, lockFile) != oldLock || !strings.Contains(read(t, filepath.Join(dir, "jk.toml")), "\njava    = 25\n") {
		t.Fatal("the dry run wrote")
	}
	// The refused build wrote nothing into the project (jk migrate refuses a dirty tree): jkd
	// refreshes AGENTS.md just after a build, so it is watched for a while.
	for i := 0; i < 30; i++ {
		if read(t, guide) != guideText {
			t.Fatalf("the refused build rewrote AGENTS.md:\n%s", read(t, guide))
		}
		time.Sleep(100 * time.Millisecond)
	}

	r = e.jk(dir, "migrate")
	out := r.stdout + r.stderr
	if r.code == 0 {
		t.Errorf("an unmigratable member, exit 0: %s", r)
	}
	for _, want := range []string{
		"rewrote lib/jk.toml",
		"droid: not built: Android is not built by this release of JumpKick",
		"lib: from the Java jk's lock: 11 rows kept as pinned",
		"translated the Java jk's jk-lock.toml (jk 0.60.0, 11 rows): 11 kept as pinned, 0 moved, 0 added",
		"migrated with notes",
		"One-way",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("jk migrate does not say %q:\n%s", want, out)
		}
	}
	if old, now := lockRows(t, oldLock, false), lockRows(t, read(t, lockFile), true); len(old) == 0 || !mapsEqual(old, now) {
		t.Errorf("the lock's versions moved:\nold %v\nnew %v", old, now)
	}
	if _, err := os.Stat(lockFile + ".old"); err == nil {
		t.Error("the old lock was left set aside")
	}
	if !strings.Contains(read(t, filepath.Join(dir, "lib", "jk.toml")), "[java.test]") {
		t.Errorf("lib's [test] jvm-args did not move:\n%s", read(t, filepath.Join(dir, "lib", "jk.toml")))
	}

	root := filepath.Join(dir, "jk.toml")
	write(t, root, strings.Replace(read(t, root), `members = ["lib", "app", "droid"]`, `members = ["lib", "app"]`, 1))
	r = e.jk(dir, "test")
	if r.code != 0 || strings.Contains(strings.ToLower(r.stdout+r.stderr), "warning") {
		t.Fatalf("jk test of the migrated workspace: %s", r)
	}
	if now := lockRows(t, read(t, lockFile), true); !mapsEqual(lockRows(t, oldLock, false), now) {
		t.Errorf("the versions moved at the first test: %v", now)
	}
	r = e.jk(dir, "build")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "wrote jk-lock.toml") {
		t.Errorf("a second build rewrote the lock or failed: %s", r)
	}
	before := read(t, lockFile)
	r = e.jk(dir, "migrate")
	if r.code != 0 || !strings.Contains(r.stdout, "nothing to migrate") || read(t, lockFile) != before {
		t.Errorf("a second jk migrate: %s", r)
	}
}

// lockRows is the [[artifact]] rows of a lock as name → version@checksum: an old lock's own, or
// (members) the union of each member's lock text in this jk's lock.
func lockRows(t *testing.T, text string, members bool) map[string]string {
	t.Helper()
	type row struct {
		Name, Version, Checksum string
	}
	type jkLock struct {
		Artifact []row `toml:"artifact"`
	}
	out := map[string]string{}
	add := func(l jkLock) {
		for _, a := range l.Artifact {
			out[a.Name] = a.Version + "@" + a.Checksum
		}
	}
	if !members {
		var l jkLock
		if err := toml.Unmarshal([]byte(text), &l); err != nil {
			t.Fatal(err)
		}
		add(l)
		return out
	}
	var doc struct {
		Pack struct {
			Java struct {
				Members map[string]string `toml:"members"`
			} `toml:"java"`
		} `toml:"pack"`
	}
	if err := toml.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	for _, m := range doc.Pack.Java.Members {
		var l jkLock
		if err := toml.Unmarshal([]byte(m), &l); err != nil {
			t.Fatal(err)
		}
		add(l)
	}
	return out
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}
