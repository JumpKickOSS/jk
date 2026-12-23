package e2e

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/workspace"
)

// The project form's reproductions (docs/design/project-form.md): each case drives real binaries
// of more than one form. formJK builds jk with release.Form and release.ReadsSince replaced (a
// go build -overlay of internal/release/form.go) and its own version, so the older and newer
// cases run for real.

var (
	formBinsMu sync.Mutex
	formBins   = map[string]string{}
)

// beginMarker is jk's begin marker in AGENTS.md, whatever it carries (its form, its list).
var beginMarker = regexp.MustCompile(`<!-- BEGIN:jumpkick[^\n]*?-->`)

// reBegin is text with its begin marker replaced by marker: an older form's, faked.
func reBegin(text, marker string) string {
	if loc := beginMarker.FindStringIndex(text); loc != nil {
		return text[:loc[0]] + marker + text[loc[1]:]
	}
	return text
}

// beginLine is text's begin marker as written.
func beginLine(text string) string { return beginMarker.FindString(text) }

// hasForm reports whether text's begin marker names form.
func hasForm(text string, form int) bool {
	f, wired := agents.GuideForm(text)
	return wired && f == form
}

// formJK is a jk of form and readsSince, built once per test binary beside the tested one.
func formJK(t *testing.T, form, readsSince int) string {
	t.Helper()
	key := fmt.Sprintf("%d-%d", form, readsSince)
	overlay := formOverlay(t, form, readsSince)
	formBinsMu.Lock()
	defer formBinsMu.Unlock()
	if b, ok := formBins[key]; ok {
		return b
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(filepath.Dir(overlay), exe("jk"))
	cmd := exec.Command("go", "build", "-overlay", overlay, "-ldflags", "-X main.version=0.0.0-form"+key, "-o", out, "./cmd/jk")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building a jk of form %s: %v\n%s", key, err, b)
	}
	if got := builtForm(t, out); got != form {
		t.Fatalf("the jk built of form %d reads form %d: the overlay %s replaced nothing", form, got, overlay)
	}
	formBins[key] = out
	return out
}

// builtForm is the project form the jk at path was built with, as jk self status -O jsonl says it,
// run in a home and user directory of its own (a test release runs only inside the test's
// temporary directory). A fixture built of another form that says this one is a test that proves
// nothing; each is held to it right after it is built.
func builtForm(t *testing.T, path string) int {
	t.Helper()
	tmp := t.TempDir()
	user := filepath.Join(tmp, "user")
	if err := os.MkdirAll(user, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "self", "status", "-O", "jsonl")
	cmd.Dir = tmp
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "JK_E2E_TMP=" + tmp, "JK_HOME=" + filepath.Join(tmp, "jkhome"),
		"HOME=" + user, "USERPROFILE=" + user, "JK_FORGE_CLI=0", "JK_AUTO_UPDATE=0", "NO_COLOR=1"}
	if v := os.Getenv("SYSTEMROOT"); v != "" {
		cmd.Env = append(cmd.Env, "SYSTEMROOT="+v)
	}
	out, err := combinedLimited(cmd, time.Minute)
	if err != nil {
		t.Fatalf("%s self status: %v\n%s", path, err, out)
	}
	for _, ev := range events(t, string(out)) {
		if ev["type"] == "self" {
			if f, ok := ev["form"].(float64); ok {
				return int(f)
			}
		}
	}
	t.Fatalf("%s self status says no form:\n%s", path, out)
	return 0
}

// combinedLimited is cmd.CombinedOutput, killed after limit.
func combinedLimited(cmd *exec.Cmd, limit time.Duration) ([]byte, error) {
	timer := time.AfterFunc(limit, func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	defer timer.Stop()
	cmd.WaitDelay = 5 * time.Second
	return cmd.CombinedOutput()
}

// formOverlay is a go build -overlay file replacing internal/release/form.go with one of form and
// readsSince (written once per test binary, beside the binaries).
func formOverlay(t *testing.T, form, readsSince int) string {
	t.Helper()
	key := fmt.Sprintf("%d-%d", form, readsSince)
	dir := filepath.Join(bin, "form-"+key)
	overlay := filepath.Join(dir, "overlay.json")
	formBinsMu.Lock()
	defer formBinsMu.Unlock()
	if fileExists(overlay) {
		return overlay
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(root, "internal", "release", "form.go"))
	if err != nil {
		t.Fatal(err)
	}
	text := regexp.MustCompile(`(?m)^const Form = \d+$`).ReplaceAllString(string(src), "const Form = "+strconv.Itoa(form))
	text = regexp.MustCompile(`(?m)^const ReadsSince = \d+$`).ReplaceAllString(text, "const ReadsSince = "+strconv.Itoa(readsSince))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	replaced := filepath.Join(dir, "form.go")
	if err := os.WriteFile(replaced, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]map[string]string{"Replace": {filepath.Join(root, "internal", "release", "form.go"): replaced}})
	if err := os.WriteFile(overlay, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return overlay
}

// with runs the jk at exe in dir with extra variables.
func (e *env) with(exe, dir string, extra []string, args ...string) result {
	e.t.Helper()
	return e.run(dir, extra, exe, args...)
}

// formRepo is a fixture in a committed git repository.
func formRepo(t *testing.T, git, name string) string {
	t.Helper()
	dir := fixture(t, name)
	formGit(t, git, dir, "init", "-q")
	formGit(t, git, dir, "add", "-A")
	formGit(t, git, dir, "commit", "-q", "-m", "fixture")
	return dir
}

func gitOrSkip(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	return git
}

func status(t *testing.T, git, dir string) string {
	t.Helper()
	return formGit(t, git, dir, "status", "--porcelain", "--untracked-files=all")
}

func commitAll(t *testing.T, git, dir, msg string) {
	t.Helper()
	formGit(t, git, dir, "add", "-A")
	formGit(t, git, dir, "commit", "-q", "--allow-empty", "-m", msg)
}

// Where jk may not write (CI, JK_AUTO_UPDATE=0, auto-update = false in the home's config.toml) a
// build writes nothing; on a developer's machine the first build writes the lock; a jk of the next
// form brings a lock of this form to its own, in each output mode, with one notice (t1-t4).
func TestFormFirstBuildWritesOnlyWhereAllowed(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := formRepo(t, git, "duo")
	cfg := filepath.Join(e.home, "config.toml")
	for _, c := range []struct {
		name   string
		extra  []string
		config string
	}{{"CI", []string{"CI=true"}, ""}, {"JK_AUTO_UPDATE=0", []string{"JK_AUTO_UPDATE=0"}, ""}, {"config", nil, "[config]\nauto-update = false\n"}} {
		if c.config != "" {
			write(t, cfg, c.config)
		}
		if r := e.runEnv(dir, c.extra, "-u", "build"); r.code != 0 {
			t.Fatalf("%s: build: %s", c.name, r)
		}
		if st := status(t, git, dir); st != "" {
			t.Fatalf("%s: the build wrote:\n%s", c.name, st)
		}
		os.Remove(cfg)
	}
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("first build: %s", r)
	}
	if form, _, _ := workspace.ReadForm(filepath.Join(dir, workspace.LockName)); form != release.Form {
		t.Fatalf("first lock at form %d", form)
	}
	commitAll(t, git, dir, "lock")
	notice := "rewrote jk-lock.toml for form " + strconv.Itoa(release.Form+1)
	for _, mode := range []struct {
		name string
		args []string
		want string
	}{
		{"plain", []string{"--no-ansi", "build"}, "notice: "},
		{"quiet", []string{"-q", "build"}, "notice: "},
		{"color", []string{"--color", "always", "build"}, ""},
		{"jsonl", []string{"-O", "jsonl", "build"}, `"code":"core:form"`},
		{"agent", []string{"-a", "build"}, "notice: "},
	} {
		r := e.with(jk2, dir, nil, mode.args...)
		if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, notice) != 1 || !strings.Contains(out, mode.want) {
			t.Errorf("%s: want one %q (with %q): %s", mode.name, notice, mode.want, r)
		}
		if form, _, _ := workspace.ReadForm(filepath.Join(dir, workspace.LockName)); form != release.Form+1 {
			t.Errorf("%s: the lock is at form %d", mode.name, form)
		}
		if mode.name == "jsonl" && r.stderr != "" {
			t.Errorf("-O jsonl wrote to stderr: %s", r.stderr)
		}
		formGit(t, git, dir, "checkout", "-q", "--", workspace.LockName)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "target", "jk-results.md")); err == nil && !strings.Contains(string(b), "rewrote") {
		t.Logf("jk-results.md does not name the form move:\n%s", b)
	}
	e.jk(dir, "daemon", "stop")
	e.with(jk2, dir, nil, "daemon", "stop")
}

