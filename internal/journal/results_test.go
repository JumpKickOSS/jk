package journal

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"unicode/utf8"

	"jumpkick.build/jk/protocol"
)

// The cases of the Java engine's JkResultsMarkdownTest that are language-neutral, on the neutral
// model: a member in place of a module, a step id in place of a task name, a container path and
// case in place of a class and method.

func record(status protocol.JobStatus, members []MemberRecord, diags []DiagRecord) *Record {
	r := &Record{
		Workspace: "/ws", Dir: "/ws", BuildNumber: 3, Verb: "build", DurationMs: 100, Version: "9.9",
		Trigger: "cli", State: StateFinished, Status: status, Members: members, Diagnostics: diags,
	}
	r.ExitCode = exitCode(r)
	return r
}

func member(name, status string, ms int64, steps ...StepRecord) MemberRecord {
	return MemberRecord{Member: name, Name: name, Status: status, DurationMs: ms, Steps: steps}
}

func step(name, stage, status string, ms int64) StepRecord {
	return StepRecord{Step: name, Stage: stage, Status: status, DurationMs: ms, CacheHit: status == "cached"}
}

func diag(sev protocol.Severity, member, step, code, msg string) DiagRecord {
	return DiagRecord{Member: member, Step: step, Diagnostic: protocol.Diagnostic{Severity: sev, Code: code, Message: msg}}
}

func render(r *Record, tr *TestReport) string { return Render(r, tr, RenderOptions{}) }

func mustContain(t *testing.T, md string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(md, w) {
			t.Errorf("missing %q in:\n%s", w, md)
		}
	}
}

func mustNotContain(t *testing.T, md string, not ...string) {
	t.Helper()
	for _, w := range not {
		if strings.Contains(md, w) {
			t.Errorf("unexpected %q in:\n%s", w, md)
		}
	}
}

func cases(member, stepName string, rs ...protocol.TestResult) *TestReport {
	tr := &TestReport{}
	for _, r := range rs {
		tr.Cases = append(tr.Cases, CaseRecord{Member: member, Step: stepName, Result: r})
	}
	return tr
}

func tc(container, name string, outcome protocol.TestOutcome, ms int64) protocol.TestResult {
	return protocol.TestResult{Test: protocol.TestID{Container: []string{container}, Case: name}, Outcome: outcome, DurationMs: ms}
}

func TestSuccessIsShortAndPointsAtDetails(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobSucceeded, []MemberRecord{member(".", "succeeded", 200, step("compile", "compile", "succeeded", 200))}, nil)
	md := Render(r, nil, RenderOptions{DetailsPath: "/state/runs/3/details.jsonl", ResultsPath: "/ws/target/jk-results.md"})
	if !strings.HasPrefix(md, "# jk results — OK") {
		t.Fatal(md)
	}
	mustContain(t, md, "build · #3", "exit 0", "/state/runs/3/details.jsonl", "/ws/target/jk-results.md")
	mustNotContain(t, md, "**exit", "## Failures", "## Failed steps", "## Warnings", "- failed", "- cancelled")
}

// The files are named as given, in the host's separators like the checkout above them: a Windows
// report once named them C:/… beside a checkout C:\….
func TestFilesNamedAsGiven(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ details, results string }{
		{"/state/runs/3/details.jsonl", "/ws/target/jk-results.md"},
		{`C:\state\runs\3\details.jsonl`, `C:\ws\target\jk-results.md`},
	} {
		md := Render(record(protocol.JobSucceeded, nil, nil), nil, RenderOptions{DetailsPath: c.details, ResultsPath: c.results})
		mustContain(t, md, "- This report: `"+c.results+"`\n", "- Step log (JSONL, job events): `"+c.details+"`\n")
	}
}

