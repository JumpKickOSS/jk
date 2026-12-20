package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/release/dist"
	"jumpkick.build/jk/protocol"
)

// pwsh is PowerShell 7 with what it needs to start (a .NET installed beside a dotnet tool), or a
// skip.
func pwsh(t *testing.T) (string, []string) {
	t.Helper()
	p, err := exec.LookPath("pwsh")
	if err != nil {
		t.Skip("no pwsh on PATH")
	}
	var env []string
	if os.Getenv("DOTNET_ROOT") == "" {
		// A `dotnet tool install` pwsh lives in <dotnet>/tools and needs DOTNET_ROOT=<dotnet>.
		if root := filepath.Dir(filepath.Dir(p)); fileExists(filepath.Join(root, exe("dotnet"))) {
			env = append(env, "DOTNET_ROOT="+root)
		}
	} else {
		env = append(env, "DOTNET_ROOT="+os.Getenv("DOTNET_ROOT"))
	}
	env = append(env, "POWERSHELL_TELEMETRY_OPTOUT=1", "POWERSHELL_UPDATECHECK=Off")
	return p, env
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// writePack writes a pack directory named name under dir, with a dist.toml, as a release ships
// one, and returns it.
func writePack(dir, name, distToml string) (string, error) {
	pack := filepath.Join(dir, name)
	for f, body := range map[string]string{
		"dist.toml":              distToml,
		"pack.json":              `{"pack":"` + name + `"}`,
		"lib/a.txt":              "a",
		"NOTICES.md":             "# none\n",
		"build-only/not-shipped": "x",
	} {
		p := filepath.Join(pack, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			return "", err
		}
	}
	return pack, nil
}

// releaseSite is the release the install and update tests share, built once per test binary
// (sharedRelease): versions 2.0.0, 2.0.1 and 2.0.2 of this platform, signed by a key made here,
// each carrying a plain pack (fake) and a payload pack (fakep, whose lib/ is an archive of its
// own, fetched on first use); and a jk 2.0.0 with the key built in. Under -tags slow, 2.0.0 is
// also built for windows/amd64 (TestReleasePipeline's install.ps1 legs). LATEST is no version's:
// a test copies the site (site) and signs the LATEST it needs (latest).
type releaseSite struct {
	dir     string // the versions, each signed; never served or changed
	pub     ed25519.PublicKey
	priv    ed25519.PrivateKey
	key     string      // pub, base64
	stamped string      // jk 2.0.0 with key built in
	plats   [][2]string // 2.0.0's platforms
	t0      time.Time   // 2.0.0's issue time; each later version a minute after the one before
}

var releaseVersions = []string{"2.0.0", "2.0.1", "2.0.2"}

// badRelease is a release of the shared site built to fail: its daemon refuses to start (build tag
// jkfailstart), for the background update's trial. Only the sites that ask for it serve it.
const badRelease = "2.0.3"

var (
	releaseOnce  sync.Once
	releaseBuilt *releaseSite
	releaseErr   error
)

// sharedRelease is the release site, built on the first call (the release links, about 10 s on a
// warm cache, are paid once rather than by each test).
func sharedRelease(t *testing.T) *releaseSite {
	t.Helper()
	releaseOnce.Do(func() {
		t0 := time.Now()
		releaseBuilt, releaseErr = buildRelease()
		if releaseErr == nil {
			t.Logf("built the shared release (%v) in %v", releaseBuilt.plats, time.Since(t0).Round(time.Millisecond))
		}
	})
	if releaseErr != nil {
		t.Fatalf("the shared release: %v", releaseErr)
	}
	return releaseBuilt
}

func buildRelease() (*releaseSite, error) {
	root, err := repoRoot()
	if err != nil {
		return nil, err
	}
	// Under the binaries' directory, so whatever removes that removes it.
	base := filepath.Join(bin, "release")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	s := &releaseSite{dir: filepath.Join(base, "site"), pub: pub, priv: priv, key: base64.StdEncoding.EncodeToString(pub),
		stamped: filepath.Join(base, exe("jk-stamped")), t0: time.Now().Add(-time.Hour)}
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	s.plats = [][2]string{host}
	if slowTests && host != [2]string{"windows", "amd64"} {
		s.plats = append(s.plats, [2]string{"windows", "amd64"})
	}
	fake, err := writePack(filepath.Join(base, "packs"), "fake", "files = [\"pack.json\", \"lib/*.txt\"]\nnotices = \"NOTICES.md\"\n")
	if err != nil {
		return nil, err
	}
	fakep, err := writePack(filepath.Join(base, "packs"), "fakep", "files = [\"pack.json\", \"lib/*.txt\"]\nnotices = \"NOTICES.md\"\npayload = [\"lib/*.txt\"]\n")
	if err != nil {
		return nil, err
	}
	for i, v := range append(slices.Clone(releaseVersions), badRelease) {
		plats := [][2]string{host}
		if i == 0 {
			plats = s.plats
		}
		// Test releases: the update's interval from JKD_UPDATE_EVERY (jke2e), and the bad one's
		// daemon refusing to start (jkfailstart).
		tags := []string{"jke2e"}
		if v == badRelease {
			tags = append(tags, "jkfailstart")
		}
		if _, err := dist.Build(context.Background(), dist.Options{Root: root, Version: v, Out: s.dir, Platforms: plats,
			Packs: []string{fake, fakep}, AllowDirty: true, Epoch: time.Unix(1795000000, 0), Tags: tags}); err != nil {
			return nil, err
		}
		if err := dist.Sign(s.dir, v, priv, false, time.Time{}); err != nil {
			return nil, err
		}
	}
	// install.sh beside the versions, as the release site serves it (the wrapper fetches it).
	b, err := os.ReadFile(filepath.Join(root, "install.sh"))
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.dir, "install.sh"), b, 0o644); err != nil {
		return nil, err
	}
	// The keys a release build stamps in are trusted with no JK_RELEASE_KEYS; the packs it records
	// are named when a home lacks one.
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", dist.LDFlags("2.0.0", []string{s.key}, []string{"fake", "fakep"}), "-o", s.stamped, "./cmd/jk")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("building a stamped jk: %v\n%s", err, out)
	}
	return s, nil
}

