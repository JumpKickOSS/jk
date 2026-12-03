package javapack_test

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"testing"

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

// starterPacksShipped is the digest of packs/java/guards (every file's slash path and bytes, in path
// order) as each release GuardPins.SAME_STARTER_PACKS_AS names shipped it.
var starterPacksShipped = map[string]string{
	"0.70.0": "aa3bda1be2fcc12d3f7cd9eb7c1e02cc1678ddad8f2f241d648b6a990508c297",
	"0.70.1": "aa3bda1be2fcc12d3f7cd9eb7c1e02cc1678ddad8f2f241d648b6a990508c297",
}

// The pack host answers a starter guard pack pinned at an earlier release with its own jar
// (GuardPins.SAME_STARTER_PACKS_AS): true only while the rules are that release's byte for byte, or
// a project that release pinned would get other rules under the digest its lock holds. A change to
// packs/java/guards drops the version from that list in the same commit.
func TestStarterPacksSameAsEarlier(t *testing.T) {
	src, err := os.ReadFile(filepath.FromSlash("jvm/server/pack-host/src/main/java/cc/jumpkick/pack/GuardPins.java"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`SAME_STARTER_PACKS_AS = Set\.of\(([^)]*)\)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("GuardPins.java: no SAME_STARTER_PACKS_AS")
	}
	h := sha256.New()
	err = filepath.WalkDir("guards", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		h.Write([]byte(filepath.ToSlash(p) + "\x00"))
		h.Write(b)
		h.Write([]byte{0})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	now := hex.EncodeToString(h.Sum(nil))
	for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		v := q[1]
		want, ok := starterPacksShipped[v]
		if !ok {
			t.Errorf("GuardPins.SAME_STARTER_PACKS_AS names %s, whose starter packs this test does not record", v)
			continue
		}
		if now != want {
			t.Errorf("packs/java/guards is %s, not the starter packs %s shipped (%s): drop %s from GuardPins.SAME_STARTER_PACKS_AS",
				now, v, want, v)
		}
	}
}