func TestHeaderNamesCheckoutTriggerAndSession(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobSucceeded, nil, nil)
	mustContain(t, render(r, nil), "\ncheckout: /ws · trigger: cli · jk 9.9\n")
	r.Checks = []string{"type-check", "vet"}
	mustContain(t, render(r, nil), "\ncheckout: /ws · trigger: cli · jk 9.9 · checks: type-check, vet\n")
	r.Checks = nil
	r.Trigger, r.Session = "mcp", "claude-code 3f9a"
	md := render(r, nil)
	want := "# jk results — OK\n\n**OK** · build · #3 · 100ms · exit 0\n" +
		"checkout: /ws · trigger: mcp · session: claude-code 3f9a · jk 9.9\ntokens ≈ "
	if !strings.HasPrefix(md, want) {
		t.Fatalf("got\n%s", md)
	}
}

func TestCompileErrorSurfacesFileLineAndSnippet(t *testing.T) {
	t.Parallel()
	d := diag(protocol.SeverityError, "core", "compile", "compile", "cannot find symbol")
	d.Diagnostic.Location = &protocol.Location{File: "/ws/core/Foo.java", Line: 12, Col: 5}
	d.Diagnostic.Snippet = &protocol.Snippet{Start: 11, Lines: []string{"    missing();", "    ^"}}
	r := record(protocol.JobFailed, []MemberRecord{member("core", "failed", 80, step("compile", "compile", "failed", 80))}, []DiagRecord{d})
	md := render(r, nil)
	if !strings.HasPrefix(md, "# jk results — FAIL") {
		t.Fatal(md)
	}
	mustContain(t, md, "**exit 1**", "- `core` `compile`: cannot find symbol", "## Failures", "### compile — core",
		"`core/Foo.java:12:5`", "missing();", "## Failed steps")
	mustNotContain(t, md, "**100%**")
}

const resolveExplanation = "\u203c Cannot resolve dependencies:\n" +
	"  \u2502 ch.qos.logback:logback-classic 1.5.6 depends on org.slf4j:slf4j-api [2.0.13,+\u221e)\n" +
	"  \u2502 The project depends on ch.qos.logback:logback-classic 1.5.6\n" +
	"  \u2502 Therefore, not org.slf4j:slf4j-api [2.0.13,+\u221e) and the project cannot be resolved\n" +
	"  \u2502 The project depends on org.slf4j:slf4j-api 1.7.36\n" +
	"  \u2502 Therefore, the project's requirements cannot be resolved\n" +
	"\n" +
	"Suggestions:\n" +
	"  \u2022 Relax or remove the project constraint on ch.qos.logback:logback-classic\n" +
	"  \u2022 Relax or remove the project constraint on org.slf4j:slf4j-api\n"

func whyOf(md string) string {
	i := strings.Index(md, "Diagnostics: ")
	if i < 0 {
		i = strings.Index(md, "## Files")
	}
	return md[:i]
}

func TestVerbatimWhyLineCarriesTheWholeExplanation(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobFailed, []MemberRecord{member("app", "failed", 300, step("resolve", "resolve", "failed", 300))},
		[]DiagRecord{diag(protocol.SeverityError, "app", "resolve", "verbatim", resolveExplanation)})
	why := whyOf(render(r, nil))
	mustContain(t, why,
		"- `app` `resolve`: \u203c Cannot resolve dependencies:\n"+
			"    \u2502 ch.qos.logback:logback-classic 1.5.6 depends on org.slf4j:slf4j-api [2.0.13,+\u221e)\n",
		"    \u2502 Therefore, the project's requirements cannot be resolved\n",
		"\n\n  Suggestions:\n    \u2022 Relax or remove the project constraint on ch.qos.logback:logback-classic\n"+
			"    \u2022 Relax or remove the project constraint on org.slf4j:slf4j-api\n")
}

