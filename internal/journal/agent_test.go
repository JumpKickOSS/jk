package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
		{name: "ok", rec: base, want: []string{"OK build " + filepath.Base(ws) + " · ran go:build · 1.2s\n"}, not: []string{"E "}},
		// The checks that ran are named, before the tests: an agent need not run them again.
		{name: "ok names the checks", rec: func() *Record {
			r := base()
			r.Verb, r.Checks, r.Tests = "test", []string{"type-check", "vet"}, &TestTotals{Total: 15, Passed: 15}
			return r
		}, want: []string{"OK test " + filepath.Base(ws) + " · type-check, vet, 15 tests · ran go:build · 1.2s\n"}},
		{name: "ok names the checks of a build", rec: func() *Record { r := base(); r.Checks = []string{"vet"}; return r },
			want: []string{"OK build " + filepath.Base(ws) + " · vet · ran go:build · 1.2s\n"}},
		// What ran and what was up to date (kept from an earlier run under the same inputs, by jk or
		// by the test tool's own cache): an agent knows the verdict covers its edit.
		{name: "ok names what ran and what was up to date", rec: func() *Record {
			r := base()
			r.Members[0].Steps = []StepRecord{{Step: "go:test", Status: "succeeded", Tests: true}}
			r.Members = append(r.Members, MemberRecord{Member: "web", Status: "succeeded", Steps: []StepRecord{
				{Step: "node:build", Status: "cached"}, {Step: "node:check", Status: "cached"}, {Step: "node:test", Status: "cached", Tests: true}}})
			r.Checks, r.Tests = []string{"type-check"}, &TestTotals{Total: 2894, Passed: 2882, Skipped: 12, Replayed: 2853}
			return r
		}, want: []string{"OK build " + filepath.Base(ws) + " · type-check, 2894 tests, 12 skipped · ran go:test (41 of 2894 tests); up to date: 3 steps, 2853 tests · 1.2s\n"}},
		{name: "ok caps the steps it names", rec: func() *Record {
			r := base()
			r.Members[0].Steps = []StepRecord{{Step: "a", Status: "succeeded"}, {Step: "b", Status: "succeeded"}, {Step: "c", Status: "succeeded"},
				{Step: "d", Status: "succeeded"}, {Step: "e", Status: "succeeded"}, {Step: "f", Status: "skipped"}}
			return r
		}, want: []string{" · ran a, b, c +2 more · 1.2s\n"}},
		// A failed run shows its problems, not the checks.
		{name: "failed names no checks", rec: func() *Record { r := failed(base()); r.Checks = []string{"vet"}; return r },
			not: []string{"vet"}},
		// Everything up to date: the verdict still names the checks, the tests and the steps it
		// covers, so an agent does not run the build again to see them run.
		{name: "up to date", rec: func() *Record {
			r := base()
			r.Verb, r.Noop, r.Checks = "test", "up to date", []string{"type-check"}
			r.Members[0].Steps[0].Status = "cached"
			r.Members[0].Steps = append(r.Members[0].Steps, StepRecord{Step: "go:test", Status: "cached", Tests: true})
			r.Tests = &TestTotals{Total: 15, Passed: 15, Replayed: 15}
			return r
		}, want: []string{"OK test " + filepath.Base(ws) + " · type-check, 15 tests · up to date: 2 steps, 15 tests · 1.2s\n"}},
		{name: "up to date without steps", rec: func() *Record { r := base(); r.Members = nil; r.Noop = "up to date"; return r },
			want: []string{"OK build " + filepath.Base(ws) + " · up to date · 1.2s"}},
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
		{name: "notices on a green run", rec: func() *Record {
			r := base()
			r.Diagnostics = []DiagRecord{{Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Code: "notice", Message: "jk: warning: offline: no toolchain download"}}}
			return r
		}, want: []string{"W offline: no toolchain download\n"}},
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
			got := AgentVerdict(tc.rec(), tc.tr)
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
		})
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
