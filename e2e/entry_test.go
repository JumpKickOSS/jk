package e2e

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

// A package manager's jk is an entry point (docs/design/release.md, "Package managers"): the
// release's archive, ENTRY at its root, unpacked into libexec and linked from a prefix (on Windows
// libexec\bin\jk.exe is run as it is). Run from there it runs the home's jk, and with nothing
// installed in the home it first installs jk there from the site and keys of the home's
// config.toml.

// entryPoint is a package manager's install of the shared release's version v beside e's home:
// the jk a person runs (prefix/bin/jk, a link into libexec; libexec\bin\jk.exe on Windows), and
// libexec.
type entryPoint struct {
	e       *env
	jk      string
	libexec string
}

// newEntryPoint unpacks version v's archive for this platform into libexec, as Homebrew and Scoop
// do, and links it from a prefix.
func newEntryPoint(t *testing.T, e *env, rel *releaseSite, v string) *entryPoint {
	t.Helper()
	root := t.TempDir()
	p := &entryPoint{e: e, libexec: filepath.Join(root, "libexec")}
	p.unpack(t, rel, v)
	p.jk = filepath.Join(p.libexec, "bin", exe("jk"))
	if runtime.GOOS != "windows" {
		prefix := filepath.Join(root, "prefix", "bin")
		if err := os.MkdirAll(prefix, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, c := range release.Executables {
			if err := os.Symlink(filepath.Join(p.libexec, "bin", c), filepath.Join(prefix, c)); err != nil {
				t.Fatal(err)
			}
		}
		p.jk = filepath.Join(prefix, "jk")
	}
	return p
}

// unpack puts version v's archive in libexec, in place of what was there (a package manager's
// upgrade).
func (p *entryPoint) unpack(t *testing.T, rel *releaseSite, v string) {
	t.Helper()
	if err := os.RemoveAll(p.libexec); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.libexec, 0o755); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(rel.dir, v, release.ArchiveName(v, runtime.GOOS, runtime.GOARCH))
	if err := release.UnpackFile(archive, p.libexec); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(p.libexec, release.EntryFile)) {
		t.Fatalf("the release archive %s has no %s", archive, release.EntryFile)
	}
}

func (p *entryPoint) run(t *testing.T, extra []string, args ...string) result {
	t.Helper()
	return p.e.run(t.TempDir(), extra, p.jk, args...)
}

// version is what the jk the entry point runs says of itself.
func (p *entryPoint) version(t *testing.T) string {
	t.Helper()
	r := p.run(t, nil, "--version")
	if r.code != 0 {
		t.Fatalf("--version: %s", r)
	}
	return strings.TrimPrefix(strings.TrimSpace(r.stdout), "jk ")
}

