package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
)

// Fresh facts on ask (JK-CK2D4), on the javagraph fixture after a build:
//   - a body edit of the file that declares Area.of, asked with --no-fresh: the callers in the
//     unchanged files stay compiler facts (bound), only the edited file's own uses are
//     syntactic, and the answer is mixed;
//   - asked again without it: jkd compiles api (no tests), answers exactly the sites the build
//     gives, and says in one line what it built (or, when the compile outlasted the asks that
//     waited on it, an earlier answer said it was compiling);
//   - a nothing-stale question compiles nothing;
//   - an edit that does not compile: the answer carries the compiler's error and is not complete.
func TestJavaFreshFactsOnAsk(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	t.Cleanup(func() {
		if t.Failed() {
			if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
				t.Logf("jkd's log, its end:\n%s", tail(string(b), 120))
			}
		}
	})
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	ask := func(q ...string) (map[string]any, []string, time.Duration) {
		t.Helper()
		start := time.Now()
		r := e.jk(dir, append([]string{"-O", "jsonl", "code"}, q...)...)
		wall := time.Since(start)
		sum := summaryOf(t, r, "graph-"+q[0])
		var sites []string
		for _, ev := range events(t, r.stdout) {
			if ev["type"] == "graph-site" {
				sites = append(sites, fmt.Sprintf("%v:%v %v %v", ev["file"], ev["line"], ev["holder"], ev["grade"]))
			}
		}
		slices.Sort(sites)
		return sum, sites, wall
	}
	// A question waits three seconds for the compile and then answers from the facts before it,
	// saying so; on a loaded machine the compile outruns that, so a fresh ask here asks again
	// until the compile it started has landed, as the note tells the caller to. waited: an
	// answer said jkd was compiling. The answer after such a compile has landed reads the facts
	// its build left, and nothing is stale for it, so it does not say "jkd compiled … for this
	// answer" (only an answer that waited through the compile does): compiled accepts either.
	fresh := func() (sum map[string]any, sites []string, wall time.Duration, waited bool) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Minute)
		for {
			sum, sites, wall = ask("usages", "Area.of(Shape)")
			if !strings.Contains(fmt.Sprint(sum["lead"]), "jkd is compiling") || time.Now().After(deadline) {
				return sum, sites, wall, waited
			}
			waited = true
			t.Logf("still compiling: %v", sum["lead"])
			time.Sleep(500 * time.Millisecond)
		}
	}
	compiled := func(note string, waited bool) bool {
		return strings.Contains(note, "jkd compiled member api for this answer") || waited && !strings.Contains(note, "compiling")
	}
	sumBuilt, built, wallBuilt := ask("usages", "Area.of(Shape)")
	if sumBuilt["tier"] != "exact" || len(built) == 0 {
		t.Fatalf("after the build: tier %v, %d sites", sumBuilt["tier"], len(built))
	}
	t.Logf("built: %d sites in %v; note %v", len(built), wallBuilt.Round(time.Millisecond), sumBuilt["note"])

	// A body edit of Area.java that moves every line down.
	area := filepath.Join(dir, "api/src/main/java/shapes/api/Area.java")
	src, _ := os.ReadFile(area)
	write(t, area, strings.Replace(string(src), "public final class Area {", "public final class Area {\n    // a comment\n", 1))
	sum, sites, wall := ask("usages", "Area.of(Shape)", "--no-fresh")
	t.Logf("--no-fresh: %d sites in %v, tier %v; targets %v; note %v", len(sites), wall.Round(time.Millisecond), sum["tier"], sum["targets"], sum["note"])
	if sum["tier"] == "exact" || sum["complete"] == true {
		t.Errorf("--no-fresh after an edit: tier %v complete %v", sum["tier"], sum["complete"])
	}
	for _, s := range built {
		if strings.HasPrefix(s, "impl/") && !slices.Contains(sites, s) {
			t.Errorf("--no-fresh dropped the unchanged file's compiler fact %q:\n%s", s, strings.Join(sites, "\n"))
		}
	}

	sum, sites, wall, waited := fresh()
	note := fmt.Sprint(sum["note"])
	t.Logf("fresh: %d sites in %v, tier %v; note %s", len(sites), wall.Round(time.Millisecond), sum["tier"], note)
	if sum["tier"] != "exact" || !compiled(note, waited) {
		t.Errorf("fresh after an edit: tier %v, note %s (an earlier answer said compiling: %v)", sum["tier"], note, waited)
	}
	if len(sites) != len(built) {
		t.Errorf("fresh: %d sites, the build gave %d:\n%s\nwant\n%s", len(sites), len(built), strings.Join(sites, "\n"), strings.Join(built, "\n"))
	}

	sum, _, wall = ask("usages", "Area.of(Shape)")
	if n := fmt.Sprint(sum["note"]) + fmt.Sprint(sum["lead"]); strings.Contains(n, "jkd compiled") || strings.Contains(n, "compiling") {
		t.Errorf("nothing stale, yet: %s", n)
	}
	t.Logf("nothing stale: %v", wall.Round(time.Millisecond))

	// An edit that does not compile.
	src, _ = os.ReadFile(area)
	write(t, area, strings.Replace(string(src), "return s.area();", "return s.areaOf();", 1))
	sum, _, _, _ = fresh()
	note = fmt.Sprint(sum["note"])
	t.Logf("broken: tier %v; note %s", sum["tier"], note)
	if sum["complete"] == true || !strings.Contains(note, "the compile failed") || !strings.Contains(note, "areaOf") {
		t.Errorf("a broken edit: complete %v, note %s", sum["complete"], note)
	}

	// An edit landing just after a build, before the graph has taken that build's facts: the
	// file is changed since its build, so the step compiles it and the answer is exact.
	write(t, area, string(src))
	if r := e.jk(dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	write(t, area, strings.Replace(string(src), "public final class Area {", "public final class Area {\n    // a comment\n    // and one more\n", 1))
	sum, sites, _, waited = fresh()
	note = fmt.Sprint(sum["note"])
	t.Logf("edit just after a build: %d sites, tier %v; note %s", len(sites), sum["tier"], note)
	if sum["tier"] != "exact" || !compiled(note, waited) || len(sites) != len(built) {
		t.Errorf("an edit just after a build: tier %v, %d sites (want %d), note %s (an earlier answer said compiling: %v)", sum["tier"], len(sites), len(built), note, waited)
	}
}

