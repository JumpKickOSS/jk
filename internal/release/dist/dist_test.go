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
		release.ArchiveName("1.2.3", "linux", "amd64"):   {{Path: "bin/jk", Data: []byte("l"), Mode: 0o755}, {Path: release.EntryFile, Data: []byte(EntryText), Mode: 0o644}},
		release.ArchiveName("1.2.3", "windows", "arm64"): {{Path: "bin/jk.exe", Data: []byte("w"), Mode: 0o755}, {Path: release.EntryFile, Data: []byte(EntryText), Mode: 0o644}},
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
	// A platform archive without ENTRY (its jk would never install into a home) is refused.
	noEntry := t.TempDir()
	if err := release.Layout(noEntry, "1.2.3", priv, map[string][]release.Entry{
		release.ArchiveName("1.2.3", "linux", "amd64"): {{Path: "bin/jk", Data: []byte("l"), Mode: 0o755}},
	}, true, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, SiteFetcher(noEntry, nil), "1.2.3", keys, [][2]string{{"linux", "amd64"}}); err == nil || !strings.Contains(err.Error(), "no ENTRY") {
		t.Errorf("an archive without ENTRY: %v", err)
	}
	// The other files SHA256SUMS lists (a pack's archive, the plugin SDK's manifest) are no
	// platform archives: no ENTRY is asked of them.
	extra := t.TempDir()
	if err := release.Layout(extra, "1.2.3", priv, map[string][]release.Entry{
		release.ArchiveName("1.2.3", "linux", "amd64"): {{Path: "bin/jk", Data: []byte("l"), Mode: 0o755}, {Path: release.EntryFile, Data: []byte(EntryText), Mode: 0o644}},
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
	sums := Sums{}
	for _, p := range Platforms {
		sums[release.ArchiveName("1.2.3", p[0], p[1])] = strings.Repeat(p[1][:1], 64)
	}
	rb, err := Homebrew("https://example.test/releases/", "1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`version "1.2.3"`, `url "https://example.test/releases/1.2.3/jk-1.2.3-darwin-arm64.tar.gz"`,
		`url "https://example.test/releases/1.2.3/jk-1.2.3-linux-amd64.tar.gz"`, "sha256 \"" + strings.Repeat("a", 64) + "\"",
		`license "Apache-2.0"`, "libexec.install", `bin.install_symlink libexec/"bin/jk" => "` + args.JkxName + `"`, `shell_output("#{bin}/jk --version")`,
		`ENV["JK_HOME"] = "#{testpath}/.jk"`, "installs jk into ~/.jk", "brew upgrade changes only this entry point", "brew uninstall leaves ~/.jk"} {
		if !strings.Contains(rb, want) {
			t.Errorf("formula lacks %q:\n%s", want, rb)
		}
	}
	if strings.Contains(rb, "not jk self update") {
		t.Errorf("the formula still sends updates to brew:\n%s", rb)
	}
	if ruby, err := exec.LookPath("ruby"); err == nil {
		f := filepath.Join(t.TempDir(), "jk.rb")
		_ = os.WriteFile(f, []byte(rb), 0o644)
		if out, err := exec.Command(ruby, "-c", f).CombinedOutput(); err != nil {
			t.Errorf("ruby -c: %v\n%s", err, out)
		}
	}
	js, err := Scoop("https://example.test/releases", "1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Notes        string
		Version      string
		Architecture map[string]struct{ URL, Hash string }
		Bin          []json.RawMessage
		Autoupdate   struct {
			Hash struct{ URL string }
		}
	}
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	var bin0 string
	var bin1 []string
	if len(m.Bin) == 2 {
		_ = json.Unmarshal(m.Bin[0], &bin0)
		_ = json.Unmarshal(m.Bin[1], &bin1)
	}
	if m.Version != "1.2.3" || m.Architecture["64bit"].URL != "https://example.test/releases/1.2.3/jk-1.2.3-windows-amd64.zip" ||
		m.Architecture["arm64"].Hash != strings.Repeat("a", 64) ||
		bin0 != `bin\jk.exe` || len(bin1) != 3 || bin1[0] != `bin\jk.exe` || bin1[1] != args.JkxName || bin1[2] != strings.Join(args.JkxPrefix, " ") ||
		m.Autoupdate.Hash.URL != "$baseurl/SHA256SUMS" {
		t.Errorf("scoop manifest: %+v\n%s", m, js)
	}
	for _, want := range []string{`installs jk into ~\.jk`, "scoop update changes only this entry point", `scoop uninstall leaves ~\.jk`} {
		if !strings.Contains(m.Notes, want) || strings.Contains(m.Notes, "not jk self update") {
			t.Errorf("scoop notes lack %q: %s", want, m.Notes)
		}
	}
	delete(sums, release.ArchiveName("1.2.3", "windows", "arm64"))
	if _, err := Scoop("x", "1.2.3", sums); err == nil {
		t.Error("a missing archive made a manifest")
	}
}

// TestBuildIsReproducible clones this repository's HEAD twice, into two different paths, builds
// the host platform's release from each, and compares the bytes. It builds the binaries twice:
// JK_TEST_REPRODUCIBLE=1 runs it (CI's release job does).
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
		out := t.TempDir()
		arts, err := Build(context.Background(), Options{Root: src, Version: "1.2.3", Out: out, Platforms: plat})
		if err != nil {
			t.Fatal(err)
		}
		if len(arts) != 2 {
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

// With no ruby or brew here, the formula is checked as Homebrew reads it: one class deriving from
// Formula, every block closed, every string closed, each platform block holding exactly one url
// under the release site with its digest, and the methods a formula needs.
func TestHomebrewFormulaStructure(t *testing.T) {
	sums := Sums{}
	for _, p := range Platforms {
		sums[release.ArchiveName("1.2.3", p[0], p[1])] = strings.Repeat("0", 63) + p[1][:1]
	}
	rb, err := Homebrew("https://example.test/releases", "1.2.3", sums)
	if err != nil {
		t.Fatal(err)
	}
	depth, urls := 0, 0
	var stack []string
	for i, line := range strings.Split(rb, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "#") || l == "" {
			continue
		}
		if strings.Count(l, `"`)%2 != 0 {
			t.Errorf("line %d: an open string: %s", i+1, l)
		}
		switch {
		case strings.HasPrefix(l, "class "):
			if l != "class Jk < Formula" {
				t.Errorf("line %d: %s", i+1, l)
			}
			stack = append(stack, "class")
		case strings.HasSuffix(l, " do") || strings.HasPrefix(l, "def "):
			stack = append(stack, l)
		case strings.HasPrefix(l, "<<~EOS"), strings.HasSuffix(l, "<<~EOS"):
			stack = append(stack, "heredoc")
		case l == "EOS":
			if len(stack) == 0 || stack[len(stack)-1] != "heredoc" {
				t.Errorf("line %d: EOS closes nothing", i+1)
			} else {
				stack = stack[:len(stack)-1]
			}
		case l == "end":
			if len(stack) == 0 {
				t.Fatalf("line %d: end closes nothing", i+1)
			}
			stack = stack[:len(stack)-1]
		case strings.HasPrefix(l, "url "):
			urls++
			if !strings.HasPrefix(l, `url "https://example.test/releases/1.2.3/jk-1.2.3-`) {
				t.Errorf("line %d: %s", i+1, l)
			}
		}
		if len(stack) > depth {
			depth = len(stack)
		}
	}
	if len(stack) != 0 {
		t.Errorf("unclosed blocks: %v", stack)
	}
	if urls != 4 || depth != 3 {
		t.Errorf("%d urls (want 4: macOS and Linux, arm and intel), nesting %d", urls, depth)
	}
	for _, want := range []string{"def install", "def caveats", "test do", "bin.install_symlink", "jk pack install java", `ENV["JK_HOME"]`} {
		if !strings.Contains(rb, want) {
			t.Errorf("the formula has no %q", want)
		}
	}
}
