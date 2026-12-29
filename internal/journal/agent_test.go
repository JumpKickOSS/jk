package journal

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

func diagAt(member, step, file string, line, col int, msg string) DiagRecord {
	return DiagRecord{Member: member, Step: step, Diagnostic: protocol.Diagnostic{
		Severity: protocol.SeverityError, Message: msg, Location: &protocol.Location{File: file, Line: line, Col: col}}}
}

func TestAgentVerdict(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, "calc"), 0o755); err != nil {
		t.Fatal(err)
	}
	src := "package calc\n\nfunc Add(a, b int) int { return a + undefinedThing }\n\nfunc Mul(a, b int) int { return a * b }\n"
	if err := os.WriteFile(filepath.Join(ws, "calc", "calc.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	dup := "x := 1\nx := 1\n"
	if err := os.WriteFile(filepath.Join(ws, "calc", "dup.go"), []byte(dup), 0o644); err != nil {
		t.Fatal(err)
	}
	base := func() *Record {
		return &Record{Workspace: ws, Verb: "build", State: StateFinished, Status: protocol.JobSucceeded, DurationMs: 1200,
			Members: []MemberRecord{{Member: ".", Name: "example.com/tiny", Status: "succeeded", Steps: []StepRecord{{Step: "go:build", Status: "succeeded"}}}}}
	}
	failed := func(r *Record) *Record {
		r.Status, r.ExitCode = protocol.JobFailed, 1
		r.Members[0].Status = "failed"
		r.Members[0].Steps[0].Status = "failed"
		return r
	}
	tests := []struct {
		name string
		rec  func() *Record
		tr   *TestReport
		want []string
		not  []string
	}{
		{name: "ok", rec: base, want: []string{"OK build " + filepath.Base(ws) + " · go:build ran now · 1.2s\n"}, not: []string{"E "}},
		// An input edited while its step ran: the result may be of either content, so run again. The
		// steps past the first are counted.
		{name: "an input moved", rec: func() *Record {
			r := base()
			for _, s := range []string{"a:compile", "b:compile", "c:compile"} {
				r.Diagnostics = append(r.Diagnostics, DiagRecord{Member: ".", Step: s, Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning,
					Code: "core:input-changed", Message: "calc/calc.go changed while " + s + " ran; its result is not cached, and the next build runs it again"}})
			}
			return r
		}, want: []string{"\nW calc/calc.go changed while a:compile ran; its result is not cached, and the next build runs it again\nW the same of 2 more steps: jk results\n"}, not: []string{"b:compile"}},
		// The ranking a person's live terminal leaves out, in one line; what was replayed was not timed.
		{name: "the slowest tests", rec: func() *Record { r := base(); r.Verb = "test"; return r }, tr: &TestReport{
			Containers: []ContainerRecord{
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Quick"}, DurationMs: 999}},
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Second"}, DurationMs: 2000}},
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.First"}, DurationMs: 12_300, Slow: []protocol.SlowCase{{Case: "ships()", DurationMs: 9800}}}},
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Third"}, DurationMs: 1500}},
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Fourth"}, DurationMs: 1000}},
				{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Old"}, DurationMs: 50_000, ReplayedFrom: 3}},
			}},
			want: []string{"\nnote: slowest tests: 12.3s a.First, 2.0s a.Second, 1.5s a.Third, +1 more; 9.8s a.First#ships()\n"},
			not:  []string{"Quick", "Old", "Fourth"}},
		{name: "no slow test", rec: func() *Record { r := base(); r.Verb = "test"; return r }, tr: &TestReport{
			Containers: []ContainerRecord{{Member: ".", Result: protocol.TestContainerResult{Container: []string{"a.Quick"}, DurationMs: 999}}}},
			not: []string{"slowest"}},
		// The checks that ran are named, before the tests: an agent need not run them again.
		{name: "ok names the checks", rec: func() *Record {
			r := base()
			r.Verb, r.Checks, r.Tests = "test", []string{"type-check", "vet"}, &TestTotals{Total: 15, Passed: 15}
			return r
		}, want: []string{"OK test " + filepath.Base(ws) + " · type-check, vet and 15 tests pass · go:build ran now · 1.2s\n"}},
		{name: "ok names the checks of a build", rec: func() *Record { r := base(); r.Checks = []string{"vet"}; return r },
			want: []string{"OK build " + filepath.Base(ws) + " · vet passes · go:build ran now · 1.2s\n"}},
		// What holds for the tree as it is, then how: what ran now and what passed before on
		// identical inputs (kept by jk or by the test tool's own cache). Never a word an agent reads
		// as skipped or stale ("up to date", "cached", "not re-run"): it would run the tests again.
		{name: "ok says what holds, what ran now and what passed before", rec: func() *Record {
			r := base()
			r.Members[0].Steps = []StepRecord{{Step: "go:test", Status: "succeeded", Tests: true}}
			r.Members = append(r.Members, MemberRecord{Member: "web", Status: "succeeded", Steps: []StepRecord{
				{Step: "node:build", Status: "cached"}, {Step: "node:check", Status: "cached"}, {Step: "node:test", Status: "cached", Tests: true}}})
			r.Checks, r.Tests = []string{"type-check"}, &TestTotals{Total: 2894, Passed: 2882, Skipped: 12, Replayed: 2853}
			return r
		}, want: []string{"OK build " + filepath.Base(ws) + " · type-check and 2882 tests pass, 12 skipped · 41 ran now; 2853 passed before on identical inputs · 1.2s\n"}},
		{name: "ok caps the steps it names", rec: func() *Record {
			r := base()
			r.Members[0].Steps = []StepRecord{{Step: "a", Status: "succeeded"}, {Step: "b", Status: "succeeded"}, {Step: "c", Status: "succeeded"},
				{Step: "d", Status: "succeeded"}, {Step: "e", Status: "succeeded"}, {Step: "f", Status: "skipped"}}
			return r
		}, want: []string{" · a, b, c +2 more ran now · 1.2s\n"}},
		// A failed run shows its problems, not the checks.
		{name: "failed names no checks", rec: func() *Record { r := failed(base()); r.Checks = []string{"vet"}; return r },
			not: []string{"vet"}},
		// Everything passed before on identical inputs: the verdict still names the checks and the
		// tests that hold, so an agent does not run the build again to see them run.
		{name: "all passed before", rec: func() *Record {
			r := base()
			r.Verb, r.Noop, r.Checks = "test", "up to date", []string{"type-check"}
			r.Members[0].Steps[0].Status = "cached"
			r.Members[0].Steps = append(r.Members[0].Steps, StepRecord{Step: "go:test", Status: "cached", Tests: true})
			r.Tests = &TestTotals{Total: 15, Passed: 15, Replayed: 15}
			return r
		}, want: []string{"OK test " + filepath.Base(ws) + " · type-check and 15 tests pass · all passed before on identical inputs · 1.2s\n"}},
		{name: "all passed before without steps", rec: func() *Record { r := base(); r.Members = nil; r.Noop = "up to date"; return r },
			want: []string{"OK build " + filepath.Base(ws) + " · all passed before on identical inputs · 1.2s"}},
		{name: "suspended", rec: func() *Record { r := base(); r.DurationMs, r.SuspendedMs = 61200, 60000; return r },
			want: []string{" · 1.2s · suspended 1m 00s"}},
		{name: "cancelled", rec: func() *Record { r := base(); r.Status = protocol.JobCancelled; return r }, want: []string{"CANCELLED build"}},
		// A step the cancel stopped did not fail: its line says it was cancelled.
		{name: "a cancelled step reads cancelled", rec: func() *Record {
			r := base()
			r.Status = protocol.JobCancelled
			r.Members[0].Status = "cancelled"
			r.Members[0].Steps[0].Status, r.Members[0].Steps[0].DurationMs = "cancelled", 300
			return r
		}, want: []string{"CANCELLED build", "E go:build: cancelled after 300ms\n"}, not: []string{": failed"}},
		{name: "a cancelled run names who cancelled it", rec: func() *Record {
			r := base()
			r.Status = protocol.JobCancelled
			r.Error = &protocol.ErrorObject{Code: -32800, Message: "the daemon was stopped"}
			return r
		}, want: []string{"CANCELLED build " + filepath.Base(ws) + " · 1.2s — the daemon was stopped\n"}},
		{name: "compile error quotes the line", rec: func() *Record {
			r := failed(base())
			r.Diagnostics = []DiagRecord{diagAt(".", "go:build", "calc/calc.go", 3, 37, "undefined: undefinedThing")}
			return r
		}, want: []string{"FAIL build " + filepath.Base(ws) + " · 1 error · 1.2s\n",
			"E calc/calc.go:3:37 undefined: undefinedThing\n",
			"  3|\tfunc Add(a, b int) int { return a + undefinedThing }\n"},
			not: []string{"E go:build: failed"}},
		{name: "a line that repeats gets its window", rec: func() *Record {
			r := failed(base())
			r.Diagnostics = []DiagRecord{diagAt(".", "go:build", "calc/dup.go", 2, 1, "no new variables on left side of :=")}
			return r
		}, want: []string{"  1|\tx := 1\n  2|\tx := 1\n"}},
		{name: "one problem from two steps is one", rec: func() *Record {
			r := failed(base())
			r.Diagnostics = []DiagRecord{diagAt(".", "go:build", "calc/calc.go", 3, 37, "undefined: undefinedThing"),
				diagAt(".", "go:vet", "calc/calc.go", 3, 37, "undefined: undefinedThing")}
			return r
		}, want: []string{" · 1 error · "}, not: []string{"more at"}},
		{name: "same message in one directory folds", rec: func() *Record {
			r := failed(base())
			r.Diagnostics = []DiagRecord{
				diagAt(".", "go:build", "calc/calc.go", 3, 37, "undefined: undefinedThing"),
				diagAt(".", "go:build", "calc/calc.go", 5, 2, "undefined: undefinedThing"),
				diagAt(".", "go:build", "calc/other.go", 9, 2, "undefined: undefinedThing"),
			}
			return r
		}, want: []string{"3 errors", "  +2 more at calc.go:5; other.go:9\n"}},
		{name: "a failed test from the test report", rec: func() *Record {
			r := failed(base())
			r.Verb = "test"
			r.Members[0].Steps[0] = StepRecord{Step: "go:test:calc", Status: "failed", Tests: true}
			r.Tests = &TestTotals{Total: 5, Passed: 3, Failed: 1, Skipped: 1}
			return r
		}, tr: &TestReport{Cases: []CaseRecord{{Member: ".", Result: protocol.TestResult{
			Test: protocol.TestID{Container: []string{"example.com/tiny/calc"}, Case: "TestBroken"}, Outcome: protocol.TestFailed,
			Message: "    fail_test.go:5: broken on purpose\n", Location: &protocol.Location{File: "calc/fail_test.go", Line: 5}}}}},
			want: []string{"FAIL test " + filepath.Base(ws) + " · 1 of 5 failed, 1 skipped", "T example.com/tiny/calc.TestBroken\n  fail_test.go:5: broken on purpose\n  at calc/fail_test.go:5\n"},
			not:  []string{"go:test:calc: failed"}},
		{name: "a failed step with nothing to show", rec: func() *Record { return failed(base()) },
			want: []string{"E go:build: failed\n"}},
		{name: "a run-level error is the reason", rec: func() *Record {
			r := failed(base())
			r.Members[0].Steps[0].Status = "skipped"
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError, Message: "jk.toml: unknown key [bogus]"}}}
			return r
		}, want: []string{" — jk.toml: unknown key [bogus]\n"}, not: []string{"E error:"}},
		{name: "a long run-level error keeps its remedy", rec: func() *Record {
			r := failed(base())
			r.Members[0].Steps[0].Status = "skipped"
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError,
				Message: "the pack is not on this machine and could not be fetched: " + strings.Repeat("no route; ", 40) + "run jk pack install"}}}
			return r
		}, want: []string{"; run jk pack install\n"}},
		{name: "notices on a green run", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "notice", Message: "jk: warning: offline: no toolchain download"}}}
			return r
		}, want: []string{"W offline: no toolchain download\n"}},
		{name: "a test result not kept says why", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "lang:test-not-cached",
				Message: "test results not cached: a test read /w/target/state.txt and then wrote it"}}}
			return r
		}, want: []string{"\nnote: test results not cached: a test read /w/target/state.txt and then wrote it\n"}, not: []string{"W test results"}},
		{name: "guards that pass with rules nothing judged", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "lang:guards-not-run",
				Message: "guard tests were not run: src/guard of lib"}}}
			return r
		}, want: []string{"\nW guard tests were not run: src/guard of lib\n"}},
		{name: "a directory that may hold tests was left out", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "lang:suite-unreadable",
				Message: "cannot read the directory /w/pgdata: permission denied; tests there, if any, were left out"}}}
			return r
		}, want: []string{"\nW cannot read the directory /w/pgdata: permission denied; tests there"}},
		{name: "tests found that do not run", rec: func() *Record {
			r := base()
			for _, m := range []string{"one() must not be private", "two() must not be private", "three() must not be private", "four() must not be private", "five() must not be private"} {
				r.Diagnostics = append(r.Diagnostics, DiagRecord{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "lang:tests-refused", Message: m}})
			}
			r.Diagnostics = append(r.Diagnostics, DiagRecord{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "lang:tests-unselected", Message: "2 tests in no class: not run"}})
			return r
		}, want: []string{"\nW one() must", "\nW three() must", "\nW 2 tests in no class: not run\n", "\nW 2 more tests that will not run: jk results\n"}, not: []string{"four()"}},
		{name: "tests ran whose cases are unknown", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: "lang:cases-unknown",
				Message: "lib: the test script passed, but its runner wrote no report, so its cases are unknown"}}}
			return r
		}, want: []string{"\nnote: lib: the test script passed, but its runner wrote no report, so its cases are unknown\n"}, not: []string{"W lib"}},
		{name: "a test step that ran rather than replay says why", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityInfo, Code: "core:test-ran-again",
				Message: "tests ran again: 1 name appeared in the member: out-8f3a.txt"}}}
			return r
		}, want: []string{"\nnote: tests ran again: 1 name appeared in the member: out-8f3a.txt\n"}, not: []string{"W tests ran"}},
		// Two members failed on their own: both are in the verdict; the step that needs the failed
		// build is named as not run, with why; a step skipped by no failure is not.
		{name: "independent failures and what they kept from running", rec: func() *Record {
			r := failed(base())
			r.Members = []MemberRecord{
				{Member: "server", Name: "example.com/shop/server", Status: "failed", Steps: []StepRecord{
					{Step: "go:build", Status: "failed"},
					{Step: "go:test", Status: "skipped", Label: "dependency server:go:build failed"}}},
				{Member: "web", Name: "shop-web", Status: "failed", Steps: []StepRecord{
					{Step: "node:check", Status: "failed"},
					{Step: "node:test", Status: "failed", Tests: true}}},
			}
			r.Diagnostics = []DiagRecord{diagAt("server", "go:build", "calc/calc.go", 3, 37, "undefined: undefinedThing"),
				diagAt("web", "node:check", "calc/dup.go", 2, 1, "Type 'string' is not assignable to type 'number'.")}
			return r
		}, tr: &TestReport{Cases: []CaseRecord{{Member: "web", Result: protocol.TestResult{
			Test: protocol.TestID{Container: []string{"test/cart.test.ts"}, Case: "summary"}, Outcome: protocol.TestFailed, Message: "totals differ"}}}},
			want: []string{"FAIL build " + filepath.Base(ws) + " · ",
				"E calc/calc.go:3:37 undefined: undefinedThing\n",
				"E calc/dup.go:2:1 Type 'string' is not assignable to type 'number'.\n",
				"T test/cart.test.ts.summary\n  totals differ\n",
				"N not run: example.com/shop/server go:test — dependency server:go:build failed\n"},
			not: []string{"node:test: failed", "N not run: shop-web"}},
		{name: "fail fast names what it stopped", rec: func() *Record {
			r := failed(base())
			r.Members = []MemberRecord{
				{Member: "server", Name: "server", Status: "failed", Steps: []StepRecord{{Step: "go:test", Status: "failed"}}},
				{Member: "web", Name: "web", Status: "cancelled", Steps: []StepRecord{
					{Step: "node:check", Status: "cancelled", Label: "stopped after server:go:test failed"},
					{Step: "node:test", Status: "skipped", Label: "stopped after server:go:test failed"}}},
			}
			return r
		}, want: []string{"E server go:test: failed\n", "N stopped: web node:check — stopped after server:go:test failed\n",
			"N not run: web node:test — stopped after server:go:test failed\n"}},
		{name: "not-run lines are capped by cause", rec: func() *Record {
			r := failed(base())
			for i := range 5 {
				m := string(rune('a' + i))
				r.Members = append(r.Members, MemberRecord{Member: m, Name: m, Status: "failed", Steps: []StepRecord{
					{Step: "compile", Status: "failed"},
					{Step: "test", Status: "skipped", Label: "dependency " + m + ":compile failed"},
					{Step: "jar", Status: "skipped", Label: "dependency " + m + ":compile failed"}}})
			}
			return r
		}, want: []string{"N not run: a test, a jar — dependency a:compile failed\n", "N not run: c test, c jar — dependency c:compile failed\n",
			"N +4 more not run: jk results\n"}, not: []string{"dependency d:compile"}},
		{name: "cap with a continuation naming the next file", rec: func() *Record {
			r := failed(base())
			for i := 1; i <= 7; i++ {
				r.Diagnostics = append(r.Diagnostics, diagAt(".", "go:build", "p"+string(rune('a'+i))+"/x.go", i, 1, "error "+string(rune('a'+i))))
			}
			return r
		}, want: []string{"7 errors", "+2 more: jk results -A | skill(tool=\"diagnostics\", args={\"file\":\"pg/x.go\"})\n"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := AgentVerdict(tc.rec(), tc.tr, callform.MCP)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("verdict lacks %q:\n%s", w, got)
				}
			}
			for _, n := range tc.not {
				if strings.Contains(got, n) {
					t.Errorf("verdict has %q:\n%s", n, got)
				}
			}
			// The shell's form says the same facts; only the call past the cap is jk's.
			want := diagnosticsCall.ReplaceAllString(got, "jk results -A")
			if r := Rerun(tc.rec(), tc.tr); r != nil && r.Command != "" {
				want = strings.Replace(want, rerunCall(tc.rec(), r, callform.MCP), r.Command, 1)
			}
			if cli := AgentVerdict(tc.rec(), tc.tr, callform.CLI); cli != want {
				t.Errorf("CLI form:\n%s\nwant:\n%s", cli, want)
			}
		})
	}
}

