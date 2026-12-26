package dist

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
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

	"jumpkick.build/jk/internal/cli/args"
	"jumpkick.build/jk/internal/release"
)

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		glob, rel string
		want      bool
	}{
		{"lib/*.jar", "lib/a.jar", true},
		{"lib/*.jar", "lib/sub/a.jar", false},
		{"plugins/**", "plugins/x/y/z.jar", true},
		{"plugins/**", "plugins", true}, // ** is zero or more elements
		{"agents/**", "agents/skill/SKILL.md", true},
		{"pack.json", "pack.json", true},
		{"pack.json", "x/pack.json", false},
		{"**/*.md", "a/b/c.md", true},
		{"**/*.md", "c.md", true},
	} {
		if got := match(c.glob, c.rel); got != c.want {
			t.Errorf("match(%q, %q) = %v", c.glob, c.rel, got)
		}
	}
}

func TestArchiveIsDeterministic(t *testing.T) {
	es := []release.Entry{{Path: "bin/jk", Data: []byte("jk"), Mode: 0o755}, {Path: "LICENSE", Data: []byte("l"), Mode: 0o644},
		{Path: "packs/p/lib/a.jar", Data: []byte("a"), Mode: 0o644}}
	rev := []release.Entry{es[2], es[0], es[1]}
	epoch := time.Unix(1795000001, 0) // odd seconds: zip keeps two-second times
	for _, name := range []string{"jk-1.0.0-linux-amd64.tar.gz", "jk-1.0.0-windows-amd64.zip"} {
		a, err := Archive(name, es, epoch)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Archive(name, rev, epoch)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s: the entries' order changed the bytes", name)
		}
		c, _ := Archive(name, es, epoch.Add(time.Hour))
		if bytes.Equal(a, c) {
			t.Errorf("%s: the epoch is not in the archive", name)
		}
		paths, modes := list(t, name, a)
		if strings.Join(paths, ",") != "LICENSE,bin/jk,packs/p/lib/a.jar" {
			t.Errorf("%s: entries %v", name, paths)
		}
		if modes["bin/jk"]&0o111 == 0 {
			t.Errorf("%s: bin/jk is not executable (%o)", name, modes["bin/jk"])
		}
	}
	if _, err := Archive("x.tar.gz", append(es, es[0]), epoch); err == nil {
		t.Error("an entry twice was accepted")
	}
}

func list(t *testing.T, name string, data []byte) ([]string, map[string]os.FileMode) {
	t.Helper()
	modes := map[string]os.FileMode{}
	var paths []string
	if strings.HasSuffix(name, ".zip") {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range zr.File {
			paths = append(paths, f.Name)
			modes[f.Name] = f.Mode()
		}
		return paths, modes
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" {
			t.Errorf("%s: %s has an owner", name, h.Name)
		}
		paths = append(paths, h.Name)
		modes[h.Name] = os.FileMode(h.Mode)
	}
	return paths, modes
}

