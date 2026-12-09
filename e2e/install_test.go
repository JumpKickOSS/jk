package e2e

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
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

// fakePack is a pack directory with a dist.toml, as a release ships one.
func fakePack(t *testing.T) string {
	t.Helper()
	return writePack(t, "fake", "files = [\"pack.json\", \"lib/*.txt\"]\nnotices = \"NOTICES.md\"\n")
}

// fakePayloadPack is a pack whose lib/ is its payload: fetched on first use, not in the archives.
func fakePayloadPack(t *testing.T) string {
	t.Helper()
	return writePack(t, "fakep", "files = [\"pack.json\", \"lib/*.txt\"]\nnotices = \"NOTICES.md\"\npayload = [\"lib/*.txt\"]\n")
}

func writePack(t *testing.T, name, distToml string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for f, body := range map[string]string{
		"dist.toml":              distToml,
		"pack.json":              `{"pack":"` + name + `"}`,
		"lib/a.txt":              "a",
		"NOTICES.md":             "# none\n",
		"build-only/not-shipped": "x",
	} {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, body)
	}
	return dir
}

// TestReleasePipeline makes a release the way CI does (jk-dist build, sign, manifests, verify),
// serves it from a local file server, and installs it with install.sh and with install.ps1
// (PowerShell 7, both the .tar.gz of this platform and the Windows .zip), then refuses a release
// whose signature does not match.
func TestReleasePipeline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS; install.ps1 runs under pwsh here")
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
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	key := base64.StdEncoding.EncodeToString(pub)
	site := t.TempDir()
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	plats := [][2]string{host}
	if host != [2]string{"windows", "amd64"} {
		plats = append(plats, [2]string{"windows", "amd64"})
	}
	ctx := context.Background()
	t0 := time.Now()
	arts, err := dist.Build(ctx, dist.Options{Root: root, Version: "2.0.0", Out: site, Platforms: plats,
		Packs: []string{fakePack(t), fakePayloadPack(t)}, AllowDirty: true, Epoch: time.Unix(1795000000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("built %d artifacts for %v in %v", len(arts), plats, time.Since(t0).Round(time.Millisecond))
	if err := dist.Sign(site, "2.0.0", priv, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if c, err := dist.Verify(ctx, dist.SiteFetcher(site, nil), "", release.Keys{pub}, plats); err != nil || c.Version != "2.0.0" {
		t.Fatalf("verify: %+v %v", c, err)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	good := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + key}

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
		if !fileExists(filepath.Join(e.home, "packs", "fake", "pack.json")) || !fileExists(filepath.Join(e.home, "bin", exeName)) {
			t.Error("the home has no bin or packs")
		}
		if st := release.State(e.home); st.Current != "2.0.0" {
			t.Errorf("state %+v", st)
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
	stamped := filepath.Join(t.TempDir(), exe("jk"))
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", dist.LDFlags("2.0.0", []string{key}), "-o", stamped, "./cmd/jk")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building a stamped jk: %v\n%s", err, out)
	}
	urlOnly := []string{"JK_RELEASES_URL=" + srv.URL}
	if r := sh.run(t.TempDir(), urlOnly, stamped, "self", "update", "--check"); r.code != 0 || !strings.Contains(r.stdout, "2.0.0 is the latest") {
		t.Errorf("a jk with the release key built in: %s", r)
	}
	if r := sh.run(t.TempDir(), urlOnly, filepath.Join(sh.home, "bin", "jk"), "self", "update", "--check"); r.code == 0 || !strings.Contains(r.stderr+r.stdout, "no release key is trusted") {
		t.Errorf("a jk with no key built in: %s", r)
	}

	var psHome *env // the home install.ps1 installed into through LATEST
	ps, psEnv := func() (string, []string) {
		if p, err := exec.LookPath("pwsh"); err == nil && p != "" {
			return pwsh(t)
		}
		return "", nil
	}()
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
		// The Windows .zip: everything but running jk.exe, which this host cannot.
		w := newEnv(t)
		if r := w.run(t.TempDir(), append(psEnv, append(good, "JK_VERSION=2.0.0", "JK_INSTALL_PLATFORM=windows/amd64")...),
			ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 {
			t.Fatalf("install.ps1 windows/amd64: %s", r)
		}
		installed(w, "jk.exe", false)
		// A second install of the same version keeps the first's file aside and the state.
		if r := w.run(t.TempDir(), append(psEnv, append(good, "JK_INSTALL_PLATFORM=windows/amd64")...),
			ps, "-NoProfile", "-NonInteractive", "-File", script); r.code != 0 {
			t.Fatalf("install.ps1 again: %s", r)
		}
		if !fileExists(filepath.Join(w.home, "bin", "jk.exe.old")) {
			t.Error("the second install did not move the first jk.exe aside")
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
	} else {
		t.Log("no pwsh: install.ps1 not run")
	}

	// A replayed LATEST, validly signed but issued before the one a home accepted, is refused by
	// both installers and by jk self update; a version asked for by name still installs.
	if err := dist.Sign(site, "2.0.0", priv, true, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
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
	if _, err := dist.Verify(ctx, dist.SiteFetcher(srv.URL, nil), "", release.Keys{pub}, plats); err == nil || !strings.Contains(err.Error(), "SHA256SUMS says") {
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
// linked from elsewhere, a home with no packs) and builds again from the fetched pack.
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
	env := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(pub),
		"JK_DAEMON_EXE=" + filepath.Join(e.home, "bin", "jkd")}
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

	// A package manager's layout: the archive in libexec, the executables linked into a prefix,
	// the home without packs; the pack fetched above serves it.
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
	if err := os.RemoveAll(filepath.Join(e.home, "packs")); err != nil {
		t.Fatal(err)
	}
	brew := []string{"JK_DAEMON_EXE=" + filepath.Join(prefix, "jkd")}
	if r := e.run(fixture(t, "javaapp"), brew, filepath.Join(prefix, "jk"), "build", "-S"); r.code != 0 {
		t.Fatalf("jk build from the package manager's layout: %s", r)
	}
}

// TestSelfUpdateCarriesAUsedPack is what a home that has used a payload pack (a 0.70.0 home that
// built Java) meets on jk self update: the new version's payload is fetched with the update, the
// one it replaces stays for rollback, and the next update removes the one neither current nor the
// rollback target. A home that never used the pack fetches nothing (TestReleasePipeline,
// rehearse.sh).
func TestSelfUpdateCarriesAUsedPack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for Linux and macOS")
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
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	site := t.TempDir()
	plats := [][2]string{{runtime.GOOS, runtime.GOARCH}}
	pack := fakePayloadPack(t)
	release1 := func(v string, issued time.Time) {
		t.Helper()
		if _, err := dist.Build(context.Background(), dist.Options{Root: root, Version: v, Out: site, Platforms: plats,
			Packs: []string{pack}, AllowDirty: true, Epoch: time.Unix(1795000000, 0)}); err != nil {
			t.Fatal(err)
		}
		if err := dist.Sign(site, v, priv, true, issued); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Now().Add(-time.Hour)
	release1("2.0.0", t0)
	srv := httptest.NewServer(http.FileServer(http.Dir(site)))
	defer srv.Close()
	good := []string{"JK_RELEASES_URL=" + srv.URL, "JK_RELEASE_KEYS=" + base64.StdEncoding.EncodeToString(pub)}
	e := newEnv(t)
	if r := e.run(t.TempDir(), good, "sh", filepath.Join(root, "install.sh")); r.code != 0 {
		t.Fatalf("install.sh: %s", r)
	}
	jk := filepath.Join(e.home, "bin", "jk")
	payload := func(v string) string { return filepath.Join(e.home, "pack-payloads", "fakep", v, "lib", "a.txt") }
	// What a person reads of a pack install and an update, piped (plain): one settled line per
	// download and the verb's own (testdata/golden/pack-update.txt).
	g := newGolden(t, e, "pack-update", "SITE="+srv.URL)
	g.jk, g.extra = jk, good
	cwd := t.TempDir()
	g.sub(cwd, "<CWD>")
	if r := g.run(cwd, []outMode{modePipe}, "pack", "install", "fakep"); r.code != 0 || !fileExists(payload("2.0.0")) {
		t.Fatalf("jk pack install fakep: %s", r)
	}

	release1("2.0.1", t0.Add(time.Minute))
	r := g.run(cwd, []outMode{modePipe}, "self", "update")
	if r.code != 0 || !strings.Contains(r.stdout, "jk: + Update > Updated jk 2.0.0 -> 2.0.1") || !strings.Contains(r.stdout, "jk: + Download > fakep pack 2.0.1 ") {
		t.Fatalf("jk self update 2.0.0 → 2.0.1: %s", r)
	}
	if !fileExists(payload("2.0.1")) || !fileExists(payload("2.0.0")) {
		t.Errorf("after the update the home should hold the 2.0.1 payload and keep 2.0.0's for rollback: %s", r)
	}
	if r := g.run(cwd, []outMode{modePlain, modeJSONL}, "pack", "list"); r.code != 0 || !strings.Contains(r.stdout, "installed 2.0.1") {
		t.Errorf("jk pack list after the update: %s", r)
	}

	release1("2.0.2", t0.Add(2*time.Minute))
	r = g.run(cwd, []outMode{modePipe}, "self", "update", "-v")
	if r.code != 0 || !fileExists(payload("2.0.2")) || !fileExists(payload("2.0.1")) || fileExists(payload("2.0.0")) ||
		!strings.Contains(r.stderr+r.stdout, "removed the pack payload") {
		t.Errorf("jk self update 2.0.1 → 2.0.2: 2.0.2 fetched, 2.0.1 kept, 2.0.0 removed: %s", r)
	}
	g.check()
}
