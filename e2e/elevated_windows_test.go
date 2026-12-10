//go:build windows

package e2e

import (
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

// TestElevatedSSHJunctionWarning: from an elevated ssh login (the Windows lane's) the jkd jk
// starts runs unelevated and keeps the login's redirection trust, so the junctions npm makes for
// a workspace's own packages are refused to it, and the package using one fails ("Cannot find
// module"). The failed step carries a warning naming the junction, the cause and the remedy: in a
// person's plain output, in -O jsonl, and in the agent's verdict (MCP's build tool). Outside such
// a login (a desktop terminal, elevated or not; a hosted runner) the workspace builds, which
// TestNodeWorkspace holds, and this test skips. No registry, no network.
func TestElevatedSSHJunctionWarning(t *testing.T) {
	needNode(t)
	if !osfile.IsElevated() || !osfile.RedirectionTrustEnforced() {
		t.Skip("needs an elevated ssh login (elevated, redirection trust enforced): its unelevated jkd may not follow its own junctions")
	}
	e := newEnv(t)
	dir := nodeMono(t, "1.0.0", false)
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	junction := filepath.Join("node_modules", "@mono", "lib") // workspace-relative
	cause := []string{"jkd may not follow the junction " + junction + " its tools made", "from an elevated ssh login jkd runs unelevated",
		"ssh follows only an administrator's junctions", "run jk daemon stop, then jk from a desktop terminal"}

	// A person's plain output: the failure, and the warning with the whole remedy.
	r := e.jk(dir, "build", "--no-ansi")
	if r.code == 0 {
		t.Fatalf("the build passed: the unelevated jkd followed npm's junction, so this login is not what the test needs: %s", r)
	}
	for _, w := range cause {
		if !strings.Contains(r.stdout+r.stderr, w) {
			t.Errorf("the plain output lacks %q:\n%s", w, r)
		}
	}

	// The agents' channel: one warning record on web's build step, naming the junction.
	_, recs := jsonlRecords(t, e, dir, 1, "build")
	var found []string
	for _, rec := range recordsOf(recs, "diagnostic") {
		d := jobj(rec["diagnostic"])
		if d["code"] != "core:untrusted-junction" {
			continue
		}
		found = append(found, fmt.Sprint(rec["member"], " ", rec["step"]))
		if d["severity"] != "warning" {
			t.Errorf("the warning record: %v", rec)
		}
		for _, w := range cause {
			if !strings.Contains(fmt.Sprint(d["message"]), w) {
				t.Errorf("the warning lacks %q: %v", w, d["message"])
			}
		}
	}
	if len(found) != 1 || !strings.HasPrefix(found[0], "packages/web ") || !strings.HasSuffix(found[0], "node:build") {
		t.Errorf("want one warning, on web's build step; got %v", found)
	}

	// MCP: the build tool's verdict carries it as a W line.
	c := elevatedMCP(e, dir)
	text, isErr := c.tool("build", map[string]any{"kind": "build"})
	if isErr || !strings.HasPrefix(text, "FAIL build") || !strings.Contains(text, "\nW jkd may not follow the junction "+junction) ||
		!strings.Contains(text, "then jk from a desktop terminal\n") {
		t.Errorf("the MCP build verdict lacks the warning:\n%s", text)
	}
}

// TestElevatedRepositoryRefusal: a repository an elevated terminal of a UAC desktop (or an
// elevated ssh login) made belongs to BUILTIN\Administrators, its token's default owner, and git
// refuses it to the unelevated jkd an elevated jk starts ("detected dubious ownership"). jk
// selective resolve --since and MCP's affected_tests then say so with the remedy whole (icacls
// /setowner from an elevated terminal), not "no git repository"; after that remedy the change is
// read. Where this elevated process's default owner is the user (a hosted runner) the repository
// it makes is the user's, which jkd reads as it is; the test then gives it to Administrators, as
// such a terminal would have made it, and goes on.
//
// Whether git refuses it is git's to say, not only the token's: a machine whose system git
// configuration trusts every directory (safe.directory=*, which a hosted Windows runner's image
// sets) lets jkd's git read it too, and jkd's environment does not carry GIT_CONFIG_NOSYSTEM. So
// the test asks git first, run as jkd runs it (osfile.DeElevatedToken, jkd's environment): where
// git refuses, jk names the refusal and the remedy; where git reads it, jk reads the change and
// says nothing of Administrators, and the test logs why. Skips unelevated, where nothing is made
// as an administrator: TestHousekeepingVerbs holds that repository.
func TestElevatedRepositoryRefusal(t *testing.T) {
	if !osfile.IsElevated() {
		t.Skip("needs an elevated session: an unelevated one makes nothing as an administrator")
	}
	gitExe, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on PATH")
	}
	e := newEnv(t)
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
		if r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) {
			t.Fatalf("a repository this elevated process made as the user: %s", r)
		}
		t.Log("this elevated process makes what is the user's; the repository is given to BUILTIN\\Administrators as a UAC elevated terminal makes it")
		giveToAdministrators(t, dir)
	}

	if why, refused := gitAsJkd(t, gitExe, dir, e.vars); !refused {
		t.Logf("git run as jkd reads a repository of BUILTIN\\Administrators here (%s); jk must read its change too", why)
		if r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) ||
			strings.Contains(r.stdout+r.stderr, "BUILTIN\\Administrators") {
			t.Fatalf("selective resolve where jkd's git reads the repository: %s", r)
		}
		return
	}

	want := []string{"dubious ownership", dir + ` belongs to BUILTIN\Administrators`, "jkd runs unelevated",
		`make it yours from an elevated terminal: icacls "` + dir + `" /setowner "`, "/t /c /q; or name the changed files with --files"}
	r := e.jk(dir, "selective", "resolve", "--since", "main", "--no-ansi")
	if r.code == 0 || strings.Contains(r.stdout+r.stderr, "no git repository") {
		t.Fatalf("selective resolve in a repository the elevated test made: %s", r)
	}
	for _, w := range want {
		if !strings.Contains(r.stdout+r.stderr, w) {
			t.Errorf("selective resolve's error lacks %q:\n%s", w, r)
		}
	}
	c := elevatedMCP(e, dir)
	text, isErr := c.tool("affected_tests", map[string]any{})
	if !isErr || !strings.Contains(text, dir+` belongs to BUILTIN\Administrators`) || !strings.Contains(text, "/setowner") {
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
	if r := e.jk(dir, "-O", "jsonl", "selective", "resolve", "--since", "main"); r.code != 0 || !strings.Contains(r.stdout, `"files":["a.txt"]`) {
		t.Errorf("after the remedy: %s", r)
	}
}

// gitAsJkd asks git about the repository at dir as jkd would run it: with the token an elevated
// jk starts jkd with and the environment a spawned jkd keeps of vars. It reports whether git
// refuses the repository for its ownership, and else why it reads it: the safe.directory entries of
// git's configuration (a hosted runner's system one). A read that no such entry explains fails t: the token would be an
// administrator's.
func gitAsJkd(t *testing.T, gitExe, dir string, vars []string) (string, bool) {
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
		t.Fatalf("git rev-parse as jkd: %v\n%s", err, out)
	}
	safe, _ := run("config", "--show-origin", "--get-all", "safe.directory")
	if safe == "" {
		// Nothing but the token can make git take it as its own: jkd's would still be an
		// administrator's (its Administrators group enabled).
		t.Fatalf("git run with the de-elevated token reads a repository of BUILTIN\\Administrators that no safe.directory names: the token jkd runs with is an administrator's (%s)", out)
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
