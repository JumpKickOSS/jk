//go:build windows

package e2e

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/minenv"
	"jumpkick.build/jk/internal/osfile"
)

// TestElevationsOwnDaemons: on Windows the daemon has its client's elevation, and a home has one
// of each. An elevated jk (the Windows lane's ssh login, an elevated terminal, a CI runner) starts
// and uses an elevated jkd; an unelevated jk beside it (the user's desktop, here a child with the
// unelevated token) is not served by it, sees it in jk daemon status, and starts an unelevated
// jkd of its own; the two build one npm workspace in turn, each on what the other wrote (the
// output tree, node_modules and its junctions, the store, the journal), without corrupting the
// home. jk daemon stop from each stops its own and names the other. No registry, no network.
func TestElevationsOwnDaemons(t *testing.T) {
	needNode(t)
	if !osfile.IsElevated() {
		t.Skip("needs an elevated session: it starts the unelevated jk beside it")
	}
	e := newEnv(t)
	u := unelevated(t, e)
	t.Cleanup(func() { u.jk(e.user, "daemon", "stop", "-n") })
	dir := nodeMono(t, "1.0.0", false)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	greet := filepath.Join(dir, "packages/lib/src/greet.js")
	t.Logf("redirection trust enforced here (an ssh login): %v", osfile.RedirectionTrustEnforced())

	build := func(who *env, name string, edit int) {
		t.Helper()
		appendTo(t, greet, fmt.Sprintf("// edit %d\n", edit))
		if r := who.jk(dir, "build", "--no-ansi"); r.code != 0 {
			t.Fatalf("the %s jk's build: %s", name, r)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "packages/web/dist/index.html")); err != nil || !strings.Contains(string(b), "hello web") {
			t.Fatalf("after the %s jk's build web's page is %q %v", name, b, err)
		}
	}
	build(e, "elevated", 1)
	up := daemonStatus(t, e)
	if !up.Running || !up.Elevated || up.PID <= 0 || len(up.Others) != 0 {
		t.Fatalf("the elevated jk's daemon: %+v", up)
	}
	if !processElevated(t, up.PID) {
		t.Fatalf("the jkd an elevated jk started (pid %d) runs unelevated", up.PID)
	}

	// The unelevated jk is not served by the elevated jkd: it is told of it, and finds none.
	r := u.jk(dir, "daemon", "status", "-O", "jsonl")
	var down statusLine
	decodeStatus(t, r, &down)
	if down.Running || down.Elevated || len(down.Others) != 1 || down.Others[0].PID != up.PID || !down.Others[0].Elevated {
		t.Fatalf("the unelevated jk's status beside the elevated jkd: %s", r)
	}

	build(u, "unelevated", 2)
	ud := daemonStatus(t, u)
	if !ud.Running || ud.Elevated || ud.PID == up.PID || len(ud.Others) != 1 || ud.Others[0].PID != up.PID {
		t.Fatalf("the unelevated jk's daemon: %+v (the elevated one is pid %d)", ud, up.PID)
	}
	if processElevated(t, ud.PID) {
		t.Fatalf("the jkd an unelevated jk started (pid %d) runs elevated", ud.PID)
	}

	build(e, "elevated", 3)
	build(u, "unelevated", 4)
	if again := daemonStatus(t, e); again.PID != up.PID || len(again.Others) != 1 || again.Others[0].PID != ud.PID || again.Others[0].Elevated {
		t.Fatalf("the elevated jk's status after both built: %+v", again)
	}
	// Both journals' runs are on disk under the one home, four of them, each whole.
	runs, err := filepath.Glob(filepath.Join(e.home, "journal", "workspaces", "*", "runs", "*", "record.json"))
	if err != nil || len(runs) != 4 {
		t.Errorf("the home's run records: %v %v, want 4", runs, err)
	}
	for _, f := range runs {
		var rec map[string]any
		if b, err := os.ReadFile(f); err != nil || json.Unmarshal(b, &rec) != nil || rec["state"] != "finished" {
			t.Errorf("%s: %v %v", f, rec["state"], err)
		}
	}

	// Each stop is its own daemon's, and names the other.
	if r := u.jk(dir, "daemon", "stop", "--no-ansi"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, fmt.Sprintf("an elevated jkd (pid %d) serves this home for elevated jk", up.PID)) {
		t.Errorf("the unelevated jk's stop: %s", r)
	}
	if s := daemonStatus(t, e); !s.Running || s.PID != up.PID || len(s.Others) != 0 {
		t.Errorf("the elevated jkd after the unelevated stop: %+v", s)
	}
	if r := e.jk(dir, "daemon", "stop", "--no-ansi"); r.code != 0 || strings.Contains(r.stdout+r.stderr, "serves this home") {
		t.Errorf("the elevated jk's stop: %s", r)
	}
}