func TestPackFiles(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"pack.json", "lib/a.jar", "lib/b.jar", "lib/notes.txt", "plugins/x/c.jar", "NOTICES.md", "assemble.sh"} {
		p := filepath.Join(dir, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(f), 0o644)
	}
	got, err := PackFiles(dir, PackSpec{Files: []string{"pack.json", "lib/*.jar", "plugins/**"}, Notices: "NOTICES.md"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "NOTICES.md,lib/a.jar,lib/b.jar,pack.json,plugins/x/c.jar" {
		t.Errorf("files %v", got)
	}
	if _, err := PackFiles(dir, PackSpec{Files: []string{"describe.json"}, Notices: "NOTICES.md"}); err == nil || !strings.Contains(err.Error(), "matches no file") {
		t.Errorf("a missing file: %v", err)
	}
	if _, err := PackFiles(dir, PackSpec{Files: []string{"pack.json"}, Notices: "THIRD.md"}); err == nil || !strings.Contains(err.Error(), "notices") {
		t.Errorf("missing notices: %v", err)
	}
}

func TestParsePrivateKey(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, s := range []string{b64(priv.Seed()), b64(priv) + "\n"} {
		k, err := ParsePrivateKey(s)
		if err != nil || !k.Equal(priv) {
			t.Errorf("ParsePrivateKey: %v", err)
		}
	}
	bad := append([]byte{}, priv...)
	bad[40] ^= 1
	for _, s := range []string{"", "!!", b64([]byte("short")), b64(bad)} {
		if _, err := ParsePrivateKey(s); err == nil {
			t.Errorf("ParsePrivateKey(%q) accepted", s)
		}
	}
}

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// site writes a fake release (two archives) into a directory and signs it.
func site(t *testing.T, priv ed25519.PrivateKey) (string, [][2]string) {
	t.Helper()
	dir := t.TempDir()
	plats := [][2]string{{"linux", "amd64"}, {"windows", "arm64"}}
	if err := release.Layout(dir, "1.2.3", priv, map[string][]release.Entry{
		release.ArchiveName("1.2.3", "linux", "amd64"):   {{Path: "bin/jk", Data: []byte("l"), Mode: 0o755}},
		release.ArchiveName("1.2.3", "windows", "arm64"): {{Path: "bin/jk.exe", Data: []byte("w"), Mode: 0o755}},
	}, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	// Layout signs SHA256SUMS; Sign must keep a good signature and add LATEST.
	if err := Sign(dir, "1.2.3", priv, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	return dir, plats
}

func TestSignAndVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	ctx := context.Background()
	dir, plats := site(t, priv)
	keys := release.Keys{pub}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	for _, base := range []string{dir, srv.URL} {
		c, err := Verify(ctx, SiteFetcher(base, nil), "", keys, plats)
		if err != nil || c.Version != "1.2.3" || !c.Latest || len(c.Archives) != 2 {
			t.Fatalf("%s: Verify = %+v, %v", base, c, err)
		}
	}
	if _, err := Verify(ctx, SiteFetcher(dir, nil), "", release.Keys{other}, plats); err == nil || !strings.Contains(err.Error(), "no trusted release key") {
		t.Errorf("another key: %v", err)
	}
	if _, err := Verify(ctx, SiteFetcher(dir, nil), "1.2.3", keys, [][2]string{{"darwin", "arm64"}}); err == nil || !strings.Contains(err.Error(), "darwin/arm64") {
		t.Errorf("a missing platform: %v", err)
	}
	if _, err := Verify(ctx, SiteFetcher(dir, nil), "", nil, plats); err == nil {
		t.Error("no keys verified")
	}
	// A changed archive, then a changed LATEST, are caught.
	arch := filepath.Join(dir, "1.2.3", release.ArchiveName("1.2.3", "linux", "amd64"))
	orig, _ := os.ReadFile(arch)
	_ = os.WriteFile(arch, append(orig, 'x'), 0o644)
	if _, err := Verify(ctx, SiteFetcher(dir, nil), "1.2.3", keys, plats); err == nil || !strings.Contains(err.Error(), "SHA256SUMS says") {
		t.Errorf("a tampered archive: %v", err)
	}
	_ = os.WriteFile(arch, orig, 0o644)
	latest := filepath.Join(dir, "latest", "LATEST")
	_ = os.WriteFile(latest, []byte("version 9.9.9\nissued 1\n"), 0o644)
	if _, err := Verify(ctx, SiteFetcher(dir, nil), "", keys, plats); err == nil || !strings.Contains(err.Error(), "LATEST") {
		t.Errorf("a tampered LATEST: %v", err)
	}
	// The other files SHA256SUMS lists (a pack's archive, the plugin SDK's manifest) are no
	// platform archives.
	extra := t.TempDir()
	if err := release.Layout(extra, "1.2.3", priv, map[string][]release.Entry{
		release.ArchiveName("1.2.3", "linux", "amd64"): {{Path: "bin/jk", Data: []byte("l"), Mode: 0o755}},
		"jk-pack-java-1.2.3.tar.gz":                    {{Path: "lib/host.jar", Data: []byte("j"), Mode: 0o644}},
	}, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	sdk := []byte("0000000000000000000000000000000000000000000000000000000000000000  cc/jumpkick/jk-plugin-sdk/1.2.3/jk-plugin-sdk-1.2.3.jar\n")
	_ = os.WriteFile(filepath.Join(extra, "1.2.3", "jk-repo-1.2.3.sha256"), sdk, 0o644)
	h := sha256.Sum256(sdk)
	sumsFile := filepath.Join(extra, "1.2.3", "SHA256SUMS")
	sums, _ := os.ReadFile(sumsFile)
	_ = os.WriteFile(sumsFile, append(sums, []byte(hex.EncodeToString(h[:])+"  jk-repo-1.2.3.sha256\n")...), 0o644)
	if err := Sign(extra, "1.2.3", priv, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if c, err := Verify(ctx, SiteFetcher(extra, nil), "1.2.3", keys, [][2]string{{"linux", "amd64"}}); err != nil || len(c.Archives) != 3 {
		t.Errorf("a release with a pack archive and the SDK's manifest: %+v, %v", c, err)
	}
	// Signing again with the same key keeps SHA256SUMS.sig's bytes.
	sig1, _ := os.ReadFile(filepath.Join(dir, "1.2.3", "SHA256SUMS.sig"))
	if err := Sign(dir, "1.2.3", priv, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	sig2, _ := os.ReadFile(filepath.Join(dir, "1.2.3", "SHA256SUMS.sig"))
	if !bytes.Equal(sig1, sig2) {
		t.Error("re-signing rewrote a good signature")
	}
}

func TestManifests(t *testing.T) {
	sh, ps := strings.Repeat("a", 64), strings.Repeat("b", 64)
	sums := Sums{InstallSh: sh, InstallPs1: ps}
	rb, err := Homebrew("https://example.test/releases/", "1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"url \"https://example.test/releases/1.2.3/install.sh\"\n  version \"1.2.3\"\n  sha256 \"" + sh + "\"\n",
		`license "Apache-2.0"`, `libexec.install "install.sh"`, `(bin/"jk").write <<~SH`, "      #!/bin/sh\n      # jk, as Homebrew installs it",
		`sh "#{opt_libexec}/install.sh" </dev/null`, `bin.install_symlink "jk" => "` + args.JkxName + `"`,
		"brew upgrade changes only the script", "brew uninstall leaves ~/.jk", `ENV["JK_HOME"] = home`} {
		if !strings.Contains(rb, want) {
			t.Errorf("formula lacks %q:\n%s", want, rb)
		}
	}
	if n := strings.Count(rb, "url "); n != 1 {
		t.Errorf("%d urls, want install.sh's alone", n)
	}
	// Homebrew's heredocs read a backslash and #{ }, #$ and #@ as Ruby does: the launcher has none.
	for _, bad := range []string{`\`, "#{", "#$", "#@"} {
		if strings.Contains(launcherSh, bad) {
			t.Errorf("launcher.sh holds %q, which the formula's heredoc would change", bad)
		}
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		f := filepath.Join(t.TempDir(), "jk.rb")
		_ = os.WriteFile(f, []byte(rb), 0o644)
		if out, err := exec.Command(ruby, "-c", f).CombinedOutput(); err != nil {
			t.Errorf("ruby -c: %v\n%s", err, out)
		}
	}
	js, err := Scoop("https://example.test/releases/", "1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Version, URL, Hash, Notes string
		Installer, Uninstaller    struct{ Script []string }
		PostInstall               []string `json:"post_install"`
		Autoupdate                struct {
			URL  string
			Hash struct{ URL string }
		}
	}
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != "1.2.3" || m.URL != "https://example.test/releases/1.2.3/install.ps1" || m.Hash != ps ||
		m.Autoupdate.URL != "https://example.test/releases/$version/install.ps1" || m.Autoupdate.Hash.URL != "$baseurl/SHA256SUMS" {
		t.Errorf("scoop manifest: %+v\n%s", m, js)
	}
	for what, has := range map[string]bool{
		"the installer run from the package":  strings.Contains(strings.Join(m.Installer.Script, "\n"), `& "$dir\install.ps1"`),
		"jk shimmed to the home's jk.exe":     slices.Contains(m.PostInstall, `shim "$jkhome\bin\jk.exe" $global 'jk'`),
		"jkx shimmed as jk tool run":          slices.Contains(m.PostInstall, `shim "$jkhome\bin\jk.exe" $global 'jkx' 'tool run'`),
		"both shims removed":                  strings.Contains(strings.Join(m.Uninstaller.Script, "\n"), `'jk', 'jkx' | ForEach-Object { rm_shim $_`),
		"what an uninstall leaves, in a note": strings.Contains(m.Notes, `scoop uninstall leaves ~\.jk`),
		"no HTML escapes (& stays itself)":    !strings.Contains(js, `\u0026`),
	} {
		if !has {
			t.Errorf("the scoop manifest lacks %s:\n%s", what, js)
		}
	}
	if _, err := Homebrew("x", "1.2.3", Sums{InstallPs1: ps}); err == nil {
		t.Error("no install.sh in SHA256SUMS made a formula")
	}
	if _, err := Scoop("x", "1.2.3", Sums{InstallSh: sh}); err == nil {
		t.Error("no install.ps1 in SHA256SUMS made a manifest")
	}
}

// TestBuildIsReproducible clones this repository's HEAD twice, into two different paths, builds
// the host platform's release from each, and compares the bytes. It builds the binaries twice:
// JK_TEST_REPRODUCIBLE=1 runs it.
func TestBuildIsReproducible(t *testing.T) {
	if os.Getenv("JK_TEST_REPRODUCIBLE") != "1" {
		t.Skip("JK_TEST_REPRODUCIBLE=1 runs it")
	}
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	plat := [][2]string{{runtime.GOOS, runtime.GOARCH}}
	var sums [2][]byte
	for i := range sums {
		src := filepath.Join(t.TempDir(), "src"+strings.Repeat("x", i)) // two different paths
		if out, err := exec.Command("git", "clone", "-q", "--no-hardlinks", root, src).CombinedOutput(); err != nil {
			t.Fatalf("git clone: %v\n%s", err, out)
		}
		head, err := git(src, "rev-parse", "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		for name, body := range map[string]string{"index.html": "<!doctype html>", WebStamp: `{"commit":"` + head + `"}`} {
			if err := os.WriteFile(filepath.Join(src, "web", "dist", name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := t.TempDir()
		arts, err := Build(context.Background(), Options{Root: src, Version: "1.2.3", Out: out, Platforms: plat})
		if err != nil {
			t.Fatal(err)
		}
		if len(arts) != 4 { // the archive, the two installers, SHA256SUMS
			t.Fatalf("artifacts %+v", arts)
		}
		sums[i], _ = os.ReadFile(filepath.Join(out, "1.2.3", "SHA256SUMS"))
	}
	if !bytes.Equal(sums[0], sums[1]) {
		t.Errorf("two builds differ:\n%s\n%s", sums[0], sums[1])
	}
}

func TestCheckInstallerKeys(t *testing.T) {
	root := t.TempDir()
	write := func(sh, ps string) {
		_ = os.WriteFile(filepath.Join(root, "install.sh"), []byte("#!/bin/sh\nBUILTIN_KEYS=\""+sh+"\"\nmain\n"), 0o644)
		_ = os.WriteFile(filepath.Join(root, "install.ps1"), []byte("$BuiltinKeys = '"+ps+"'  # comment\n"), 0o644)
	}
	write("AAA BBB", "AAA,BBB")
	if err := CheckInstallerKeys(root, []string{"AAA", "BBB"}); err != nil {
		t.Errorf("both name both: %v", err)
	}
	write("AAA", "AAA,BBB")
	if err := CheckInstallerKeys(root, []string{"AAA", "BBB"}); err == nil || !strings.Contains(err.Error(), "install.sh") {
		t.Errorf("install.sh lacks BBB: %v", err)
	}
	write("AAA BBB", "")
	if err := CheckInstallerKeys(root, []string{"AAA"}); err == nil || !strings.Contains(err.Error(), "install.ps1") {
		t.Errorf("install.ps1 lacks AAA: %v", err)
	}
	for _, c := range []struct {
		keys, packs []string
		want        []string
		not         []string
	}{
		{[]string{"AAA", "BBB"}, []string{"java", "sql"},
			[]string{"-X jumpkick.build/jk/internal/release.BuiltinKeys=AAA,BBB", "-X jumpkick.build/jk/internal/release.Packs=java,sql"}, nil},
		{nil, nil, []string{"-X main.version=1.0.0"}, []string{"BuiltinKeys", "release.Packs"}},
	} {
		f := LDFlags("1.0.0", c.keys, c.packs)
		for _, w := range c.want {
			if !strings.Contains(f, w) {
				t.Errorf("LDFlags(%v, %v) = %q, lacks %q", c.keys, c.packs, f, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(f, n) {
				t.Errorf("LDFlags(%v, %v) = %q, has %q", c.keys, c.packs, f, n)
			}
		}
	}
}

// A pack with a payload: the payload's files and the notices in one platform-independent archive,
// the rest (and the notices) left for the platform archives, and payload.json naming the
// archive's digest and size, which ReadPackPayload accepts.
func TestBuildPayload(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"pack.json", "describe.json", "lib/a.jar", "lib/b.jar", "plugins/x/c.jar", "guards/g/jk-guards.toml", "NOTICES.md"} {
		p := filepath.Join(dir, f)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(f), 0o644)
	}
	spec := PackSpec{Files: []string{"pack.json", "describe.json", "lib/*.jar", "plugins/**", "guards/**"}, Notices: "NOTICES.md",
		Payload: []string{"lib/*.jar", "plugins/**", "guards/**"}}
	files, err := PackFiles(dir, spec)
	if err != nil {
		t.Fatal(err)
	}
	vdir := t.TempDir()
	epoch := time.Unix(1795000000, 0)
	stub, art, desc, err := buildPayload(dir, "demo", spec, files, "1.2.3", epoch, vdir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(stub, ",") != "NOTICES.md,describe.json,pack.json" {
		t.Errorf("stub %v", stub)
	}
	if art.Name != "jk-pack-demo-1.2.3.tar.gz" {
		t.Errorf("archive %+v", art)
	}
	data, _ := os.ReadFile(filepath.Join(vdir, art.Name))
	var names []string
	gz, _ := gzip.NewReader(bytes.NewReader(data))
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
	}
	if strings.Join(names, ",") != "NOTICES.md,guards/g/jk-guards.toml,lib/a.jar,lib/b.jar,plugins/x/c.jar" {
		t.Errorf("payload entries %v", names)
	}
	_ = os.WriteFile(filepath.Join(dir, release.PayloadFile), desc, 0o644)
	p, err := release.ReadPackPayload(dir)
	if err != nil || p.SHA256 != art.SHA256 || p.Size != art.Size || p.Version != "1.2.3" {
		t.Errorf("payload.json %s: %+v %v", desc, p, err)
	}
	// The same input, the same bytes.
	_, again, _, _ := buildPayload(dir, "demo", spec, files, "1.2.3", epoch, t.TempDir())
	if again.SHA256 != art.SHA256 {
		t.Error("the payload archive is not reproducible")
	}
	spec.Payload = []string{"pack.json"}
	if _, _, _, err := buildPayload(dir, "demo", spec, files, "1.2.3", epoch, t.TempDir()); err == nil {
		t.Error("a payload took pack.json")
	}
	spec.Payload = []string{"bin/*"}
	if _, _, _, err := buildPayload(dir, "demo", spec, files, "1.2.3", epoch, t.TempDir()); err == nil {
		t.Error("a payload glob that matches nothing")
	}
}