// An older jk meeting a newer form: where jk may not write or fetch it fetches nothing and says
// why; elsewhere it tries to update (here it cannot: this jk is not installed in the home, and the
// site the environment names is never asked, TestFormUpdatesThroughTheBackgroundUpdate updates
// for real) and says so; a re-run
// mark of another form does not stop it; no verb changes the tree, and nothing is installed
// (t6).
func TestFormNewerFetchesOnlyThroughTheHomesJk(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := formRepo(t, git, "duo")
	if r := e.with(jk2, dir, nil, "-u", "build"); r.code != 0 {
		t.Fatalf("jk2 build: %s", r)
	}
	e.with(jk2, dir, nil, "daemon", "stop")
	commitAll(t, git, dir, "form 2")
	var asked atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		http.NotFound(w, nil)
	}))
	defer site.Close()
	unreachable := "JK_RELEASES_URL=" + site.URL
	for _, c := range []struct {
		name  string
		extra []string
		want  string
	}{
		// Which of its true reasons (not run from a home's bin; installed in another home than the
		// one named) depends on where the test's binary lives: the gate stages it in a bin.
		{"dev", []string{unreachable}, "here: this jk is not the one installed in its home ("},
		{"CI", []string{unreachable, "CI=true"}, "jk fetches no release by itself here: CI=true"},
		{"off", []string{unreachable, "JK_AUTO_UPDATE=0"}, "auto-update is off (JK_AUTO_UPDATE)"},
		// A re-run jk never chooses again, whatever form its mark names.
		{"another form's re-run mark", []string{unreachable, "JK_FORM_RERUN=1"}, "which another jk ran for form 1"},
	} {
		r := e.runEnv(dir, c.extra, "-u", "build")
		if r.code != 2 || !strings.Contains(r.stdout+r.stderr, c.want) {
			t.Errorf("%s: want %q: %s", c.name, c.want, r)
		}
	}
	for _, v := range [][]string{{"status"}, {"history"}, {"config", "list"}, {"env"}, {"results"}, {"lock"}, {"toolchain", "list"}} {
		r := e.runEnv(dir, []string{unreachable, "CI=true"}, append([]string{"-u"}, v...)...)
		if r.code == 0 && v[0] == "lock" {
			t.Errorf("jk %v on a newer form succeeded: %s", v, r)
		}
	}
	r := e.runEnv(dir, []string{unreachable, "CI=true"}, "-O", "jsonl", "build")
	if r.code == 0 || r.stderr != "" || !strings.Contains(r.stdout, `"severity":"error"`) || !strings.Contains(r.stdout, `"code":"core:form"`) {
		t.Errorf("-O jsonl: %s", r)
	}
	if st := status(t, git, dir); st != "" {
		t.Errorf("the tree changed:\n%s", st)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("the site JK_RELEASES_URL names was asked %d times: a form's update reads only the home's", n)
	}
	if _, err := os.Stat(filepath.Join(e.home, "bin")); err == nil {
		t.Errorf("a release was installed into the home")
	}
}

// Where jk may not write, a jk of the next form runs a build from a lock of this form as it is,
// with an info fact and no write, and a command whose purpose is the write (jk lock) writes; a jk
// whose oldest read form is past the lock's refuses the build there, naming jk lock, and brings
// the lock to its form (resolving it anew) where it may write (t7, rule C).
func TestFormOlderLockWhereJkMayNotWrite(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := formRepo(t, git, "duo")
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	e.jk(dir, "daemon", "stop")
	commitAll(t, git, dir, "form 1")
	lock := filepath.Join(dir, workspace.LockName)
	for _, c := range []struct {
		name  string
		extra []string
		cause string
	}{{"CI", []string{"CI=true"}, "CI=true"}, {"off", []string{"JK_AUTO_UPDATE=0"}, "auto-update is off (JK_AUTO_UPDATE)"}} {
		r := e.with(jk2, dir, c.extra, "-u", "-O", "jsonl", "build")
		if r.code != 0 || !strings.Contains(r.stdout, "is at form "+strconv.Itoa(release.Form)+"; jk reads it as it is and writes nothing by itself here: "+c.cause) {
			t.Errorf("%s: build: %s", c.name, r)
		}
		if st := status(t, git, dir); st != "" {
			t.Errorf("%s: the build wrote:\n%s", c.name, st)
		}
		r = e.with(jk2, dir, c.extra, "-u", "lock")
		if form, _, _ := workspace.ReadForm(lock); r.code != 0 || form != release.Form+1 {
			t.Errorf("%s: jk lock (form %d): %s", c.name, form, r)
		}
		formGit(t, git, dir, "checkout", "-q", "--", workspace.LockName)
	}
	e.with(jk2, dir, nil, "daemon", "stop")

	jk2s := formJK(t, release.Form+1, release.Form+1)
	r := e.with(jk2s, dir, []string{"CI=true"}, "-u", "build")
	if r.code == 0 || !strings.Contains(r.stdout+r.stderr, "older than any this jk") || !strings.Contains(r.stdout+r.stderr, "Run jk lock") ||
		!strings.Contains(r.stdout+r.stderr, "here: CI=true") {
		t.Errorf("a stale lock on CI: %s", r)
	}
	if st := status(t, git, dir); st != "" {
		t.Errorf("a refused build wrote:\n%s", st)
	}
	r = e.with(jk2s, dir, nil, "-u", "build")
	if form, _, _ := workspace.ReadForm(lock); r.code != 0 || form != release.Form+1 || !strings.Contains(r.stdout+r.stderr, "rewrote jk-lock.toml for form") {
		t.Errorf("a stale lock off CI (form %d): %s", form, r)
	}
	e.with(jk2s, dir, nil, "daemon", "stop")
}

