package javapack_test

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"jumpkick.build/jk/packs/java/manifest"
)

// One version for the release, the Java pack and the plugin SDK: the jk.toml of the Java tree
// (the version jk-plugin-sdk and jk-host publish as, and that a clean checkout of the tag builds
// unsuffixed), the pack host's own (PackHostMain.VERSION, its describe answer, which the release
// build holds to the release's version), the starter guard packs' pin (manifest.PackVersion), the
// newest CHANGELOG.md section (the release notes build.sh requires) and the SDK the third-party
// plugin fixture compiles against all say the same.
func TestOneVersion(t *testing.T) {
	read := func(rel, pattern string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.FromSlash(rel))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(pattern).FindSubmatch(b)
		if m == nil {
			t.Fatalf("%s: no match for %s", rel, pattern)
		}
		return string(m[1])
	}
	want := read("jvm/jk.toml", `(?m)^version = "([^"]+)"`)
	got := map[string]string{
		"PackHostMain.VERSION":               read("jvm/server/pack-host/src/main/java/cc/jumpkick/pack/PackHostMain.java", `static final String VERSION = "([^"]+)"`),
		"manifest.PackVersion":               manifest.PackVersion,
		"CHANGELOG.md's newest section":      read("../../CHANGELOG.md", `(?m)^## ([0-9][^\s]*)$`),
		"the plugin fixture's jk-plugin-sdk": read("../../e2e/testdata/javaplugin/hello-plugin/jk.toml", `= "cc\.jumpkick:jk-plugin-sdk:([^"]+)"`),
		"the plugin fixture's jk-host":       read("../../e2e/testdata/javaplugin/hello-plugin/jk.toml", `= "cc\.jumpkick:jk-host:([^"]+)"`),
		"the plugin fixture's manifest sdk":  read("../../e2e/testdata/javaplugin/hello-plugin/src/main/resources/jk-plugin.toml", `(?m)^sdk\s*=\s*"([^"]+)"`),
		"the third-party test's SDK":         read("../../e2e/thirdparty_test.go", `const sdkVersion = "([^"]+)"`),
	}
	for what, v := range got {
		if v != want {
			t.Errorf("%s is %s; packs/java/jvm/jk.toml says %s: one version for the binary, the pack and the SDK", what, v, want)
		}
	}
}

