package e2e

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/release"
)

// TestSelfUpdate takes one home through the shared release (install.sh, install.ps1 on Windows):
// 2.0.0 installed through LATEST and a payload pack installed; jk self update to 2.0.1 replaces the
// daemon (the next build starts 2.0.1's) and fetches the pack's 2.0.1 payload, keeping 2.0.0's for
// rollback; the update to 2.0.2 removes 2.0.0's payload, neither current nor the rollback target;
// a rollback; then a tampered archive and an untrusted key are refused and change nothing. Last,
// in a home with no jk, ./jk (jk wrapper) installs the latest through install.sh and runs it. What
// a person reads of the pack install and the updates, piped, is testdata/golden/pack-update.txt.
func TestSelfUpdate(t *testing.T) {
	parallel(t, generalSlots) // the release is built beside the other tests, not before them
	tools := []string{"sh", "tar"}
	if runtime.GOOS == "windows" {
		tools = []string{"powershell"}
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	rel := sharedRelease(t)
	site := rel.site(t)
	rel.latest(t, site, "2.0.0", 0)
	root, _ := repoRoot()
	// install runs the platform's installer with extra environment.
	install := func(e *env, extra []string) result {
		if runtime.GOOS == "windows" {
			return e.run(t.TempDir(), extra, "powershell", "-NoProfile", "-ExecutionPolicy", "Bypass",
				"-File", filepath.Join(root, "install.ps1"))
		}
		return e.run(t.TempDir(), extra, "sh", filepath.Join(root, "install.sh"))
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()

	e := newEnv(t)
	env := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key}
	if r := install(e, env); r.code != 0 {
		t.Fatalf("installer: %s", r)
	}
	jk := filepath.Join(e.home, "bin", exe("jk"))
	// The installed jk starts its daemon itself (jk daemon run).
	if r := e.run(t.TempDir(), env, jk, "--version"); r.code != 0 || strings.TrimSpace(r.stdout) != "jk 2.0.0" {
		t.Fatalf("installed jk --version: %s", r)
	}

	// The piped runs a person reads, pinned (the goldens are Unix output; on Windows they only
	// run): one settled line per download and the verb's own.
	payload := func(v string) string { return filepath.Join(e.home, "pack-payloads", "fakep", v, "lib", "a.txt") }
	cwd := t.TempDir()
	var g *golden
	if runtime.GOOS != "windows" {
		g = newGolden(t, e, "pack-update", "SITE="+srv.URL)
		g.jk, g.extra = jk, env
		g.sub(cwd, "<CWD>")
	}
	run := func(modes []outMode, args ...string) result {
		t.Helper()
		if g != nil {
			return g.run(cwd, modes, args...)
		}
		return e.run(cwd, env, jk, append(args, modes[len(modes)-1].args...)...)
	}
	if r := run([]outMode{modePipe}, "pack", "install", "fakep"); r.code != 0 || !fileExists(payload("2.0.0")) {
		t.Fatalf("jk pack install fakep: %s", r)
	}

	rel.latest(t, site, "2.0.1", 0)
	if r := e.run(t.TempDir(), env, jk, "self", "update", "--check"); r.code != 0 || !strings.Contains(r.stdout, "jk 2.0.1 is available") {
		t.Fatalf("self update --check: %s", r)
	}
	dir := fixture(t, "duo")
	if r := e.run(dir, env, jk, "build", "-S"); r.code != 0 {
		t.Fatalf("build with 2.0.0: %s", r)
	}
	r := run([]outMode{modePipe}, "self", "update")
	if r.code != 0 || !strings.Contains(r.stdout, "jk: + Update > Updated jk 2.0.0 -> 2.0.1") || !strings.Contains(r.stdout, "jk: + Download > fakep pack 2.0.1 ") {
		t.Fatalf("jk self update 2.0.0 → 2.0.1: %s", r)
	}
	if !fileExists(payload("2.0.1")) || !fileExists(payload("2.0.0")) {
		t.Errorf("after the update the home should hold the 2.0.1 payload and keep 2.0.0's for rollback: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version", "-v"); r.code != 0 || !strings.Contains(r.stdout, "jk 2.0.1") || strings.Contains(r.stdout, "daemon  2.0.0") {
		t.Fatalf("after the update: %s", r)
	}
	// The old daemon was stopped: the next build starts 2.0.1's.
	if r := e.run(dir, env, jk, "build", "-S"); r.code != 0 {
		t.Fatalf("build with 2.0.1: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version", "-v"); !strings.Contains(r.stdout, "daemon  2.0.1") {
		t.Fatalf("the daemon is not 2.0.1's: %s", r)
	}
	if st := release.State(e.home); st.Current != "2.0.1" || st.Previous != "2.0.0" {
		t.Fatalf("state %+v", st)
	}
	if r := run([]outMode{modePlain}, "pack", "list"); r.code != 0 || !strings.Contains(r.stdout, "installed 2.0.1") {
		t.Errorf("jk pack list after the update: %s", r)
	}
	if r := e.run(cwd, env, jk, "pack", "list", "-O", "jsonl"); r.code != 0 || r.stderr != "" ||
		!strings.Contains(r.stdout, `"pack":"fakep"`) || !strings.Contains(r.stdout, `"state":"installed 2.0.1"`) ||
		!strings.Contains(r.stdout, mustJSON(filepath.Join(e.home, "pack-payloads", "fakep", "2.0.1"))) {
		t.Errorf("jk pack list -O jsonl after the update: %s", r)
	}

	rel.latest(t, site, "2.0.2", 0)
	r = run([]outMode{modePipe}, "self", "update", "-v")
	if r.code != 0 || !fileExists(payload("2.0.2")) || !fileExists(payload("2.0.1")) {
		t.Errorf("jk self update 2.0.1 → 2.0.2: 2.0.2 fetched, 2.0.1 kept: %s", r)
	}
	// A pack's payload stays as long as its version does: a project held to it would fetch it again.
	if !fileExists(filepath.Join(e.home, "versions", "2.0.0")) || !fileExists(payload("2.0.0")) {
		t.Errorf("2.0.0, used today, and its payload are not both kept: %s", r)
	}
	if g != nil {
		g.check()
	}

	// The key that is not built in is said as a warning, which -q keeps: a person must know whose
	// signature made a version current.
	if r := e.run(t.TempDir(), env, jk, "-q", "self", "rollback"); r.code != 0 || !strings.Contains(r.stderr, "trusting 1 key(s) of JK_RELEASE_KEYS") {
		t.Fatalf("self rollback: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Fatalf("after rollback: %s", r)
	}

	// A tampered archive and an untrusted key are refused, and nothing changes.
	name := release.ArchiveName("2.0.2", runtime.GOOS, runtime.GOARCH)
	if err := os.RemoveAll(filepath.Join(e.home, "versions", "2.0.2")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(site, "2.0.2", name)
	good, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	write(t, archive, string(good)+"x")
	if r := e.run(t.TempDir(), env, jk, "self", "update"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "SHA256SUMS says") {
		t.Fatalf("a tampered archive: %s", r)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	bad := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(other)}
	if r := e.run(t.TempDir(), bad, jk, "self", "update"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no trusted release key") {
		t.Fatalf("an untrusted key: %s", r)
	}
	if r := install(e, append(bad, "JK_VERSION=2.0.2")); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no trusted release key") {
		t.Fatalf("the installer with an untrusted key: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version"); strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Fatalf("a refused update changed the install: %s", r)
	}

	// jk wrapper: in a home with no jk, ./jk installs the latest through install.sh and runs it.
	if runtime.GOOS == "windows" {
		return // the wrapper is a POSIX shell script
	}
	write(t, archive, string(good))
	fresh := newEnv(t)
	proj := fixture(t, "duo")
	if r := fresh.jk(proj, "wrapper"); r.code != 0 || !strings.Contains(r.stdout, "Wrote") {
		t.Fatalf("jk wrapper: %s", r)
	}
	r = fresh.run(proj, []string{"PATH=/usr/bin:/bin", "JK_INSTALL_URL=" + srv.URL + "/install.sh", "JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key},
		"./jk", "--version")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "jk 2.0.2" {
		t.Fatalf("./jk --version in a home with no jk: %s", r)
	}
	if !dirExists(filepath.Join(fresh.home, "versions", "2.0.2")) {
		t.Fatalf("the wrapper did not install into the home")
	}
}