// A wired repository with no jk.toml (go.mod alone), wired for Claude Code only, an earlier
// form's marker, a person's own edits, a deleted settings file and a .vscode directory a teammate
// added: no command that runs no job, and no job where jk may not write (CI, the off switch),
// writes into it, this jk's or the next form's (a job elsewhere regenerates it:
// TestFormWiringWithoutLock). Given a jk.toml, the job that writes the lock regenerates only what holds jk's entry: the
// section, and .mcp.json with the person's server kept; the deleted file stays deleted and no file
// appears for another agent, until jk agents writes it. A read-only AGENTS.md is left alone, with
// one warning naming it on each job (t8, t13).
func TestFormRewritesOnlyJksWiring(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	jk := filepath.Join(bin, exe("jk"))
	dir := fixture(t, "tiny")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil { // the project uses Claude Code
		t.Fatal(err)
	}
	formGit(t, git, dir, "init", "-q")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	for _, f := range []string{".mcp.json", ".claude/settings.json"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Fatalf("Claude Code was not wired: %v", err)
		}
	}
	e.jk(dir, "daemon", "stop")
	commitAll(t, git, dir, "wired")
	guide := filepath.Join(dir, agents.GuideFile)
	b, _ := os.ReadFile(guide)
	write(t, guide, reBegin(string(b), agents.BeginPrefix+" -->")+"my own note outside\n")
	mcp, _ := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	write(t, filepath.Join(dir, ".mcp.json"), strings.Replace(string(mcp), `"mcpServers": {`, `"mcpServers": {"other": {"command": "x"},`, 1))
	write(t, filepath.Join(dir, ".vscode", "settings.json"), "{}\n")
	if err := os.Remove(filepath.Join(dir, ".claude", "settings.json")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, git, dir, "older form and a person's edits")

	for _, c := range []struct {
		name   string
		exe    string
		extra  []string
		config string
		args   []string
		says   string // the one notice the job ends with, "" for none
	}{
		{"status", jk, nil, "", []string{"-u", "status"}, ""},
		{"the next form's status", jk2, nil, "", []string{"-u", "status"}, ""},
		{"CI", jk, []string{"CI=true"}, "", []string{"-u", "build"}, ""},
		{"the next form on CI", jk2, []string{"CI=true"}, "", []string{"-u", "build"}, ""},
		{"off", jk, []string{"JK_AUTO_UPDATE=0"}, "", []string{"-u", "--no-ansi", "build"}, "auto-update is off (JK_AUTO_UPDATE): jk agents brings the wiring to form"},
		{"config", jk, nil, "[config]\nauto-update = false\n", []string{"-u", "--no-ansi", "build"}, "jk agents brings the wiring to form"},
	} {
		if c.config != "" {
			write(t, filepath.Join(e.home, "config.toml"), c.config)
		}
		r := e.with(c.exe, dir, c.extra, c.args...)
		e.with(c.exe, dir, nil, "daemon", "stop") // the off switch's notice is a daemon's once per root
		os.Remove(filepath.Join(e.home, "config.toml"))
		if st := status(t, git, dir); st != "" || strings.Contains(r.stdout+r.stderr, "rewrote") {
			t.Errorf("%s: wrote into a repository with no jk.toml where no job may write:\n%s%s", c.name, st, r)
		}
		if out := r.stdout + r.stderr; c.says == "" && strings.Contains(out, "notice: ") ||
			c.says != "" && (strings.Count(out, "notice: ") != 1 || !strings.Contains(out, c.says)) {
			t.Errorf("%s: want one notice saying %q: %s", c.name, c.says, r)
		}
	}
	e.with(jk2, dir, nil, "daemon", "stop")
	e.timeout = 20 * time.Second
	e.runEnv(dir, nil, "mcp")
	e.timeout = 0
	if st := status(t, git, dir); st != "" {
		t.Errorf("jk mcp changed the tree:\n%s", st)
	}

	write(t, filepath.Join(dir, "jk.toml"), "")
	commitAll(t, git, dir, "a jk.toml")
	// A read-only AGENTS.md: one warning naming it, said to a person on the first job (an info
	// fact after it, for the agents' channels), nothing written.
	if err := os.Chmod(guide, 0o444); err != nil {
		t.Fatal(err)
	}
	if fh, err := os.OpenFile(guide, os.O_WRONLY, 0); err == nil {
		fh.Close() // root ignores the mode
	} else {
		for i := range 2 {
			r := e.jk(dir, "-u", "--no-ansi", "build")
			out := r.stdout + r.stderr
			if i == 0 && (strings.Count(out, "AGENTS.md cannot be written") != 1 || !strings.Contains(out, "warning: ")) ||
				i == 1 && strings.Contains(out, "AGENTS.md cannot be written") {
				t.Errorf("read-only AGENTS.md, job %d: %s", i+1, r)
			}
			// The cause is the system's own words ("permission denied", "Access is denied.").
			if j := e.jk(dir, "-u", "-O", "jsonl", "build"); !strings.Contains(j.stdout, "AGENTS.md cannot be written (") || !strings.Contains(j.stdout, "): fix it, then build") {
				t.Errorf("read-only AGENTS.md, -O jsonl: %s", j)
			}
			if st := status(t, git, dir); st != "" {
				t.Errorf("a read-only AGENTS.md: the tree changed:\n%s", st)
			}
		}
	}
	if err := os.Chmod(guide, 0o644); err != nil {
		t.Fatal(err)
	}

	r := e.jk(dir, "-u", "-O", "jsonl", "build")
	if !strings.Contains(r.stdout, `"code":"core:form"`) || r.stderr != "" {
		t.Errorf("-O jsonl build: %s", r)
	}
	st := status(t, git, dir)
	for _, want := range []string{"AGENTS.md", "jk-lock.toml"} {
		if !strings.Contains(st, want) {
			t.Errorf("%s was not written:\n%s", want, st)
		}
	}
	for _, not := range []string{".claude", ".vscode", ".cursor", ".gemini", ".mcp.json"} {
		if strings.Contains(st, not) {
			t.Errorf("%s was written:\n%s", not, st)
		}
	}
	b, _ = os.ReadFile(guide)
	if form, _ := agents.GuideForm(string(b)); form != release.Form || !strings.Contains(string(b), "my own note outside") {
		t.Errorf("AGENTS.md:\n%s", b)
	}
	if mcp, _ := os.ReadFile(filepath.Join(dir, ".mcp.json")); !strings.Contains(string(mcp), `"other"`) {
		t.Errorf(".mcp.json lost the person's server:\n%s", mcp)
	}
	if r := e.jk(dir, "-u", "build"); strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Errorf("a second command rewrote again: %s", r)
	}
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude", "settings.json")); err != nil {
		t.Errorf("jk agents did not write the deleted file again: %v", err)
	}
}

