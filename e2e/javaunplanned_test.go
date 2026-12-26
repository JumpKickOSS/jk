package e2e

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A member the build's selection left out (`jk build -m api`: impl, which calls Area.of, never
// built; hoplite's twenty of twenty-four members on the scoreboard) keeps an answer from being
// complete, and the answer says so by name; the question starts jkd's idle-only background
// compile of that member, and once it lands the same question is exact and complete. jk code
// status names the member as not built yet, not as one no pack gives exact facts.
func TestJavaGraphUnplannedMember(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javagraph")
	if r := firstJavaBuild(t, e, dir, "build", "-S", "-m", "api"); r.code != 0 {
		t.Fatalf("build -m api: %s", r)
	}
	ask := func() map[string]any {
		t.Helper()
		return summaryOf(t, e.jk(dir, "-O", "jsonl", "code", "usages", "Area.of(Shape)"), "graph-usages")
	}
	first := ask()
	note := fmt.Sprint(first["note"])
	t.Logf("first: tier %v complete %v; note %s", first["tier"], first["complete"], note)
	if first["complete"] == true {
		t.Fatalf("complete with impl never built: %v", first)
	}
	if !strings.Contains(note, "member impl, which this jk has not compiled yet") || !strings.Contains(note, "compiling 1 member this jk has not compiled yet") {
		t.Errorf("the first answer does not name the member no build compiled, or the compile it started: %s", note)
	}
	st := e.jk(dir, "-O", "jsonl", "code", "status")
	if !strings.Contains(st.stdout, `"member":"impl"`) || !strings.Contains(st.stdout, "not built by this jk yet") {
		t.Errorf("status does not say impl is not built yet: %s", st)
	}
	start := time.Now()
	var last map[string]any
	for time.Since(start) < 3*time.Minute {
		time.Sleep(100 * time.Millisecond)
		if last = ask(); last["complete"] == true {
			break
		}
	}
	t.Logf("after %v: tier %v complete %v sites %v; note %v", time.Since(start).Round(time.Second), last["tier"], last["complete"], last["sites"], last["note"])
	if last["complete"] != true || last["tier"] != "exact" {
		t.Errorf("the background compile of impl did not make the answer exact and complete: %v", last)
	}
}