func TestLongExplanationLineWrapsUnderItsRail(t *testing.T) {
	t.Parallel()
	chain := "  \u2502 " + strings.Repeat("org.example.group:an-artifact-with-a-long-name 1.0.0 depends on ", 3) + "org.example:leaf [1.0,2.0)"
	r := record(protocol.JobFailed, nil, []DiagRecord{diag(protocol.SeverityError, "app", "resolve", "verbatim", "\u203c Cannot resolve dependencies:\n"+chain+"\n")})
	why := whyOf(render(r, nil))
	var rail, hang bool
	for _, l := range strings.Split(why, "\n") {
		if utf8.RuneCountInString(l) > maxWhyWrap+2 {
			t.Errorf("line past the wrap: %q", l)
		}
		rail = rail || strings.HasPrefix(l, "    \u2502 org.example.group")
		hang = hang || (strings.HasPrefix(l, "      ") && strings.HasSuffix(l, "org.example:leaf [1.0,2.0)"))
	}
	if !rail || !hang {
		t.Errorf("rail %v hang %v:\n%s", rail, hang, why)
	}
}

func TestUnbreakableTokenInWrappedRemainderIsWrittenWhole(t *testing.T) {
	t.Parallel()
	url := "https://repo.example.org/maven2/" + strings.Repeat("segment/", 20) + "artifact-1.0.0.pom"
	line := "  \u2502 Resolution budget exceeded: no decision advanced for 120 s while reading the dependencies of" +
		" org.slf4j:slf4j-api:jar:@2.0.18 (after 113 completed); waiting on " + url + " (120 s)"
	r := record(protocol.JobFailed, nil, []DiagRecord{diag(protocol.SeverityError, "app", "resolve", "verbatim", "\u203c Cannot resolve dependencies:\n"+line+"\n")})
	lines := strings.Split(strings.TrimRight(whyOf(render(r, nil)), "\n"), "\n")
	if len(lines) >= 12 {
		t.Errorf("%d lines", len(lines))
	}
	found := false
	for _, l := range lines {
		if strings.HasPrefix(l, "      ") && strings.Contains(l, url) {
			found = true
		}
		if l != "" && strings.TrimSpace(l) == "" {
			t.Errorf("blank-but-not-empty line %q", l)
		}
	}
	if !found {
		t.Errorf("url not whole on a hanging line:\n%s", strings.Join(lines, "\n"))
	}
}

func TestLauncherFailureIsAFailedStepNotARedTest(t *testing.T) {
	t.Parallel()
	msg := "test discovery exited 70 before any test ran — the test engine failed to discover tests\n" +
		"engine: junit-jupiter\n\nFix: `jk why org.junit.jupiter:junit-jupiter-api` names who asked for each version"
	d := diag(protocol.SeverityError, "app", "test", "test-launcher", msg)
	d.Diagnostic.Stack = "runner: test discovery failed\n  caused by: missing method"
	r := record(protocol.JobFailed, []MemberRecord{member("app", "failed", 900, step("test", "test", "failed", 900))}, []DiagRecord{d})
	md := render(r, nil)
	mustContain(t, md, "- `app` `test`: test discovery exited 70 before any test ran — the test engine failed to discover tests",
		"### test — app", "`jk why org.junit.jupiter:junit-jupiter-api`", "runner: test discovery failed", "## Failed steps")
	mustNotContain(t, md, "Tests:", "## Tests")
}

func TestTestFailureUsesIdentityAndStack(t *testing.T) {
	t.Parallel()
	d := diag(protocol.SeverityError, "core", "test", "test-failure", "expected: <1> but was: <2>")
	d.Diagnostic.Exception = "org.opentest4j.AssertionFailedError"
	d.Diagnostic.Test = &protocol.TestID{Container: []string{"com.acme.FooTest"}, Case: "bar"}
	d.Diagnostic.Stack = "at com.acme.FooTest.bar(FooTest.java:9)\nat java.base/..."
	d.Diagnostic.Location = &protocol.Location{File: "FooTest.java", Line: 9}
	r := record(protocol.JobFailed, []MemberRecord{member("core", "failed", 400, step("test", "test", "failed", 400))}, []DiagRecord{d})
	r.Tests = &TestTotals{Total: 10, Passed: 9, Failed: 1}
	md := render(r, nil)
	mustContain(t, md, "**exit 1**", "- `core` `test`: expected: <1> but was: <2>", "Tests: **1 failed**, 9 passed (10 total)",
		"## Failures", "### Tests", "`core :: com.acme.FooTest.bar` — org.opentest4j.AssertionFailedError", "expected: <1> but was: <2>")
}

