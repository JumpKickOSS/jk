package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A step over the compiled classes through jkd ([java.transform.<name>], docs/user/java/plugins.md),
// as HikariCP and Joda-Time have one: a class of the module itself writes another class beside the
// compiled ones, a second step reads what the first left, and one more changes the test classes. The
// tests, the jar and a member that compiles against the written class see the last step's output. A
// no-op build replays the steps, a body edit of what they write leaves the dependent's compile, and a
// tool that fails is said with the step, its output and the line that threw.
func TestJavaTransform(t *testing.T) {
	e := pluginEnv(t, "transformer", nil)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), `name = "shop"
version = "1.0.0"

[java]
group = "com.example"
version = 25

[workspace]
members = ["lib", "app"]
`)
	manifest := `name = "lib"

[java.transform.write]
main = "shop.build.Writer"
args = ["${classes}", "words/word.txt"]
inputs = ["words/*.txt"]

[java.transform.list]
main = "shop.build.Lister"
args = ["${classes}", "made.txt"]

[java.transform.mark-tests]
main = "shop.build.Lister"
classes = "test"
args = ["${classes}", "tests.txt"]

[java.test-dependencies]
junit-jupiter = "6.1.3"
`
	writeAll(t, filepath.Join(dir, "lib/jk.toml"), manifest)
	word := filepath.Join(dir, "lib/words/word.txt")
	writeAll(t, word, "one")
	writer := filepath.Join(dir, "lib/src/main/java/shop/build/Writer.java")
	source := `package shop.build;

import java.lang.classfile.ClassFile;
import java.lang.constant.ClassDesc;
import java.lang.constant.ConstantDescs;
import java.lang.constant.MethodTypeDesc;
import java.nio.file.Files;
import java.nio.file.Path;

/** Writes shop.Made, whose word() is what the file says. */
public final class Writer {
    public static void main(String[] args) throws Exception {
        String word = Files.readString(Path.of(args[1]));
        byte[] made = ClassFile.of().build(ClassDesc.of("shop.Made"), c -> c.withFlags(ClassFile.ACC_PUBLIC)
                .withMethodBody("word", MethodTypeDesc.of(ConstantDescs.CD_String),
                        ClassFile.ACC_PUBLIC | ClassFile.ACC_STATIC, b -> b.loadConstant(word).areturn()));
        Files.write(Path.of(args[0], "shop", "Made.class"), made);
    }
}
`
	writeAll(t, writer, source)
	writeAll(t, filepath.Join(dir, "lib/src/main/java/shop/build/Lister.java"), `package shop.build;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.stream.Collectors;

/** Writes the names of the classes it is given into a file beside them. */
public final class Lister {
    public static void main(String[] args) throws Exception {
        Path classes = Path.of(args[0]);
        try (var files = Files.walk(classes)) {
            Files.writeString(classes.resolve(args[1]), files.filter(Files::isRegularFile)
                    .map(f -> f.getFileName().toString()).sorted().collect(Collectors.joining(" ")));
        }
    }
}
`)
	writeAll(t, filepath.Join(dir, "lib/src/test/java/shop/LibTest.java"), `package shop;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class LibTest {
    static String read(String name) throws Exception {
        try (var in = LibTest.class.getResourceAsStream(name)) {
            return new String(in.readAllBytes());
        }
    }

    @Test
    void theStepsRanInTheirOrder() throws Exception {
        assertEquals("Lister.class Made.class Writer.class", read("/made.txt"));
        assertEquals("LibTest.class", read("/tests.txt"));
    }
}
`)
	writeAll(t, filepath.Join(dir, "app/jk.toml"), `name = "app"

[java.dependencies]
lib.workspace = true

[java.test-dependencies]
junit-jupiter = "6.1.3"
`)
	writeAll(t, filepath.Join(dir, "app/src/main/java/app/App.java"), "package app;\n\npublic final class App {\n    public static String word() {\n        return shop.Made.word();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "app/src/test/java/app/AppTest.java"), `package app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class AppTest {
    @Test
    void theWrittenClassIsCompiledAgainstAndRun() {
        assertEquals(3, App.word().length());
    }
}
`)

	const (
		write   = "lib java:plugin:transform-write"
		list    = "lib java:plugin:transform-list"
		mark    = "lib java:plugin:transform-mark-tests"
		compile = "app java:compile"
	)
	// Without the tests: the dependent's compile needs the written class.
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build", "-S")
	if st := stepStatuses(t, r.stdout); r.code != 0 || st[write] != "succeeded" || st[compile] != "succeeded" {
		t.Fatalf("jk build -S of a member that needs a written class: %v\n%s", st, r)
	}
	r = e.jk(dir, "-O", "jsonl", "build")
	if r.code != 0 {
		t.Fatalf("jk build with transforms failed:\n%s", r)
	}
	if st := stepStatuses(t, r.stdout); st[list] == "" || st[mark] != "succeeded" {
		t.Errorf("the steps did not run: %v", st)
	}
	if n := passedCases(t, r.stdout); n != 2 {
		t.Errorf("jk build passed %d tests, want 2:\n%s", n, r)
	}
	jar := findFile(t, e.out(dir), "lib-1.0.0-SNAPSHOT.jar")
	zipEntry(t, jar, "shop/Made.class")
	if got := string(zipEntry(t, jar, "made.txt")); got != "Lister.class Made.class Writer.class" {
		t.Errorf("the jar's made.txt is %q", got)
	}

	r = e.jk(dir, "-O", "jsonl", "build")
	st := stepStatuses(t, r.stdout)
	for _, step := range []string{write, list, mark, compile} {
		if r.code != 0 || st[step] == "succeeded" {
			t.Errorf("a no-op build ran %s again: %s", step, r)
		}
	}
	// What it reads changes the written class's body, not what is compiled against.
	writeAll(t, word, "two")
	r = e.jk(dir, "-O", "jsonl", "test")
	st = stepStatuses(t, r.stdout)
	if r.code != 0 || st[write] != "succeeded" || st["app java:test"] != "succeeded" || st[compile] == "succeeded" {
		t.Errorf("after an edit of the step's input: %v, want the step and the dependent's tests run and its compile not\n%s", st, r)
	}
	// A longer word fails the dependent's test: it runs the class as the step last wrote it.
	writeAll(t, word, "three")
	if r = e.jk(dir, "-O", "jsonl", "test"); r.code == 0 {
		t.Errorf("the dependent's test did not see the written class change:\n%s", r)
	}

	writeAll(t, word, "one")
	writeAll(t, writer, strings.Replace(source, "        String word =", "        if (true) throw new IllegalStateException(\"no \" + \"words today\");\n        String word =", 1))
	r = e.jk(dir, "build")
	out := r.stdout + r.stderr
	for _, want := range []string{"no words today", "Writer.java:13", "write"} {
		if r.code == 0 || !strings.Contains(out, want) {
			t.Errorf("a failed step does not say %q (exit %d):\n%s", want, r.code, out)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "lib/target/classes/shop/Made.class")); err == nil {
		t.Error("the written class is in the compiler's own folder")
	}
}
