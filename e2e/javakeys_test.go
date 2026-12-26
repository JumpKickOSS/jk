package e2e

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeTree writes files (by slashed name) under dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for _, name := range slices.Sorted(maps.Keys(files)) {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		write(t, p, files[name])
	}
}

// compiledIn tells whether a compile step of member ran in a -O jsonl run.
func compiledIn(t *testing.T, stdout, member string) bool {
	t.Helper()
	for step, status := range stepStatuses(t, stdout) {
		if m, name, _ := strings.Cut(step, " "); m == member && strings.Contains(name, "compile") && status == "succeeded" {
			return true
		}
	}
	return false
}

// TestJavaCompileKeyFollowsWhatItReads: one row per thing app's compile takes from its siblings.
// An edit to what it reads compiles app again, with the new answer in its classes; an edit beside it
// is a hit.
func TestJavaCompileKeyFollowsWhatItReads(t *testing.T) {
	e := langEnv(t)
	root := func(lang, members string) string {
		return "name = \"ws\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n" + lang +
			"\n[workspace]\nmembers = [" + members + "]\n"
	}
	member := func(name string, deps ...string) string {
		s := "name = \"" + name + "\"\n\n[java.dependencies]\n"
		for _, d := range deps {
			s += d + ".workspace = true\n"
		}
		return s
	}
	processor := map[string]string{
		"jk.toml":                              root("", `"text", "gen", "plain", "app"`),
		"text/jk.toml":                         member("text"),
		"gen/jk.toml":                          member("gen", "text"),
		"plain/jk.toml":                        member("plain"),
		"app/jk.toml":                          member("app", "gen", "plain"),
		"text/src/main/java/text/Text.java":    "package text;\n\npublic class Text {\n    public static String value() {\n        return \"answer-1\";\n    }\n}\n",
		"plain/src/main/java/plain/Plain.java": "package plain;\n\npublic class Plain {\n    public static String value() {\n        return \"plain-1\";\n    }\n}\n",
		"app/src/main/java/app/Main.java":      "package app;\n\npublic class Main {\n    public static String all() {\n        return generated.Stamp.VALUE + plain.Plain.value();\n    }\n}\n",
		"gen/src/main/resources/META-INF/services/javax.annotation.processing.Processor": "gen.Gen\n",
		"gen/src/main/java/gen/Gen.java": `package gen;

import java.io.IOException;
import java.io.UncheckedIOException;
import java.io.Writer;
import java.util.Set;
import javax.annotation.processing.AbstractProcessor;
import javax.annotation.processing.RoundEnvironment;
import javax.annotation.processing.SupportedAnnotationTypes;
import javax.lang.model.SourceVersion;
import javax.lang.model.element.TypeElement;

@SupportedAnnotationTypes("*")
public class Gen extends AbstractProcessor {
    private boolean done;

    @Override
    public SourceVersion getSupportedSourceVersion() {
        return SourceVersion.latestSupported();
    }

    @Override
    public boolean process(Set<? extends TypeElement> annotations, RoundEnvironment env) {
        if (done) return false;
        done = true;
        try (Writer w = processingEnv.getFiler().createSourceFile("generated.Stamp").openWriter()) {
            w.write("package generated;\n\npublic final class Stamp {\n    public static final String VALUE = \"" + text.Text.value() + "\";\n}\n");
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        }
        return false;
    }
}
`,
	}
	kotlin := map[string]string{
		"jk.toml":                           root("kotlin = \"2.4.21\"\n", `"lib", "app"`),
		"lib/jk.toml":                       member("lib"),
		"app/jk.toml":                       member("app", "lib"),
		"lib/src/main/kotlin/lib/Inline.kt": "package lib\n\ninline fun answer(f: (String) -> String): String = f(\"answer-1\")\n",
		"lib/src/main/kotlin/lib/Plain.kt":  "package lib\n\nfun plain(): String = \"plain-1\"\n",
		"app/src/main/kotlin/app/Main.kt":   "package app\n\nimport lib.answer\nimport lib.plain\n\nfun all(): String = answer { it + plain() }\n",
	}
	order := map[string]string{
		"jk.toml":                         root("", `"one", "two", "app"`),
		"one/jk.toml":                     member("one"),
		"two/jk.toml":                     member("two"),
		"app/jk.toml":                     member("app", "one", "two"),
		"one/src/main/java/x/Dup.java":    "package x;\n\npublic class Dup {\n    public static final String VALUE = \"answer-1\";\n}\n",
		"two/src/main/java/x/Dup.java":    "package x;\n\npublic class Dup {\n    public static final String VALUE = \"answer-2\";\n}\n",
		"app/src/main/java/app/Main.java": "package app;\n\npublic class Main {\n    public static String all() {\n        return x.Dup.VALUE;\n    }\n}\n",
	}
	for _, c := range []struct {
		name     string
		files    map[string]string
		file     string
		from, to string
		runs     bool
		class    string // of app's classes, which holds answer-1 before and answer-2 after an edit that runs it
	}{
		{"the body of a helper a sibling's processor calls", processor, "text/src/main/java/text/Text.java", "answer-1", "answer-2", true, "generated/Stamp.class"},
		{"the body of a sibling no processor reaches", processor, "plain/src/main/java/plain/Plain.java", "plain-1", "plain-2", false, "generated/Stamp.class"},
		{"the body of a sibling's inline function", kotlin, "lib/src/main/kotlin/lib/Inline.kt", "answer-1", "answer-2", true, "app/MainKt.class"},
		{"the body of a sibling's Kotlin function", kotlin, "lib/src/main/kotlin/lib/Plain.kt", "plain-1", "plain-2", false, "app/MainKt.class"},
		{"the order of two dependencies", order, "app/jk.toml", "one.workspace = true\ntwo.workspace = true", "two.workspace = true\none.workspace = true", true, "app/Main.class"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			dir := t.TempDir()
			writeTree(t, dir, c.files)
			if r := firstJavaBuild(t, e, dir, "-O", "jsonl", "build"); r.code != 0 {
				t.Fatalf("first build: %s", tail(r.stdout+r.stderr, 40))
			}
			class := filepath.Join(dir, "target", "app", "classes", filepath.FromSlash(c.class))
			holds := func(want string) {
				t.Helper()
				if b, err := os.ReadFile(class); err != nil || !strings.Contains(string(b), want) {
					t.Errorf("app's %s does not hold %s (%v)", c.class, want, err)
				}
			}
			holds("answer-1")
			src := filepath.Join(dir, filepath.FromSlash(c.file))
			b, err := os.ReadFile(src)
			if err != nil || !strings.Contains(string(b), c.from) {
				t.Fatalf("%s does not hold %q (%v)", c.file, c.from, err)
			}
			write(t, src, strings.Replace(string(b), c.from, c.to, 1))
			r := e.jk(dir, "-O", "jsonl", "build")
			if r.code != 0 {
				t.Fatalf("after the edit: %s", tail(r.stdout+r.stderr, 40))
			}
			if ran := compiledIn(t, r.stdout, "app"); ran != c.runs {
				t.Errorf("app compiled: %v, want %v: %v", ran, c.runs, stepStatuses(t, r.stdout))
			}
			if c.runs {
				holds("answer-2")
			} else {
				holds("answer-1")
			}
		})
	}
}
