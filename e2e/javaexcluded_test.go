package e2e

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A main source the manifest's exclude-src leaves out of the compile (guava-gwt's
// ForceGuavaCompilationEntryPoint, imported from the POM's compiler <excludes>) is one no build
// compiles: once the build has passed, a usages answer that finds a use there is still complete,
// and jk code find still finds the excluded class by its syntactic facts. Two shapes: a file beside
// compiled ones, and a whole package the glob leaves out (no compiled file in its directory).
func TestJavaExcludedSourceIsNoBuild(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"gwtish\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n[java.build]\nexclude-src = [\"**/ForceCompilation*\", \"**/gwtonly/**\"]\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/Lib.java"), "package com.acme;\n\npublic final class Lib {\n    public static String shout(String s) {\n        return s.toUpperCase();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/User.java"), "package com.acme;\n\nfinal class User {\n    String hi() {\n        return Lib.shout(\"hi\");\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/ForceCompilationEntryPoint.java"), "package com.acme;\n\nclass ForceCompilationEntryPoint implements com.google.gwt.core.client.EntryPoint {\n    String load() {\n        return Lib.shout(\"gwt\");\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "src/main/java/com/acme/gwtonly/GwtShim.java"), "package com.acme.gwtonly;\n\nclass GwtShim extends com.google.gwt.user.client.ui.Composite {\n    String load() {\n        return com.acme.Lib.shout(\"shim\");\n    }\n}\n")
	// Sources older than the build's report, as in a checkout (the left-out rule's racy window).
	old := time.Now().Add(-time.Minute)
	filepath.WalkDir(filepath.Join(dir, "src"), func(p string, _ fs.DirEntry, _ error) error { return os.Chtimes(p, old, old) })
	if r := firstJavaBuild(t, e, dir, "build", "-S"); r.code != 0 {
		t.Fatalf("jk build with exclude-src: %s", r)
	}
	s := summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Lib.shout(String)"), "graph-usages")
	t.Logf("usages: tier %v complete %v sites %v; note %v", s["tier"], s["complete"], s["sites"], s["note"])
	if s["complete"] != true {
		t.Errorf("the answer is not complete though every file left out is excluded by the manifest: %v", s)
	}
	if n := fmt.Sprint(s["note"]); strings.Contains(n, "ForceCompilationEntryPoint.java") && !strings.Contains(n, "no build") {
		t.Errorf("the excluded file is named as something other than one no build compiles: %s", n)
	}
	for _, name := range []string{"ForceCompilationEntryPoint", "GwtShim"} {
		r := e.jk(dir, "code", "find", name)
		if r.code != 0 || !strings.Contains(r.stdout, name+".java") {
			t.Errorf("jk code find %s does not find the excluded class: %s", name, r)
		}
	}
}

// guava-gwt's shape, which the fixture above did not have and the scoreboard's guava failed on
// (JK-GJY04): a member in the simple layout whose main root holds only the files its exclude-src
// leaves out (so its compile has no input and no report covers that root), tests from an
// extra-src root, left out of the build's selection (`jk build -m core`) so jkd's idle background
// compile builds it, and every source as fresh as the build (a clone built at once). After that
// compile the answer is exact and complete, the excluded files are named as ones no build
// compiles (never as changed since a build), and jk code find finds the excluded class.
func TestJavaExcludedRootIsNoBuild(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"gwtish\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n[workspace]\nmembers = [\"core\", \"gwt\"]\n")
	writeAll(t, filepath.Join(dir, "core/jk.toml"), "name = \"core\"\n")
	writeAll(t, filepath.Join(dir, "core/src/main/java/com/acme/Lib.java"), "package com.acme;\n\npublic final class Lib {\n    public static String shout(String s) {\n        return s.toUpperCase();\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "gwt/jk.toml"), "name = \"gwt\"\n\n[java.dependencies]\ncore.workspace = true\n\n[java.build]\nexclude-src = [\"**/ForceCompilation*\", \"**/DummyJavadocClass*\"]\n\n[java.test]\nextra-src = [\"test\"]\n")
	writeAll(t, filepath.Join(dir, "gwt/src/com/acme/ForceCompilationEntryPoint.java"), "package com.acme;\n\nclass ForceCompilationEntryPoint implements com.google.gwt.core.client.EntryPoint {\n    String load() {\n        return Lib.shout(\"gwt\");\n    }\n}\n")
	writeAll(t, filepath.Join(dir, "gwt/src/com/acme/DummyJavadocClass.java"), "package com.acme;\n\n/** Only for javadoc. */\nclass DummyJavadocClass {}\n")
	writeAll(t, filepath.Join(dir, "gwt/test/com/acme/GwtUse.java"), "package com.acme;\n\nclass GwtUse {\n    String use() {\n        return Lib.shout(\"test\");\n    }\n}\n")
	if r := firstJavaBuild(t, e, dir, "build", "-S", "-m", "core"); r.code != 0 {
		t.Fatalf("jk build -m core: %s", r)
	}
	ask := func() map[string]any {
		t.Helper()
		return summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Lib.shout(String)"), "graph-usages")
	}
	start := time.Now()
	last := ask()
	for last["complete"] != true && time.Since(start) < 3*time.Minute {
		time.Sleep(100 * time.Millisecond)
		last = ask()
	}
	note, why := fmt.Sprint(last["note"]), fmt.Sprint(last["completeness"])
	t.Logf("after %v: tier %v complete %v sites %v; note %s; completeness %s", time.Since(start).Round(time.Second), last["tier"], last["complete"], last["sites"], note, why)
	if last["complete"] != true || last["tier"] != "exact" {
		t.Errorf("the answer is not exact and complete after gwt's background compile: %v", last)
	}
	if strings.Contains(note, "changed since") || strings.Contains(why, "only syntactic facts") {
		t.Errorf("the excluded files are counted as changed or awaiting facts: note %s; completeness %s", note, why)
	}
	if !strings.Contains(why, "no build compiles") || !strings.Contains(why, "ForceCompilationEntryPoint.java") {
		t.Errorf("the completeness line does not name the excluded file as one no build compiles: %s", why)
	}
	for _, name := range []string{"ForceCompilationEntryPoint", "DummyJavadocClass"} {
		r := e.jk(dir, "code", "find", name)
		if r.code != 0 || !strings.Contains(r.stdout, name+".java") {
			t.Errorf("jk code find %s does not find the excluded class: %s", name, r)
		}
	}
}
