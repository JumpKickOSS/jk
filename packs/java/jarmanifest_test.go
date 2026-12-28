package javapack_test

import (
	"archive/zip"
	"io"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
)

// TestJavaJarManifest proves [java.manifest] lands in the member's jar, as jk's packaging wrote
// it on every jar (JK-51Z1P: commons-io's Automatic-Module-Name was lost, the jar holding only
// Manifest-Version), and that changing an attribute packages the jar again.
func TestJavaJarManifest(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+`
[java.manifest]
Automatic-Module-Name = "com.example.app"
Implementation-Title = "App"
`)
	out := filepath.Join(t.TempDir(), "out")
	b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"jar": "ran"})
	if t.Failed() {
		t.Fatalf("diagnostics: %v", b.diagnostics())
	}
	manifest := jarManifest(t, out, "app-0.1.0-SNAPSHOT.jar")
	for _, want := range []string{"Automatic-Module-Name: com.example.app", "Implementation-Title: App"} {
		if !strings.Contains(manifest, want) {
			t.Errorf("the jar's manifest has no %q:\n%s", want, manifest)
		}
	}
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+`
[java.manifest]
Automatic-Module-Name = "com.example.renamed"
`)
	did, _ = b.build()
	expect(t, "rebuild", did, map[string]string{"compile": "cached", "jar": "ran"})
	if m := jarManifest(t, out, "app-0.1.0-SNAPSHOT.jar"); !strings.Contains(m, "Automatic-Module-Name: com.example.renamed") || strings.Contains(m, "Implementation-Title") {
		t.Errorf("after the change the manifest is:\n%s", m)
	}
}

// jarManifest is META-INF/MANIFEST.MF of the jar named name under out.
func jarManifest(t *testing.T, out, name string) string {
	t.Helper()
	z := openJar(t, out, name)
	defer z.Close()
	for _, f := range z.File {
		if f.Name == "META-INF/MANIFEST.MF" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			return string(b)
		}
	}
	t.Fatalf("%s has no manifest", name)
	return ""
}

// openJar opens the jar named name under out.
func openJar(t *testing.T, out, name string) *zip.ReadCloser {
	t.Helper()
	var jar string
	_ = filepath.WalkDir(out, func(p string, e fs.DirEntry, err error) error {
		if err == nil && filepath.Base(p) == name {
			jar = p
		}
		return nil
	})
	if jar == "" {
		t.Fatalf("no %s under %s", name, out)
	}
	z, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	return z
}