// A form move takes out what the wiring's list named and the newer jk no longer writes (the list
// says what the form before wrote: here, this jk's list with an earlier form's files added): a rule
// file still as jk wrote it goes, with its empty directory; one a person edited stays, named; jk's
// entry goes from a shared file, the person's server staying. The one notice names each, the
// agents' channels (-O jsonl) every one, and the new list, written last with the form, names none.
func TestFormMoveTakesOutWhatTheFormNoLongerWrites(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := fixture(t, "tiny")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	formGit(t, git, dir, "init", "-q")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	e.jk(dir, "daemon", "stop")
	listed := agents.ReadMarker(dir).Files
	var paths []string
	for _, f := range listed {
		paths = append(paths, f.Path)
	}
	for _, want := range []string{".claude/settings.json", ".mcp.json", "CLAUDE.md"} {
		if !slices.Contains(paths, want) {
			t.Fatalf("jk agents listed %v, without %s", paths, want)
		}
	}
	const text = "an earlier form's rule\n"
	sum := sha256.Sum256([]byte(text))
	digest := hex.EncodeToString(sum[:])[:12]
	writeAll(t, filepath.Join(dir, ".old", "rules", "jk.md"), text)
	writeAll(t, filepath.Join(dir, ".older", "jk.md"), text+"and a person's line\n")
	writeAll(t, filepath.Join(dir, ".old", "mcp.json"), "{\n  \"mcpServers\": {\n    \"jk\": {\"command\": \"jk\", \"args\": [\"mcp\"]},\n    \"mine\": {\"command\": \"m\"}\n  }\n}\n")
	earlier := append(slices.Clone(listed), agents.WiringFile{Path: ".old/rules/jk.md", Sum: digest},
		agents.WiringFile{Path: ".older/jk.md", Sum: digest}, agents.WiringFile{Path: ".old/mcp.json"})
	guide := filepath.Join(dir, agents.GuideFile)
	b, _ := os.ReadFile(guide)
	write(t, guide, reBegin(string(b), agents.BeginWith(release.Form, earlier)))
	commitAll(t, git, dir, "an earlier form's wiring")

	r := e.with(jk2, dir, nil, "-u", "--no-ansi", "build")
	says := "removed .old/rules/jk.md, jk's entry in .old/mcp.json, left .older/jk.md (edited by hand): commit them"
	if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "notice: ") != 1 || !strings.Contains(out, says) {
		t.Errorf("want one notice saying %q: %s", says, r)
	}
	st := status(t, git, dir)
	for _, want := range []string{" D .old/rules/jk.md", " M .old/mcp.json", " M AGENTS.md"} {
		if !strings.Contains(st, want) {
			t.Errorf("status lacks %q:\n%s", want, st)
		}
	}
	if strings.Contains(st, ".older") || fileExists(filepath.Join(dir, ".old", "rules")) {
		t.Errorf("the edited file was touched, or the emptied directory stays:\n%s", st)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ".old", "mcp.json")); strings.Contains(string(got), `"jk"`) || !strings.Contains(string(got), `"mine"`) {
		t.Errorf(".old/mcp.json:\n%s", got)
	}
	m := agents.ReadMarker(dir)
	if m.Form != release.Form+1 || len(m.Files) != len(listed) {
		t.Errorf("the next form's marker: form %d, list %v", m.Form, m.Files)
	}
	if r := e.with(jk2, dir, nil, "-u", "build"); strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Errorf("a second build moved again: %s", r)
	}

	// The agents' channel names every one, whatever the notice's width.
	formGit(t, git, dir, "reset", "-q", "--hard")
	formGit(t, git, dir, "clean", "-qfd")
	j := e.with(jk2, dir, nil, "-u", "-O", "jsonl", "build")
	for _, want := range []string{"marker named files this jk's wiring no longer writes", "removed .old/rules/jk.md, jk's entry in .old/mcp.json", "left .older/jk.md (edited by hand)"} {
		if !strings.Contains(j.stdout, want) {
			t.Errorf("-O jsonl lacks %q: %s", want, j)
		}
	}
	if j.stderr != "" {
		t.Errorf("-O jsonl wrote to stderr: %s", j.stderr)
	}
	e.with(jk2, dir, nil, "daemon", "stop")
}

