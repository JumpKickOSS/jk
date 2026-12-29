package javapack_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaTestsJUnitRefusesAreWarned proves a test method Jupiter will not run for how it is
// declared (it returns a value, it is private) is a warning, said once however many JVMs the suite
// is listed for, that a green run says and a replay of it says again.
func TestJavaTestsJUnitRefusesAreWarned(t *testing.T) {
	parallelRows(t)
	const pay = `package com.example;

import org.junit.jupiter.api.Test;

class PayTest {
    @Test
    void pays() {}

    @Test
    int returns() {
        return 1;
    }

    @Test
    private void hidden() {}
}
`
	for _, c := range []struct{ name, toml string }{
		{"one JVM", ""},
		{"a JVM a class", "\n[java.test]\nclasses-per-jvm = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/PayTest.java"), pay)
			b := newBuilder(t, f, dir)
			for _, step := range []string{"ran", "cached"} {
				did, _ := b.build()
				expect(t, step, did, map[string]string{"test": step})
				said := map[string]int{}
				for _, d := range b.diagnostics() {
					if d.Code != "java:tests-refused" {
						continue
					}
					if d.Severity != protocol.SeverityWarning {
						t.Errorf("%s: a refused test is %s, want a warning", step, d.Severity)
					}
					for _, m := range []string{"returns()", "hidden()"} {
						if strings.Contains(d.Message, m) && strings.Contains(d.Message, "will not be executed") {
							said[m]++
						}
					}
				}
				if len(said) != 2 || said["returns()"] != 1 || said["hidden()"] != 1 {
					t.Errorf("%s: refused tests said %v, want each once: %v", step, said, b.diagnostics())
				}
			}
		})
	}
}

// TestJavaOldTestsNotRunAreNamed holds what of JUnit 4 and JUnit 3 does not run, though Vintage is
// there: a test with a wrong declaration, and a class that is not public or not listed, is named.
// Gradle 9.7.1 and Surefire 3.5.6 run the same tests of these classes, and say nothing of the others
// (Gradle runs the static nested class). One JVM and a JVM a class say the same.
func TestJavaOldTestsNotRunAreNamed(t *testing.T) {
	parallelRows(t)
	classes := map[string]string{
		"FourTest":     `public class FourTest { @Test public void ok() {} public static class In { @Test public void t() {} } public class Bare { @Test public void t() {} } }`,
		"PkgTest":      `class PkgTest { @Test public void t() {} }`,
		"AbsTest":      `public abstract class AbsTest { @Test public void t() {} }`,
		"ThreeTest":    `public class ThreeTest extends junit.framework.TestCase { public void testOk() {} @Test public void noPrefix() {} public int testReturns() { return 1; } }`,
		"ThreePkgTest": `class ThreePkgTest extends junit.framework.TestCase { public void testOk() {} }`,
		"MixTest":      `class MixTest { @org.junit.jupiter.api.Test void jupiter() {} @Test public void four() {} }`,
		"EnclosedTest": `@org.junit.runner.RunWith(org.junit.experimental.runners.Enclosed.class) public class EnclosedTest { public static class In { @Test public void t() {} } }`,
	}
	for _, c := range []struct{ name, toml string }{
		{"one JVM", ""},
		{"a JVM a class", "\n[java.test]\nclasses-per-jvm = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setupJUnit4(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), junit4Toml+c.toml)
			for name, body := range classes {
				write(t, filepath.Join(dir, "src/test/java/com/example", name+".java"), "package com.example;\n\nimport org.junit.Test;\n\n"+body+"\n")
			}
			b := newBuilder(t, f, dir)
			did, _ := b.build()
			expect(t, "build", did, map[string]string{"test": "ran"})
			var said strings.Builder
			for _, d := range b.diagnostics() {
				if d.Severity == protocol.SeverityWarning {
					said.WriteString(d.Message + "\n")
				}
			}
			for _, want := range []string{
				"FourTest$In", "FourTest$Bare (an inner class without @Nested)", "PkgTest", "AbsTest; no class",
				"ThreeTest.noPrefix()", "ThreeTest.testReturns() (returns a value)", "ThreePkgTest", "MixTest.four()",
			} {
				if !strings.Contains(said.String(), "com.example."+want) {
					t.Errorf("no warning names %s:\n%s", want, said.String())
				}
			}
			if strings.Contains(said.String(), "EnclosedTest") {
				t.Errorf("a class that Enclosed ran is called not run:\n%s", said.String())
			}
			var ran []string
			for _, r := range b.cases() {
				ran = append(ran, strings.Join(r.Test.Container, "/")+"#"+r.Test.Case)
			}
			for _, want := range []string{"FourTest", "ThreeTest", "MixTest", "EnclosedTest$In"} {
				if !slices.ContainsFunc(ran, func(s string) bool { return strings.Contains(s, "com.example."+want) }) {
					t.Errorf("no test of %s ran: %v", want, ran)
				}
			}
		})
	}
}
