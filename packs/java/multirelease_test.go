package javapack_test

import (
	"archive/zip"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
)

// TestJavaMultiReleaseJar proves [multi-release] is built, as jk's compile-versions built it (and
// guava's Maven build lays it out): a Java 8 module whose module descriptor is a Java 17 entry
// naming it alone (include, as guava's <includes>) and is left out of the main compile, a Java 21
// entry that replaces a class; the jar carries both under META-INF/versions/ with Multi-Release:
// true, and the suite, on a JDK 25, reads the class the jar would give it.
func TestJavaMultiReleaseJar(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), strings.Replace(fixtureToml, "version = 25\n", "version = 8\n", 1)+`
[java.multi-release]
17 = { src = "src/main/java", include = ["module-info.java"] }
21 = "src/main/java21"
`)
	write(t, filepath.Join(dir, "src/main/java/module-info.java"), "module app {\n    requires org.apache.commons.lang3;\n    exports com.example;\n}\n")
	write(t, filepath.Join(dir, "src/main/java/com/example/Where.java"), "package com.example;\n\npublic class Where {\n    public static String where() {\n        return \"base\";\n    }\n}\n")
	write(t, filepath.Join(dir, "src/main/java21/com/example/Where.java"), "package com.example;\n\npublic class Where {\n    public static String where() {\n        return \"versioned\";\n    }\n}\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/WhereTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class WhereTest {
    @Test
    void readsTheVersionedClass() {
        // The suite runs on a JDK 25: the jar would give it the Java 21 class.
        assertEquals("versioned", Where.where());
    }
}
`)
	out := filepath.Join(t.TempDir(), "out")
	b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile": "ran", "jar": "ran", "test": "ran"})
	if t.Failed() {
		t.Fatalf("diagnostics: %v", b.diagnostics())
	}
	passed := 0
	for _, c := range b.cases() {
		if c.Outcome != "passed" {
			t.Errorf("case %v: %s %s", c.Test, c.Outcome, c.Message)
		} else {
			passed++
		}
	}
	if passed < 3 {
		t.Errorf("%d cases passed, want GreeterTest's two and WhereTest's", passed)
	}
	var jar string
	_ = filepath.WalkDir(out, func(p string, e fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, "app-0.1.0-SNAPSHOT.jar") {
			jar = p
		}
		return nil
	})
	if jar == "" {
		t.Fatalf("no app-0.1.0-SNAPSHOT.jar under %s", out)
	}
	z, err := zip.OpenReader(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	have := map[string]bool{}
	manifest, descriptor := "", ""
	for _, f := range z.File {
		have[f.Name] = true
		if f.Name == "META-INF/MANIFEST.MF" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			manifest = string(b)
		}
		if f.Name == "META-INF/versions/17/module-info.class" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			r.Close()
			descriptor = string(b)
		}
	}
	for _, want := range []string{"com/example/Where.class", "META-INF/versions/17/module-info.class", "META-INF/versions/21/com/example/Where.class"} {
		if !have[want] {
			t.Errorf("the jar has no %s", want)
		}
	}
	if !strings.Contains(descriptor, "0.1.0-SNAPSHOT") {
		t.Error("the versioned module descriptor names no module version")
	}
	if have["module-info.class"] {
		t.Error("the jar has a module-info.class at its root: the main compile (Java 8) took the descriptor")
	}
	if have["META-INF/versions/17/com/example/Where.class"] {
		t.Error("the Java 17 entry compiled more than its include names")
	}
	if !strings.Contains(manifest, "Multi-Release: true") {
		t.Errorf("the manifest has no Multi-Release: true:\n%s", manifest)
	}
}

// TestJavaModuleVersion: a module's descriptor carries the member's version, as Maven's compiler
// plugin stamps it, so Module.getDescriptor().version() says it to the module's tests; a new
// version compiles the descriptor again.
func TestJavaModuleVersion(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "src/main/java/module-info.java"), "module app {\n    requires org.apache.commons.lang3;\n    exports com.example;\n}\n")
	for _, version := range []string{"0.1.0", "0.2.0"} {
		write(t, filepath.Join(dir, "jk.toml"), strings.Replace(fixtureToml, `version = "0.1.0"`, `version = "`+version+`"`, 1))
		out := filepath.Join(t.TempDir(), "out")
		b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
		did, _ := b.build()
		expect(t, "build of "+version, did, map[string]string{"compile": "ran", "jar": "ran"})
		if t.Failed() {
			t.Fatalf("diagnostics: %v", b.diagnostics())
		}
		descriptor, err := os.ReadFile(filepath.Join(out, "classes", "module-info.class"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(descriptor), version+"-SNAPSHOT") {
			t.Errorf("the descriptor of %s names no such module version", version)
		}
	}
}

// TestJavaTestsRedeclareTheModule: tests whose module-info.java declares the module of the main
// sources again, with what only they need, are that module with main's classes patched in
// (junit-pioneer, as Gradle's guide to modular tests has it). They compile, run and see main's
// packages, and a change to main's classes compiles them again.
func TestJavaTestsRedeclareTheModule(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	const module = "module app {\n    requires org.apache.commons.lang3;\n    exports com.example;\n"
	write(t, filepath.Join(dir, "src/main/java/module-info.java"), module+"}\n")
	write(t, filepath.Join(dir, "src/test/java/module-info.java"), module+"    requires org.junit.jupiter.api;\n    opens com.example to org.junit.platform.commons;\n}\n")
	main := filepath.Join(dir, "src/main/java/com/example/Where.java")
	write(t, main, "package com.example;\n\nclass Where {\n    static String where() {\n        return Where.class.getModule().getName();\n    }\n}\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/WhereTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class WhereTest {
    @Test
    void isInTheModuleOfTheTests() {
        assertEquals("app", Where.where());
        assertEquals("app", WhereTest.class.getModule().getName());
    }
}
`)
	out := filepath.Join(t.TempDir(), "out")
	b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran"})
	if t.Failed() {
		t.Fatalf("diagnostics: %v", b.diagnostics())
	}
	if n := len(b.cases()); n != 3 {
		t.Errorf("%d cases, want GreeterTest's two and WhereTest's", n)
	}
	write(t, main, "package com.example;\n\nclass Where {\n    static String there() {\n        return \"\";\n    }\n}\n")
	did, _ = b.build()
	expect(t, "build without the method the tests call", did, map[string]string{"compile": "ran", "compile-test": "failed"})
}