// A wired repository with no jk.toml (a go.mod alone) holds no lock, so its AGENTS.md marker is its
// record (JK-WZZA2): the first job of a jk of a newer form regenerates what jk agents wrote there,
// the section and every file holding jk's entry, and says so on one notice line; no lock appears.
// As in a jk.toml workspace, only what holds jk's entry is rewritten: a deleted file stays deleted,
// a teammate's .vscode directory and another server in .mcp.json are left as they are. In CI it
// runs from it as it is with an info fact; with the off switch the job ends with one notice naming
// jk agents; a read-only AGENTS.md is one warning and nothing written; markers taken out by hand
// are no wiring. The job an MCP tool runs moves it too, and the answer of whichever tool ran it
// (build, rename with check) carries the notice. A newer form's wiring is left alone by every
// path: an older jk's job, and its jk agents and jk agents -R named from outside the project.
func TestFormWiringWithoutLock(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := fixture(t, "tiny")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil { // the project uses Claude Code
		t.Fatal(err)
	}
	formGit(t, git, dir, "init", "-q")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	e.jk(dir, "daemon", "stop")
	guide := filepath.Join(dir, agents.GuideFile)
	settings := filepath.Join(dir, ".claude", "settings.json")
	mcpFile := filepath.Join(dir, ".mcp.json")
	b, _ := os.ReadFile(guide)
	set, _ := os.ReadFile(settings)
	mcp, _ := os.ReadFile(mcpFile)
	rule := `"Bash(jk build *)",`
	if !strings.Contains(string(set), rule) {
		t.Fatalf("%s lacks %s:\n%s", settings, rule, set)
	}
	// What an earlier jk wrote: a marker of no form, a rule it did not write; then a person's and a
	// teammate's edits: another MCP server, CLAUDE.md deleted, a .vscode directory.
	write(t, guide, reBegin(string(b), agents.BeginPrefix+" -->")+"my own note outside\n")
	write(t, settings, strings.Replace(string(set), rule, "", 1))
	write(t, mcpFile, strings.Replace(string(mcp), `"mcpServers": {`, `"mcpServers": {"other": {"command": "x"},`, 1))
	if err := os.Remove(filepath.Join(dir, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, ".vscode", "settings.json"), "{}\n")
	commitAll(t, git, dir, "an earlier form's wiring")

	for _, c := range []struct {
		name  string
		extra []string
		args  []string
		want  string
	}{
		{"CI", []string{"CI=true"}, []string{"-u", "-O", "jsonl", "build"}, `"text":"AGENTS.md is at form 0; jk reads it as it is and writes nothing by itself here: CI=true"`},
		{"another CI's variable", []string{"TF_BUILD=True"}, []string{"-u", "-O", "jsonl", "build"}, "writes nothing by itself here: TF_BUILD=True"},
		{"off", []string{"JK_AUTO_UPDATE=0"}, []string{"-u", "--no-ansi", "build"}, "AGENTS.md is at form 0 and auto-update is off (JK_AUTO_UPDATE): jk agents brings the wiring to form " + strconv.Itoa(release.Form)},
	} {
		r := e.runEnv(dir, c.extra, c.args...)
		if r.code != 0 || strings.Count(r.stdout+r.stderr, c.want) != 1 || strings.Contains(r.stdout+r.stderr, "rewrote") ||
			c.name == "off" && strings.Count(r.stdout+r.stderr, "notice: ") != 1 {
			t.Errorf("%s: want %q and nothing rewritten: %s", c.name, c.want, r)
		}
		if st := status(t, git, dir); st != "" {
			t.Errorf("%s: wrote:\n%s", c.name, st)
		}
	}
	if r := e.runEnv(dir, []string{"CI=true"}, "-u", "--no-ansi", "build"); strings.Contains(r.stdout+r.stderr, agents.GuideFile) {
		t.Errorf("CI: a person was told of the wiring: %s", r)
	}
	// With updates off a person hears it once per daemon; the agents' channels every time.
	offSaid := "AGENTS.md is at form 0 and auto-update is off (JK_AUTO_UPDATE): jk agents brings the wiring to form "
	if r := e.runEnv(dir, []string{"JK_AUTO_UPDATE=0"}, "-u", "--no-ansi", "build"); strings.Contains(r.stdout+r.stderr, offSaid) {
		t.Errorf("off, a second time: a person was told again: %s", r)
	}
	if r := e.runEnv(dir, []string{"JK_AUTO_UPDATE=0"}, "-u", "-O", "jsonl", "build"); !strings.Contains(r.stdout, offSaid) || !strings.Contains(r.stdout, `"severity":"info"`) {
		t.Errorf("off, -O jsonl: the fact is gone: %s", r)
	}
	// With CI set too, CI wins: nothing names jk agents.
	if r := e.runEnv(dir, []string{"CI=true", "JK_AUTO_UPDATE=0"}, "-u", "-O", "jsonl", "build"); strings.Contains(r.stdout+r.stderr, "jk agents brings") || !strings.Contains(r.stdout, "writes nothing by itself here: auto-update is off") {
		t.Errorf("CI and off: %s", r)
	}

	// A read-only AGENTS.md: one warning naming it, nothing written.
	if err := os.Chmod(guide, 0o444); err != nil {
		t.Fatal(err)
	}
	if fh, err := os.OpenFile(guide, os.O_WRONLY, 0); err == nil {
		fh.Close() // root ignores the mode
	} else {
		r := e.jk(dir, "-u", "--no-ansi", "build")
		if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "AGENTS.md cannot be written") != 1 || !strings.Contains(out, "warning: ") {
			t.Errorf("read-only AGENTS.md: %s", r)
		}
		if st := status(t, git, dir); st != "" {
			t.Errorf("a read-only AGENTS.md: the tree changed:\n%s", st)
		}
	}
	if err := os.Chmod(guide, 0o644); err != nil {
		t.Fatal(err)
	}
	// A directory that takes no new file, and a file that does not read (it may hold jk's entry):
	// each one warning naming the file, never a staging file; nothing written, no notice (Y1).
	claudeDir := filepath.Join(dir, ".claude")
	for _, c := range []struct {
		name, want string
		path       string
		mode       os.FileMode
	}{
		{"a read-only directory", ".claude/settings.json cannot be written (its directory: permission denied): fix it, then build", claudeDir, 0o555},
		{"a file that does not read", ".claude/settings.json cannot be read (permission denied): fix it, then build", settings, 0},
	} {
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			break
		}
		if err := os.Chmod(c.path, c.mode); err != nil {
			t.Fatal(err)
		}
		r := e.jk(dir, "-u", "--no-ansi", "build")
		out := r.stdout + r.stderr
		if r.code != 0 || strings.Count(out, c.want) != 1 || !strings.Contains(out, "warning: ") || strings.Contains(out, "rewrote") || strings.Contains(out, ".put-") {
			t.Errorf("%s: %s", c.name, r)
		}
		// Said to a person once per daemon and cause (each case's cause is new: a warning again);
		// the agents' channels carry it every time.
		if again := e.jk(dir, "-u", "--no-ansi", "build"); strings.Contains(again.stdout+again.stderr, c.want) {
			t.Errorf("%s, a second job: a person was warned again: %s", c.name, again)
		}
		j := e.jk(dir, "-u", "-O", "jsonl", "build")
		if strings.Contains(j.stdout, `"severity":"notice"`) || !strings.Contains(j.stdout, c.want) {
			t.Errorf("%s, -O jsonl: %s", c.name, j)
		}
		restore := os.FileMode(0o644)
		if c.path == claudeDir {
			restore = 0o755
		}
		if err := os.Chmod(c.path, restore); err != nil {
			t.Fatal(err)
		}
		if st := status(t, git, dir); st != "" {
			t.Errorf("%s: the tree changed:\n%s", c.name, st)
		}
	}

	// A developer's machine: the first job regenerates, one notice, no lock: in each output mode.
	moved := func(name string) {
		t.Helper()
		if st := status(t, git, dir); st != " M .claude/settings.json\n M AGENTS.md\n" {
			t.Errorf("%s changed:\n%s", name, st)
		}
		got, _ := os.ReadFile(guide)
		if form, _ := agents.GuideForm(string(got)); form != release.Form || !strings.Contains(string(got), "my own note outside") {
			t.Errorf("%s: AGENTS.md:\n%s", name, got)
		}
		if got, _ := os.ReadFile(settings); !strings.Contains(string(got), strings.TrimSuffix(rule, ",")) {
			t.Errorf("%s: %s was not regenerated:\n%s", name, settings, got)
		}
		if got, _ := os.ReadFile(mcpFile); !strings.Contains(string(got), `"other"`) {
			t.Errorf("%s: .mcp.json lost the person's server:\n%s", name, got)
		}
	}
	notice := "rewrote AGENTS.md, .claude/settings.json for form " + strconv.Itoa(release.Form)
	r := e.jk(dir, "-u", "-O", "jsonl", "build")
	if r.code != 0 || r.stderr != "" || strings.Count(r.stdout, notice) != 1 || !strings.Contains(r.stdout, `"code":"core:form"`) {
		t.Fatalf("-O jsonl build over an earlier wiring: %s", r)
	}
	moved("-O jsonl build")
	refreshesSettled(t, e)
	formGit(t, git, dir, "checkout", "-q", "--", ".")
	r = e.jk(dir, "-u", "--no-ansi", "build")
	if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "notice: ") != 1 || !strings.Contains(out, notice) {
		t.Fatalf("build over an earlier wiring: %s", r)
	}
	moved("build")
	if r := e.jk(dir, "-u", "build"); strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Errorf("a second build rewrote again: %s", r)
	}
	refreshesSettled(t, e)

	// Over MCP alone (no command line ever run there): the job of whichever tool ran it regenerates
	// the wiring, and that tool's answer says so: build, and rename with its check.
	for _, tool := range []struct {
		name string
		args map[string]any
	}{
		{"build", nil},
		{"rename", map[string]any{"address": "calc.Add", "to": "Plus", "check": true}},
	} {
		formGit(t, git, dir, "checkout", "-q", "--", ".")
		c := e.mcp(dir)
		c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		c.notify("notifications/initialized")
		if text, isErr := c.tool(tool.name, tool.args); isErr || strings.Count(text, "notice: "+notice) != 1 {
			t.Errorf("MCP %s over an earlier wiring: %v %s", tool.name, isErr, text)
		}
		if st := status(t, git, dir); !strings.Contains(st, " M .claude/settings.json\n M AGENTS.md\n") {
			t.Errorf("the MCP %s changed:\n%s", tool.name, st)
		}
		refreshesSettled(t, e)
	}
	formGit(t, git, dir, "checkout", "-q", "--", ".")
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	refreshesSettled(t, e)
	commitAll(t, git, dir, "this form's wiring")

	// On CI the section's refresh after a build writes nothing either: a hand edit inside jk's
	// markers stays, and the daemon logs why.
	got, _ := os.ReadFile(guide)
	write(t, guide, strings.Replace(string(got), beginLine(string(got))+"\n", beginLine(string(got))+"\nmy hand edit\n", 1))
	commitAll(t, git, dir, "a hand edit inside the section")
	if r := e.runEnv(dir, []string{"CI=true"}, "-u", "build"); r.code != 0 {
		t.Fatalf("CI build: %s", r)
	}
	refreshesSettled(t, e)
	if st := status(t, git, dir); st != "" || !slices.Contains(refreshesEnded(t, e), "frozen: CI=true") {
		t.Errorf("CI: the refresh wrote, or logged no frozen end (%q):\n%s", refreshesEnded(t, e), st)
	}
	formGit(t, git, dir, "reset", "-q", "--hard", "HEAD~1")

	// Markers taken out by hand: no wiring, nothing rewritten, by this jk or the next form's.
	got, _ = os.ReadFile(guide)
	write(t, guide, strings.NewReplacer(beginLine(string(got))+"\n", "", agents.End+"\n", "").Replace(string(got)))
	commitAll(t, git, dir, "markers out")
	if r := e.with(jk2, dir, nil, "-u", "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "rewrote") || status(t, git, dir) != "" {
		t.Errorf("the next form's build without markers: %s\n%s", r, status(t, git, dir))
	}
	formGit(t, git, dir, "reset", "-q", "--hard", "HEAD~1")

	// The next form's jk regenerates it; then this (older) jk leaves that newer wiring alone.
	if r := e.with(jk2, dir, nil, "-u", "build"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "rewrote AGENTS.md for form "+strconv.Itoa(release.Form+1)) {
		t.Fatalf("the next form's build: %s", r)
	}
	e.with(jk2, dir, nil, "daemon", "stop")
	commitAll(t, git, dir, "the next form's wiring")
	if r := e.jk(dir, "-u", "build"); r.code == 0 || status(t, git, dir) != "" {
		t.Errorf("an older jk's build in a newer wiring: %s\n%s", r, status(t, git, dir))
	}
	for _, args := range [][]string{{"agents"}, {"agents", "-R"}} {
		// The project by its real path, as jk names it (a Windows TEMP may be an 8.3 short name).
		call := "jk -C " + osfile.RealPath(dir) + " " + strings.Join(args, " ") + ", which updates jk first"
		r = e.jk(filepath.Dir(dir), append(append([]string{"-u"}, args...), filepath.Base(dir))...)
		if r.code != 2 || !strings.Contains(r.stdout+r.stderr, "AGENTS.md is at form "+strconv.Itoa(release.Form+1)) || !strings.Contains(r.stdout+r.stderr, call) || status(t, git, dir) != "" {
			t.Errorf("an older jk %v named from outside a newer wiring: %s\n%s", args, r, status(t, git, dir))
		}
	}
	e.jk(dir, "daemon", "stop")
}

