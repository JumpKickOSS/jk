package javapack_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// suiteTest is a class of one test, which passes or does not.
func suiteTest(class string, passes bool) string {
	body := ""
	if !passes {
		body = `throw new AssertionError("it ran");`
	}
	return "package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass " + class + " {\n    @Test\n    void runs() {\n        " + body + "\n    }\n}\n"
}

// TestJavaExtraSourcesAreNoSuite: tests in a folder [java.test] extra-src names run with the default
// suite, though the folder is where a suite of its own would be, and there is no such suite.
func TestJavaExtraSourcesAreNoSuite(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct{ name, layout, test, extra string }{
		{"beside src/test", "", "src/test/java", "src/unit/java"},
		{"alone", "layout = \"traditional\"\n", "", "src/unit/java"},
		{"the folder above the language's", "", "src/test/java", "src/unit"},
		{"simple layout", "layout = \"simple\"\n", "test/src", "unit/src"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := t.TempDir()
			write(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n"+c.layout+
				"\n[java.test]\nextra-src = [\""+c.extra+"\"]\n\n"+junitDeps)
			at := c.extra
			if at == "src/unit" {
				at += "/java"
			}
			write(t, filepath.Join(dir, at, "com/example/UnitTest.java"), suiteTest("UnitTest", false))
			want := []string{"UnitTest#runs()=failed"}
			if c.test != "" {
				write(t, filepath.Join(dir, c.test, "com/example/PlainTest.java"), suiteTest("PlainTest", true))
				want = append([]string{"PlainTest#runs()=passed"}, want...)
			}
			b := newBuilder(t, f, dir)
			b.verb = "test"
			for _, sel := range []*protocol.TestSelection{nil, {Suites: []string{"test"}}, {AllSuites: true}} {
				b.request = &protocol.BuildRequest{Tests: sel}
				did, _ := b.build()
				if got := ran(b); !slices.Equal(got, want) {
					t.Errorf("%+v: ran %v, want %v (%v)", sel, got, want, b.diagnostics())
				}
				expect(t, "test", did, map[string]string{"test": "failed"})
			}
			b.request = &protocol.BuildRequest{Tests: &protocol.TestSelection{Suites: []string{"unit"}}}
			b.build()
			if !slices.Equal(b.plan.UnknownSuites, []string{"unit"}) {
				t.Errorf("unknown suites %v, want unit", b.plan.UnknownSuites)
			}
		})
	}
}

// TestJavaSuiteNamesHoldCapitals: src/integrationTest/java, as Gradle's builds name it, is a suite: a
// plain run says it was left out, and it runs by its name, with -A, and under settings of its own.
func TestJavaSuiteNamesHoldCapitals(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "jk.toml"), "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+junitDeps+
		"\n[test.suites.smokeTest]\nenv = { SMOKE = \"yes\" }\n")
	write(t, filepath.Join(dir, "src/test/java/com/example/PlainTest.java"), suiteTest("PlainTest", true))
	write(t, filepath.Join(dir, "src/integrationTest/java/com/example/DeepTest.java"), suiteTest("DeepTest", true))
	write(t, filepath.Join(dir, "src/smokeTest/java/com/example/SmokeTest.java"), strings.Replace(suiteTest("SmokeTest", true),
		"void runs() {\n", "void runs() {\n        org.junit.jupiter.api.Assertions.assertEquals(\"yes\", System.getenv(\"SMOKE\"));\n", 1))
	b := newBuilder(t, f, dir)
	b.verb = "test"
	run := func(sel *protocol.TestSelection, want ...string) {
		t.Helper()
		b.request = &protocol.BuildRequest{Tests: sel}
		b.build()
		if got := ran(b); !slices.Equal(got, want) {
			t.Errorf("%+v: ran %v, want %v (%v)", sel, got, want, b.diagnostics())
		}
	}
	run(nil, "PlainTest#runs()=passed")
	for _, suite := range []string{"integrationTest", "smokeTest"} {
		if diagnosticWith(b.diagnostics(), "core:suite-left", "suite "+suite+" was not run") == nil {
			t.Errorf("nothing says %s was left out: %v", suite, b.diagnostics())
		}
	}
	run(&protocol.TestSelection{Suites: []string{"integrationTest"}}, "DeepTest#runs()=passed")
	run(&protocol.TestSelection{Suites: []string{"smokeTest"}}, "SmokeTest#runs()=passed")
	run(&protocol.TestSelection{AllSuites: true}, "DeepTest#runs()=passed", "PlainTest#runs()=passed", "SmokeTest#runs()=passed")
}