func TestTestStepFarLongerThanItsTestsShowsBesideTheirTime(t *testing.T) {
	t.Parallel()
	tr := cases("app", "test", tc("com.acme.WebTest", "a()", protocol.TestPassed, 1000), tc("com.acme.DbTest", "b()", protocol.TestPassed, 1600))
	slow := StepRecord{Step: "test", Status: "succeeded", DurationMs: 27300, Tests: true}
	fast := StepRecord{Step: "test", Status: "succeeded", DurationMs: 3100, Tests: true}
	mustContain(t, render(record(protocol.JobSucceeded, []MemberRecord{member("app", "succeeded", 0, slow)}, nil), tr), "_took 2.6s (test 27.3s)_")
	md := render(record(protocol.JobSucceeded, []MemberRecord{member("app", "succeeded", 0, fast)}, nil), tr)
	mustContain(t, md, "_took 2.6s_")
	mustNotContain(t, md, "(test ")
}

func TestTestDetailsFoldContainerTableAndSkipDiagDuplicate(t *testing.T) {
	t.Parallel()
	fail := tc("com.acme.FooTest", "bar()", protocol.TestFailed, 12)
	fail.Message, fail.Stack = "expected: <1> but was: <2>", "at com.acme.FooTest.bar(FooTest.java:9)"
	tr := cases("core", "test", fail, tc("com.acme.FooTest", "ok()", protocol.TestPassed, 4), tc("com.acme.other.BarTest", "pending()", protocol.TestSkipped, 0))
	d := diag(protocol.SeverityError, "core", "test", "test-failure", "expected: <1> but was: <2>")
	d.Diagnostic.Test = &protocol.TestID{Container: []string{"com.acme.FooTest"}, Case: "bar()"}
	r := record(protocol.JobFailed, []MemberRecord{member("core", "failed", 400, StepRecord{Step: "test", Status: "failed", DurationMs: 400, Tests: true})}, []DiagRecord{d})
	md := render(r, tr)
	mustContain(t, md, "## Tests", "| Container | Fail | Skip | Pass | Total |", "| com.acme.FooTest | 1 | 0 | 1 | 2 |",
		"| com.acme.other.BarTest | 0 | 1 | 0 | 1 |", "### Failed tests", "`bar()`", "_took 12ms_", "**67%** pass")
	mustNotContain(t, md, "**100%** pass", "### Tests", "`core :: com.acme.FooTest.bar()`")
}

func TestMemoryWaitAndHeapRetryNamedOncePerStep(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobSucceeded, nil, []DiagRecord{
		diag(protocol.SeverityWarning, "", "test", "memory-wait", "waited 12s for memory"),
		diag(protocol.SeverityWarning, "", "test", "memory-wait", "waited 1s for memory"),
		diag(protocol.SeverityWarning, "", "compile", "heap-retry", "retried with 256 MiB heap after running out of 128 MiB"),
	})
	md := render(r, nil)
	mustContain(t, md, "- `test` waited 12s for memory\n", "- `compile` retried with 256 MiB heap after running out of 128 MiB\n")
	mustNotContain(t, md, "waited 1s for memory")
	if strings.Index(md, "waited 12s") > strings.Index(md, "retried with 256") {
		t.Error("order")
	}
}

func TestWarningsAndCancelledShowUp(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobCancelled, nil, []DiagRecord{diag(protocol.SeverityWarning, "", "compile", "compile", "deprecated API")})
	r.Job, r.Commit = 7, "abc123"
	md := render(r, nil)
	if !strings.HasPrefix(md, "# jk results — CANCELLED") {
		t.Fatal(md)
	}
	mustContain(t, md, "**exit 130**", "- cancelled", "## Warnings", "deprecated API", "jid 7", "commit: abc123")
	mustNotContain(t, md, "## Failed steps")
}