var diagnosticsCall = regexp.MustCompile(`jk results -A \| skill\(tool="diagnostics", args=\{[^}]*\}\)`)

// TestAgentVerdictReadsVerified: a passing verdict leads with what holds for the tree as it is
// and says how in words no agent reads as skipped or stale, in one line no longer than the line
// that sent 2 of 3 agents in bench series t6 to rerun tsc and node --test by hand.
func TestAgentVerdictReadsVerified(t *testing.T) {
	t.Parallel()
	ws := filepath.Join(t.TempDir(), "sandbox")
	rec := func(steps []StepRecord, tests *TestTotals) *Record {
		return &Record{Workspace: ws, Verb: "test", State: StateFinished, Status: protocol.JobSucceeded, DurationMs: 1200,
			Checks: []string{"type-check"}, Tests: tests,
			Members: []MemberRecord{{Member: ".", Name: "sandbox", Status: "succeeded", Steps: steps}}}
	}
	node := func(test string) []StepRecord {
		return []StepRecord{{Step: "node:install", Status: "cached"}, {Step: "node:build", Status: "cached"},
			{Step: "node:check", Status: "cached"}, {Step: "node:test", Status: test, Tests: true}}
	}
	const old = "OK test sandbox · type-check, 15 tests · ran go:test (7 of 15 tests); up to date: 3 steps, 8 tests · 1.2s"
	tests := []struct {
		name string
		rec  *Record
		want string
	}{
		{"the bench's run", rec(node("succeeded"), &TestTotals{Total: 15, Passed: 15, Replayed: 8}),
			"OK test sandbox · type-check and 15 tests pass · 7 ran now; 8 passed before on identical inputs · 1.2s"},
		{"every test ran", rec(node("succeeded"), &TestTotals{Total: 15, Passed: 15}),
			"OK test sandbox · type-check and 15 tests pass · node:test ran now; 3 steps passed before on identical inputs · 1.2s"},
		{"every test passed before, a step ran", rec([]StepRecord{{Step: "node:check", Status: "succeeded"}, {Step: "node:test", Status: "cached", Tests: true}},
			&TestTotals{Total: 15, Passed: 15, Replayed: 15}),
			"OK test sandbox · type-check and 15 tests pass · node:check ran now; 15 tests passed before on identical inputs · 1.2s"},
		{"nothing ran", rec(node("cached"), &TestTotals{Total: 15, Passed: 15, Replayed: 15}),
			"OK test sandbox · type-check and 15 tests pass · all passed before on identical inputs · 1.2s"},
		{"one test", func() *Record {
			r := rec(node("succeeded"), &TestTotals{Total: 1, Passed: 1})
			r.Checks = nil
			return r
		}(), "OK test sandbox · 1 test passes · node:test ran now; 3 steps passed before on identical inputs · 1.2s"},
		{"only skipped", func() *Record {
			r := rec(node("succeeded"), &TestTotals{Total: 2, Skipped: 2})
			r.Checks = nil
			return r
		}(), "OK test sandbox · 2 skipped · node:test ran now; 3 steps passed before on identical inputs · 1.2s"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.TrimSuffix(AgentVerdict(tc.rec, nil, callform.MCP), "\n")
			if got != tc.want {
				t.Errorf("verdict\n got %q\nwant %q", got, tc.want)
			}
			for _, w := range []string{"up to date", "cached", "re-run", "not run", "stale"} {
				if strings.Contains(got, w) {
					t.Errorf("verdict says %q: %q", w, got)
				}
			}
		})
	}
	if got := strings.TrimSuffix(AgentVerdict(tests[0].rec, nil, callform.MCP), "\n"); len(got) > len(old) {
		t.Errorf("the bench's verdict is %d bytes, longer than the %d of the line it replaces: %q", len(got), len(old), got)
	}
}