// freshEntry is an entry point of version v beside a home with nothing installed but a config.toml
// naming a site of the shared release (LATEST naming latest) and its key, and the count of
// requests that site answered. wrap, when given, stands between the site and its requests.
func freshEntry(t *testing.T, v, latest, config string, wrap ...func(http.Handler) http.Handler) (*entryPoint, *atomic.Int64) {
	t.Helper()
	e := newEnv(t)
	rel := sharedRelease(t)
	site := rel.site(t)
	rel.latest(t, site, latest, 0)
	hits := new(atomic.Int64)
	var fsrv http.Handler = http.FileServer(http.Dir(site))
	for _, w := range wrap {
		fsrv = w(fsrv)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fsrv.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	if err := os.MkdirAll(e.home, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(e.home, "config.toml"), "[release]\nsite = \""+srv.URL+"\"\ntrusted-keys = [\""+rel.key+"\"]\n\n"+config)
	return newEntryPoint(t, e, rel, v), hits
}

// TestEntryFirstRunInstalls: --version answers as the entry point and fetches nothing; the first
// command installs LATEST into the home, says so once on stderr, and runs there, its exit code and
// output the home's jk's; from then on the entry point is the home's jk.
func TestEntryFirstRunInstalls(t *testing.T) {
	p, hits := freshEntry(t, "2.0.0", "2.0.1", "")
	if v := p.version(t); v != "2.0.0" || hits.Load() != 0 || dirExists(filepath.Join(p.e.home, "versions")) {
		t.Fatalf("--version before an install: %s, %d requests", v, hits.Load())
	}
	r := p.run(t, nil, "config")
	if r.code != 0 || strings.Count(r.stderr, "jk 2.0.1 installed in") != 1 {
		t.Fatalf("the first command: %s", r)
	}
	if st := release.State(p.e.home); st.Current != "2.0.1" {
		t.Fatalf("the home after the first command: %+v", st)
	}
	if dirExists(filepath.Join(p.e.home, "versions", "2.0.0")) {
		t.Error("the entry point's own version was installed")
	}
	if v := p.version(t); v != "2.0.1" {
		t.Errorf("--version after the install: %s", v)
	}
	if r := p.run(t, nil, "config"); r.code != 0 || strings.Contains(r.stderr, "installed in") {
		t.Errorf("the second command: %s", r)
	}
	// The exit code and the output are the home's jk's.
	home := filepath.Join(p.e.home, "bin", exe("jk"))
	via, direct := p.run(t, nil, "config", "--no-such-flag"), p.e.run(t.TempDir(), nil, home, "config", "--no-such-flag")
	if via.code == 0 || via.code != direct.code || via.stdout != direct.stdout || via.stderr != direct.stderr {
		t.Errorf("through the entry point: %s\nthe home's jk: %s", via, direct)
	}
}

// TestEntryHandsOverOlderAndNewer: an installed home's jk runs whether it is older or newer than
// the entry point, and nothing is fetched for it.
func TestEntryHandsOverOlderAndNewer(t *testing.T) {
	for _, tc := range []struct{ home, entry string }{{"2.0.0", "2.0.1"}, {"2.0.2", "2.0.0"}} {
		h := newUpdateHome(t, tc.home)
		p := newEntryPoint(t, h.e, h.rel, tc.entry)
		if v := p.version(t); v != tc.home {
			t.Errorf("home %s, entry point %s: --version says %s", tc.home, tc.entry, v)
		}
		if r := p.run(t, nil, "config"); r.code != 0 || strings.Contains(r.stderr, "installed in") {
			t.Errorf("home %s, entry point %s: %s", tc.home, tc.entry, r)
		}
		if st := release.State(h.e.home); st.Current != tc.home {
			t.Errorf("home %s, entry point %s: the home is on %+v", tc.home, tc.entry, st)
		}
	}
}

// TestEntryFollowsBackgroundUpdate: the home's daemon, started through the entry point, updates
// the home; the entry point then runs the new version.
func TestEntryFollowsBackgroundUpdate(t *testing.T) {
	h := newUpdateHome(t, "2.0.0")
	p := newEntryPoint(t, h.e, h.rel, "2.0.0")
	h.rel.latest(t, h.site, "2.0.1", 0)
	if r := p.run(t, h.vars, "daemon", "start"); r.code != 0 {
		t.Fatalf("daemon start: %s", r)
	}
	h.waitCurrent(t, "2.0.1")
	if v := p.version(t); v != "2.0.1" {
		t.Errorf("--version after the update: %s", v)
	}
	if r := p.run(t, h.vars, "daemon", "stop"); r.code != 0 {
		t.Errorf("daemon stop: %s", r)
	}
}

// TestEntryReplacedLeavesHome: the package manager's upgrade replaces only the entry point, and
// its uninstall only removes it: the home keeps its version, and its jk runs.
func TestEntryReplacedLeavesHome(t *testing.T) {
	h := newUpdateHome(t, "2.0.1")
	p := newEntryPoint(t, h.e, h.rel, "2.0.0")
	before := listVersions(t, h.e.home)
	if v := p.version(t); v != "2.0.1" {
		t.Fatalf("--version: %s", v)
	}
	p.unpack(t, h.rel, "2.0.2")
	if v := p.version(t); v != "2.0.1" {
		t.Errorf("--version after the package manager's upgrade: %s", v)
	}
	if r := p.run(t, nil, "config"); r.code != 0 {
		t.Errorf("a command after the upgrade: %s", r)
	}
	if after := listVersions(t, h.e.home); !slices.Equal(before, after) || release.State(h.e.home).Current != "2.0.1" {
		t.Errorf("the upgrade changed the home: %v, then %v (%+v)", before, after, release.State(h.e.home))
	}
	if err := os.RemoveAll(p.libexec); err != nil {
		t.Fatal(err)
	}
	if r := h.e.run(t.TempDir(), nil, h.jk, "--version"); r.code != 0 || strings.TrimSpace(r.stdout) != "jk 2.0.1" {
		t.Errorf("the home's jk after the uninstall: %s", r)
	}
}

func listVersions(t *testing.T, home string) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(home, "versions"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// TestEntryCIAndOffSwitch: on CI and with the off switch (the environment's or the home's
// config.toml) the entry point runs every command as itself: the site gets no request and the home
// gets no version.
func TestEntryCIAndOffSwitch(t *testing.T) {
	parallel(t, generalSlots)
	for _, tc := range []struct {
		name   string
		vars   []string
		config string
		why    string
	}{
		{"CI", []string{"CI=true"}, "", "CI=true"},
		{"JK_AUTO_UPDATE", []string{"JK_AUTO_UPDATE=0"}, "", "JK_AUTO_UPDATE=0"},
		{"config.toml", nil, "[config]\nauto-update = false\n", "auto-update"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, hits := freshEntry(t, "2.0.0", "2.0.1", tc.config)
			if r := p.run(t, tc.vars, "config"); r.code != 0 || strings.Contains(r.stderr, "installed in") {
				t.Errorf("config: %s", r)
			}
			if r := p.run(t, tc.vars, "self", "status"); r.code != 0 || !strings.Contains(r.stdout, "runs as itself") || !strings.Contains(r.stdout, tc.why) {
				t.Errorf("self status: %s", r)
			}
			if hits.Load() != 0 || dirExists(filepath.Join(p.e.home, "versions")) {
				t.Errorf("%d requests; versions there: %v", hits.Load(), dirExists(filepath.Join(p.e.home, "versions")))
			}
		})
	}
}

// TestEntryOffline: offline, the entry point runs as itself and asks the site nothing.
func TestEntryOffline(t *testing.T) {
	p, hits := freshEntry(t, "2.0.0", "2.0.1", "")
	if r := p.run(t, []string{"JK_OFFLINE=1"}, "config"); r.code != 0 || strings.Contains(r.stderr, "installed in") {
		t.Errorf("config offline: %s", r)
	}
	if hits.Load() != 0 || dirExists(filepath.Join(p.e.home, "versions")) {
		t.Errorf("offline: %d requests", hits.Load())
	}
}

// TestEntryTwoFirstRuns: two first commands at once both run, on one install. The site holds the
// first request for the archive until the second arrives: both installs were under way together.
func TestEntryTwoFirstRuns(t *testing.T) {
	archive := release.ArchiveName("2.0.1", runtime.GOOS, runtime.GOARCH)
	var asked atomic.Int32
	second := make(chan struct{})
	var overlapped atomic.Bool
	p, _ := freshEntry(t, "2.0.0", "2.0.1", "", func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/"+archive) {
				switch asked.Add(1) {
				case 1:
					select {
					case <-second:
						overlapped.Store(true)
					case <-time.After(2 * time.Minute):
					}
				case 2:
					close(second)
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	var wg sync.WaitGroup
	rs := make([]result, 2)
	for i := range rs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rs[i] = p.e.run(p.libexec, nil, p.jk, "config")
		}()
	}
	wg.Wait()
	for i, r := range rs {
		if r.code != 0 {
			t.Errorf("first run %d: %s", i, r)
		}
	}
	if !overlapped.Load() {
		t.Errorf("the two installs did not overlap: %d requests for the archive", asked.Load())
	}
	if st := release.State(p.e.home); st.Current != "2.0.1" {
		t.Errorf("the home: %+v", st)
	}
	for _, v := range listVersions(t, p.e.home) {
		if strings.HasPrefix(v, ".") || strings.Contains(v, "tmp") {
			t.Errorf("left %s in versions", v)
		}
	}
	if v := p.version(t); v != "2.0.1" {
		t.Errorf("--version: %s", v)
	}
}

// TestEntryRefusesForeignBin: a home whose jk others could change, or that is a link, is never run:
// a command fails with exit 2 saying what to do, nothing is installed over it, and --version
// answers as the entry point.
func TestEntryRefusesForeignBin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes and links: Windows checks the owner and reparse points")
	}
	p, _ := freshEntry(t, "2.0.0", "2.0.1", "")
	if r := p.run(t, nil, "config"); r.code != 0 {
		t.Fatalf("the first command: %s", r)
	}
	bin := filepath.Join(p.e.home, "bin")
	if err := os.Chmod(bin, 0o775); err != nil {
		t.Fatal(err)
	}
	before := listVersions(t, p.e.home)
	r := p.run(t, nil, "config")
	if r.code != 2 || !strings.Contains(r.stderr, "chmod go-w "+p.e.home) || !strings.Contains(r.stderr, bin+" (mode 0775)") {
		t.Errorf("a group-writable bin: %s", r)
	}
	if v := p.version(t); v != "2.0.0" {
		t.Errorf("--version with the home refused: %s", v)
	}
	if r := p.run(t, nil, "self", "status"); r.code != 0 || !strings.Contains(r.stdout, "chmod go-w") {
		t.Errorf("self status with the home refused: %s", r)
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	// bin/jk a link to another jk.
	jk := filepath.Join(bin, "jk")
	other := filepath.Join(t.TempDir(), "jk")
	if out, err := exec.Command("cp", jk, other).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	if err := os.Remove(jk); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, jk); err != nil {
		t.Fatal(err)
	}
	if r := p.run(t, nil, "config"); r.code != 2 || !strings.Contains(r.stderr, "is a link to "+other) {
		t.Errorf("bin/jk a link: %s", r)
	}
	if after := listVersions(t, p.e.home); !slices.Equal(before, after) {
		t.Errorf("a refused home changed: %v, then %v", before, after)
	}
}