// Usages right after an edit, over MCP, as an agent asks (JK-WD1MD: on commons-lang the edited
// file came back "matched by name only" and the agent grepped): a new method in Area that calls
// Area.of, asked at once, answers it verified, because the question waits for the compile of
// the edited member (3 s, or as long as its last compile took, at most 8 s); when the compile
// outlasts that, the answer says so and names the one call that waits for it, build(jid=N), and
// the question asked after that call is verified.
func TestUsagesAfterEditJava(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build"); r.code != 0 {
		t.Fatalf("build: %s", r)
	}
	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	if text, _ := c.tool("usages", map[string]any{"address": "Area.of(Shape)"}); !strings.Contains(text, "(all verified)") {
		t.Fatalf("before the edit:\n%s", text)
	}
	area := filepath.Join(dir, "api/src/main/java/shapes/api/Area.java")
	src, _ := os.ReadFile(area)
	for i, name := range []string{"twice", "thrice"} {
		edited := strings.Replace(string(src), "public static double of(Shape s) {",
			"public static double "+name+"(Shape s) {\n        return Area.of(s) * 2;\n    }\n\n    public static double of(Shape s) {", 1)
		write(t, area, edited)
		start := time.Now()
		text, _ := c.tool("usages", map[string]any{"address": "Area.of(Shape)"})
		t.Logf("edit %d: answered in %v", i+1, time.Since(start).Round(time.Millisecond))
		if m := regexp.MustCompile(`build\(jid=(\d+)\) waits for it`).FindStringSubmatch(text); m != nil {
			if !strings.HasPrefix(text, "jkd is compiling") {
				t.Errorf("the compile still running is said after the answer's first line:\n%s", text)
			}
			t.Logf("the compile outlasted the wait: %s", m[0])
			jid, _ := strconv.Atoi(m[1])
			if v, _ := c.tool("build", map[string]any{"jid": jid}); !strings.HasPrefix(v, "OK ") {
				t.Errorf("build(jid=%d):\n%s", jid, v)
			}
			text, _ = c.tool("usages", map[string]any{"address": "Area.of(Shape)"})
		}
		if !strings.Contains(text, "(all verified)") || !strings.Contains(text, "Area."+name+"(Shape)") {
			t.Errorf("edit %d, asked at once: want the new caller, verified:\n%s", i+1, text)
		}
	}
}
