package e2e

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
)

// A lock of a form this jk does not read is never read in silence: jk deps, jk why, jk export, jk
// sync and jk toolchain list answer without it and say so (and refuse on a CI, as a build does),
// the verb that writes a new one over it says what that lost, and jk lock that cannot write fails
// naming the file in the way. People and agents both hear it.
func TestJavaLockNotReadIsSaid(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	if r := firstJavaBuild(t, e, dir, "lock"); r.code != 0 {
		t.Fatalf("jk lock: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	old := strconv.Itoa(release.ReadsSince - 1)
	stale := "form = " + old + "\n\n[inputs]\njava = \"sha256:" + strings.Repeat("a", 64) + "\"\n\n" +
		"[[toolchain]]\nkind = \"jdk\"\ntoolchain = \"toolchain:jdk:temurin-1.2.3\"\nversion = \"1.2.3\"\nexact = true\n\n" +
		"[[source]]\nname = \"lib\"\ngit = \"file:///r/lib\"\nref = \"tag:v1\"\ncommit = \"" + strings.Repeat("a", 40) + "\"\n\n" +
		"[pack.java.members]\n\".\" = '''\nversion = 1\n'''\n"
	write(t, lock, stale)
	unread := workspace.LockName + " is at form " + old + ", older than any this jk reads, so jk resolved without it: run jk lock"
	replaced := workspace.LockName + " was at form " + old + ", which this jk does not read: everything was resolved anew, so versions may have moved; pin again what jk toolchain pin had pinned"
	noPins := workspace.LockName + " (form " + old + ") is not read, nor its pins: run jk lock"

	// Answers that write no lock.
	for _, c := range []struct {
		args       []string
		says, want string
	}{
		{[]string{"deps"}, unread, "commons-lang3 3.21.0"},
		{[]string{"why", "commons-lang3"}, unread, "declared 3.21.0 in jk.toml"},
		{[]string{"why", "no-such-package"}, unread, "no member depends on no-such-package"},
		{[]string{"export", "maven", "--dry-run"}, unread, "would write pom.xml"},
		{[]string{"sync"}, unread, "Synced"},
		{[]string{"toolchain", "list"}, noPins, ""},
	} {
		r := e.jk(dir, c.args...)
		if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, c.says) != 1 || !strings.Contains(out, c.want) || strings.Contains(out, "1.2.3") {
			t.Errorf("jk %v: want %q once and %q: %s", c.args, c.says, c.want, r)
		}
		if r := e.jk(dir, append([]string{"-O", "jsonl"}, c.args...)...); r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, c.says) {
			t.Errorf("jk -O jsonl %v: want %q: %s", c.args, c.says, r)
		}
		if c.says == unread && c.args[0] != "sync" {
			if r := e.runEnv(dir, []string{"CI=true"}, c.args...); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "Run jk lock") {
				t.Errorf("jk %v on a CI: %s", c.args, r)
			}
		}
	}
	if got := read(t, lock); got != stale {
		t.Fatalf("a question wrote the lock:\n%s", got)
	}

	// The agent wiring moves with the lock: a file of it jk cannot rewrite stops both.
	mcp := filepath.Join(dir, ".mcp.json")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	guide := filepath.Join(dir, agents.GuideFile)
	write(t, guide, reBegin(read(t, guide), agents.BeginPrefix+" -->"))
	strict := read(t, mcp)
	write(t, mcp, "// mine\n"+strict)
	if r := e.jk(dir, "build"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, unread) {
		t.Errorf("jk build beside a .mcp.json with a comment: %s", r)
	}
	for _, args := range [][]string{{"lock"}, {"-O", "jsonl", "lock"}} {
		r := e.jk(dir, args...)
		if out := r.stdout + r.stderr; r.code == 0 || !strings.Contains(out, workspace.LockName+" was not written: .mcp.json: ") ||
			!strings.Contains(out, "fix it, then run jk lock") || strings.Contains(out, "up to date") {
			t.Errorf("jk %v beside a .mcp.json with a comment: %s", args, r)
		}
	}
	if got := read(t, lock); got != stale {
		t.Fatalf("the lock was written:\n%s", got)
	}
	write(t, mcp, strict)

	// The verbs that write it.
	for _, args := range [][]string{{"build"}, {"lock"}, {"-O", "jsonl", "build"}, {"-O", "jsonl", "lock"}} {
		write(t, lock, stale)
		r := e.jk(dir, args...)
		if n := strings.Count(r.stdout+r.stderr, replaced); r.code != 0 || n == 0 || n > 1 && args[0] != "-O" {
			t.Errorf("jk %v: said %d times: %s", args, n, r)
		}
		l, err := workspace.ReadLock(lock)
		if err != nil || l.Form != release.Form || len(l.Toolchains)+len(l.Sources) != 0 || len(l.Packs["java"]) == 0 {
			t.Errorf("jk %v: the lock (%v):\n%s", args, err, read(t, lock))
		}
		if r := e.jk(dir, args...); r.code != 0 || strings.Contains(r.stdout+r.stderr, "resolved anew") {
			t.Errorf("jk %v again: %s", args, r)
		}
	}
}