func TestLockNotesHaveTheirOwnSectionApartFromTheWarningsCap(t *testing.T) {
	t.Parallel()
	var ds []DiagRecord
	for i := 0; i < maxWarnings+5; i++ {
		ds = append(ds, diag(protocol.SeverityWarning, ".", "resolve", "lock-override", fmt.Sprintf("com.foo:m%d 1.0: tests use the main version", i)))
	}
	note := "lib locks its own versions of 1 dependency: com.foo:leaf 1.0 (workspace 2.0)"
	ds = append(ds, diag(protocol.SeverityWarning, ".", "resolve", "lock-note", note))
	md := render(record(protocol.JobSucceeded, nil, ds), nil)
	mustContain(t, md, "## Lock notes\n\n- "+note+"\n", "Diagnostics: 25 warnings, 1 lock note")
	if !(strings.Index(md, "## Lock notes") < strings.Index(md, "## Warnings") && strings.Index(md, "## Warnings") < strings.Index(md, "- _+5 more")) {
		t.Errorf("order:\n%s", md)
	}
}

// A warning whose message names a few of its members and counts the rest lists them all.
func TestAWarningListsEveryMemberOfItsData(t *testing.T) {
	t.Parallel()
	counts := diag(protocol.SeverityWarning, "", "", "core:lock", "each version of aa, bb, cc and 1 more was chosen anew")
	counts.Diagnostic.Data = []byte(`{"members":["aa","bb","cc","dd"]}`)
	names := diag(protocol.SeverityWarning, "", "", "core:lock", "each version of ee was chosen anew")
	names.Diagnostic.Data = []byte(`{"members":["ee"]}`)
	md := render(record(protocol.JobSucceeded, nil, []DiagRecord{counts, names}), nil)
	mustContain(t, md, "- each version of aa, bb, cc and 1 more was chosen anew (members: aa, bb, cc, dd)\n", "- each version of ee was chosen anew\n")
}

func TestLongWarningIsCappedOnOneLine(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	b.WriteString("org.example:bom-a:1.0 wins over org.example:bom-b:1.0 on 9 members:")
	for i := 0; i < 9; i++ {
		fmt.Fprintf(&b, " com.example.group:artifact-%d 2.0.0 over 1.0.0,", i)
	}
	b.WriteString(" and more; the highest version wins")
	md := render(record(protocol.JobSucceeded, nil, []DiagRecord{diag(protocol.SeverityWarning, "", "resolve", "bom-override", b.String())}), nil)
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "- `resolve`") {
			if !strings.HasSuffix(l, "…") || !strings.Contains(l, "com.example.group:artifact-0 2.0.0 over 1.0.0") ||
				utf8.RuneCountInString(l) > maxWarningLine+len("- `resolve` …") {
				t.Errorf("line %q", l)
			}
			return
		}
	}
	t.Fatal(md)
}

func TestExtraErrorsAreCapped(t *testing.T) {
	t.Parallel()
	var ds []DiagRecord
	for i := 0; i < 50; i++ {
		ds = append(ds, diag(protocol.SeverityError, "", "compile", "compile", fmt.Sprintf("e%d", i)))
	}
	md := render(record(protocol.JobFailed, nil, ds), nil)
	mustContain(t, md, "_+10 more errors — see `details.jsonl`._")
	if n := strings.Count(md, "### compile"); n != 1 {
		t.Errorf("%d headers", n)
	}
}

func TestSingleFailureInLargeSuiteIsNotAHundredPercent(t *testing.T) {
	t.Parallel()
	rs := []protocol.TestResult{tc("com.acme.FooTest", "boom()", protocol.TestFailed, 1)}
	for i := 0; i < 200; i++ {
		rs = append(rs, tc("com.acme.FooTest", fmt.Sprintf("ok%d()", i), protocol.TestPassed, 1))
	}
	r := record(protocol.JobFailed, []MemberRecord{member("core", "failed", 400, StepRecord{Step: "test", Status: "failed", DurationMs: 400, Tests: true})}, nil)
	md := render(r, cases("core", "test", rs...))
	mustContain(t, md, "**1 failed**", "**99%** pass")
	mustNotContain(t, md, "**100%** pass")
}

