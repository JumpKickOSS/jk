package javapack_test

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// workspaceBuilder is a builder over a workspace of Java members, laid down as files (paths from the
// workspace's root, each member's jk.toml its own text below its name, group and Java level). The
// first member's actions are the unprefixed ones of what build answers; the others keep their id.
func workspaceBuilder(t *testing.T, members []string, files map[string]string, configure ...func(*pack.Config)) (*builder, string) {
	t.Helper()
	f := setup(t)
	root := t.TempDir()
	write(t, filepath.Join(root, "jk.toml"), "name = \"ws\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\""+strings.Join(members, `", "`)+"\"]\n")
	for name, text := range files {
		if filepath.Base(name) == "jk.toml" {
			text = "name = \"" + filepath.Dir(name) + "\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n" + text
		}
		write(t, filepath.Join(root, filepath.FromSlash(name)), text)
	}
	return workspaceAt(t, f, root, members, configure...), root
}

// workspaceAt is a builder over the members of the workspace laid down at root.
func workspaceAt(t *testing.T, f *fx, root string, members []string, configure ...func(*pack.Config)) *builder {
	t.Helper()
	var listed []protocol.WorkspaceMember
	for _, m := range members {
		listed = append(listed, protocol.WorkspaceMember{Member: m, Name: m, Dir: filepath.Join(root, m), Packs: []string{"java"}})
	}
	b := newBuilder(t, f, filepath.Join(root, members[0]), configure...)
	for i, m := range members {
		pm := pack.Member{ID: m, Dir: filepath.Join(root, m), Pack: "java", Tables: tables, Workspace: listed}
		if i == 0 {
			b.member = pm
		} else {
			b.siblings = append(b.siblings, pm)
		}
	}
	return b
}

// passed fails the test when an action of did failed, with what the build said.
func passed(t *testing.T, b *builder, when string, did map[string]string) {
	t.Helper()
	for id, what := range did {
		if what != "ran" && what != "cached" {
			for _, d := range b.diagnostics() {
				t.Logf("%s: %s: %s", when, d.Severity, d.Message)
			}
			for _, c := range b.cases() {
				t.Logf("%s: case %+v", when, c)
			}
			t.Fatalf("%s: %s %s", when, id, what)
		}
	}
}

// echoProcessor generates, for each class annotated with proc.Echo, <Name>Words, whose WORDS is what
// META-INF/words.txt of the class output holds ("none" when it is not there), and writes the file
// back with "+merged" behind.
const echoProcessor = `package proc;

import java.io.*;
import java.nio.charset.StandardCharsets;
import java.util.*;
import javax.annotation.processing.*;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.*;
import javax.tools.*;

@SupportedAnnotationTypes("proc.Echo")
public class EchoProcessor extends AbstractProcessor {
    @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latest(); }

    @Override public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment round) {
        for (Element e : round.getElementsAnnotatedWith(Echo.class)) {
            Filer filer = processingEnv.getFiler();
            String words = "none";
            try (InputStream in = filer.getResource(StandardLocation.CLASS_OUTPUT, "", "META-INF/words.txt").openInputStream()) {
                words = new String(in.readAllBytes(), StandardCharsets.UTF_8).strip();
            } catch (IOException absent) {
            }
            try {
                if (!words.equals("none")) {
                    try (Writer w = filer.createResource(StandardLocation.CLASS_OUTPUT, "", "META-INF/words.txt").openWriter()) {
                        w.write(words + "+merged");
                    }
                }
                try (Writer w = filer.createSourceFile("app." + e.getSimpleName() + "Words", e).openWriter()) {
                    w.write("package app; public class " + e.getSimpleName() + "Words { public static final String WORDS = \"" + words + "\"; }");
                }
            } catch (IOException x) {
                throw new UncheckedIOException(x);
            }
        }
        return true;
    }
}
`