// Odd form lines (t11): one past the first KiB, CRLF line ends, a quoted, zero, or non-numeric
// value, a key named form inside a table: a jk of this form never writes a lower form over a
// higher one, and never rewrites a lock it does not read.
func TestFormOddFormLines(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	lock := filepath.Join(dir, workspace.LockName)
	pad := strings.Repeat("# padding line xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx\n", 25)
	next := strconv.Itoa(release.Form + 1)
	for _, c := range []struct {
		name, text string
		refused    bool
	}{
		{"past the first KiB", "# h\n" + pad + "form = " + next + "\n", true},
		{"CRLF, newer", "# h\r\nform = " + next + "\r\n", true},
		{"CRLF, this form", "# h\r\nform = " + strconv.Itoa(release.Form) + "\r\n", false},
		{"quoted", "# h\nform = \"" + next + "\"\n", false},
		{"zero", "# h\nform = 0\n", false},
		{"garbage", "# h\nform = abc\n", false},
		{"in a table", "# h\n\n[inputs]\nform = " + next + "\n", false},
	} {
		write(t, lock, c.text)
		commitAll(t, git, dir, c.name)
		r := e.jk(dir, "-u", "build")
		if c.refused && r.code == 0 {
			t.Errorf("%s: a newer form built: %s", c.name, r)
		}
		if got, _ := os.ReadFile(lock); string(got) != c.text {
			if form, _, _ := workspace.ReadForm(lock); c.refused || form < release.Form+1 && strings.Contains(c.text, "form = "+next) {
				t.Errorf("%s: the lock was rewritten:\n%s", c.name, got)
			}
		}
		formGit(t, git, dir, "checkout", "-q", "--", ".")
	}
}

// The IDE sync never writes the form (t15): under CI it writes no lock into a workspace that has
// none, and leaves a lock without a form as it is.
func TestFormIdeSyncWritesNoForm(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	lock := filepath.Join(dir, workspace.LockName)
	for _, extra := range [][]string{{"CI=true"}, {"JK_AUTO_UPDATE=0"}, nil} {
		e.runEnv(dir, extra, "-u", "sync")
		if _, err := os.Stat(lock); err == nil {
			b, _ := os.ReadFile(lock)
			t.Errorf("%v: jk sync wrote a lock:\n%s", extra, b)
			os.Remove(lock)
		}
	}
	write(t, lock, "# x\n")
	e.runEnv(dir, []string{"CI=true"}, "-u", "sync")
	e.runEnv(dir, nil, "-u", "sync")
	if b, _ := os.ReadFile(lock); string(b) != "# x\n" {
		t.Errorf("jk sync stamped the lock:\n%s", b)
	}
}

// A 0.73-like project (no form line, an AGENTS.md marker without one, .mcp.json gone, which stays
// gone): jk sync
// changes nothing of the record, the next build brings the lock and the wiring to this form
// together on one notice line, the one after it says nothing (t5, t16).
func TestFormSyncThenBuildMovesOnce(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	refreshesSettled(t, e)
	lock, guide := filepath.Join(dir, workspace.LockName), filepath.Join(dir, agents.GuideFile)
	held, _ := os.ReadFile(lock)
	write(t, lock, strings.Replace(string(held), "form = "+strconv.Itoa(release.Form)+"\n", "", 1))
	b, _ := os.ReadFile(guide)
	write(t, guide, reBegin(string(b), agents.BeginPrefix+" -->"))
	if err := os.Remove(filepath.Join(dir, ".mcp.json")); err != nil {
		t.Fatal(err)
	}
	commitAll(t, git, dir, "as 0.73 left it")
	e.jk(dir, "-u", "sync")
	if st := status(t, git, dir); st != "" {
		t.Errorf("jk sync changed the record:\n%s", st)
	}
	r := e.runEnv(dir, []string{"JK_OFFLINE=1"}, "-u", "build")
	if out := r.stdout + r.stderr; r.code != 0 || strings.Count(out, "notice: ") != 1 || !strings.Contains(out, "rewrote jk-lock.toml, AGENTS.md for form") {
		t.Fatalf("build: %s", r)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mcp.json")); err == nil {
		t.Errorf("a deleted .mcp.json was written again")
	}
	if got, _ := os.ReadFile(lock); string(got) != string(held) {
		t.Errorf("the lock:\n%s\nwant:\n%s", got, held)
	}
	if r := e.jk(dir, "-u", "build"); strings.Contains(r.stdout+r.stderr, "rewrote") {
		t.Errorf("a second build rewrote: %s", r)
	}
}

