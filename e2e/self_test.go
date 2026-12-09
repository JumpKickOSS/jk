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
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

// buildVersion builds jk, jkd and jk-gocacheprog stamped with version into a directory.
func buildVersion(t *testing.T, version string) map[string][]byte {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := map[string][]byte{}
	for _, c := range release.Executables {
		p := filepath.Join(dir, exe(c))
		cmd := exec.Command("go", "build", "-ldflags", "-X main.version="+version, "-o", p, "./cmd/"+c)
		cmd.Dir = root
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("building %s %s: %v\n%s", c, version, err, b)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		out[c] = b
	}
	return out
}

// TestSelfUpdate publishes two releases to a local site (signed with a key made here), installs
// the first with install.sh (install.ps1 on Windows), updates to the latest with jk self update (the daemon it starts is
// the new one), rolls back, and refuses a tampered archive and an untrusted key.
func TestSelfUpdate(t *testing.T) {
	parallel(t, generalSlots) // the releases are built beside the other tests, not before them
	tools := []string{"sh", "tar"}
	if runtime.GOOS == "windows" {
		tools = []string{"powershell"}
	}
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	site := t.TempDir()
	for i, v := range []string{"1.0.0", "1.1.0"} {
		name := release.ArchiveName(v, runtime.GOOS, runtime.GOARCH)
		if err := release.Layout(site, v, priv, map[string][]release.Entry{name: entriesOf(t, v)}, i == 1, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	root, _ := repoRoot()
	if b, err := os.ReadFile(filepath.Join(root, "install.sh")); err == nil {
		_ = os.WriteFile(filepath.Join(site, "install.sh"), b, 0o644)
	}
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
	key := base64.StdEncoding.EncodeToString(pub)
	env := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + key}
	r := install(e, append(env, "JK_VERSION=1.0.0"))
	if r.code != 0 {
		t.Fatalf("installer: %s", r)
	}
	jk := filepath.Join(e.home, "bin", exe("jk"))
	// The installed jk starts the installed jkd.
	env = append(env, "JK_DAEMON_EXE="+filepath.Join(e.home, "bin", exe("jkd")))
	if r := e.run(t.TempDir(), env, jk, "--version"); r.code != 0 || strings.TrimSpace(r.stdout) != "jk 1.0.0" {
		t.Fatalf("installed jk --version: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "self", "update", "--check"); r.code != 0 || !strings.Contains(r.stdout, "jk 1.1.0 is available") {
		t.Fatalf("self update --check: %s", r)
	}
	dir := fixture(t, "duo")
	if r := e.run(dir, env, jk, "build", "-S"); r.code != 0 {
		t.Fatalf("build with 1.0.0: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "self", "update"); r.code != 0 || !strings.Contains(strings.ReplaceAll(r.stdout, "->", "→"), "Updated jk 1.0.0 → 1.1.0") {
		t.Fatalf("self update: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version", "-v"); r.code != 0 || !strings.Contains(r.stdout, "jk 1.1.0") || strings.Contains(r.stdout, "daemon  1.0.0") {
		t.Fatalf("after the update: %s", r)
	}
	// The old daemon was stopped: the next build starts 1.1.0's.
	if r := e.run(dir, env, jk, "build", "-S"); r.code != 0 {
		t.Fatalf("build with 1.1.0: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version", "-v"); !strings.Contains(r.stdout, "daemon  1.1.0") {
		t.Fatalf("the daemon is not 1.1.0's: %s", r)
	}
	st := release.State(e.home)
	if st.Current != "1.1.0" || st.Previous != "1.0.0" {
		t.Fatalf("state %+v", st)
	}
	if r := e.run(t.TempDir(), env, jk, "self", "rollback"); r.code != 0 || !strings.Contains(strings.ReplaceAll(r.stdout, "->", "→"), "1.1.0 → 1.0.0") {
		t.Fatalf("self rollback: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version"); strings.TrimSpace(r.stdout) != "jk 1.0.0" {
		t.Fatalf("after rollback: %s", r)
	}

	// A tampered archive and an untrusted key are refused, and nothing changes.
	name := release.ArchiveName("1.1.0", runtime.GOOS, runtime.GOARCH)
	if err := os.RemoveAll(filepath.Join(e.home, "versions", "1.1.0")); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(site, "1.1.0", name), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("x"))
	f.Close()
	if r := e.run(t.TempDir(), env, jk, "self", "update"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "SHA256SUMS says") {
		t.Fatalf("a tampered archive: %s", r)
	}
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	bad := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(other), "JK_DAEMON_EXE=" + filepath.Join(e.home, "bin", exe("jkd"))}
	if r := e.run(t.TempDir(), bad, jk, "self", "update"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no trusted release key") {
		t.Fatalf("an untrusted key: %s", r)
	}
	if r := install(e, append(bad, "JK_VERSION=1.1.0")); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no trusted release key") {
		t.Fatalf("the installer with an untrusted key: %s", r)
	}
	if r := e.run(t.TempDir(), env, jk, "--version"); strings.TrimSpace(r.stdout) != "jk 1.0.0" {
		t.Fatalf("a refused update changed the install: %s", r)
	}

	// jk wrapper: in a home with no jk, ./jk installs the latest through install.sh and runs it.
	if runtime.GOOS == "windows" {
		return // the wrapper is a POSIX shell script
	}
	if err := os.WriteFile(filepath.Join(site, "1.1.0", name), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := release.Layout(site, "1.1.0", priv, map[string][]release.Entry{name: entriesOf(t, "1.1.0")}, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	fresh := newEnv(t)
	proj := fixture(t, "duo")
	if r := fresh.jk(proj, "wrapper"); r.code != 0 || !strings.Contains(r.stdout, "Wrote") {
		t.Fatalf("jk wrapper: %s", r)
	}
	r = fresh.run(proj, []string{"PATH=/usr/bin:/bin", "JK_INSTALL_URL=" + srv.URL + "/install.sh", "JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + key},
		"./jk", "--version")
	if r.code != 0 || strings.TrimSpace(r.stdout) != "jk 1.1.0" {
		t.Fatalf("./jk --version in a home with no jk: %s", r)
	}
	if !dirExists(filepath.Join(fresh.home, "versions", "1.1.0")) {
		t.Fatalf("the wrapper did not install into the home")
	}
}

var (
	built   = map[string][]release.Entry{}
	builtMu sync.Mutex
)

// entriesOf is a version's archive entries, built once per test binary.
func entriesOf(t *testing.T, v string) []release.Entry {
	t.Helper()
	builtMu.Lock()
	defer builtMu.Unlock()
	if es, ok := built[v]; ok {
		return es
	}
	bins := buildVersion(t, v)
	var es []release.Entry
	for _, c := range release.Executables {
		es = append(es, release.Entry{Path: "bin/" + exe(c), Data: bins[c], Mode: 0o755})
	}
	built[v] = es
	return es
}