func TestTestStepCrashIsNotACleanHundredPercent(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobFailed, []MemberRecord{member("web", "failed", 80, StepRecord{Step: "test", Status: "failed", DurationMs: 44, Tests: true})},
		[]DiagRecord{diag(protocol.SeverityError, "web", "test", "exception", `Illegal char <:> at index 24: C:\a\bin C:\b\bin`)})
	md := render(r, cases("web", "test", tc("com.acme.FooTest", "ok()", protocol.TestPassed, 4)))
	if !strings.HasPrefix(md, "# jk results — FAIL") {
		t.Fatal(md)
	}
	mustContain(t, md, "**exit 1**", "- `web` `test`: Illegal char <:> at index 24: C:\\a\\bin C:\\b\\bin", "**test failed**", "## Failures", "## Failed steps")
	mustNotContain(t, md, "**100%** pass", "No failures for")
}

func TestWorkspaceFailedMemberIsListed(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobFailed, []MemberRecord{
		member("core", "failed", 80, step("compile", "compile", "failed", 80)),
		member("app", "succeeded", 20, step("compile", "compile", "succeeded", 20)),
	}, nil)
	md := render(r, nil)
	mustContain(t, md, "**exit 1**", "- `core` `compile` failed", "Members: 2 (**1 failed**)", "## Members", "| core | FAIL |", "## Failed steps")
}

func TestFailedRunWithNoStepsStillNamesTheExit(t *testing.T) {
	t.Parallel()
	md := render(record(protocol.JobFailed, nil, nil), nil)
	mustContain(t, md, "**exit 1**", "- failed (exit 1)")
	mustNotContain(t, md, "**100%**", "## Failed steps")
}

func TestFailedRunWithNoFailedStepNamesItsRunLevelErrorElseItsWarning(t *testing.T) {
	t.Parallel()
	wait := diag(protocol.SeverityWarning, ".", "test", "memory-wait", "waited 1s")
	dropped := diag(protocol.SeverityWarning, ".", "test", "tag-excluded", "dropped")
	verdict := diag(protocol.SeverityError, "", "", "run-error", "no test containers matched")
	v := newView(record(protocol.JobFailed, nil, []DiagRecord{wait, dropped, verdict}), &TestReport{})
	if got := v.whyLines(); len(got) != 1 || got[0] != "no test containers matched" {
		t.Errorf("%q", got)
	}
	v = newView(record(protocol.JobFailed, nil, []DiagRecord{wait, dropped}), &TestReport{})
	if got := v.whyLines(); len(got) != 1 || got[0] != "`ws` `test`: dropped" {
		t.Errorf("%q", got)
	}
}

// A cancelled run says who cancelled it when the daemon recorded that.
func TestCancelledRunNamesWhoCancelledIt(t *testing.T) {
	t.Parallel()
	v := newView(record(protocol.JobCancelled, nil, nil), &TestReport{})
	if got := v.whyLines(); len(got) != 1 || got[0] != "cancelled" {
		t.Errorf("%q", got)
	}
	r := record(protocol.JobCancelled, nil, nil)
	r.Error = &protocol.ErrorObject{Code: -32800, Message: "the daemon was stopped"}
	if got := newView(r, &TestReport{}).whyLines(); len(got) != 1 || got[0] != "cancelled: the daemon was stopped" {
		t.Errorf("%q", got)
	}
}

func TestCachedStepsDoNotBuryAFailedStep(t *testing.T) {
	t.Parallel()
	var steps []StepRecord
	for i := 0; i < 45; i++ {
		steps = append(steps, step(fmt.Sprintf("compile-%d", i), "compile", "cached", 0))
	}
	steps = append(steps, step("test", "test", "failed", 40))
	md := render(record(protocol.JobFailed, []MemberRecord{member(".", "failed", 40, steps...)}, nil), nil)
	mustContain(t, md, "## Failed steps", "`test`", "| FAILED |", "45 steps cached.", "- `.` `test` failed")
	mustNotContain(t, md, "| CACHED |", "`compile-0`")
}

