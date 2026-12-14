package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// nodeStripsTypes skips t unless the Node on PATH runs TypeScript files as they are (type
// stripping on by default: Node 22.18 and 23.6 on).
func nodeStripsTypes(t *testing.T) {
	t.Helper()
	needNode(t)
	out, err := exec.Command("node", "--version").Output()
	if err != nil {
		t.Fatalf("node --version: %v", err)
	}
	var major, minor int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "v%d.%d", &major, &minor); err != nil {
		t.Fatalf("node --version %q: %v", out, err)
	}
	if major < 22 || major == 22 && minor < 18 || major == 23 && minor < 6 {
		nodeMissing(t, "node %s does not strip TypeScript's types by default", strings.TrimSpace(string(out)))
	}
}

// A red TypeScript member's scoped rerun names its failed test file and case (the relayts
// fixture: an npm workspace of two TypeScript members tested with node --test; delivery's
// backoff is off by one, failing one case of retry.test.ts, beside three cases that each wait
// 1.5 s). Every agent channel names the file and the case: -O jsonl's outcome, the results file,
// the MCP verdict's NEXT line. The command, run as given (quoted: the case has spaces), runs
// that case alone in that file alone; it fails until the fix and passes after; the build tool's
// tests do the same. The wall of the scoped rerun against the member's is logged.
func TestRedNodeVerdictNamesTheFailedFile(t *testing.T) {
	nodeStripsTypes(t)
	e := newEnv(t)
	dir := fixture(t, "relayts")
	lockWith(t, e, dir, "npm", "install", "--offline", "--no-audit", "--no-fund")
	const (
		sel     = "packages/delivery/test/retry.test.ts#doubles each attempt"
		command = "jk test -S '" + sel + "'"
	)

	r := e.jk(dir, "-O", "jsonl", "test")
	if r.code != 4 {
		t.Fatalf("test: want exit 4 (tests failed): %s", r)
	}
	rerun := jobj(outcomeOf(t, r.stdout)["rerun"])
	if fmt.Sprint(rerun["members"], rerun["passed"], rerun["failed"], rerun["tests"]) != "3 2 [packages/delivery] ["+sel+"]" || rerun["command"] != command {
		t.Fatalf("-O jsonl's outcome: rerun %v", rerun)
	}
	res, err := os.ReadFile(e.out(dir, "jk-results.md"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "Rerun only the failed tests: `" + command + "`;"; !strings.Contains(string(res), want) {
		t.Errorf("results file lacks %q:\n%s", want, res)
	}

	c := e.mcpFor(t, dir)
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.notify("notifications/initialized")
	text, _ := c.tool("build", map[string]any{"kind": "test"})
	if want := "\nNEXT 2 of 3 members passed; failed: packages/delivery. Rerun only the failed tests: build(kind=test, tests=[" + strconv.Quote(sel) + "]); "; !strings.Contains(text, want) {
		t.Errorf("MCP verdict lacks %q:\n%s", want, text)
	}

	// What a run ran: the steps that did work, and the cases.
	ran := func(out string) (steps, cases []string) {
		for step, st := range stepStatuses(t, out) {
			if st != "cached" {
				steps = append(steps, step)
			}
		}
		sort.Strings(steps)
		return steps, casesIn(t, out)
	}
	args := append([]string{"-O", "jsonl"}, shellFields(t, command)[1:]...)
	r = e.jk(dir, args...)
	steps, cases := ran(r.stdout)
	if r.code != 4 || !slices.Equal(steps, []string{"packages/delivery node:test"}) ||
		!slices.Equal(cases, []string{"@relay/delivery backoff doubles each attempt failed"}) {
		t.Errorf("%s before the fix: exit %d, ran %v, cases %v, want the one case, failed\n%s", command, r.code, steps, cases, r)
	}
	text, _ = c.tool("build", map[string]any{"kind": "test", "tests": []any{sel}})
	if !strings.HasPrefix(text, "FAIL test ") || !strings.Contains(text, "doubles each attempt") || strings.Contains(text, "stops at the maximum") {
		t.Errorf("the MCP call before the fix:\n%s", text)
	}

	// The wall of the scoped rerun against the member's, red both (a failed run is not kept),
	// alternated.
	var scoped, member []time.Duration
	for range 3 {
		start := time.Now()
		r := e.jk(dir, args...)
		scoped = append(scoped, time.Since(start))
		if st := stepStatuses(t, r.stdout); r.code != 4 || st["packages/delivery node:test"] != "failed" {
			t.Fatalf("scoped rerun ran %v: %s", st, r)
		}
		start = time.Now()
		r = e.jk(dir, "-O", "jsonl", "test", "-X", "-m", "packages/delivery")
		member = append(member, time.Since(start))
		if st := stepStatuses(t, r.stdout); r.code != 4 || st["packages/delivery node:test"] != "failed" || len(casesIn(t, r.stdout)) != 4 {
			t.Fatalf("the member's tests ran %v: %s", st, r)
		}
	}
	t.Logf("wall, red: the scoped rerun %v, the member's tests %v", scoped, member)

	src := filepath.Join(dir, "packages", "delivery", "src", "retry.ts")
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	write(t, src, strings.Replace(string(b), "2 ** attempt", "2 ** (attempt - 1)", 1))
	r = e.jk(dir, args...)
	steps, cases = ran(r.stdout)
	if r.code != 0 || !slices.Equal(steps, []string{"packages/delivery node:test"}) ||
		!slices.Equal(cases, []string{"@relay/delivery backoff doubles each attempt passed"}) {
		t.Errorf("%s after the fix: exit %d, ran %v, cases %v, want the one case, passed\n%s", command, r.code, steps, cases, r)
	}
	if text, _ = c.tool("build", map[string]any{"kind": "test", "tests": []any{sel}}); !strings.HasPrefix(text, "OK test ") || strings.Contains(text, "NEXT") {
		t.Errorf("the MCP call after the fix:\n%s", text)
	}
	r = e.jk(dir, "-O", "jsonl", "test")
	steps, cases = ran(r.stdout)
	delivery := slices.DeleteFunc(cases, func(c string) bool {
		return !strings.HasPrefix(c, "@relay/delivery ") || !strings.HasSuffix(c, " passed")
	})
	if r.code != 0 || !slices.Equal(steps, []string{"packages/delivery node:test"}) || len(delivery) != 4 {
		t.Errorf("the whole run after the fix: exit %d, ran %v, cases %v, want delivery's four cases, passed", r.code, steps, cases)
	}
	if outcomeOf(t, r.stdout)["rerun"] != nil {
		t.Errorf("a green outcome with a rerun")
	}
}