// TestJavaFoldersOfGradleThatAreNoSuites: an Android build's instrumented tests are never compiled, by
// -A neither, and that they need a device is said to who asks (info); Gradle's fixtures folder that
// the manifest does not name is a warning that says how to, and none once it is named.
func TestJavaFoldersOfGradleThatAreNoSuites(t *testing.T) {
	f := setup(t)
	dir := t.TempDir()
	manifest := "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n" + junitDeps
	write(t, filepath.Join(dir, "jk.toml"), manifest)
	write(t, filepath.Join(dir, "src/test/java/com/example/PlainTest.java"), suiteTest("PlainTest", true))
	device := strings.Replace(suiteTest("DeviceTest", true), "class DeviceTest", "class DeviceTest extends androidx.test.Absent", 1)
	write(t, filepath.Join(dir, "src/androidTest/java/com/example/DeviceTest.java"), device)
	write(t, filepath.Join(dir, "src/androidTestDebug/java/com/example/DeviceTest.java"), device)
	fixture := filepath.Join(dir, "src/testFixtures/java/com/example/Fix.java")
	write(t, fixture, "package com.example;\n\npublic class Fix extends absent.Absent {}\n")
	b := newBuilder(t, f, dir)
	b.verb = "test"
	run := func(warned ...string) {
		t.Helper()
		b.request = &protocol.BuildRequest{Tests: &protocol.TestSelection{AllSuites: true}}
		did, _ := b.build()
		passed(t, b, "test -A", did)
		if got := ran(b); !slices.Equal(got, []string{"PlainTest#runs()=passed"}) {
			t.Errorf("ran %v", got)
		}
		if said := notCompiled(b.plan.Diagnostics); !slices.Equal(said, warned) {
			t.Errorf("warned %q, want %q", said, warned)
		}
		var told []string
		for _, d := range b.plan.Diagnostics {
			if d.Code == "java:not-compiled" && d.Severity == "info" {
				told = append(told, d.Message)
			}
		}
		if want := []string{
			"app: the tests in src/androidTest need a device or an emulator, and jk does not run them",
			"app: the tests in src/androidTestDebug need a device or an emulator, and jk does not run them",
		}; !slices.Equal(told, want) {
			t.Errorf("told %q, want %q", told, want)
		}
	}
	run(`app: src/testFixtures is not compiled: name it, [java.test] fixtures = "src/testFixtures/java"`)

	write(t, fixture, "package com.example;\n\npublic class Fix {}\n")
	write(t, filepath.Join(dir, "jk.toml"), manifest+"\n[java.test]\nfixtures = \"src/testFixtures/java\"\n")
	run()
}

// TestJavaMemberFoldersWithSpaces: members whose folders hold a space build, test and are read by each
// other, and are cached.
func TestJavaMemberFoldersWithSpaces(t *testing.T) {
	f := setup(t)
	root := t.TempDir()
	manifest := func(name, more string) string {
		return "name = \"" + name + "\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n" + more
	}
	write(t, filepath.Join(root, "jk.toml"), manifest("ws", "[workspace]\nmembers = [\"tool app\", \"tool lib\"]\n"))
	write(t, filepath.Join(root, "tool lib/jk.toml"), manifest("lib", ""))
	write(t, filepath.Join(root, "tool lib/src/main/java/com/example/Lib.java"), "package com.example;\n\npublic class Lib {}\n")
	write(t, filepath.Join(root, "tool app/jk.toml"), manifest("app", "[java.dependencies]\nlib.workspace = true\n\n"+junitDeps))
	write(t, filepath.Join(root, "tool app/src/main/java/com/example/App.java"), "package com.example;\n\npublic class App {\n    Lib lib;\n}\n")
	write(t, filepath.Join(root, "tool app/src/test/java/com/example/AppTest.java"), suiteTest("AppTest", true))
	out := filepath.Join(t.TempDir(), "out")
	b := workspaceAt(t, f, root, []string{"tool app", "tool lib"}, func(c *pack.Config) { c.OutputRoot = out })
	for i, name := range []string{"app", "lib"} {
		b.member.Workspace[i].Name = name // one list, every member's
	}
	did, _ := b.build()
	passed(t, b, "build", did)
	if got := ran(b); !slices.Equal(got, []string{"AppTest#runs()=passed"}) {
		t.Errorf("ran %v (%v)", got, did)
	}
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	did, _ = b.build()
	for id, what := range did {
		if what != "cached" {
			t.Errorf("again: %s %s, want cached", id, what)
		}
	}
}
