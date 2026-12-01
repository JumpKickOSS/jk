package javapack_test

import (
	"path/filepath"
	"testing"
)

// TestJavaDeclaredSourceGlobs proves the pack compiles what a build's declared source includes
// and excludes take, as maven-compiler-plugin's <includes>, <excludes>, <testIncludes> and
// <testExcludes> do and as jk import writes them (JK-XZP48): guava-gwt keeps a GWT entry point
// that needs gwt-user, a test dependency, out of its compile with [java.build] exclude-src; an
// include-src leaves a tree no include names out; [java.test] exclude-src and include-src do the
// same for the tests. Each left-out file fails to compile, so a build that read one fails.
func TestJavaDeclaredSourceGlobs(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+`
[java.build]
include-src = ["com/example/"]
exclude-src = ["**/ForceCompilation*"]

[java.test]
include-src = ["**/*Test.java"]
exclude-src = ["**/Broken*"]
`)
	broken := func(pkg, class string) string {
		return "package " + pkg + ";\n\nclass " + class + " extends com.google.gwt.core.client.EntryPoint {}\n"
	}
	write(t, filepath.Join(dir, "src/main/java/com/example/ForceCompilationEntryPoint.java"), broken("com.example", "ForceCompilationEntryPoint"))
	write(t, filepath.Join(dir, "src/main/java/other/Outside.java"), broken("other", "Outside"))
	write(t, filepath.Join(dir, "src/test/java/com/example/BrokenTest.java"), broken("com.example", "BrokenTest"))
	write(t, filepath.Join(dir, "src/test/java/com/example/Helper.java"), broken("com.example", "Helper"))
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "build", did, map[string]string{"compile": "ran", "compile-test": "ran", "test": "ran", "jar": "ran"})
	for _, diag := range b.diagnostics() {
		if diag.Severity == "error" {
			t.Errorf("a left-out source was compiled: %s %v", diag.Message, diag.Location)
		}
	}
	if n := len(b.cases()); n != 2 {
		t.Errorf("%d test cases, want GreeterTest's 2: %v", n, b.cases())
	}
}
