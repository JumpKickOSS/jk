package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaGuardSuitesNotRun: jk runs no guard written as a test under src/guard, so a guard run over
// a member that has some says so: a warning naming the member, to a person and in the records, again
// when the judgement is a replay, under jk test -g too, and with no jk-guards.toml at all. A build,
// which runs no guards, does not mention it.
func TestJavaGuardSuitesNotRun(t *testing.T) {
	e := javaEnv(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "jk.toml"), "name = \"shop\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n\n[workspace]\nmembers = [\"lib\", \"app\"]\n")
	for _, m := range []string{"lib", "app"} {
		writeFile(t, filepath.Join(dir, m, "jk.toml"), "name = \""+m+"\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\n")
		writeFile(t, filepath.Join(dir, m, "src/main/java", m, "Leaf.java"), "package "+m+";\n\n/** A leaf. */\npublic final class Leaf {\n    private Leaf() {}\n}\n")
	}
	rules := filepath.Join(dir, "jk-guards.toml")
	writeFile(t, rules, "[guards.no-exit]\nkind = \"text\"\npattern = 'System\\.exit\\('\nhit = \"System.exit(1);\"\ninstead = \"return a status\"\nwhy = \"an exit skips every finally\"\n")
	const warning = "were not run"
	if r := firstJavaBuild(t, e, dir, "guard"); r.code != 0 || strings.Contains(r.stdout+r.stderr, warning) {
		t.Fatalf("jk guard with no guard tests: %s", r)
	}
	writeFile(t, filepath.Join(dir, "lib/src/guard/java/house/HouseRules.java"), "package house;\n\n@GuardSuite\nfinal class HouseRules {\n    @Guard(id = \"never\", why = \"it always fails\")\n    void never(Violations v) {\n        v.add(null, \"always\");\n    }\n}\n")
	says := func(what string, args ...string) {
		t.Helper()
		r := e.jk(dir, args...)
		out := r.stdout + r.stderr
		if r.code != 0 || strings.Count(out, warning) != 1 || !strings.Contains(out, "src/guard of lib)") {
			t.Errorf("%s: want one warning naming lib: %s", what, r)
		}
		if strings.Contains(strings.Join(args, " "), "jsonl") &&
			(!strings.Contains(out, `"java:guards-not-run"`) || !strings.Contains(out, `"severity":"warning"`)) {
			t.Errorf("%s: want the java:guards-not-run warning in the records: %s", what, r)
		}
	}
	says("jk guard", "guard")
	says("a replayed judgement", "guard")
	says("the records", "-O", "jsonl", "guard")
	says("jk test -g", "test", "-g")
	if r := e.jk(dir, "build"); r.code != 0 || strings.Contains(r.stdout+r.stderr, warning) {
		t.Errorf("jk build runs no guards and says nothing of them: %s", r)
	}
	if err := os.Remove(rules); err != nil {
		t.Fatal(err)
	}
	says("no jk-guards.toml", "guard")

	// In the simple layout the tests are in guard/src, and the root is named, not shown as a dot;
	// a member of the workspace called guard is not the root's guard tests.
	simple := t.TempDir()
	manifest := "name = \"solo\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 25\nlayout = \"simple\"\n"
	writeFile(t, filepath.Join(simple, "jk.toml"), manifest+"\n[workspace]\nmembers = [\".\", \"guard\"]\n")
	writeFile(t, filepath.Join(simple, "src/A.java"), "/** A leaf. */\npublic final class A {\n    private A() {}\n}\n")
	writeFile(t, filepath.Join(simple, "guard/src/B.java"), "/** A leaf. */\npublic final class B {\n    private B() {}\n}\n")
	writeFile(t, filepath.Join(simple, "guard/jk.toml"), strings.Replace(manifest, "solo", "guard", 1))
	if r := e.jk(simple, "guard"); r.code != 0 || strings.Contains(r.stdout+r.stderr, warning) {
		t.Errorf("a member named guard: %s", r)
	}
	if err := os.Remove(filepath.Join(simple, "guard/jk.toml")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(simple, "jk.toml"), manifest)
	if r := e.jk(simple, "guard"); r.code != 0 || !strings.Contains(r.stdout+r.stderr, "(guard/src of solo)") {
		t.Errorf("a simple layout's guard tests: %s", r)
	}
}
