package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// A static import of an overloaded method (mockito's `import static org.mockito.Mockito.mock;`,
// eight overloads) imports every overload of that name: after a build the answer about them is
// exact and complete, its import rows bound like its calls, not matched by name (the syntactic
// tier's name match at the import stayed beside the exact facts, graded ambiguous: mockito's 832).
func TestJavaGraphStaticImportOverloads(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "jk.toml"), "name = \"si\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
	writeAll(t, filepath.Join(dir, "src/main/java/p/Util.java"), `package p;

public final class Util {
    private Util() {}
    public static <T> T mock(Class<T> c) { return null; }
    public static <T> T mock(Class<T> c, String name) { return null; }
    public static <T> T mock(T... reified) { return null; }
}
`)
	writeAll(t, filepath.Join(dir, "src/main/java/q/User.java"), `package q;

import static p.Util.mock;

public final class User {
    public Object make() { return mock(String.class); }
    public Object named() { return mock(String.class, "n"); }
}
`)
	// Indexed before the build, as mockito's tree was after `build -S` and before its tests
	// compiled: the files' syntactic facts are read first, and the build's exact facts land over them.
	if r := e.jk(dir, "-O", "jsonl", "code", "usages", "Util.mock", "--no-fresh"); r.code != 0 {
		t.Fatalf("the first question: %s", r)
	}
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	r := e.jk(dir, "-O", "jsonl", "code", "usages", "Util.mock")
	sum := summaryOf(t, r, "graph-usages")
	var rows []string
	for _, ev := range events(t, r.stdout) {
		if ev["type"] == "graph-site" {
			rows = append(rows, fmt.Sprintf("%v:%v %v %v %v", ev["file"], ev["line"], ev["rel"], ev["grade"], ev["target"]))
		}
	}
	t.Logf("tier %v complete %v; completeness %v\n%s", sum["tier"], sum["complete"], sum["completeness"], strings.Join(rows, "\n"))
	for _, row := range rows {
		if strings.Contains(row, " ambiguous ") || strings.Contains(row, " inferred ") {
			t.Errorf("a site matched by name: %s", row)
		}
	}
	if sum["complete"] != true {
		t.Errorf("not complete: %v", sum["completeness"])
	}
}