func TestAgentProblems(t *testing.T) {
	t.Parallel()
	r := &Record{Workspace: "/w", Verb: "build", State: StateFinished, Status: protocol.JobFailed}
	if got := AgentProblems(r, nil, "", 0); got != "0 diagnostics\n" {
		t.Errorf("clean run: %q", got)
	}
	for i := 0; i < 7; i++ {
		r.Diagnostics = append(r.Diagnostics, diagAt(".", "go:build", "a/f.go", i+1, 1, "e"+string(rune('a'+i))))
	}
	r.Diagnostics = append(r.Diagnostics, diagAt(".", "go:build", "b/g.go", 3, 1, "other"))
	if got := AgentProblems(r, nil, "", 0); strings.Count(got, "\nE ")+1 != 8 || strings.Contains(got, "more:") {
		t.Errorf("all problems:\n%s", got)
	}
	got := AgentProblems(r, nil, "b/g.go", 0)
	if !strings.Contains(got, "E b/g.go:3:1 other") || strings.Contains(got, "a/f.go") {
		t.Errorf("file filter:\n%s", got)
	}
	got = AgentProblems(r, nil, "a/f.go", 2)
	if !strings.Contains(got, `+5 more: skill(tool="diagnostics", args={"file":"a/f.go","limit":200})`) {
		t.Errorf("file cap:\n%s", got)
	}
	if got := AgentProblems(nil, nil, "", 0); got != "0 diagnostics\n" {
		t.Errorf("nil: %q", got)
	}
}