// statusLine is what a test reads of jk daemon status -O jsonl.
type statusLine struct {
	Running  bool `json:"running"`
	Elevated bool `json:"elevated"`
	PID      int  `json:"pid"`
	Others   []struct {
		PID      int  `json:"pid"`
		Elevated bool `json:"elevated"`
	} `json:"otherDaemons"`
}

// daemonStatus is who's jk daemon status, which must find its daemon running.
func daemonStatus(t *testing.T, who *env) statusLine {
	t.Helper()
	var s statusLine
	r := who.jk(who.user, "daemon", "status", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("jk daemon status: %s", r)
	}
	decodeStatus(t, r, &s)
	return s
}

func decodeStatus(t *testing.T, r result, s *statusLine) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		if strings.Contains(line, `"daemon-status"`) {
			if err := json.Unmarshal([]byte(line), s); err != nil {
				t.Fatalf("%v: %s", err, line)
			}
			return
		}
	}
	t.Fatalf("no daemon-status record: %s", r)
}

// unelevated is e as the same user's unelevated processes beside this elevated test: the same
// home and environment, every process started with the unelevated token (osfile.DeElevatedToken).
func unelevated(t *testing.T, e *env) *env {
	t.Helper()
	tok, err := osfile.DeElevatedToken()
	if err != nil || tok == 0 {
		t.Fatalf("DeElevatedToken: %v %v", tok, err)
	}
	t.Cleanup(func() { tok.Close() })
	u := *e
	u.attr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	return &u
}

// plain is e as a person's plain terminal runs it: e itself, or, when the test runs elevated
// (an elevated ssh login), e with the unelevated token of the same user; true then.
func plain(t *testing.T, e *env) (*env, bool) {
	t.Helper()
	if !osfile.IsElevated() {
		return e, false
	}
	return unelevated(t, e), true
}

// processElevated reports whether the process pid runs with an elevated token.
func processElevated(t *testing.T, pid int) bool {
	t.Helper()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		t.Fatalf("open process %d: %v", pid, err)
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		t.Fatalf("token of process %d: %v", pid, err)
	}
	defer tok.Close()
	return tok.IsElevated()
}

