package e2e

import (
	"path/filepath"
	"testing"
)

// TestJavaTestModuleOnItsSiblingsJars: tests that declare a module run as that module on the
// module path, reading their siblings' jars, as gson's test-jpms does under Maven's verify. lib is
// a Java 8 library whose descriptor is a multi-release entry (META-INF/versions/9), as gson's:
// the module system reads it only inside the jar, so the tests must be given lib's jar, not its
// classes tree. The tests assert their own module, lib's module and that lib came from a jar, and
// that lib's unexported package is closed to them.
func TestJavaTestModuleOnItsSiblingsJars(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"duo\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"jpms\"]\n")
	writeAll(t, filepath.Join(dir, "lib/jk.toml"), "name = \"lib\"\n\n[java]\nversion = 8\n\n[java.multi-release]\n9 = { src = \"src/main/java\", include = [\"module-info.java\"] }\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/module-info.java"), "module com.example.lib {\n    exports lib;\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/lib/Api.java"), "package lib;\n\npublic final class Api {\n    public static String name() {\n        return lib.internal.Impl.NAME;\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "lib/src/main/java/lib/internal/Impl.java"), "package lib.internal;\n\npublic final class Impl {\n    public static final String NAME = \"lib\";\n}\n")
	// The member's own main code is a placeholder module, as gson's test-jpms has.
	writeAll(t, filepath.Join(dir, "jpms/jk.toml"), "name = \"jpms\"\n\n[java.test-dependencies]\nlib.workspace = true\njunit-jupiter = \"6.1.3\"\n")
	writeAll(t, filepath.Join(dir, "jpms/src/main/java/module-info.java"), "module com.example.dummy {}\n")
	writeAll(t, filepath.Join(dir, "jpms/src/test/java/module-info.java"), "open module com.example.jpms {\n    requires com.example.lib;\n    requires org.junit.jupiter.api;\n}\n")
	writeAll(t, filepath.Join(dir, "jpms/src/test/java/jpms/ModuleTest.java"), `package jpms;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class ModuleTest {
    @Test
    void ownModule() {
        assertEquals("com.example.jpms", getClass().getModule().getName());
    }

    @Test
    void libIsItsJarsModule() {
        assertEquals("com.example.lib", lib.Api.class.getModule().getName());
        String where = lib.Api.class.getProtectionDomain().getCodeSource().getLocation().getPath();
        assertTrue(where.endsWith(".jar"), where);
        assertEquals("lib", lib.Api.name());
    }

    @Test
    void libsInternalsAreClosed() {
        assertFalse(lib.Api.class.getModule().isExported("lib.internal"));
    }
}
`)
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build -S: %s", r)
	}
	r := e.jk(dir, "-O", "jsonl", "test", "-m", "jpms")
	if passed, failed, _ := jkCases(r.stdout); r.code != 0 || passed != 3 || failed != 0 {
		t.Fatalf("jk test -m jpms: %d passed, %d failed, want 3 and 0: %s", passed, failed, r)
	}
}

// jkCases counts the test-case events of a jk -O jsonl run by outcome.
func jkCases(out string) (passed, failed, skipped int) {
	for _, ev := range looseEvents(out) {
		res, ok := ev["result"].(map[string]any)
		if !ok || ev["type"] != "test-case" {
			continue
		}
		switch res["outcome"] {
		case "passed":
			passed++
		case "failed", "error":
			failed++
		case "skipped", "ignored", "aborted":
			skipped++
		}
	}
	return
}
