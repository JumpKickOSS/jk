package e2e

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestJavaAotCache: jk build --aot-cache (jk-examples' java-cli) trains the program's startup
// cache beside its jar, laid out as the Java jk's (target/aot-cache: the thin jar, lib/, the
// cache, aot-cache.toml, run.sh). The cache survives being where jkd put it: its launcher starts
// the program with -XX:AOTMode=on, which refuses to start a JVM that cannot map the cache (a jar
// whose time moved, another JVM). A member without a program trains nothing and says so.
func TestJavaAotCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launcher checked here is run.sh")
	}
	e := javaEnv(t)
	dir := t.TempDir()
	writeAll(t, filepath.Join(dir, "jk.toml"), "name = \"cli\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[java.dependencies]\ncommons-lang3 = \"3.21.0\"\n\n[java.application]\nmain = \"demo.Main\"\n")
	writeAll(t, filepath.Join(dir, "src/main/java/demo/Main.java"), "package demo;\n\npublic final class Main {\n    public static void main(String[] args) {\n        System.out.println(org.apache.commons.lang3.StringUtils.capitalize(\"cached\"));\n    }\n}\n")
	r := firstJavaBuild(t, e, dir, "build", "-S", "--aot-cache")
	if r.code != 0 {
		t.Fatalf("jk build --aot-cache: %s", r)
	}
	out := filepath.Join(dir, "target", "aot-cache")
	for _, f := range []string{"app.aot", "aot-cache.toml", "run.sh", "cli-0.1.0-SNAPSHOT.jar", "lib/commons-lang3-3.21.0.jar"} {
		if _, err := os.Stat(filepath.Join(out, f)); err != nil {
			t.Fatalf("target/aot-cache/%s: %v\n%s", f, err, r)
		}
	}
	run := e.run(dir, []string{"JK_JAVA_OPTS=-XX:AOTMode=on -Xlog:aot"}, filepath.Join(out, "run.sh"))
	if run.code != 0 || !strings.Contains(run.stdout, "Cached") || strings.Contains(run.stdout+run.stderr, "[error") {
		t.Fatalf("run.sh with the cache required: %s", run)
	}
	// The action is cached (JK-01Z3N): the cache is keyed to its jars' times, and jkd restores the
	// directory with the times it was stored with (keepTimes), so a restored cache still maps.
	r = e.jk(dir, "-O", "jsonl", "build", "-S", "--aot-cache")
	if st := stepStatuses(t, r.stdout)[". cli:java:aot-cache"]; r.code != 0 || st == "succeeded" {
		t.Fatalf("second jk build --aot-cache: the training ran again (%q): %s", st, r)
	}
	if err := os.RemoveAll(out); err != nil {
		t.Fatal(err)
	}
	r = e.jk(dir, "-O", "jsonl", "build", "-S", "--aot-cache")
	if st := stepStatuses(t, r.stdout)[". cli:java:aot-cache"]; r.code != 0 || st == "succeeded" {
		t.Fatalf("jk build --aot-cache after the directory went: want it restored, not trained (%q): %s", st, r)
	}
	if run := e.run(dir, []string{"JK_JAVA_OPTS=-XX:AOTMode=on -Xlog:aot"}, filepath.Join(out, "run.sh")); run.code != 0 || strings.Contains(run.stdout+run.stderr, "[error") {
		t.Fatalf("run.sh on the restored cache, required: %s", run)
	}
}