// TestEntryMCPRelay: jk mcp through an entry point installs jk first and relays to the home's
// jk: the client gets its answers. An install that outlasts the client's patience (a busy machine)
// answers from the entry point's own jk, says so, and a later start finishes it.
func TestEntryMCPRelay(t *testing.T) {
	p, _ := freshEntry(t, "2.0.0", "2.0.1", "")
	const starts = 4
	for n := 1; ; n++ {
		cmd := exec.Command(p.jk, "mcp")
		cmd.Dir = t.TempDir()
		cmd.Env = append([]string{}, p.e.vars...)
		if err := p.e.checkEnv(cmd.Env); err != nil {
			t.Fatal(err)
		}
		c := startMCP(t, cmd)
		init := c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "e2e", "version": "1"}})
		info, _ := init["serverInfo"].(map[string]any)
		if info == nil {
			t.Fatalf("initialize: %v\nstderr: %s", init, c.stderrText())
		}
		said := c.stderrText()
		if n < starts && strings.Contains(said, "; jk mcp runs as ") && strings.Contains(said, "its next start tries again") {
			t.Logf("start %d answered before the install ended", n)
			continue
		}
		if st := release.State(p.e.home); st.Current != "2.0.1" {
			t.Errorf("the home after jk mcp: %+v\nstderr: %s", st, said)
		}
		if !strings.Contains(said, "jk 2.0.1 installed in") {
			t.Errorf("stderr: %s", said)
		}
		return
	}
}