// noisyProcessor generates <Name>Words for each class annotated with proc.Echo, and before it does:
// writes half a line to descriptor 1 and goes on after it is done, starts a process on its own
// standard streams, and reads its standard input to the end.
const noisyProcessor = `package proc;

import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.*;
import javax.annotation.processing.*;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.*;

@SupportedAnnotationTypes("proc.Echo")
public class EchoProcessor extends AbstractProcessor {
    @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latest(); }

    @Override public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment round) {
        for (Element e : round.getElementsAnnotatedWith(Echo.class)) {
            try {
                FileOutputStream raw = new FileOutputStream(FileDescriptor.out);
                raw.write("half a line from the processor".getBytes(StandardCharsets.UTF_8));
                String java = Path.of(System.getProperty("java.home"), "bin", "java").toString();
                new ProcessBuilder(java, "--version").inheritIO().start().waitFor();
                Thread.ofVirtual().start(() -> { // until the answer to the compile has been written
                    try {
                        for (int i = 0; i < 2000; i++) {
                            raw.write("and more ".getBytes(StandardCharsets.UTF_8));
                            Thread.sleep(1);
                        }
                    } catch (IOException | InterruptedException x) {
                    }
                });
                int in = new FileInputStream(FileDescriptor.in).read();
                try (Writer w = processingEnv.getFiler().createSourceFile("app." + e.getSimpleName() + "Words", e).openWriter()) {
                    w.write("package app; public class " + e.getSimpleName() + "Words { public static final int IN = " + in + "; }");
                }
            } catch (IOException | InterruptedException x) {
                throw new IllegalStateException(x);
            }
        }
        return true;
    }
}
`

// TestJavaAProcessorsPrintsNeverTouchTheProtocol: an annotation processor runs in the pack's own
// process. What it writes to descriptor 1, or a process it starts writes there, is that process's
// log and no part of a message to jkd, and descriptor 0 holds nothing of jkd's for it to read.
func TestJavaAProcessorsPrintsNeverTouchTheProtocol(t *testing.T) {
	b, _ := workspaceBuilder(t, []string{"app", "echo", "proc"}, map[string]string{
		"echo/jk.toml":                               "",
		"echo/src/main/java/proc/Echo.java":          "package proc;\n\npublic @interface Echo {}\n",
		"proc/jk.toml":                               "[java.javac]\nargs = [\"-proc:none\"]\n\n[java.dependencies]\necho.workspace = true\n",
		"proc/src/main/java/proc/EchoProcessor.java": noisyProcessor,
		"proc/src/main/resources/META-INF/services/javax.annotation.processing.Processor": "proc.EchoProcessor\n",
		"app/jk.toml":                     "[java.dependencies]\necho.workspace = true\n\n[java.processor-dependencies]\nproc.workspace = true\n",
		"app/src/main/java/app/Main.java": "package app;\n\n@proc.Echo\npublic class Main {\n    // Compiles only when the processor's read met the end of input.\n    static final byte ENDED = MainWords.IN == -1 ? 1 : 1000;\n}\n",
	}, func(c *pack.Config) {})
	did, _ := b.build()
	passed(t, b, "build", did)
}