func TestFrameLocus(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"at app.Main.run(Main.java:12)":           "Main.java:12",
		"/home/u/w/calc/calc_test.go:17 +0x1d":    "/home/u/w/calc/calc_test.go:17",
		"main.main()":                             "",
		"	example.com/tiny/calc.TestX(0xc000102)": "",
	} {
		got, ok := frameLocus(strings.TrimSpace(in))
		if got != want || ok != (want != "") {
			t.Errorf("frameLocus(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

// TestAgentVerdictSaysSuitesLeft: a passing run that left tests to a suite says how many and the
// call that runs them, in the reader's form; jk-results.md carries the run's note.
func TestAgentVerdictSaysSuitesLeft(t *testing.T) {
	rec := &Record{Verb: "test", State: StateFinished, Status: protocol.JobSucceeded, Tests: &TestTotals{Total: 1},
		SuitesLeft: []protocol.SuiteLeft{{Suite: "integration", Tests: 102, Members: []string{"."}}}}
	for form, want := range map[callform.Form]string{
		callform.MCP: `note: suite not run: integration (102 tests): build(kind=test, suites=["integration"])` + "\n",
		callform.CLI: "note: suite not run: integration (102 tests): jk test -s integration\n",
	} {
		if got := AgentVerdict(rec, nil, form); !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}

// A line of a settings file may hold a login, and the problem may be that it does: it is named and never
// quoted, from the file or from a pack's snippet; a source file's line is quoted.
func TestProblemsQuoteNoSettings(t *testing.T) {
	ws := t.TempDir()
	const line = `lib = { git = "https://user:TOKEN@example.invalid/lib.git" }`
	for _, c := range []struct {
		file    string
		snippet bool
		quoted  bool
	}{{file: "jk.toml"}, {file: "jk.toml", snippet: true}, {file: "web/package.json"}, {file: "gradle.properties"}, {file: "application.yaml"}, {file: ".npmrc"}, {file: "a.go", quoted: true}} {
		p := filepath.Join(ws, filepath.FromSlash(c.file))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("first\n"+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		d := protocol.Diagnostic{Severity: protocol.SeverityError, Message: "lib: the URL carries a credential", Location: &protocol.Location{File: c.file, Line: 2}}
		if c.snippet {
			d.Snippet = &protocol.Snippet{Start: 2, Lines: []string{line}}
		}
		got := AgentProblems(&Record{Workspace: ws, Verb: "build", Status: "failed", Diagnostics: []DiagRecord{{Diagnostic: d}}}, nil, "", 0)
		if !strings.Contains(got, c.file+":2") || strings.Contains(got, "TOKEN") != c.quoted {
			t.Errorf("%s (a snippet: %v): %s", c.file, c.snippet, got)
		}
	}
}