// Two jobs at once over a lock of an earlier jk: the lock and the wiring are brought to this form
// once, and one notice line says so between them.
func TestFormTwoJobsMoveTheLockOnce(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	refreshesSettled(t, e)
	lock, guide := filepath.Join(dir, workspace.LockName), filepath.Join(dir, agents.GuideFile)
	held, _ := os.ReadFile(lock)
	write(t, lock, strings.Replace(string(held), "form = "+strconv.Itoa(release.Form)+"\n", "", 1))
	b, _ := os.ReadFile(guide)
	write(t, guide, reBegin(string(b), agents.BeginPrefix+" -->"))
	var wg sync.WaitGroup
	rs := make([]result, 2)
	for i, v := range []string{"build", "test"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rs[i] = e.jk(dir, "-u", v)
		}()
	}
	wg.Wait()
	n := 0
	for _, r := range rs {
		if r.code != 0 {
			t.Fatalf("a job failed: %s", r)
		}
		n += strings.Count(r.stdout+r.stderr, "rewrote jk-lock.toml")
	}
	if n != 1 {
		t.Errorf("%d notices, want 1: %s\n%s", n, rs[0], rs[1])
	}
	if got, _ := os.ReadFile(lock); string(got) != string(held) {
		t.Errorf("the lock:\n%s", got)
	}
	if b, _ := os.ReadFile(guide); !hasForm(string(b), release.Form) {
		t.Errorf("the wiring was not rewritten:\n%s", b)
	}
}

// Another jk holding the root's regeneration past the wait (V1): the job leaves the wiring to it,
// and the lock keeps its older form with it, no notice; the next job moves both.
func TestFormWiringHeldPastTheWaitKeepsTheLocksForm(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	refreshesSettled(t, e)
	lock, guide := filepath.Join(dir, workspace.LockName), filepath.Join(dir, agents.GuideFile)
	held, _ := os.ReadFile(lock)
	older := strings.Replace(string(held), "form = "+strconv.Itoa(release.Form)+"\n", "", 1)
	write(t, lock, older)
	b, _ := os.ReadFile(guide)
	olderGuide := reBegin(string(b), agents.BeginPrefix+" -->")
	write(t, guide, olderGuide)
	// The daemon keeps its regeneration locks where this test's temporary directory is.
	unlock, ok := agents.LockRegeneration(dir)
	if !ok {
		t.Fatal("the regeneration lock was not taken")
	}
	r := e.jk(dir, "-u", "build")
	unlock()
	if out := r.stdout + r.stderr; r.code != 0 || strings.Contains(out, "rewrote") {
		t.Fatalf("build while another jk holds the wiring: %s", r)
	}
	if got, _ := os.ReadFile(lock); string(got) != older {
		t.Errorf("the lock took this form while the wiring kept the older one:\n%s", got)
	}
	if got, _ := os.ReadFile(guide); string(got) != olderGuide {
		t.Errorf("AGENTS.md:\n%s", got)
	}
	r = e.jk(dir, "-u", "build")
	if out := r.stdout + r.stderr; r.code != 0 || !strings.Contains(out, "rewrote jk-lock.toml, AGENTS.md for form") {
		t.Fatalf("the next build: %s", r)
	}
	if got, _ := os.ReadFile(lock); string(got) != string(held) {
		t.Errorf("the lock after the next build:\n%s", got)
	}
}

// The home's user-level wiring moves with the daemon's form (t9, t10): jk agents -g under a
// private home, the record's form taken out; the first daemon of a newer form re-applies it and
// stamps the record, writing only under that home.
func TestFormHomeWiringMovesWithTheDaemon(t *testing.T) {
	e := newEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := t.TempDir()
	if r := e.jk(dir, "-u", "agents", "-g"); r.code != 0 {
		t.Fatalf("jk agents -g: %s", r)
	}
	e.jk(dir, "daemon", "stop")
	rec := filepath.Join(e.home, agents.RecordFile)
	var m map[string]any
	b, _ := os.ReadFile(rec)
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", rec, err)
	}
	delete(m, "form")
	b, _ = json.Marshal(m)
	write(t, rec, string(b))
	e.with(jk2, dir, nil, "daemon", "start")
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if back, err := agents.LoadRecord(rec); err == nil && back.Form == release.Form+1 {
			break
		}
	}
	back, err := agents.LoadRecord(rec)
	e.with(jk2, dir, nil, "daemon", "stop")
	if err != nil || back.Form != release.Form+1 {
		t.Errorf("the record's form %d (%v), want %d", back.Form, err, release.Form+1)
	}
	// An older jk never rewrites the home's wiring of a newer form, even when asked.
	held, _ := os.ReadFile(rec)
	if r := e.jk(dir, "-u", "agents", "-g"); r.code == 0 || !strings.Contains(r.stdout+r.stderr, "agents.json is at form "+strconv.Itoa(release.Form+1)) {
		t.Errorf("an older jk agents -g over a newer record: %s", r)
	}
	e.jk(dir, "daemon", "stop")
	if got, _ := os.ReadFile(rec); string(got) != string(held) {
		t.Errorf("the record changed:\n%s", got)
	}

	// Whoever writes the record writes its form: a newer jk's jk agents -g in a home whose record
	// has none (or none yet) stamps it, so an older jk's -g -R, -g and daemon leave it.
	f := newEnv(t)
	if r := f.with(jk2, dir, nil, "-u", "agents", "-g"); r.code != 0 {
		t.Fatalf("the next form's jk agents -g: %s", r)
	}
	f.with(jk2, dir, nil, "daemon", "stop")
	rec = filepath.Join(f.home, agents.RecordFile)
	if back, err := agents.LoadRecord(rec); err != nil || back.Form != release.Form+1 {
		t.Fatalf("the newer jk's record: form %d (%v)", back.Form, err)
	}
	// An older jk's jk agents in a project writes the record too: never its form down (Y2).
	project := t.TempDir()
	if r := f.jk(project, "-u", "--no-ansi", "agents"); r.code != 0 {
		t.Fatalf("an older jk's jk agents in a project: %s", r)
	}
	if back, err := agents.LoadRecord(rec); err != nil || back.Form != release.Form+1 {
		t.Fatalf("an older jk's project jk agents stamped the record: form %d (%v)", back.Form, err)
	}
	held, _ = os.ReadFile(rec)
	f.jk(dir, "daemon", "stop")
	f.jk(dir, "daemon", "start")
	for _, args := range [][]string{{"agents", "-g", "-R"}, {"agents", "-g"}} {
		r := f.jk(dir, append([]string{"-u", "--no-ansi"}, args...)...)
		if r.code != 2 || !strings.Contains(r.stdout+r.stderr, "agents.json is at form "+strconv.Itoa(release.Form+1)) {
			t.Errorf("an older jk %v over a newer record: %s", args, r)
		}
	}
	f.jk(dir, "daemon", "stop")
	if got, _ := os.ReadFile(rec); string(got) != string(held) {
		t.Errorf("an older jk's daemon start, -g or -g -R changed the newer record:\n%s", got)
	}
}