// TestJavaWorkspaceProcessor: a workspace member named in [java.processor-dependencies] runs as an
// annotation processor in its dependent's main, test and fixtures compiles, and is in none of its
// jars; and a processor reads the module's own resources from the class output, as under Maven:
// what it writes over one is what ships, and an edit of the resource reaches it.
func TestJavaWorkspaceProcessor(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	b, root := workspaceBuilder(t, []string{"app", "echo", "proc"}, map[string]string{
		"echo/jk.toml":                               "",
		"echo/src/main/java/proc/Echo.java":          "package proc;\n\npublic @interface Echo {}\n",
		"proc/jk.toml":                               "[java.javac]\nargs = [\"-proc:none\"]\n\n[java.dependencies]\necho.workspace = true\n",
		"proc/src/main/java/proc/EchoProcessor.java": echoProcessor,
		"proc/src/main/resources/META-INF/services/javax.annotation.processing.Processor": "proc.EchoProcessor\n",
		"app/jk.toml": "[java.application]\nmain = \"app.Main\"\nlib-dir = \"lib\"\n\n[java.dependencies]\necho.workspace = true\n\n" +
			"[java.processor-dependencies]\nproc.workspace = true\nlombok = \"1.18.48\"\n\n" + junitDeps,
		"app/src/main/resources/META-INF/words.txt": "one\n",
		"app/src/main/java/app/Main.java":           "package app;\n\n@proc.Echo\npublic class Main {\n    public static void main(String[] a) {}\n\n    public static String words() {\n        return MainWords.WORDS;\n    }\n}\n",
		"app/src/fixtures/java/app/Fix.java":        "package app;\n\n@proc.Echo\npublic class Fix {\n    public static String words() {\n        return FixWords.WORDS;\n    }\n}\n",
		"app/src/test/java/app/MainTest.java": "package app;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\nimport org.junit.jupiter.api.Test;\n\n@proc.Echo\nclass MainTest {\n    @Test\n    void words() throws Exception {\n" +
			"        try (var in = Main.class.getResourceAsStream(\"/META-INF/words.txt\")) {\n            assertEquals(Main.words() + \"+merged\", new String(in.readAllBytes()));\n        }\n        assertEquals(System.getProperty(\"want\", \"one\"), Main.words());\n        assertEquals(\"none\", Fix.words());\n        assertEquals(\"none\", MainTestWords.WORDS);\n    }\n}\n",
	}, func(c *pack.Config) { c.OutputRoot = out })
	did, _ := b.build()
	passed(t, b, "build", did)
	if n := len(b.cases()); n != 1 {
		t.Fatalf("%d cases ran, want 1", n)
	}
	_ = filepath.WalkDir(filepath.Join(out, "app"), func(p string, e os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(e.Name(), "proc-") {
			t.Errorf("the application ships its processor: %s", p)
		}
		return nil
	})

	// The resource edited: the processor reads the new one, not what it merged last time.
	write(t, filepath.Join(root, "app/src/main/resources/META-INF/words.txt"), "two\n")
	test := filepath.Join(root, "app/src/test/java/app/MainTest.java")
	text, err := os.ReadFile(test)
	if err != nil {
		t.Fatal(err)
	}
	write(t, test, strings.Replace(string(text), `"want", "one"`, `"want", "two"`, 1))
	did, _ = b.build()
	passed(t, b, "after the edit", did)

	// Another source edited: the merged file stands, compiled in part or in full.
	write(t, filepath.Join(root, "app/src/main/java/app/Other.java"), "package app;\n\nclass Other {}\n")
	did, _ = b.build()
	passed(t, b, "with another source", did)

	// The resource deleted: nothing of it is left to read.
	if err := os.Remove(filepath.Join(root, "app/src/main/resources/META-INF/words.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, test, "package app;\n\nimport static org.junit.jupiter.api.Assertions.*;\n\nimport org.junit.jupiter.api.Test;\n\nclass MainTest {\n    @Test\n    void words() {\n        assertEquals(\"none\", Main.words());\n        assertNull(Main.class.getResource(\"/META-INF/words.txt\"));\n    }\n}\n")
	did, _ = b.build()
	passed(t, b, "with the resource gone", did)
}

// TestJavaTestProcessors: a processor in [java.test-processor-dependencies] runs on the tests and
// not on the main sources, with a main table beside it or none; the tests run the main table's too,
// but not under inherit = false. A member's processor and a repository's alike.
func TestJavaTestProcessors(t *testing.T) {
	const echo = "[java.dependencies]\necho.workspace = true\n\n"
	manifest := func(tables string) string {
		return "name = \"app\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n" + echo + tables + "\n" + junitDeps
	}
	b, root := workspaceBuilder(t, []string{"app", "echo", "proc"}, map[string]string{
		"echo/jk.toml":                               "",
		"echo/src/main/java/proc/Echo.java":          "package proc;\n\npublic @interface Echo {}\n",
		"proc/jk.toml":                               "[java.javac]\nargs = [\"-proc:none\"]\n\n" + echo,
		"proc/src/main/java/proc/EchoProcessor.java": echoProcessor,
		"proc/src/main/resources/META-INF/services/javax.annotation.processing.Processor": "proc.EchoProcessor\n",
		"app/jk.toml":                     echo + "[java.test-processor-dependencies]\nproc.workspace = true\n\n" + junitDeps,
		"app/src/main/java/app/Main.java": "package app;\n\n@proc.Echo\npublic class Main {}\n",
		"app/src/test/java/app/MainTest.java": "package app;\n\nimport static org.junit.jupiter.api.Assertions.*;\n\nimport org.junit.jupiter.api.Test;\n\n@proc.Echo\nclass MainTest {\n    @Test\n    void words() {\n" +
			"        assertEquals(\"none\", MainTestWords.WORDS);\n        assertThrows(ClassNotFoundException.class, () -> Class.forName(\"app.MainWords\"));\n    }\n}\n",
	})
	did, _ := b.build()
	passed(t, b, "the test table alone", did)
	if n := len(b.cases()); n != 1 {
		t.Fatalf("%d cases ran, want 1", n)
	}

	const lombok = "lombok = \"1.18.48\"\n"
	path := func(id string) string {
		var on []string
		for _, a := range b.plan.Actions {
			if !strings.HasSuffix(a.ID, id) {
				continue
			}
			for _, in := range a.Inputs {
				if in.Role == "processorpath" {
					on = append(on, cmp.Or(in.Action, in.Package))
				}
			}
		}
		said := strings.Join(on, " ")
		var names []string
		for _, n := range []string{"proc:", "lombok"} {
			if strings.Contains(said, n) {
				names = append(names, strings.TrimSuffix(n, ":"))
			}
		}
		return strings.Join(names, " ")
	}
	for _, c := range []struct{ name, tables, main, tests string }{
		{"a repository's, tests alone", "[java.test-processor-dependencies]\n" + lombok, "", "lombok"},
		{"both", "[java.processor-dependencies]\n" + lombok + "\n[java.test-processor-dependencies]\nproc.workspace = true\n", "lombok", "proc lombok"},
		{"both, not inherited", "[java.processor-dependencies]\n" + lombok + "\n[java.test-processor-dependencies]\ninherit = false\nproc.workspace = true\n", "lombok", "proc"},
		{"none for the tests", "[java.processor-dependencies]\n" + lombok + "\n[java.test-processor-dependencies]\ninherit = false\n", "lombok", ""},
		{"the main table alone", "[java.processor-dependencies]\nproc.workspace = true\n", "proc", "proc"},
	} {
		write(t, filepath.Join(root, "app/jk.toml"), manifest(c.tables))
		b.build()
		if main, tests := path("app:java:compile"), path("app:java:compile-test"); main != c.main || tests != c.tests {
			t.Errorf("%s: main runs %q, want %q; the tests %q, want %q", c.name, main, c.main, tests, c.tests)
		}
	}
}

// TestJavaFixturesByConvention: src/fixtures is a module's test fixtures with no key written, its
// resources beside its classes, for its own tests and those of a member that takes them; resources
// alone are fixtures too; an edit of one runs both members' tests again; fixtures = false takes
// none; a declared root that is not there is said.
func TestJavaFixturesByConvention(t *testing.T) {
	test := func(pkg, wantFixture string) string {
		return "package " + pkg + ";\n\nimport static org.junit.jupiter.api.Assertions.*;\n\nimport org.junit.jupiter.api.Test;\n\nclass UseTest {\n    @Test\n    void reads() throws Exception {\n" +
			"        try (var in = getClass().getResourceAsStream(\"/schema.txt\")) {\n            assertNotNull(in);\n            assertTrue(new String(in.readAllBytes()).startsWith(\"v\"));\n        }\n" + wantFixture + "    }\n}\n"
	}
	b, root := workspaceBuilder(t, []string{"app", "lib"}, map[string]string{
		"lib/jk.toml":                           junitDeps,
		"lib/src/main/java/lib/Lib.java":        "package lib;\n\npublic class Lib {}\n",
		"lib/src/fixtures/java/lib/Fix.java":    "package lib;\n\npublic class Fix {\n    public static final int N = 7;\n}\n",
		"lib/src/fixtures/resources/schema.txt": "v1",
		"lib/src/test/java/lib/UseTest.java":    test("lib", "        assertEquals(7, Fix.N);\n"),
		"app/jk.toml":                           "[java.dependencies]\nlib.workspace = true\n\n" + junitDeps + "lib-fixtures = { workspace = true, name = \"lib\", fixtures = true }\n",
		"app/src/main/java/app/App.java":        "package app;\n\npublic class App {}\n",
		"app/src/test/java/app/UseTest.java":    test("app", "        assertEquals(7, lib.Fix.N);\n"),
	})
	did, _ := b.build()
	passed(t, b, "build", did)
	if n := len(b.cases()); n != 2 {
		t.Fatalf("%d cases ran, want both members'", n)
	}

	write(t, filepath.Join(root, "lib/src/fixtures/resources/schema.txt"), "v2")
	did, _ = b.build()
	passed(t, b, "after the edit", did)
	if n := len(b.cases()); n != 2 {
		t.Errorf("an edited fixture resource ran %d cases again, want both members': %v", n, did)
	}

	// Resources alone.
	if err := os.RemoveAll(filepath.Join(root, "lib/src/fixtures/java")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "lib/src/test/java/lib/UseTest.java"), test("lib", ""))
	write(t, filepath.Join(root, "app/src/test/java/app/UseTest.java"), test("app", ""))
	did, _ = b.build()
	passed(t, b, "with resources alone", did)

	planned := func(when, table string) (fixtures bool, warned string) {
		t.Helper()
		write(t, filepath.Join(root, "lib/jk.toml"), "name = \"lib\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n"+junitDeps+"\n"+table)
		b.build()
		for _, a := range b.plan.Actions {
			fixtures = fixtures || strings.HasSuffix(a.ID, "lib:java:compile-fixtures")
		}
		for _, d := range b.plan.Diagnostics {
			if d.Code == "java:fixtures" {
				warned = d.Message
			}
		}
		return fixtures, warned
	}
	if got, warned := planned("fixtures = false", "[java.test]\nfixtures = false\n"); got || warned != "" {
		t.Errorf("fixtures = false: planned %v, said %q", got, warned)
	}
	if got, warned := planned("a root not there", "[java.test]\nfixtures = \"src/testFixtures/java\"\n"); got || !strings.Contains(warned, "src/testFixtures/java, which is not there") {
		t.Errorf("a declared root that is not there: planned %v, said %q", got, warned)
	}
	write(t, filepath.Join(root, "lib/src/testFixtures/resources/schema.txt"), "v3")
	if got, _ := planned("resources beside a declared root", "[java.test]\nfixtures = \"src/testFixtures/java\"\n"); !got {
		t.Errorf("resources beside a declared java root are no fixtures")
	}
}

// TestJavaDevDependencies: a package of [java.dev-dependencies] is beside the program jk run and jk
// dev start, and in nothing that ships.
func TestJavaDevDependencies(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.application]\nmain = \"com.example.Greeter\"\nlib-dir = \"lib\"\n\n[java.dev-dependencies]\nlombok = \"1.18.48\"\n")
	out := filepath.Join(t.TempDir(), "out")
	b := newBuilder(t, f, dir, func(c *pack.Config) { c.OutputRoot = out })
	b.verb = "run"
	did, _ := b.build()
	passed(t, b, "run", did)
	b.verb = "build"
	did, _ = b.build()
	passed(t, b, "build", did)
	var at []string
	_ = filepath.WalkDir(out, func(p string, e os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(e.Name(), "lombok") {
			at = append(at, filepath.ToSlash(p))
		}
		return nil
	})
	if len(at) != 1 || !strings.Contains(at[0], "/launch/lib/") {
		t.Errorf("the development dependency lies at %v, want the launch layout alone", at)
	}
}

// TestJavaGuardLeavesProcessorPackagesOut: a package only an annotation processor writes into is
// not judged by the guard's package rules, and a hand-written one still is.
func TestJavaGuardLeavesProcessorPackagesOut(t *testing.T) {
	const processor = `package proc;

import java.io.*;
import java.util.*;
import javax.annotation.processing.*;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.TypeElement;

@SupportedAnnotationTypes("*")
public class Marks extends AbstractProcessor {
    private boolean done;

    @Override public SourceVersion getSupportedSourceVersion() { return SourceVersion.latest(); }

    @Override public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment round) {
        if (done) return false;
        done = true;
        try (Writer w = processingEnv.getFiler().createSourceFile("aggregated.Mark").openWriter()) {
            w.write("package aggregated; public class Mark {}");
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return false;
    }
}
`
	b, _ := workspaceBuilder(t, []string{"app", "proc"}, map[string]string{
		"jk-guards.toml": "[guards.marked]\nkind = \"annotate\"\nrequire = \"marks.Marked\"\non = \"package\"\nscope = [\"app\"]\n" +
			"instead = \"a package-info.java\"\nwhy = \"every package says it\"\n",
		"proc/jk.toml":                       "[java.javac]\nargs = [\"-proc:none\"]\n",
		"proc/src/main/java/proc/Marks.java": processor,
		"proc/src/main/resources/META-INF/services/javax.annotation.processing.Processor": "proc.Marks\n",
		"app/jk.toml":                               "[java.processor-dependencies]\nproc.workspace = true\n",
		"app/src/main/java/marks/Marked.java":       "package marks;\n\n@java.lang.annotation.Target(java.lang.annotation.ElementType.PACKAGE)\npublic @interface Marked {}\n",
		"app/src/main/java/marks/package-info.java": "@Marked\npackage marks;\n",
		"app/src/main/java/app/Main.java":           "package app;\n\npublic class Main {}\n",
	})
	b.verb = "guard"
	b.build()
	if saying(b.diagnostics(), "app") == nil {
		t.Errorf("the hand-written package is not judged: %v", b.diagnostics())
	}
	if d := saying(b.diagnostics(), "aggregated"); d != nil {
		t.Errorf("the processor's package is judged: %s", d.Message)
	}
}

// TestJavaLinkedSourceRoot: a source root that is a link to a directory elsewhere is read, listed
// and keyed as the directory it names. Its tests were found by nobody and the build passed.
func TestJavaLinkedSourceRoot(t *testing.T) {
	f := setup(t)
	dir := fixture(t)
	shared := t.TempDir()
	tests := filepath.Join(dir, "src", "test", "java")
	linked := filepath.Join(shared, "java")
	if err := os.CopyFS(linked, os.DirFS(tests)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(tests); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linked, tests); err != nil {
		t.Skipf("no links here: %v", err)
	}
	b := newBuilder(t, f, dir)
	did, _ := b.build()
	passed(t, b, "build", did)
	n := len(b.cases())
	if n == 0 {
		t.Fatal("no case of the linked root ran")
	}
	write(t, filepath.Join(linked, "com", "example", "AddedTest.java"), "package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass AddedTest {\n    @Test\n    void added() {}\n}\n")
	did, _ = b.build()
	passed(t, b, "after an edit behind the link", did)
	if got := len(b.cases()); got != n+1 {
		t.Errorf("after a test was added behind the link %d cases ran, want %d", got, n+1)
	}
}

// saying is the first of ds whose message holds text, or nil.
func saying(ds []protocol.Diagnostic, text string) *protocol.Diagnostic {
	for i := range ds {
		if strings.Contains(ds[i].Message, text) {
			return &ds[i]
		}
	}
	return nil
}