// issued is version v's issue time.
func (s *releaseSite) issued(v string) time.Time {
	return s.t0.Add(time.Duration(slices.Index(append(slices.Clone(releaseVersions), badRelease), v)) * time.Minute)
}

// site is a copy of the release for t to serve and change: versions (every one when none is
// named) and install.sh, with no LATEST.
func (s *releaseSite) site(t *testing.T, versions ...string) string {
	t.Helper()
	if len(versions) == 0 {
		versions = releaseVersions
	}
	dir := t.TempDir()
	for _, v := range versions {
		copyTree(t, filepath.Join(s.dir, v), filepath.Join(dir, v))
	}
	copyTree(t, filepath.Join(s.dir, "install.sh"), filepath.Join(dir, "install.sh"))
	return dir
}

// latest signs site's LATEST naming v, issued at v's issue time plus by.
func (s *releaseSite) latest(t *testing.T, site, v string, by time.Duration) {
	t.Helper()
	if err := dist.Sign(site, v, s.priv, true, s.issued(v).Add(by)); err != nil {
		t.Fatal(err)
	}
}

// TestReleasePipeline serves the shared release (jk-dist build and sign, as CI makes it), verifies
// it, and installs it with install.sh through LATEST (and with a payload pack asked for), then
// refuses a replayed LATEST and a tampered archive; a jk with the release key built in trusts it
// with no JK_RELEASE_KEYS. Under -tags slow it also installs with install.ps1 (PowerShell 7, both
// this platform's .tar.gz and the Windows .zip), which the Windows job runs natively in
// TestSelfUpdate.
func TestReleasePipeline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS; install.ps1 runs natively in TestSelfUpdate")
	}
	parallel(t, generalSlots) // the release is built beside the other tests, not before them
	for _, tool := range []string{"sh", "ssh-keygen", "tar", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	rel := sharedRelease(t)
	site := rel.site(t, "2.0.0")
	rel.latest(t, site, "2.0.0", 0)
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	ctx := context.Background()
	if c, err := dist.Verify(ctx, dist.SiteFetcher(site, nil), "", release.Keys{rel.pub}, rel.plats); err != nil || c.Version != "2.0.0" {
		t.Fatalf("verify: %+v %v", c, err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	good := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + rel.key}

	installed := func(e *env, exeName string, run bool) {
		t.Helper()
		v := filepath.Join(e.home, "versions", "2.0.0")
		for _, f := range []string{"bin/" + exeName, "LICENSE", "NOTICE", "THIRD_PARTY_NOTICES.md", "packs/fake/pack.json",
			"packs/fake/lib/a.txt", "packs/fake/NOTICES.md"} {
			if !fileExists(filepath.Join(v, filepath.FromSlash(f))) {
				t.Errorf("the release has no %s", f)
			}
		}
		if fileExists(filepath.Join(v, "packs", "fake", "build-only")) || fileExists(filepath.Join(v, "packs", "fake", "dist.toml")) {
			t.Error("the release ships a pack file its dist.toml does not name")
		}
		if !run {
			// Another platform's build is unpacked, not made current: that machine's jk does it.
			if fileExists(filepath.Join(e.home, "bin", exeName)) || release.State(e.home).Current != "" {
				t.Errorf("another platform's build was made current here: %+v", release.State(e.home))
			}
		} else {
			if !fileExists(filepath.Join(e.home, "packs", "fake", "pack.json")) || !fileExists(filepath.Join(e.home, "bin", exeName)) {
				t.Error("the home has no bin or packs")
			}
			if st := release.State(e.home); st.Current != "2.0.0" {
				t.Errorf("state %+v", st)
			}
		}
		// The payload pack: its stub in the release, its lib/ in an archive of its own.
		if !fileExists(filepath.Join(v, "packs", "fakep", "payload.json")) || fileExists(filepath.Join(v, "packs", "fakep", "lib")) {
			t.Error("the payload pack's stub is not what the release ships")
		}
		if run {
			if r := e.run(t.TempDir(), nil, filepath.Join(e.home, "bin", exeName), "--version"); r.code != 0 || strings.TrimSpace(r.stdout) != "jk 2.0.0" {
				t.Errorf("installed jk --version: %s", r)
			}
		}
	}

	// install.sh, through LATEST.
	sh := newEnv(t)
	if r := sh.run(t.TempDir(), good, "sh", filepath.Join(root, "install.sh")); r.code != 0 {
		t.Fatalf("install.sh: %s", r)
	}
	installed(sh, "jk", true)
	// The payload pack is fetched by jk pack install, from the site, into the home by version.
	payloadDir := filepath.Join(sh.home, "pack-payloads", "fakep", "2.0.0")
	if r := sh.run(t.TempDir(), good, filepath.Join(sh.home, "bin", "jk"), "pack", "list"); r.code != 0 || !strings.Contains(r.stdout, "fetched on first use") {
		t.Errorf("jk pack list before: %s", r)
	}
	if r := sh.run(t.TempDir(), good, filepath.Join(sh.home, "bin", "jk"), "pack", "install", "fakep"); r.code != 0 ||
		!fileExists(filepath.Join(payloadDir, "lib", "a.txt")) || !fileExists(filepath.Join(payloadDir, "pack.json")) {
		t.Errorf("jk pack install fakep: %s", r)
	}
	if r := sh.run(t.TempDir(), good, filepath.Join(sh.home, "bin", "jk"), "pack", "list"); r.code != 0 || !strings.Contains(r.stdout, "installed 2.0.0") {
		t.Errorf("jk pack list after: %s", r)
	}
	// The installer asked for it: fetched, checked against SHA256SUMS and installed.
	with := newEnv(t)
	if r := with.run(t.TempDir(), append(good, "JK_INSTALL_WITH=fakep"), "sh", filepath.Join(root, "install.sh")); r.code != 0 ||
		!fileExists(filepath.Join(with.home, "pack-payloads", "fakep", "2.0.0", "lib", "a.txt")) {
		t.Errorf("install.sh with fakep: %s", r)
	}

	// The keys a release build stamps in are trusted with no JK_RELEASE_KEYS; without them, none is.
	urlOnly := []string{"JK_RELEASES_URL=" + srv.URL}
	if r := sh.run(t.TempDir(), urlOnly, rel.stamped, "self", "update", "--check"); r.code != 0 || !strings.Contains(r.stdout, "2.0.0 is the latest") {
		t.Errorf("a jk with the release key built in: %s", r)
	}
	if r := sh.run(t.TempDir(), urlOnly, filepath.Join(sh.home, "bin", "jk"), "self", "update", "--check"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no release key is trusted") {
		t.Errorf("a jk with no key built in: %s", r)
	}

	// install.ps1 under PowerShell 7: the slow tier (the Windows job runs it natively).
	var psHome *env // the home install.ps1 installed into through LATEST
	ps, psEnv := "", []string(nil)
	if !slowTests {
		t.Log("install.ps1 not run: go test -tags slow runs it under pwsh")
	} else if p, err := exec.LookPath("pwsh"); err == nil && p != "" {
		ps, psEnv = pwsh(t)
	} else {
		t.Log("no pwsh: install.ps1 not run")
	}
	if ps != "" {
		script := filepath.Join(root, "install.ps1")
		// install.ps1 for this platform's .tar.gz (pwsh on Linux and macOS), through LATEST.
		e := newEnv(t)
		if r := e.run(t.TempDir(), append(psEnv, good...), ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 {
			t.Fatalf("install.ps1: %s", r)
		}
		installed(e, "jk", true)
		psHome = e
		ew := newEnv(t)
		if r := ew.run(t.TempDir(), append(psEnv, append(good, "JK_INSTALL_WITH=fakep")...), ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 ||
			!fileExists(filepath.Join(ew.home, "pack-payloads", "fakep", "2.0.0", "lib", "a.txt")) {
			t.Errorf("install.ps1 with fakep: %s", r)
		}
		// The Windows .zip: unpacked and recorded; jk.exe, which this host cannot run, makes it
		// current on its own machine.
		w := newEnv(t)
		if r := w.run(t.TempDir(), append(psEnv, append(good, "JK_VERSION=2.0.0", "JK_INSTALL_PLATFORM=windows/amd64")...),
			ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 {
			t.Fatalf("install.ps1 windows/amd64: %s", r)
		}
		installed(w, "jk.exe", false)
		// A second install of the same archive keeps the first's files.
		first, _ := os.Stat(filepath.Join(w.home, "versions", "2.0.0", "bin", "jk.exe"))
		if r := w.run(t.TempDir(), append(psEnv, append(good, "JK_INSTALL_PLATFORM=windows/amd64")...),
			ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "self activate 2.0.0") {
			t.Fatalf("install.ps1 again: %s", r)
		}
		if again, err := os.Stat(filepath.Join(w.home, "versions", "2.0.0", "bin", "jk.exe")); err != nil || first == nil || !os.SameFile(first, again) {
			t.Error("the second install of the same archive replaced the first's files")
		}
		// Refusals: an untrusted key, a tampered SHA256SUMS, no key given.
		other, _, _ := ed25519.GenerateKey(rand.Reader)
		bad := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(other)}
		x := newEnv(t)
		if r := x.run(t.TempDir(), append(psEnv, bad...), ps, "-NoProfile", "-NonInteractive", "-File", script); r.code == 0 ||
			!strings.Contains(r.stderr+r.stdout, "matches no trusted release key") {
			t.Errorf("install.ps1 with an untrusted key: %s", r)
		}
		// With no key given, only the script's built-in release key is trusted, and this site is
		// signed by the test's.
		if r := x.run(t.TempDir(), append(psEnv, "JK_RELEASES_URL="+srv.URL), ps, "-NoProfile", "-NonInteractive", "-File", script); r.code == 0 ||
			!strings.Contains(r.stderr+r.stdout, "matches no trusted release key") {
			t.Errorf("install.ps1 with only its built-in key: %s", r)
		}
		if fileExists(filepath.Join(x.home, "bin")) {
			t.Error("a refused install.ps1 wrote the home's bin")
		}
	}

	// A replayed LATEST, validly signed but issued before the one a home accepted, is refused by
	// both installers and by jk self update; a version asked for by name still installs.
	rel.latest(t, site, "2.0.0", -time.Minute)
	if r := sh.run(t.TempDir(), good, "sh", filepath.Join(root, "install.sh")); r.code == 0 || !strings.Contains(r.stderr, "stale or replayed") {
		t.Errorf("install.sh of a replayed LATEST: %s", r)
	}
	if r := sh.run(t.TempDir(), good, filepath.Join(sh.home, "bin", "jk"), "self", "update"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "stale or replayed") {
		t.Errorf("jk self update to a replayed LATEST: %s", r)
	}
	if r := sh.run(t.TempDir(), append(good, "JK_VERSION=2.0.0"), "sh", filepath.Join(root, "install.sh")); r.code != 0 {
		t.Errorf("install.sh of a version by name, LATEST replayed: %s", r)
	}
	if psHome != nil {
		if r := psHome.run(t.TempDir(), append(psEnv, good...), ps, "-NoProfile", "-NonInteractive", "-File", filepath.Join(root, "install.ps1")); r.code == 0 ||
			!strings.Contains(r.stderr+r.stdout, "stale or replayed") {
			t.Errorf("install.ps1 of a replayed LATEST: %s", r)
		}
	}

	// A tampered archive is refused by both installers, and by verify.
	name := release.ArchiveName("2.0.0", host[0], host[1])
	f, err := os.OpenFile(filepath.Join(site, "2.0.0", name), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write([]byte("x"))
	f.Close()
	if _, err := dist.Verify(ctx, dist.SiteFetcher(srv.URL, nil), "", release.Keys{rel.pub}, rel.plats); err == nil || !strings.Contains(err.Error(), "SHA256SUMS says") {
		t.Errorf("verify of a tampered archive: %v", err)
	}
	y := newEnv(t)
	if r := y.run(t.TempDir(), good, "sh", filepath.Join(root, "install.sh")); r.code == 0 || !strings.Contains(r.stderr, "does not match SHA256SUMS") {
		t.Errorf("install.sh of a tampered archive: %s", r)
	}
	if ps != "" {
		if r := y.run(t.TempDir(), append(psEnv, good...), ps, "-NoProfile", "-NonInteractive", "-File", filepath.Join(root, "install.ps1")); r.code == 0 ||
			!strings.Contains(r.stderr+r.stdout, "does not match SHA256SUMS") {
			t.Errorf("install.ps1 of a tampered archive: %s", r)
		}
	}
	if fileExists(filepath.Join(y.home, "versions", "2.0.0")) {
		t.Error("a refused install unpacked the release")
	}
}

// withoutVar is vars without any KEY=… entry.
func withoutVar(vars []string, key string) []string {
	var out []string
	for _, kv := range vars {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// TestReleaseShipsJavaPack builds this platform's release with the assembled Java pack in it (its
// stub in the platform archive, its jars in the pack's own archive), installs it with install.sh,
// and makes, builds and tests a Java project with nothing but what the release put in the home
// (no JK_PACKS): the first use (jk new) fetches the pack's archive from the site and says so. A first use
// with the site unreachable fails naming the command and the offline overrides. Then it lays the
// same archive out as a package manager does (libexec/bin and libexec/packs, the executables
// linked from elsewhere) beside a home with nothing installed, and builds on CI, where the entry
// point runs as itself, from the packs beside it and the pack fetched above, installing nothing.
func TestReleaseShipsJavaPack(t *testing.T) {
	slowTest(t)
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS")
	}
	e := javaEnv(t) // skips when the pack is not assembled
	e.vars = withoutVar(e.vars, "JK_PACKS")
	root, _ := repoRoot()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	site := t.TempDir()
	// A release ships the pack built for it (dist.CheckPackVersion): the version is the pack's.
	var described struct {
		Version string `json:"version"`
	}
	if b, err := os.ReadFile(filepath.Join(root, "packs", "java", "describe.json")); err != nil || json.Unmarshal(b, &described) != nil {
		t.Fatalf("packs/java/describe.json: %v", err)
	}
	v := described.Version
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	t0 := time.Now()
	arts, err := dist.Build(context.Background(), dist.Options{Root: root, Version: v, Out: site,
		Platforms: [][2]string{host}, Packs: []string{filepath.Join(root, "packs", "java")}, AllowDirty: true, Epoch: time.Unix(1795000000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	archive := release.ArchiveName(v, host[0], host[1])
	for _, a := range arts {
		t.Logf("built %s (%d MiB)", a.Name, a.Size>>20)
	}
	t.Logf("in %v", time.Since(t0).Round(time.Millisecond))
	if err := dist.Sign(site, v, priv, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	env := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(pub)}
	if r := e.run(t.TempDir(), env, "sh", filepath.Join(root, "install.sh")); r.code != 0 {
		t.Fatalf("install.sh: %s", r)
	}
	for _, f := range []string{"packs/java/pack.json", "packs/java/describe.json", "packs/java/payload.json",
		"packs/java/THIRD_PARTY_NOTICES.md"} {
		if !fileExists(filepath.Join(e.home, filepath.FromSlash(f))) {
			t.Errorf("the installed home has no %s", f)
		}
	}
	if fileExists(filepath.Join(e.home, "packs", "java", "lib")) {
		t.Error("the platform archive carried the pack's jars")
	}
	jk := filepath.Join(e.home, "bin", "jk")
	payload := filepath.Join(e.home, "pack-payloads", "java", v)

	// First use with the site unreachable: refused, naming what to do.
	if r := e.run(fixture(t, "javaapp"), append(slices.Clone(env), "JK_RELEASES_URL=http://127.0.0.1:9"), jk, "build"); r.code == 0 ||
		!strings.Contains(r.stdout+r.stderr, "jk pack install java") || !strings.Contains(r.stdout+r.stderr, "JK_PACKS") {
		t.Errorf("first use offline: %s", r)
	}
	if fileExists(payload) {
		t.Fatal("a failed first use left the pack's directory")
	}
	// That daemon was started with the unreachable site in its environment, which a request that is
	// not a job (jk new) fetches from; the next one starts with the release's.
	if r := e.run(t.TempDir(), env, jk, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}

	// A new user's first use is jk new's: it fetches the pack and says so, as a build does
	// (JK-RDQT3: jk new had fetched it, and on macOS and Windows a JDK, in silence): on plain
	// output a jk: milestone when it starts and one when it is installed.
	if r := e.run(t.TempDir(), env, jk, "new", "-t", "java/library", "-U", "com.acme", "demo"); r.code != 0 ||
		!strings.Contains(r.stdout, "jk: * Download > java pack "+v+": ") || !strings.Contains(r.stdout, "jk: + Download > java pack "+v+" ") ||
		!fileExists(filepath.Join(payload, "lib", "jk-pack-host.jar")) {
		t.Errorf("jk new's first use did not fetch the pack, saying so: %s", r)
	}
	dir := fixture(t, "javaapp")
	// On -O jsonl, where a job's first use would be a note.
	r := e.run(dir, env, jk, "test", "-O", "jsonl")
	if r.code == protocol.ExitResolve && os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skipf("the fixture's packages are not in the local stores:\n%s", r)
	}
	if r.code != 0 {
		t.Fatalf("jk test with the installed release: %s", r)
	}
	if strings.Contains(r.stdout+r.stderr, "first use of the java pack") {
		t.Errorf("the pack jk new fetched was fetched again: %s", r)
	}
	if r := e.run(dir, env, jk, "daemon", "stop"); r.code != 0 {
		t.Fatalf("daemon stop: %s", r)
	}

	// A package manager's layout: the archive in libexec (ENTRY at its root), the executables
	// linked into a prefix, and a home with nothing installed but the pack fetched above.
	libexec := filepath.Join(t.TempDir(), "libexec")
	prefix := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(libexec, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("tar", "-xzf", filepath.Join(site, v, archive), "-C", libexec).CombinedOutput(); err != nil {
		t.Fatalf("tar: %v\n%s", err, out)
	}
	_ = os.MkdirAll(prefix, 0o755)
	for _, c := range release.Executables {
		if err := os.Symlink(filepath.Join(libexec, "bin", c), filepath.Join(prefix, c)); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"bin", "packs", "versions"} {
		if err := os.RemoveAll(filepath.Join(e.home, d)); err != nil {
			t.Fatal(err)
		}
	}
	// On CI the entry point installs nothing and runs as itself: the linked jk spawns its daemon
	// from libexec/bin, links resolved, where the release's packs are beside it.
	if r := e.run(fixture(t, "javaapp"), []string{"CI=true"}, filepath.Join(prefix, "jk"), "build", "-S"); r.code != 0 {
		t.Fatalf("jk build from the package manager's layout on CI: %s", r)
	}
	if fileExists(filepath.Join(e.home, "bin")) || fileExists(filepath.Join(e.home, "versions")) {
		t.Error("the entry point installed into the home on CI")
	}
}