// The starter guard packs' record of releases (packs/java/guards/released.txt), which the pack host
// reads to answer a pin of a starter pack at an earlier release with its own jar only when that
// release shipped the same files (GuardPins.shippedFor). It cannot be forgotten at a version bump:
// the current version's lines must be the packs as they are, so the version commit fails here,
// naming the lines to add (JK_STARTER_PACKS_RECORD=1 appends them), and the previous version's
// lines were held to its packs while it was current. Every release tag the checkout has is held to
// the packs at that tag, which also catches a line edited after its release; a checkout without
// tags (a shallow CI clone) checks the current version alone, and says so.
func TestStarterPacksRecorded(t *testing.T) {
	recorded := readReleased(t)
	now, err := packDigests(os.DirFS("guards"))
	if err != nil {
		t.Fatal(err)
	}
	if len(now) == 0 {
		t.Fatal("packs/java/guards holds no starter pack")
	}
	v := manifest.PackVersion
	var missing []string
	for _, pack := range sortedKeys(now) {
		key := v + " " + pack
		got, ok := recorded[key]
		switch {
		case !ok:
			missing = append(missing, key+" "+now[pack])
		case got != now[pack]:
			t.Errorf("guards/released.txt records %s's %s pack as %s, but its files are %s now: a released version's rules never change "+
				"(bump the version first); before %s is released, set its line to %s %s", v, pack, got, now[pack], v, key, now[pack])
		}
	}
	for key := range recorded {
		if ver, pack, _ := strings.Cut(key, " "); ver == v && now[pack] == "" {
			t.Errorf("guards/released.txt records a %s pack at %s, which packs/java/guards does not have", pack, v)
		}
	}
	if len(missing) > 0 {
		if os.Getenv("JK_STARTER_PACKS_RECORD") == "1" {
			f, err := os.OpenFile(filepath.FromSlash("guards/released.txt"), os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err := f.WriteString(strings.Join(missing, "\n") + "\n"); err != nil {
				t.Fatal(err)
			}
			t.Logf("appended to guards/released.txt:\n%s", strings.Join(missing, "\n"))
		} else {
			t.Errorf("guards/released.txt has no line for the starter packs at %s, this tree's version: a project pinned at %s "+
				"would lose its guard pins at the next version. Add (or run with JK_STARTER_PACKS_RECORD=1):\n%s",
				v, v, strings.Join(missing, "\n"))
		}
	}

	tags, err := exec.Command("git", "tag", "-l", "v[0-9]*").Output()
	if err != nil {
		t.Logf("no git tags read (%v): only %s's lines checked", err, v)
		return
	}
	checked := 0
	for _, tag := range strings.Fields(string(tags)) {
		if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(tag) {
			continue
		}
		ver := strings.TrimPrefix(tag, "v")
		archive, err := exec.Command("git", "archive", "--format=tar", tag, "--", "guards").Output()
		if err != nil {
			continue // the tag has no packs/java/guards (or git cannot read it)
		}
		then, err := tarPackDigests(archive)
		if err != nil {
			t.Fatalf("%s: %v", tag, err)
		}
		checked++
		for _, pack := range sortedKeys(then) {
			key := ver + " " + pack
			if got, ok := recorded[key]; !ok {
				t.Errorf("guards/released.txt has no line for %s's %s pack, which that release shipped: add %s %s", tag, pack, key, then[pack])
			} else if got != then[pack] {
				t.Errorf("guards/released.txt records %s's %s pack as %s, but %s shipped %s", ver, pack, got, tag, then[pack])
			}
		}
	}
	if checked == 0 {
		t.Logf("no release tag with packs/java/guards in this checkout: only %s's lines checked", v)
	}
}

// readReleased reads guards/released.txt: "<version> <pack>" to the files digest.
func readReleased(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.FromSlash("guards/released.txt"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 || len(f[2]) != 64 {
			t.Fatalf("guards/released.txt: not `<version> <pack> <sha256>`: %q", line)
		}
		key := f[0] + " " + f[1]
		if _, dup := out[key]; dup {
			t.Fatalf("guards/released.txt: %s twice", key)
		}
		out[key] = f[2]
	}
	return out
}

// packDigests is the digest of each starter pack (a directory holding jk-guards.toml) in fsys, as
// GuardPins.filesDigest computes it: SHA-256 over each file's slash path relative to the pack's
// directory, a NUL, its bytes and a NUL, in path order.
func packDigests(fsys fs.FS) (map[string]string, error) {
	files := map[string]map[string][]byte{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		pack, rel, ok := strings.Cut(p, "/")
		if !ok {
			return nil // a file beside the packs (released.txt)
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if files[pack] == nil {
			files[pack] = map[string][]byte{}
		}
		files[pack][rel] = b
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for pack, fm := range files {
		if _, ok := fm["jk-guards.toml"]; !ok {
			continue
		}
		h := sha256.New()
		for _, rel := range sortedKeys(fm) {
			h.Write([]byte(rel))
			h.Write([]byte{0})
			h.Write(fm[rel])
			h.Write([]byte{0})
		}
		out[pack] = hex.EncodeToString(h.Sum(nil))
	}
	return out, nil
}

// tarPackDigests is packDigests over git archive's tar of packs/java/guards.
func tarPackDigests(archive []byte) (map[string]string, error) {
	m := fstest.MapFS{}
	r := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		rel, ok := strings.CutPrefix(h.Name, "guards/")
		if !ok {
			continue
		}
		b, err := io.ReadAll(r)
		if err != nil {
			return nil, err
		}
		m[rel] = &fstest.MapFile{Data: b}
	}
	return packDigests(m)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