func TestPassingTestsDoNotGreenAFailedCompile(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobFailed, []MemberRecord{member("core", "failed", 80, step("compile", "compile", "failed", 80))}, nil)
	md := render(r, cases("core", "test", tc("com.acme.FooTest", "ok()", protocol.TestPassed, 4)))
	mustContain(t, md, "**exit 1**", "- `core` `compile` failed", "Recorded tests passed", "Tests: 1 passed (1 total)")
	mustNotContain(t, md, "**100%** pass", "No failures for")
}

func TestStoppedStepsAndMembersInAFailedRun(t *testing.T) {
	t.Parallel()
	r := record(protocol.JobFailed, []MemberRecord{
		member("a", "failed", 80, step("compile", "compile", "failed", 80)),
		member("b", "cancelled", 70, step("test", "test", "cancelled", 70)),
	}, []DiagRecord{
		diag(protocol.SeverityError, "a", "compile", "compile", "boom"),
		diag(protocol.SeverityError, "b", "test", "cancelled", "`test` was stopped"),
	})
	md := render(r, nil)
	mustContain(t, md, "_1 step stopped by the failure._", "Members: 2 (**1 failed**, 1 skipped)", "| b | SKIPPED |", "Diagnostics: **1 error**")
	mustNotContain(t, md, "was stopped", "| CANCELLED |")
}

func TestGuardsSection(t *testing.T) {
	t.Parallel()
	clean := record(protocol.JobSucceeded, []MemberRecord{member(".", "succeeded", 1, step("guard", "", "succeeded", 1), step("guard-docs", "", "cached", 0))}, nil)
	mustContain(t, render(clean, nil), "## Guards\n\nGuards: clean · 2 checks (1 cached)\n")
	g := diag(protocol.SeverityError, ".", "guard", "no-sleep", "src/A.java: Thread.sleep in a test\n  Why: sleeps make tests slow\n  Instead: use a clock")
	g.Diagnostic.Location = &protocol.Location{File: "src/A.java", Line: 4}
	red := record(protocol.JobFailed, []MemberRecord{member(".", "failed", 1, step("guard", "", "failed", 1))}, []DiagRecord{g})
	md := render(red, nil)
	mustContain(t, md, "**1 rule broken** (1 site)", "### no-sleep — sleeps make tests slow  (1 site)", "- `src/A.java:4`  Thread.sleep in a test\n  → use a clock\n")
	mustNotContain(t, md, "## Failures")
}

func TestIncompleteRecord(t *testing.T) {
	t.Parallel()
	r := record("", []MemberRecord{member("lib", "", 0, StepRecord{Step: "compile", Status: StatusInterrupted, DurationMs: 0})}, nil)
	r.State, r.IncompleteReason = StateIncomplete, "the daemon stopped before the job finished"
	md := render(r, nil)
	if !strings.HasPrefix(md, "# jk results — INCOMPLETE") {
		t.Fatal(md)
	}
	mustContain(t, md, "- `lib` `compile` interrupted", "| INTERRUPTED |")
	mustNotContain(t, md, "exit 0")
	r.Members = nil
	mustContain(t, render(r, nil), "- the daemon stopped before the job finished")
}

func TestTokensLineSizesTheWholeFile(t *testing.T) {
	t.Parallel()
	md := render(record(protocol.JobSucceeded, nil, nil), nil)
	i := strings.Index(md, tokensLabel)
	var n int
	fmt.Sscanf(md[i+len(tokensLabel):], "%d", &n)
	if want := int(math.Ceil(float64(utf8.RuneCountInString(md)) / charsPerToken)); n != want {
		t.Errorf("tokens %d, want %d", n, want)
	}
}

