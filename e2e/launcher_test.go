//go:build !windows

package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
)

// launcher is the script Homebrew installs (dist.Launcher), as jk in a directory of its own with
// jkx linked to it, running this repository's install.sh.
func launcher(t *testing.T) string {
	t.Helper()
	for _, tool := range []string{"sh", "ssh-keygen", "tar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	// A space in the path: the script quotes what it runs.
	dir := filepath.Join(t.TempDir(), "a prefix")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	jk := filepath.Join(dir, "jk")
	if err := os.WriteFile(jk, []byte(dist.Launcher(filepath.Join(root, "install.sh"))), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("jk", filepath.Join(dir, "jkx")); err != nil {
		t.Fatal(err)
	}
	return jk
}

// launcherSite serves the shared release's 2.0.0 and gives the environment that names it.
func launcherSite(t *testing.T) []string {
	t.Helper()
	rel := sharedRelease(t)
	site := rel.site(t, "2.0.0")
	rel.latest(t, site, "2.0.0", 0)
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	t.Cleanup(srv.Close)
	return []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key}
}

// TestLauncherFirstRunInstalls: the first jk of a machine with nothing in the home installs jk
// there and runs the command, whose stdout is its own (plain jk included, which once printed help
// from the package's copy and installed nothing); after that nothing is installed or said.
func TestLauncherFirstRunInstalls(t *testing.T) {
	parallel(t, generalSlots)
	jk, site := launcher(t), launcherSite(t)
	e := newEnv(t)
	r := e.run(t.TempDir(), site, jk)
	if r.code != 0 || !strings.HasPrefix(r.stdout, "JumpKick") || !strings.Contains(r.stderr, "installed jk 2.0.0") {
		t.Fatalf("the first jk: %s", r)
	}
	if strings.Contains(r.stderr, "PATH") {
		t.Errorf("the first jk says to change PATH, which Homebrew's jk is on: %s", r)
	}
	if st := release.State(e.home); st.Current != "2.0.0" {
		t.Errorf("the home is on %+v", st)
	}
	// No site any more: the home's jk is all it takes.
	if r := e.run(t.TempDir(), nil, jk, "--version"); r.code != 0 || r.stdout != "jk 2.0.0\n" || r.stderr != "" {
		t.Errorf("the second jk: %s", r)
	}
	if r := e.run(t.TempDir(), nil, filepath.Join(filepath.Dir(jk), "jkx"), "--help"); r.code != 0 || !strings.Contains(r.stdout, "jk tool run") {
		t.Errorf("jkx --help: %s", r)
	}
}

// TestLauncherTwoFirstRuns: several first commands at once (an editor starting its MCP servers)
// all run, and leave one whole install and nothing beside it.
func TestLauncherTwoFirstRuns(t *testing.T) {
	parallel(t, generalSlots)
	jk, site := launcher(t), launcherSite(t)
	e := newEnv(t)
	got := make([]result, 4)
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range got {
		wg.Go(func() { got[i] = e.run(dir, site, jk, "--version") })
	}
	wg.Wait()
	for i, r := range got {
		if r.code != 0 || r.stdout != "jk 2.0.0\n" {
			t.Errorf("first run %d: %s", i, r)
		}
	}
	left, err := filepath.Glob(filepath.Join(e.home, "versions", "*2.0.0*"))
	if err != nil || len(left) != 1 {
		t.Errorf("versions holds %v (%v), want 2.0.0 alone", left, err)
	}
	if nested, _ := filepath.Glob(filepath.Join(e.home, "versions", "2.0.0", "*.part*")); len(nested) != 0 {
		t.Errorf("one install is inside the other: %v", nested)
	}
}

// TestInstallerPlacedByAnother: an installer that finds its version placed by another run just before
// its own move, which the system then refuses (a rename onto a directory that is not empty), keeps
// that one and goes on; a move that fails for another reason is said, and leaves nothing behind.
func TestInstallerPlacedByAnother(t *testing.T) {
	parallel(t, generalSlots)
	jk, site := launcher(t), launcherSite(t)
	mv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, place, why string }{
		{"placed", `cp -R "$1" "$2"`, "Directory not empty"},
		{"refused", ":", "Permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, tools := newEnv(t), t.TempDir()
			script := "#!/bin/sh\ncase \"$1\" in\n*.part-*)\n  " + tc.place + "\n  echo \"mv: " + tc.why +
				"\" >&2\n  exit 1 ;;\nesac\nexec '" + mv + "' \"$@\"\n"
			if err := os.WriteFile(filepath.Join(tools, "mv"), []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			env := append([]string{"PATH=" + tools + string(os.PathListSeparator) + os.Getenv("PATH")}, site...)
			got := e.run(t.TempDir(), env, jk, "--version")
			left, _ := filepath.Glob(filepath.Join(e.home, "versions", "*2.0.0*"))
			if tc.name == "placed" {
				if got.code != 0 || got.stdout != "jk 2.0.0\n" || len(left) != 1 {
					t.Errorf("%s\nversions holds %v, want 2.0.0 alone", got, left)
				}
				return
			}
			if got.code != 1 || !strings.Contains(got.stderr, "cannot put jk 2.0.0 in place: mv: "+tc.why) || len(left) != 0 {
				t.Errorf("%s\nversions holds %v, want nothing", got, left)
			}
		})
	}
}

// TestLauncherPassesThrough: the home's jk gets the arguments as given, stdin and the environment,
// and its exit code is the launcher's; jkx runs the home's jkx.
func TestLauncherPassesThrough(t *testing.T) {
	jk := launcher(t)
	e := newEnv(t)
	bin := filepath.Join(e.home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s:' \"${0##*/}\"\nprintf '[%s]' \"$@\"\ncat\nexit 7\n"
	for _, n := range []string{"jk", "jkx"} {
		if err := os.WriteFile(filepath.Join(bin, n), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"jk", "jkx"} {
		cmd := exec.Command(filepath.Join(filepath.Dir(jk), n), "a b", "", `$x "q" \`, "*", "-O", "jsonl")
		cmd.Env, cmd.Stdin = e.vars, strings.NewReader("the input")
		out, _ := cmd.CombinedOutput()
		if want := n + `:[a b][][$x "q" \][*][-O][jsonl]the input`; string(out) != want || cmd.ProcessState.ExitCode() != 7 {
			t.Errorf("%s: exit %d, %q; want 7, %q", n, cmd.ProcessState.ExitCode(), out, want)
		}
	}
}

// TestLauncherInstallFails: with no site there is nothing to run: exit 1, the installer's reason,
// and a home with nothing current.
func TestLauncherInstallFails(t *testing.T) {
	jk := launcher(t)
	e := newEnv(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	r := e.run(t.TempDir(), []string{"JK_RELEASES_URL=" + srv.URL}, jk, "build")
	if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, "cannot read "+srv.URL+"/latest/LATEST") {
		t.Errorf("jk with no site: %s", r)
	}
	if fileExists(filepath.Join(e.home, "bin", "jk")) {
		t.Error("a failed install left a jk")
	}
}
