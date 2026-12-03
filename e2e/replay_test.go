package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaTestGuardReplays: a second identical jk test -g replays everything (JK-A61NN): the
// default suite, the integration suite and the guard lanes come from the cache, no step runs (no
// test JVM, no guard worker), and the guard's summary is said again from its report. The guard is
// keyed on what its lanes read: a new file where the text rules look runs it again (and a rule
// bites in it: no false replay), and taking that file away replays the earlier green judgement
// (after a red run, once the lane evidence it left is written back).
func TestJavaTestGuardReplays(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javatrio")
	write(t, filepath.Join(dir, "lib/src/test/java/trio/lib/NamesIT.java"), `package trio.lib;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;

@Tag("integration")
class NamesIT {
    @Test
    void titlesAName() {
        assertEquals("Ada", Names.title("ada"));
    }
}
`)
	write(t, filepath.Join(dir, "jk-guards.toml"), `[guards.module-layers]
kind   = "layers"
layers = { lib = "lib", service = "service", app = "app" }
access = { app = ["service"], service = ["lib"], lib = [] }
edges  = "manifest"
closed = true
why    = "the module graph is the architecture"

[guards.no-fixme-in-docs]
kind    = "text"
pattern = "FIXME"
files   = ["docs/**/*.md"]
hit     = "FIXME: say it"
instead = "an issue in the tracker"
why     = "the docs are what users read"
`)
	writeAll(t, filepath.Join(dir, "docs/guide.md"), "# Guide\n")
	steps := []string{"lib java:test", "lib java:test-integration", "service java:test", ". java:guard"}
	statuses := func(out string) map[string]string {
		st := stepStatuses(t, out)
		got := map[string]string{}
		for k, v := range st {
			switch {
			case strings.HasSuffix(k, "java:guard"):
				got[". java:guard"] = v
			default:
				got[k] = v
			}
		}
		return got
	}
	r := firstJavaBuild(t, e, dir, "-O", "jsonl", "test", "-g")
	if r.code != 0 || !strings.Contains(r.stdout, "titlesAName") || !strings.Contains(r.stdout, "guards: 2 rules") {
		t.Fatalf("the first jk test -g: want both suites and the guard run\n%s", r)
	}
	first := statuses(r.stdout)
	for _, s := range steps {
		if first[s] != "succeeded" {
			t.Errorf("the first jk test -g: %s %q, want succeeded (%v)", s, first[s], first)
		}
	}

	r = e.jk(dir, "-O", "jsonl", "test", "-g")
	if r.code != 0 {
		t.Fatalf("the second jk test -g: %s", r)
	}
	second := stepStatuses(t, r.stdout)
	for k, v := range second {
		if v != "cached" {
			t.Errorf("the second identical jk test -g ran %s (%s): every step should replay", k, v)
		}
	}
	if got := statuses(r.stdout); got[". java:guard"] != "cached" || got["lib java:test-integration"] != "cached" {
		t.Errorf("the second jk test -g: %v", got)
	}
	if !strings.Contains(r.stdout, "guards: 2 rules") {
		t.Errorf("the replayed guard does not say its summary again:\n%s", r.stdout)
	}

	guard := func(what, want string, code int) result {
		t.Helper()
		r := e.jk(dir, "-O", "jsonl", "test", "-g")
		got := statuses(r.stdout)
		if got[". java:guard"] != want || got["lib java:test"] != "cached" || (code == 0) != (r.code == 0) {
			t.Fatalf("%s: want the guard %s and the tests replayed (exit %d: %v)\n%s", what, want, r.code, got, r)
		}
		return r
	}
	// A new file where the text rules look runs the guard (the tests replay); the tree of the
	// second run back replays its judgement.
	writeAll(t, filepath.Join(dir, "docs/extra.md"), "# Extra\n")
	guard("a new doc", "succeeded", 0)
	if err := os.Remove(filepath.Join(dir, "docs/extra.md")); err != nil {
		t.Fatal(err)
	}
	guard("the new doc gone", "cached", 0)
	// A new file the text rule bites in: the guard runs and is red, no earlier judgement answers.
	writeAll(t, filepath.Join(dir, "docs/notes.md"), "FIXME: write the notes\n")
	if r := guard("a FIXME in a new doc", "failed", 1); !strings.Contains(r.stdout, "guard:no-fixme-in-docs") {
		t.Errorf("the text rule did not name the new doc:\n%s", r.stdout)
	}
	if err := os.Remove(filepath.Join(dir, "docs/notes.md")); err != nil {
		t.Fatal(err)
	}
	// The red run left its lane evidence (target/jk-guards), which the green one replaced: the
	// guard runs once to write it back, then replays.
	guard("the FIXME gone", "succeeded", 0)
	guard("unchanged after the FIXME", "cached", 0)
	// An edit of a file the rules read (by content, not by time) runs the guard again.
	writeAll(t, filepath.Join(dir, "docs/guide.md"), "# Guide\n\nMore.\n")
	guard("an edited doc", "succeeded", 0)
}