func TestByteBudgetCutsHonestly(t *testing.T) {
	t.Parallel()
	var ds []DiagRecord
	for i := 0; i < 200; i++ {
		d := diag(protocol.SeverityError, "core", "compile", "compile", fmt.Sprintf("error %d: %s", i, strings.Repeat("x", 1500)))
		ds = append(ds, d)
	}
	for i := 0; i < 30; i++ {
		ds = append(ds, diag(protocol.SeverityWarning, "core", "compile", "compile", fmt.Sprintf("warning %d", i)))
	}
	var members []MemberRecord
	for i := 0; i < 30; i++ {
		members = append(members, member(fmt.Sprintf("m%d", i), "failed", 10, step("compile", "compile", "failed", 10)))
	}
	r := record(protocol.JobFailed, members, ds)
	for _, budget := range []int{4 << 10, 8 << 10, 16 << 10, 48 << 10} {
		md := Render(r, nil, RenderOptions{MaxBytes: budget})
		if len(md) > budget {
			t.Errorf("budget %d: %d bytes", budget, len(md))
		}
		mustContain(t, md, "# jk results — FAIL", "## Files")
		if !strings.Contains(md, "more errors — see `details.jsonl`") && !strings.Contains(md, "Left out to keep this file under") {
			t.Errorf("budget %d: no honest cut:\n%s", budget, md)
		}
	}
	md := Render(r, nil, RenderOptions{MaxBytes: 8 << 10})
	mustContain(t, md, "_Left out to keep this file under 8 KiB: ")
}

func TestFmtDuration(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		ms   int64
		want string
	}{{0, "0ms"}, {640, "640ms"}, {4200, "4.2s"}, {59_949, "59.9s"}, {185_000, "3m 05s"}, {-1, ""}} {
		if got := fmtDuration(c.ms); got != c.want {
			t.Errorf("%d: %q want %q", c.ms, got, c.want)
		}
	}
}

func TestClipStackKeepsTheTestFrame(t *testing.T) {
	t.Parallel()
	var lines []string
	lines = append(lines, "AssertionError: boom")
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("at org.framework.Deep%d.call(Deep.java:%d)", i, i))
	}
	lines = append(lines, "at org.assertj.Assert.isEqualTo(Assert.java:1)", "at com.acme.FooTest.bar(FooTest.java:9)", "at runner.Main(Main.java:1)")
	got := clipStack(strings.Join(lines, "\n"), &protocol.TestID{Container: []string{"com.acme.FooTest"}, Case: "bar()"}, maxStackLines)
	mustContain(t, got, "at com.acme.FooTest.bar(FooTest.java:9)", "at org.assertj.Assert.isEqualTo", "… 1 frame")
	if n := strings.Count(got, "\n") + 1; n > maxStackLines+2 {
		t.Errorf("%d lines", n)
	}
}

// What a person sees only under -v (notes, notice and info diagnostics) an agent reads in the
// results file whatever the flags: the human gate never thins the agent channel.
func TestNotesSectionKeepsWhatHumansSeeOnlyUnderVerbose(t *testing.T) {
	t.Parallel()
	ds := []DiagRecord{
		diag(protocol.SeverityInfo, ".", "test", "test-runtime", "tests run on runtime-25: app"),
		diag(protocol.SeverityNotice, ".", "guard", "guards", "3 rules, all clean\nsecond line"),
		diag(protocol.SeverityWarning, ".", "compile", "compile", "deprecated API"),
	}
	r := record(protocol.JobSucceeded, nil, ds)
	r.Notes = []string{"wrote jk-lock.toml", "registry.example.org is rate-limiting this network (HTTP 429) (1 refusal)"}
	md := render(r, nil)
	mustContain(t, md, "## Notes\n\n- wrote jk-lock.toml\n- registry.example.org is rate-limiting this network (HTTP 429) (1 refusal)\n",
		"- `test` tests run on runtime-25: app\n", "- `guard` 3 rules, all clean\n", "## Warnings")
	if i := strings.Index(md, "## Notes"); i < strings.Index(md, "## Warnings") || strings.Contains(md[i:], "deprecated API") {
		t.Errorf("a warning stays in Warnings, ahead of the notes:\n%s", md)
	}
	var many []string
	for i := 0; i < maxNoteLines+3; i++ {
		many = append(many, fmt.Sprintf("note %d", i))
	}
	r = record(protocol.JobSucceeded, nil, nil)
	r.Notes = many
	mustContain(t, render(r, nil), "- note 19\n- _+3 more — see `details.jsonl`._")
}