// TestElevatedRepositoryRefusal: a repository an elevated terminal of a UAC desktop (or an
// elevated ssh login) made belongs to BUILTIN\Administrators, its token's default owner. The
// elevated jk's own jkd, elevated too, reads it. An unelevated jk in it (the user's desktop, here
// a child with the unelevated token) has an unelevated jkd, and git refuses that one the
// repository ("detected dubious ownership"): jk selective resolve --since and MCP's
// affected_tests then say so with the remedy whole (icacls /setowner from an elevated terminal),
// not "no git repository"; after that remedy the change is read. Where this elevated process's
// default owner is the user (a hosted runner) the repository it makes is the user's; the test
// then gives it to Administrators, as such a terminal would have made it, and goes on.
//
// Whether git refuses it is git's to say, not only the token's: a machine whose system git
// configuration trusts every directory (safe.directory=*, which a hosted Windows runner's image
// sets) lets the unelevated jkd's git read it too, and jkd's environment does not carry
// GIT_CONFIG_NOSYSTEM. So the test asks git first, run as the unelevated jkd runs it: where git
// refuses, jk names the refusal and the remedy; where git reads it, jk reads the change and says
// nothing of Administrators, and the test logs why. Skips unelevated, where nothing is made as an
// administrator: TestHousekeepingVerbs holds that repository.
func TestElevatedRepositoryRefusal(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("needs an elevated session: an unelevated one makes nothing as an administrator")
	}
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	e := newEnv(t)
	u := unelevated(t, e)
	t.Cleanup(func() { u.jk(e.user, "daemon", "stop", "-n") })
	dir := filepath.Join(t.TempDir(), "repo")
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"repo\"\nversion = \"1.0.0\"\n")
	writeFile(t, filepath.Join(dir, "a.txt"), "a\n")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command(gitExe, append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+e.user, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+filepath.Join(e.user, ".gitconfig"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", ".")
	git("commit", "-q", "-m", "base")
	writeFile(t, filepath.Join(dir, "a.txt"), "b\n")
	if !ownedByAdministrators(t, dir) {
		t.Log("this elevated process makes what is the user's; the repository is given to BUILTIN\\Administrators as a UAC elevated terminal makes it")
		giveToAdministrators(t, dir)
	}
	// The elevated jk's jkd is elevated: the repository is its own kind's.
	if r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) {
		t.Fatalf("the elevated jk in a repository of BUILTIN\\Administrators: %s", r)
	}

	if why, refused := gitUnelevated(t, gitExe, dir, e.vars); !refused {
		t.Logf("git run unelevated reads a repository of BUILTIN\\Administrators here (%s); jk must read its change too", why)
		if r := u.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) ||
			strings.Contains(r.stdout+r.stderr, "BUILTIN\\Administrators") {
			t.Fatalf("selective resolve where the unelevated jkd's git reads the repository: %s", r)
		}
		return
	}

	// The repository by its real path, as jkd names a job's directory (a hosted runner's TEMP is an
	// 8.3 short name).
	real := osfile.RealPath(dir)
	want := []string{"dubious ownership", real + ` belongs to BUILTIN\Administrators`, "jkd runs unelevated",
		`make it yours from an elevated terminal: icacls "` + real + `" /setowner "`, "/t /c /q; or name the changed files with --files"}
	r := u.jk(dir, "selective", "resolve", "--since", "main", "--no-ansi")
	if r.code == 0 || strings.Contains(r.stdout+r.stderr, "no git repository") {
		t.Fatalf("the unelevated jk's selective resolve in a repository the elevated test made: %s", r)
	}
	for _, w := range want {
		if !strings.Contains(r.stdout+r.stderr, w) {
			t.Errorf("selective resolve's error lacks %q:\n%s", w, r)
		}
	}
	c := elevatedMCP(u, dir)
	text, isErr := c.tool("affected_tests", map[string]any{})
	if !isErr || !strings.Contains(text, real+` belongs to BUILTIN\Administrators`) || !strings.Contains(text, "/setowner") {
		t.Errorf("affected_tests: %q", text)
	}

	// The remedy, as the error names it, makes the change readable.
	_, user, ok := strings.Cut(r.stdout+r.stderr, `/setowner "`)
	if user, _, ok = strings.Cut(user, `"`); !ok {
		t.Fatalf("no remedy to follow in: %s", r)
	}
	if out, err := exec.Command("icacls", dir, "/setowner", user, "/t", "/c", "/q").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v\n%s", err, out)
	}
	if r := u.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) {
		t.Errorf("after the remedy: %s", r)
	}
}

// gitUnelevated asks git about the repository at dir as the unelevated jkd would run it: with
// the unelevated token and the environment a spawned jkd keeps of vars. It reports whether git
// refuses the repository for its ownership, and else why it reads it: the safe.directory entries
// of git's configuration (a hosted runner's system one). A read that no such entry explains fails
// t: the token would be an administrator's.
func gitUnelevated(t *testing.T, gitExe, dir string, vars []string) (string, bool) {
	t.Helper()
	tok, err := osfile.DeElevatedToken()
	if err != nil || tok == 0 {
		t.Fatalf("DeElevatedToken: %v %v", tok, err)
	}
	defer tok.Close()
	run := func(args ...string) (string, error) {
		cmd := exec.Command(gitExe, args...)
		cmd.Dir, cmd.Env = dir, minenv.Of(vars)
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	out, err := run("rev-parse", "--show-toplevel")
	if strings.Contains(out, "dubious ownership") {
		return "", true
	}
	if err != nil {
		t.Fatalf("git rev-parse unelevated: %v\n%s", err, out)
	}
	safe, _ := run("config", "--show-origin", "--get-all", "safe.directory")
	if safe == "" {
		t.Fatalf("git run with the unelevated token reads a repository of BUILTIN\\Administrators that no safe.directory names: the token is an administrator's (%s)", out)
	}
	return "git's configuration names safe.directory: " + strings.ReplaceAll(safe, "\n", "; "), false
}

// ownedByAdministrators reports whether path belongs to BUILTIN\Administrators.
func ownedByAdministrators(t *testing.T, path string) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	return owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// giveToAdministrators makes BUILTIN\Administrators the owner of root and everything under it.
func giveToAdministrators(t *testing.T, root string) {
	t.Helper()
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(root, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return windows.SetNamedSecurityInfo(p, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, admins, nil, nil, nil)
	})
	if err != nil {
		t.Fatalf("give %s to BUILTIN\\Administrators: %v", root, err)
	}
}

// elevatedMCP is an initialized MCP session in dir.
func elevatedMCP(e *env, dir string) *mcpClient {
	c := e.mcp(dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	return c
}
