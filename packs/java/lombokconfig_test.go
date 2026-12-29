package javapack_test

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
)

// TestJavaLombokConfig: Lombok reads lombok.config beside and above each source, past the compiler,
// so an edit of one rebuilt nothing. Each file that decides a compile is in its key, wherever it
// lies: in a package, at the workspace's root, above the workspace, named by an import. One that
// is written, edited, renamed or removed compiles the member in full, and the members that see the
// changed API; a member without Lombok, and a file past config.stopBubbling, are left alone.
func TestJavaLombokConfig(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	const lombok = "[java.provided-dependencies]\nlombok = \"1.18.48\"\n\n"
	bean := func(pkg, name string) string {
		return "package " + pkg + ";\n\n@lombok.Setter\npublic class " + name + " {\n    private int x;\n}\n"
	}
	b, root := workspaceBuilder(t, []string{"app", "lib", "plain"}, map[string]string{
		"app/jk.toml":                           "[java.dependencies]\nlib.workspace = true\n",
		"app/src/main/java/app/Main.java":       "package app;\n\npublic class Main {\n    static void set() {\n        new lib.Bean().setX(1);\n    }\n}\n",
		"lib/jk.toml":                           lombok + junitDeps,
		"lib/src/main/java/lib/Bean.java":       bean("lib", "Bean"),
		"lib/src/main/java/other/Other.java":    "package other;\n\npublic class Other {}\n",
		"lib/src/fixtures/java/fix/Fix.java":    bean("fix", "Fix"),
		"lib/src/test/java/lib/TestedBean.java": bean("lib", "TestedBean"),
		"plain/jk.toml":                         "",
		"plain/src/main/java/plain/Plain.java":  "package plain;\n\npublic class Plain {}\n",
	}, func(c *pack.Config) { c.OutputRoot = out })
	at := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	put := func(rel, text string) func() { return func() { write(t, at(rel), text) } }
	remove := func(rel string) func() {
		return func() {
			if err := os.Remove(at(rel)); err != nil {
				t.Fatal(err)
			}
		}
	}
	archive := func(rel, entry, text string) func() {
		return func() {
			var buf bytes.Buffer
			z := zip.NewWriter(&buf)
			w, err := z.Create(entry)
			if err == nil {
				_, err = io.WriteString(w, text)
			}
			if err == nil {
				err = z.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			write(t, at(rel), buf.String())
		}
	}
	const chain, plain = "lombok.accessors.chain = true\n", "lombok.accessors.chain = false\n"
	const full = "compiled 2 of 2 files (full: a file its annotation processors read changed)"
	all := map[string]string{"lib:java:compile": "ran", "lib:java:compile-fixtures": "ran", "lib:java:compile-test": "ran", "compile": "ran", "plain:java:compile": "cached"}
	none := map[string]string{"lib:java:compile": "cached", "lib:java:compile-fixtures": "cached", "lib:java:compile-test": "cached", "compile": "cached"}
	for _, step := range []struct {
		name    string
		do      func()
		chained bool              // whether lib.Bean's setter answers the bean
		did     map[string]string // what is asked of the actions beyond that
		label   string            // of lib's main compile
	}{
		{name: "with none", do: func() {}},
		{name: "written at the workspace's root", do: put("lombok.config", chain), chained: true, did: all, label: full},
		{name: "another source edited", do: put("lib/src/main/java/other/Other.java", "package other;\n\npublic class Other {\n    int y;\n}\n"), chained: true, label: "compiled 1 of 2 files (incremental)"},
		{name: "edited", do: put("lombok.config", "# as it was\n"+plain), did: all, label: full},
		{name: "written in the member", do: put("lib/lombok.config", chain), chained: true},
		{name: "renamed", do: func() {
			if err := os.Rename(at("lib/lombok.config"), at("lib/lombok.config.off")); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "written in a package", do: put("lib/src/main/java/lib/lombok.config", chain), chained: true},
		{name: "removed from it", do: remove("lib/src/main/java/lib/lombok.config")},
		{name: "written above the workspace", do: func() { remove("lombok.config")(); put("../lombok.config", chain)() }, chained: true},
		{name: "stopped below it", do: put("lombok.config", "config.stopBubbling = true\n")},
		{name: "edited past the stop", do: put("../lombok.config", chain+"# and more\n"), did: none},
		{name: "an import of a file not there", do: put("lombok.config", "import ../shared/common.config\nconfig.stopBubbling = true\n")},
		{name: "the import written", do: put("../shared/common.config", chain), chained: true},
		{name: "the import edited", do: put("../shared/common.config", plain)},
		{name: "an import from an archive", do: func() {
			archive("../shared/common.jar", "in/a.config", chain)()
			put("lombok.config", "import ../shared/common.jar!in/a.config\nconfig.stopBubbling = true\n")()
		}, chained: true},
		{name: "the archive edited", do: archive("../shared/common.jar", "in/a.config", plain)},
	} {
		step.do()
		did, _ := b.build()
		passed(t, b, step.name, did)
		expect(t, step.name, did, step.did)
		if got := strings.Contains(classIn(t, out, "lib-0.1.0-SNAPSHOT.jar", "lib/Bean.class"), "(I)Llib/Bean;"); got != step.chained {
			t.Errorf("%s: the setter answers the bean: %t, want %t", step.name, got, step.chained)
		}
		if l := b.labels()["lib:java:compile"]; step.label != "" && (len(l) == 0 || l[len(l)-1] != step.label) {
			t.Errorf("%s: %q, want %q", step.name, l, step.label)
		}
	}
}

// classIn is the class file name in the jar named jar under out.
func classIn(t *testing.T, out, jar, name string) string {
	t.Helper()
	z := openJar(t, out, jar)
	defer z.Close()
	f, err := z.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	text, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
