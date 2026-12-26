package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A key the Java pack's tables do not take fails the member's read, through the real jk, jkd and
// Java pack: the core hands [java], [java.test] and [workspace.java] to the pack unjudged, and jk's
// model read no scalar at its top level it did not know, so a misspelt `[java] gruop` built as if
// it were not there. The error names the table, the key and the nearest key it takes, at the
// key's line, for a person (plain output) and for an agent (-O jsonl's diagnostic record, with its
// location).
func TestJavaUnknownPackKey(t *testing.T) {
	e := javaEnv(t)
	app, _ := os.ReadFile(filepath.Join("testdata", "javaapp", "jk.toml"))
	trio, _ := os.ReadFile(filepath.Join("testdata", "javatrio", "jk.toml"))
	javaTable := "[java]\n"
	for _, c := range []struct {
		name, fixture, manifest, want, mark string
	}{
		{"a scalar under [java]", "javaapp", strings.Replace(string(app), javaTable, javaTable+"gruop = \"com.example\"\n", 1),
			"[java] unknown key `gruop` (did you mean `group`?)", "gruop"},
		{"an array under [java]", "javaapp", strings.Replace(string(app), javaTable, javaTable+"sourcs = [\"src\"]\n", 1),
			"[java] unknown key `sourcs` (did you mean `sources`?)", "sourcs"},
		{"a table under [java]", "javaapp", string(app) + "\n[java.aplication]\nmain = \"com.example.Main\"\n",
			"[java] unknown key `aplication` (did you mean `application`?)", "[java.aplication]"},
		{"a key of [java.test]", "javaapp", string(app) + "\n[java.test]\njvm-arg = [\"-ea\"]\n",
			"[java.test] unknown key `jvm-arg` (did you mean `jvm-args`?)", "jvm-arg"},
		{"a key of a profile", "javaapp", string(app) + "\n[profiles.ci.java]\njvm-arg = [\"-ea\"]\n",
			"[profiles.ci.java] unknown key `jvm-arg` (did you mean `jvm-args`?)", "jvm-arg"},
		{"a key of the root's [workspace.java]", "javatrio", string(trio) + "\n[workspace.java.dependncies]\ncommons-lang3 = \"3.21.0\"\n",
			"[workspace.java] unknown key `dependncies` (did you mean `dependencies`?)", "[workspace.java.dependncies]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := e.sub(t)
			dir := fixture(t, c.fixture)
			write(t, filepath.Join(dir, "jk.toml"), c.manifest)
			// The key's line: a table's header, where the file names the table.
			line := 0
			for i, l := range strings.Split(c.manifest, "\n") {
				if strings.HasPrefix(l, c.mark) {
					line = i + 1
				}
			}
			r := e.jk(dir, "build")
			at := fmt.Sprintf("jk.toml:%d:", line)
			if r.code == 0 || !strings.Contains(r.stdout+r.stderr, c.want) || !strings.Contains(r.stdout+r.stderr, at) {
				t.Fatalf("jk build: want a failure naming %q at %s: %s", c.want, at, r)
			}
			rj := e.jk(dir, "-O", "jsonl", "build")
			found := false
			for _, ev := range events(t, rj.stdout) {
				d, _ := ev["diagnostic"].(map[string]any)
				if ev["type"] != "diagnostic" || d == nil || !strings.Contains(fmt.Sprint(d["message"]), c.want) {
					continue
				}
				loc, _ := d["location"].(map[string]any)
				if d["severity"] != "error" || loc == nil || !strings.HasSuffix(fmt.Sprint(loc["file"]), "jk.toml") || loc["line"] != float64(line) {
					t.Errorf("the diagnostic: %v", ev)
				}
				found = true
			}
			if !found || rj.code == 0 {
				t.Errorf("-O jsonl: want exit non-zero and an error diagnostic naming %q: exit %d\n%s", c.want, rj.code, rj.stdout)
			}
		})
	}
}
