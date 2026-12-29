package javapack_test

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/packs/java/javatest"
)

// TestJavaProcessorsIncrementalAsClean: what an incremental compile leaves is what a compile from
// nothing writes, with each of the common annotation processors, alone and beside Lombok, which
// wraps javac's file manager, and with a Lombok whose doc comments javac cannot read (doclinks). The workspace (e2e/testdata/javaprocessors) has a member a processor,
// each with the same three sources, and an overlay that adds Lombok. The members take each edit
// together; then every file of their classes and generated sources, byte for byte, is compared with
// a build of the same tree that keeps no state.
func TestJavaProcessorsIncrementalAsClean(t *testing.T) {
	f := setup(t)
	packages := append(slices.Clone(javatest.FixturePackages), javatest.ProcessorPackages...)
	slices.Sort(packages)
	f.stores = javatest.SeedLocal(t, t.TempDir(), slices.Compact(packages))
	const fixture = "../../e2e/testdata/javaprocessors"
	root := t.TempDir()
	lay := func(tree string) {
		t.Helper()
		for name, text := range filesIn(t, filepath.Join(fixture, tree)) {
			write(t, filepath.Join(root, filepath.FromSlash(name)), text)
		}
	}
	lay("members")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var members []string
	for _, e := range entries {
		if e.IsDir() {
			members = append(members, e.Name())
		}
	}
	source := func(m, name string) string {
		return filepath.Join(root, m, "src", "main", "java", m, name+".java")
	}
	each := func(do func(m string)) func() {
		return func() {
			for _, m := range members {
				do(m)
			}
		}
	}
	replaceIn := func(p, old, new string) {
		b, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			return // a source of some members only
		}
		if err != nil {
			t.Fatal(err)
		}
		write(t, p, strings.Replace(string(b), old, new, 1))
	}
	replace := func(name, old, new string) func() {
		return each(func(m string) { replaceIn(source(m, name), old, new) })
	}
	remove := func(name string) func() {
		return each(func(m string) {
			if err := os.Remove(source(m, name)); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Their processors name one source for each file they write.
	isolating := []string{"autos", "dagger", "doclinks", "hibernate", "immutables", "mapstruct", "micronaut"}
	out, clean := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "out")
	b := workspaceAt(t, f, root, members, func(c *pack.Config) { c.OutputRoot = out })
	reference := workspaceAt(t, f, root, members, func(c *pack.Config) { c.OutputRoot = clean })

	for _, step := range []struct {
		name string
		do   func()
		// incremental are the members the edit must not compile whole.
		incremental []string
		fails       bool
	}{
		{name: "without Lombok", do: func() {}},
		{name: "a body", do: replace("Plain", `"one"`, `"two"`), incremental: isolating},
		{name: "a body of an annotated type", do: replace("Main", `"one"`, `"other"`), incremental: isolating},
		{name: "Lombok added", do: func() { lay("lombok") }},
		{name: "a body beside Lombok", do: replace("Plain", `"two"`, `"three"`), incremental: isolating},
		{name: "a body of an annotated type beside Lombok", do: replace("Main", `"other"`, `"two"`), incremental: isolating},
		{name: "a field added to a bean", do: replace("Bean", "private String name;", "private String name;\n    private int size;")},
		{name: "a field added to what it is mapped to", do: replace("BeanDto", "String name;", "String name;\n    int size;")},
		{name: "the type of what a generated type has", do: each(func(m string) {
			if m == "autos" || m == "immutables" {
				replaceIn(source(m, "Main"), "String name();", "CharSequence name();")
			}
		})},
		{name: "an edit that fails", do: func() {
			replace("Main", `"two"`, `"never"`)()
			replace("Plain", `"three"`, `3`)()
		}, fails: true},
		{name: "the edit undone, and another", do: func() {
			replace("Main", `"never"`, `"two"`)()
			replace("Plain", `3`, `"four"`)()
		}},
		{name: "an annotated type renamed", do: func() {
			remove("Extra")()
			for name, text := range filesIn(t, filepath.Join(fixture, "members")) {
				if m, file, _ := strings.Cut(name, "/"); strings.HasSuffix(file, "/Extra.java") && m != "micronaut" {
					write(t, source(m, "Renamed"), strings.ReplaceAll(text, "Extra", "Renamed"))
				} else if m == "micronaut" && strings.HasSuffix(file, "/Extra.java") {
					write(t, source(m, "Extra"), strings.Replace(text, "class Extra {", "class Extra {\n    int added;\n", 1))
				}
			}
		}},
		{name: "a bean deleted", do: func() {
			for _, m := range members {
				for _, gone := range []string{"Renamed", "BeanMapper", "Wired"} {
					if err := os.Remove(source(m, gone)); err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
				}
			}
		}},
	} {
		step.do()
		did, _ := b.build()
		if step.fails {
			for _, m := range members {
				if did[m+":java:compile"] != "failed" {
					t.Fatalf("%s: %s: %v", step.name, m, did)
				}
			}
			continue
		}
		passed(t, b, step.name, did)
		labels := b.labels()
		if err := os.RemoveAll(filepath.Join(clean, ".state")); err != nil {
			t.Fatal(err)
		}
		did, _ = reference.build()
		passed(t, reference, step.name+", clean", did)
		for _, m := range members {
			id := m + ":java:compile"
			l := labels[id]
			t.Logf("%s: %s: %q; clean %q", step.name, m, l, reference.labels()[id])
			if slices.Contains(step.incremental, m) && !strings.HasSuffix(strings.Join(l, "\n"), "(incremental)") {
				t.Errorf("%s: %s: %q, want an incremental compile", step.name, m, l)
			}
			for _, tree := range []string{"classes", "processed-sources"} {
				got, want := filesIn(t, filepath.Join(out, m, tree)), filesIn(t, filepath.Join(clean, m, tree))
				for _, name := range slices.Sorted(maps.Keys(want)) {
					if text, there := got[name]; !there {
						t.Errorf("%s: %s: %s/%s is gone", step.name, m, tree, name)
					} else if text != want[name] {
						t.Errorf("%s: %s: %s/%s is not what a clean compile writes", step.name, m, tree, name)
					}
				}
				for _, name := range slices.Sorted(maps.Keys(got)) {
					if _, there := want[name]; !there {
						t.Errorf("%s: %s: %s/%s is left over", step.name, m, tree, name)
					}
				}
			}
		}
	}
}

var generatedAt = regexp.MustCompile(`date = "[^"]*"`)

// filesIn are the files below dir, by their slash-separated path from it; none when it is not there.
func filesIn(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			if os.IsNotExist(err) && p == dir {
				return nil
			}
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		// MapStruct writes the time it ran into a generated source's @Generated.
		out[filepath.ToSlash(rel)] = generatedAt.ReplaceAllString(string(b), `date = ""`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