// refreshesSettled waits until the AGENTS.md refresh jkd runs after each build job has ended for
// every job so far (its count in jkd's log holds still for half a second): an edit a test makes
// to AGENTS.md after a build must not race the refresh of that build.
func refreshesSettled(t *testing.T, e *env) {
	t.Helper()
	n, still := -1, time.Now()
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got := len(refreshesEnded(t, e)); got != n {
			n, still = got, time.Now()
		} else if time.Since(still) > 500*time.Millisecond {
			return
		}
	}
}

// conflicted is a lock an unresolved merge left, whose sides name this form and the next.
func conflicted(held string) string {
	head, rest, _ := strings.Cut(held, "\n")
	return head + "\n<<<<<<< HEAD\nform = " + strconv.Itoa(release.Form) + "\n=======\nform = " + strconv.Itoa(release.Form+1) +
		"\n>>>>>>> other\n" + strings.Replace(rest, "form = "+strconv.Itoa(release.Form)+"\n", "", 1)
}

// A lock an unresolved merge left names no form (review 3, items 1 and 2): no jk reads the form
// line inside the conflict, a build never rewrites it (not one of the next form, whether it reads
// this form as it is or not), and each build warns, naming the first conflict line and jk lock;
// under CI the error, if any, never calls it a lock of a form. jk lock replaces it.
func TestFormConflictedLockNamesNoForm(t *testing.T) {
	git := gitOrSkip(t)
	e := newEnv(t)
	dir := formRepo(t, git, "duo")
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	held, _ := os.ReadFile(lock)
	text := conflicted(string(held))
	write(t, lock, text)
	commitAll(t, git, dir, "an unresolved merge")
	e.jk(dir, "daemon", "stop")
	for _, b := range []struct {
		name string
		exe  string
	}{
		{"this jk", filepath.Join(bin, exe("jk"))},
		{"the next form, reading this one", formJK(t, release.Form+1, release.ReadsSince)},
		{"the next form, reading only its own", formJK(t, release.Form+1, release.Form+1)},
	} {
		for _, extra := range [][]string{nil, {"CI=true"}} {
			for _, mode := range [][]string{{"--no-ansi"}, {"-O", "jsonl"}} {
				r := e.with(b.exe, dir, extra, append(append([]string{"-u"}, mode...), "build")...)
				out := r.stdout + r.stderr
				if r.code != 0 || strings.Count(out, "does not parse at line 2 (<<<<<<< HEAD)") != 1 || !strings.Contains(out, "resolve it or run jk lock") ||
					strings.Contains(out, "rewrote") || strings.Contains(out, "is at form") {
					t.Errorf("%s %v %v: %s", b.name, extra, mode, r)
				}
				if mode[0] == "-O" && (r.stderr != "" || !strings.Contains(r.stdout, `"severity":"warning"`)) {
					t.Errorf("%s %v: -O jsonl: %s", b.name, extra, r)
				}
				if st := status(t, git, dir); st != "" {
					t.Fatalf("%s %v: the conflicted lock was written:\n%s", b.name, extra, st)
				}
			}
		}
		e.with(b.exe, dir, nil, "daemon", "stop")
	}
	if r := e.jk(dir, "-u", "lock"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "does not parse") {
		t.Fatalf("jk lock: %s", r)
	}
	if got, _ := os.ReadFile(lock); string(got) != string(held) {
		t.Errorf("jk lock wrote:\n%s\nwant:\n%s", got, held)
	}
}

// A Java project's lock, with real sections, moves from this form to the next byte for byte apart
// from its form line; one that does not parse is a warning and a build that resolves afresh.
func TestFormJavaLockMovesByteForByte(t *testing.T) {
	git := gitOrSkip(t)
	e := javaEnv(t)
	jk2 := formJK(t, release.Form+1, release.ReadsSince)
	dir := fixture(t, "javaapp")
	formGit(t, git, dir, "init", "-q")
	if r := e.jk(dir, "-u", "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	lock := filepath.Join(dir, workspace.LockName)
	held, _ := os.ReadFile(lock)
	if !strings.Contains(string(held), "[[pack.java.artifact]]") {
		t.Fatalf("the lock holds no Java section:\n%s", held)
	}
	commitAll(t, git, dir, "form 1")
	e.stopDaemon()
	if r := e.with(jk2, dir, nil, "-u", "build"); r.code != 0 {
		t.Fatalf("the next form's build: %s", r)
	}
	got, _ := os.ReadFile(lock)
	cur, next := "form = "+strconv.Itoa(release.Form)+"\n", "form = "+strconv.Itoa(release.Form+1)+"\n"
	if string(got) != strings.Replace(string(held), cur, next, 1) {
		t.Errorf("the lock at the next form differs beyond its form line:\n%s\nwas:\n%s", got, held)
	}
	e.with(jk2, dir, nil, "daemon", "stop")

	write(t, lock, conflicted(string(held)))
	commitAll(t, git, dir, "an unresolved merge")
	r := e.jk(dir, "-u", "--no-ansi", "build")
	if r.code != 0 || !strings.Contains(r.stdout+r.stderr, "does not parse at line 2") {
		t.Errorf("a Java build over a conflicted lock: %s", r)
	}
	if st := status(t, git, dir); st != "" {
		t.Errorf("the conflicted lock was written:\n%s", st)
	}
}

// A root with no jk.toml whose pack locks something (a Maven reactor, its pom.xml alone), wired
// at an earlier form: one job brings it to this form, the wiring and the lock it writes at this
// form together, on one notice line; the next job says nothing (W9).
func TestFormPomAloneMovesInOneJob(t *testing.T) {
	git := gitOrSkip(t)
	e := mavenEnv(t)
	dir := fixture(t, "mavenreactor")
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	formGit(t, git, dir, "init", "-q")
	if r := e.jk(dir, "-u", "agents"); r.code != 0 {
		t.Fatalf("jk agents: %s", r)
	}
	guide := filepath.Join(dir, agents.GuideFile)
	b, _ := os.ReadFile(guide)
	write(t, guide, reBegin(string(b), agents.BeginPrefix+" -->"))
	commitAll(t, git, dir, "an earlier form's wiring")
	lock := filepath.Join(dir, workspace.LockName)
	r := e.jk(dir, "-u", "--no-ansi", "build", "--offline")
	out := r.stdout + r.stderr
	if r.code != 0 || strings.Count(out, "notice: ") != 1 || !strings.Contains(out, "rewrote AGENTS.md") {
		t.Fatalf("the first build: %s", r)
	}
	// The Maven pack locks nothing: no lock appears (a pack that does is TestFirstPackLockWithoutJkTomlIsAtThisForm's).
	if fileExists(lock) {
		got, _ := os.ReadFile(lock)
		t.Errorf("a lock appeared:\n%s", got)
	}
	refreshesSettled(t, e)
	if r := e.jk(dir, "-u", "--no-ansi", "build", "--offline"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "notice: ") {
		t.Errorf("the second build: %s", r)
	}
}
