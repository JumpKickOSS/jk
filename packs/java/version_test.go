package javapack_test

import (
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
