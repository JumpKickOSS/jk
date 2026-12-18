package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
)

// formGit runs git in dir with no user or system configuration, failing t.
func formGit(t *testing.T, git, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The project's form in a Go-only jk.toml workspace (docs/design/project-form.md): on CI a build
// without a lock runs and leaves the tree untouched; on a developer's machine the first build
// writes a lock of the form alone; a lock of an earlier jk is rewritten with one notice line, in
// each output mode; a newer form makes jk update itself, and an update that cannot happen is one
// plain error that writes nothing; a lock and an agent wiring of an earlier jk are rewritten
// together by the next build, offline, on one notice line.
func TestFormGoWorkspace(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	e := newEnv(t)
	dir := fixture(t, "duo")
	lock := filepath.Join(dir, workspace.LockName)
	formLine := "form = " + strconv.Itoa(release.Form) + "\n"
	formGit(t, git, dir, "init", "-q")
	formGit(t, git, dir, "add", "-A")
	formGit(t, git, dir, "commit", "-q", "-m", "fixture")

	// CI: the record is absent, nothing jk owns needs regenerating: the build runs, writes
	// nothing, and says nothing to a person.
	r := e.runEnv(dir, []string{"CI=true"}, "-u", "build")
	if r.code != 0 {
		t.Fatalf("CI build without a lock: %s", r)
	}
	if st := formGit(t, git, dir, "status", "--porcelain", "--untracked-files=all"); st != "" {
		t.Fatalf("a CI build changed the tree:\n%s", st)
	}
	if strings.Contains(r.stdout+r.stderr, workspace.LockName) {
		t.Errorf("a CI build told a person about the lock:\n%s", r)
	}
	// The agent channel has the fact.
	r = e.runEnv(dir, []string{"CI=true"}, "-O", "jsonl", "build")
	if r.code != 0 || !strings.Contains(r.stdout, "jk-lock.toml is missing, and jk writes none by itself here: CI=true") {
		t.Fatalf("CI build under -O jsonl lacks the info note: %s", r)
	}

	// A developer's machine: the first build writes the lock, the form alone.
	if r = e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if b, err := os.ReadFile(lock); err != nil || !strings.HasSuffix(string(b), formLine) || strings.Contains(string(b), "[") {
		t.Fatalf("first build's lock (%v):\n%s", err, b)
	}
	if strings.Contains(r.stdout+r.stderr, "notice") {
		t.Errorf("a first lock is no form move:\n%s", r)
	}

	// A lock an earlier jk wrote (no form): the next build rewrites it, one notice line.
	notice := "rewrote jk-lock.toml for form " + strconv.Itoa(release.Form)
	for _, mode := range []struct {
		name string
		args []string
		want string
	}{
		{"plain", []string{"-u", "build"}, "notice: "},
		{"quiet", []string{"-u", "-q", "build"}, "notice: "},
		{"color", []string{"--color", "always", "build"}, ""},
		{"jsonl", []string{"-O", "jsonl", "build"}, `"code":"core:form"`},
	} {
		write(t, lock, "# jk-lock.toml: written by an earlier jk\n")
		r = e.jk(dir, mode.args...)
		if r.code != 0 {
			t.Fatalf("%s: build over an earlier lock: %s", mode.name, r)
		}
		out := r.stdout + r.stderr
		if strings.Count(out, notice) != 1 || !strings.Contains(out, mode.want) {
			t.Errorf("%s: want one %q line (with %q):\n%s", mode.name, notice, mode.want, r)
		}
		if b, _ := os.ReadFile(lock); !strings.Contains(string(b), formLine) {
			t.Errorf("%s: the lock was not rewritten:\n%s", mode.name, b)
		}
		// Nothing moved: the next build says nothing of it.
		if r = e.jk(dir, mode.args...); r.code != 0 || strings.Contains(r.stdout+r.stderr, notice) {
			t.Errorf("%s: a second build: %s", mode.name, r)
		}
	}

	// A newer form: jk would update itself; not installed in the home it cannot, and fails writing
	// nothing.
	newer := "# jk-lock.toml\nform = " + strconv.Itoa(release.Form+1) + "\n"
	write(t, lock, newer)
	r = e.jk(dir, "-u", "build")
	want := "jk-lock.toml is at form " + strconv.Itoa(release.Form+1) + " and this jk ("
	if r.code == 0 || !strings.Contains(r.stderr, want) || !strings.Contains(r.stderr, "this jk is not the one installed in its home") {
		t.Fatalf("build of a newer form: %s", r)
	}
	if b, _ := os.ReadFile(lock); string(b) != newer {
		t.Fatalf("the newer lock changed:\n%s", b)
	}
	write(t, lock, "# h\n"+formLine)

	// The agent wiring: written by jk agents, then made an earlier jk's (a lock and a marker
	// without a form, as a 0.73 project holds), with a file jk agents wrote gone: the next build,
	// offline, reads the lock as it is, writes it back at this form, rewrites what jk agents wrote,
	// and names every file on one notice line.
	if r = e.jk(dir, "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	guide := filepath.Join(dir, agents.GuideFile)
	b, _ := os.ReadFile(guide)
	if form, wired := agents.GuideForm(string(b)); !wired || form != release.Form {
		t.Fatalf("jk agents wrote form %d:\n%s", form, b)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	if r = e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	// The AGENTS.md refresh after that build must not race the edits below (it would write the
	// marker back at this form, and the next build would have no wiring to rewrite).
	refreshesSettled(t, e)
	held, _ := os.ReadFile(lock)
	write(t, lock, strings.Replace(string(held), formLine, "", 1))
	write(t, guide, strings.Replace(string(b), agents.Begin, agents.BeginPrefix+" -->", 1))
	mcp := filepath.Join(dir, ".mcp.json")
	if err := os.Remove(mcp); err != nil {
		t.Fatal(err)
	}
	r = e.runEnv(dir, []string{"JK_OFFLINE=1"}, "-u", "build")
	if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "notice: ") != 1 || !strings.Contains(out, "rewrote jk-lock.toml, AGENTS.md for form") {
		t.Fatalf("offline build after an earlier lock and wiring: %s", r)
	}
	if got, _ := os.ReadFile(lock); string(got) != string(held) {
		t.Errorf("the lock was not written back as it was, at this form:\n%s\nwant:\n%s", got, held)
	}
	b, _ = os.ReadFile(guide)
	if form, _ := agents.GuideForm(string(b)); form != release.Form {
		t.Fatalf("the wiring was not rewritten:\n%s", b)
	}
	if _, err := os.Stat(mcp); err == nil {
		t.Fatalf("a deleted .mcp.json was written again: only jk agents writes a file that is not there")
	}
	if r = e.jk(dir, "-u", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Fatalf("a second build rewrote again: %s", r)
	}
}

// A group root's members each get the check (docs/design/project-form.md): a member whose lock is
// of a newer form stops with the error its job would end with while the others run, and each
// member lock an earlier jk wrote is rewritten with a notice line of its own.
func TestFormGroupRoot(t *testing.T) {
	e := newEnv(t)
	root := t.TempDir()
	member := func(name, lock string) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "go.mod"), "module example.com/"+name+"\n\ngo 1.25\n")
		write(t, filepath.Join(dir, name+".go"), "package "+name+"\n\nfunc Answer() int { return 42 }\n")
		write(t, filepath.Join(dir, "jk.toml"), "name = \""+name+"\"\n")
		if lock != "" {
			write(t, filepath.Join(dir, workspace.LockName), lock)
		}
		return filepath.Join(dir, workspace.LockName)
	}
	earlier := "# jk-lock.toml: written by an earlier jk\n"
	newer := "# jk-lock.toml\nform = " + strconv.Itoa(release.Form+1) + "\n"
	alpha, bravo, charlie := member("alpha", earlier), member("bravo", earlier), member("charlie", newer)
	write(t, filepath.Join(root, "jk.toml"), "[workspaces]\nmembers = [\"alpha\", \"bravo\", \"charlie\"]\n")

	// On CI: the members whose locks name no form build as they are and nothing is written; the
	// newer one fails, fetching nothing, its error naming the member as -C takes it from here.
	r := e.runEnv(root, []string{"CI=true"}, "-u", "build")
	if r.code == 0 || strings.Contains(r.stdout+r.stderr, "rewrote") || !strings.Contains(r.stdout+r.stderr, "run the command in the member itself (jk -C charlie ...)") {
		t.Fatalf("a group root on CI: %s", r)
	}
	for _, f := range []string{alpha, bravo} {
		if b, _ := os.ReadFile(f); string(b) != earlier {
			t.Errorf("on CI %s was written:\n%s", f, b)
		}
	}

	r = e.jk(root, "-u", "build")
	if r.code == 0 {
		t.Fatalf("a member of a newer form did not fail the run: %s", r)
	}
	notice := "rewrote jk-lock.toml for form " + strconv.Itoa(release.Form)
	if n := strings.Count(r.stdout+r.stderr, notice); n != 2 {
		t.Errorf("%d notice lines, want one per member lock rewritten (2): %s", n, r)
	}
	want := "jk-lock.toml is at form " + strconv.Itoa(release.Form+1) + " and this jk ("
	if !strings.Contains(r.stderr, want) || !strings.Contains(r.stdout+r.stderr, "charlie") {
		t.Errorf("charlie's error is missing: %s", r)
	}
	for _, f := range []string{alpha, bravo} {
		if form, _, _ := workspace.ReadForm(f); form != release.Form {
			t.Errorf("%s is at form %d", f, form)
		}
	}
	if b, _ := os.ReadFile(charlie); string(b) != newer {
		t.Errorf("charlie's newer lock changed:\n%s", b)
	}
	r = e.jk(root, "-u", "build", "-m", "alpha", "-m", "bravo")
	if r.code != 0 || strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Errorf("a second build of the members: %s", r)
	}
}

// runEnv is jk in dir with extra variables.
func (e *env) runEnv(dir string, extra []string, args ...string) result {
	e.t.Helper()
	return e.run(dir, extra, filepath.Join(bin, exe("jk")), args...)
}
