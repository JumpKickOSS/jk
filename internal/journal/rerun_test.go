package journal

import (
	"reflect"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

// five is a failed test run of five members, alpha to epsilon, each with a test step; members
// named in failed failed, the rest passed.
func five(verb string, failed ...string) *Record {
	r := &Record{Workspace: "/w", Verb: verb, State: StateFinished, Status: protocol.JobFailed, ExitCode: 4}
	for _, m := range []string{"alpha", "beta", "gamma", "delta", "epsilon"} {
		st, step := "succeeded", StepRecord{Step: "go:test", Status: "succeeded", Tests: true}
		for _, f := range failed {
			if f == m {
				st, step.Status = "failed", "failed"
			}
		}
		r.Members = append(r.Members, MemberRecord{Member: m, Name: "example.com/" + m, Status: st,
			Steps: []StepRecord{{Step: "go:build", Status: "succeeded"}, step}})
	}
	return r
}

// inSuites is r asked for with the test selection t.
func inSuites(r *Record, t protocol.TestSelection) *Record {
	r.Request = &protocol.BuildRequest{Tests: &t}
	return r
}

func failedCase(member string, container []string, cs string) CaseRecord {
	return CaseRecord{Member: member, Step: "go:test", Result: protocol.TestResult{
		Test: protocol.TestID{Container: container, Case: cs}, Outcome: protocol.TestFailed, Message: "wrong"}}
}

// selected is c with the selector its pack gave it.
func selected(c CaseRecord, container, cs string) CaseRecord {
	c.Result.Selector = &protocol.TestSelector{Container: container, Case: cs}
	return c
}

func failedCases(cs ...CaseRecord) *TestReport { return &TestReport{Cases: cs} }

func TestRerun(t *testing.T) {
	t.Parallel()
	compileError := func(r *Record, member string) *Record {
		for i := range r.Members {
			if r.Members[i].Member == member {
				r.Members[i].Status = "failed"
				r.Members[i].Steps[0].Status = "failed"
				r.Members[i].Steps[1] = StepRecord{Step: "go:test", Status: "skipped", Label: "dependency " + member + ":go:build failed"}
			}
		}
		r.ExitCode = 1
		r.Diagnostics = append(r.Diagnostics, diagAt(member, "go:build", member+"/x.go", 3, 1, "undefined: y"))
		return r
	}
	long := strings.Repeat("x", 120)
	tests := []struct {
		name string
		rec  *Record
		tr   *TestReport
		want *protocol.Rerun
	}{
		{name: "a passing run says nothing", rec: func() *Record { r := five("test"); r.Status = protocol.JobSucceeded; return r }()},
		{name: "a cancelled run says nothing", rec: func() *Record { r := five("test", "beta"); r.Status = protocol.JobCancelled; return r }()},
		{name: "an interrupted run says nothing", rec: func() *Record { r := five("test", "beta"); r.State = StateIncomplete; return r }()},
		{name: "a verb that judges no code says nothing", rec: five("install", "beta"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf"))},
		{name: "one member's failed test", rec: five("test", "beta"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"example.com/beta#TestHalf"},
				Command: "jk test -S example.com/beta#TestHalf"}},
		{name: "a case whose name holds a masked value runs with its container", rec: five("test", "beta"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "Test***Half")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Wider: true, Tests: []string{"example.com/beta"},
				Command: "jk test -S example.com/beta"}},
		{name: "a container whose name holds one is run by the same call", rec: five("test", "beta"),
			tr:   failedCases(failedCase("beta", []string{"example.com/***"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}}},
		{name: "a build's failed tests rerun through test", rec: five("build", "beta", "delta"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf"), failedCase("delta", []string{"example.com/delta"}, "TestX"),
				failedCase("delta", []string{"example.com/delta"}, "TestX")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta", "delta"},
				Tests: []string{"example.com/beta#TestHalf", "example.com/delta#TestX"}, Command: "jk test -S example.com/beta#TestHalf,example.com/delta#TestX"}},
		// Not a test's failure: no call; the same call again is as cheap, as what passed replays.
		{name: "a compile error names the member and no call", rec: compileError(five("build"), "alpha"),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"alpha"}}},
		{name: "a compile error beside a failed test: no call", rec: compileError(five("test", "beta"), "alpha"),
			tr:   failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"alpha", "beta"}}},
		{name: "a failed test step with no failed case: no call", rec: five("test", "beta"),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}}},
		{name: "a failed test step with no failed case beside one with: no call", rec: five("test", "beta", "delta"),
			tr:   failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta", "delta"}}},
		{name: "an error beside a failed test in its member: no call", rec: func() *Record {
			r := five("test", "beta")
			r.Diagnostics = []DiagRecord{diagAt("beta", "go:test", "beta/other_test.go", 4, 2, "undefined: z")}
			return r
		}(), tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}}},
		{name: "a failed member's non-test step: no call", rec: func() *Record {
			r := five("test", "beta")
			r.Members[1].Steps[0].Status = "failed"
			return r
		}(), tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}}},
		// A nested container's case cannot be named in its outermost one: the container is.
		{name: "a nested case names its outermost container", rec: five("test", "beta"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta", "TestTable"}, "row_2")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"example.com/beta"}, Wider: true,
				Command: "jk test -S example.com/beta"}},
		// A selection crosses containers with cases: one whole container makes every one whole.
		{name: "beside a whole container every container is whole", rec: five("test", "beta", "gamma"),
			tr: failedCases(failedCase("beta", []string{"example.com/beta", "TestTable"}, "row_2"), failedCase("gamma", []string{"example.com/gamma"}, "TestG")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta", "gamma"}, Tests: []string{"example.com/beta", "example.com/gamma"}, Wider: true,
				Command: "jk test -S example.com/beta,example.com/gamma"}},
		{name: "too many cases name their containers", rec: five("test", "beta"),
			tr:   failedCases(failedCase("beta", []string{"c"}, long+"1"), failedCase("beta", []string{"c"}, long+"2")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"c"}, Wider: true, Command: "jk test -S c"}},
		{name: "too many containers: no call", rec: five("test", "beta"),
			tr:   failedCases(failedCase("beta", []string{long + "1"}, "a"), failedCase("beta", []string{long + "2"}, "b")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}}},
		{name: "a failed test reported only as a diagnostic", rec: func() *Record {
			r := five("test", "beta")
			r.Diagnostics = []DiagRecord{{Member: "beta", Step: "go:test", Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError,
				Code: "test-failure", Message: "boom", Test: &protocol.TestID{Container: []string{"com.acme.CartTest"}, Case: "totals()"}}}}
			return r
		}(), want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartTest#totals()"},
			Command: "jk test -S 'com.acme.CartTest#totals()'"}}, // a shell reads parentheses
		// Stopped by another's failure (--fail-fast): neither passed nor failed.
		{name: "a stopped member is neither", rec: func() *Record {
			r := five("test", "beta")
			r.Members[2].Status = "cancelled"
			return r
		}(), tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta"}, Tests: []string{"example.com/beta#TestHalf"},
				Command: "jk test -S example.com/beta#TestHalf"}},
		{name: "one member's compile error says nothing", rec: func() *Record {
			r := compileError(five("build"), "alpha")
			r.Members = r.Members[:1]
			return r
		}()},
		{name: "one member's failed test gets its call", rec: func() *Record { r := five("test", "alpha"); r.Members = r.Members[:1]; return r }(),
			tr: failedCases(failedCase("alpha", []string{"example.com/alpha"}, "TestA")),
			want: &protocol.Rerun{Members: 1, Failed: []string{"alpha"}, Tests: []string{"example.com/alpha#TestA"},
				Command: "jk test -S example.com/alpha#TestA"}},
		// A pack's selector names a case its container's first level does not (a test file
		// below a package): the file, with the case where the runner selects it.
		{name: "a selector names the file and the case", rec: five("test", "beta"),
			tr: failedCases(selected(failedCase("beta", []string{"@w/beta", "retry"}, "doubles"), "beta/test/retry.test.ts", "doubles")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"beta/test/retry.test.ts#doubles"},
				Command: "jk test -S beta/test/retry.test.ts#doubles"}},
		// A failed invocation of a template: the selection reaches the template, and says so.
		{name: "a selector wider than its case", rec: five("test", "beta"),
			tr: failedCases(selected(failedCase("beta", []string{"com.acme.CartTest", "adds(int)"}, "same (2)"), "com.acme.CartTest", "adds")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartTest#adds"}, Wider: true,
				Command: "jk test -S com.acme.CartTest#adds"}},
		{name: "a case name with spaces is quoted on the command line", rec: five("test", "beta"),
			tr: failedCases(selected(failedCase("beta", []string{"@w/beta", "retry"}, "backoff doubles"), "beta/test/retry.test.ts", "backoff doubles"),
				selected(failedCase("beta", []string{"@w/beta", "beta/test/sig.test.ts"}, "it's late"), "beta/test/sig.test.ts", "it's late")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"},
				Tests:   []string{"beta/test/retry.test.ts#backoff doubles", "beta/test/sig.test.ts#it's late"},
				Command: `jk test -S 'beta/test/retry.test.ts#backoff doubles,beta/test/sig.test.ts#it'\''s late'`}},
		{name: "a selector without a case names its file whole, and so every file", rec: five("test", "beta"),
			tr: failedCases(selected(failedCase("beta", []string{"@w/beta", "a.test.js"}, "(test file)"), "beta/a.test.js", ""),
				selected(failedCase("beta", []string{"@w/beta", "b.test.js"}, "x"), "beta/b.test.js", "x")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"beta/a.test.js", "beta/b.test.js"}, Wider: true,
				Command: "jk test -S beta/a.test.js,beta/b.test.js"}},
		// A case no selection reaches (its pack's runner cannot be scoped): the member-wide offer,
		// never a call that would run nothing.
		{name: "an empty selector: no call", rec: five("test", "beta", "gamma"),
			tr: failedCases(failedCase("gamma", []string{"example.com/gamma"}, "TestG"),
				CaseRecord{Member: "beta", Step: "node:test", Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"@w/beta", "spec.ts"}, Case: "x"},
					Outcome: protocol.TestFailed, Selector: &protocol.TestSelector{}}}),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta", "gamma"}}},
		{name: "a diagnostic's case takes its record's selector", rec: func() *Record {
			r := five("test", "beta")
			r.Diagnostics = []DiagRecord{{Member: "beta", Step: "node:test", Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityError,
				Code: "test-failure", Message: "boom", Test: &protocol.TestID{Container: []string{"@w/beta", "retry"}, Case: "doubles"}}}}
			return r
		}(), tr: failedCases(selected(failedCase("beta", []string{"@w/beta", "retry"}, "doubles"), "beta/test/retry.test.ts", "doubles")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"beta/test/retry.test.ts#doubles"},
				Command: "jk test -S beta/test/retry.test.ts#doubles"}},
		// A selection finds a test only in the suites its run is of: the rerun chooses the run's.
		{name: "a named suite's failed test", rec: inSuites(five("test", "beta"), protocol.TestSelection{Suites: []string{"integration"}}),
			tr: failedCases(failedCase("beta", []string{"com.acme.CartIT"}, "totals")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartIT#totals"},
				Command: "jk test -s integration -S com.acme.CartIT#totals"}},
		{name: "failures in the default suite and a named one", rec: inSuites(five("test", "beta", "gamma"), protocol.TestSelection{Suites: []string{"test", "integration"}}),
			tr: failedCases(failedCase("beta", []string{"com.acme.CartIT"}, "totals"), failedCase("gamma", []string{"com.acme.TaxTest"}, "rounds")),
			want: &protocol.Rerun{Members: 5, Passed: 3, Failed: []string{"beta", "gamma"}, Tests: []string{"com.acme.CartIT#totals", "com.acme.TaxTest#rounds"},
				Command: "jk test -s test,integration -S com.acme.CartIT#totals,com.acme.TaxTest#rounds"}},
		{name: "every suite", rec: inSuites(five("test", "beta"), protocol.TestSelection{AllSuites: true}),
			tr: failedCases(failedCase("beta", []string{"com.acme.CartIT"}, "totals")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartIT#totals"},
				Command: "jk test -A -S com.acme.CartIT#totals"}},
		{name: "the guard's suites", rec: inSuites(five("test", "beta"), protocol.TestSelection{Guard: true}),
			tr: failedCases(failedCase("beta", []string{"com.acme.CartIT"}, "totals")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartIT#totals"},
				Command: "jk test -g -S com.acme.CartIT#totals"}},
		{name: "a selection that chose no suite", rec: inSuites(five("test", "beta"), protocol.TestSelection{Containers: []string{"com.acme.CartTest"}}),
			tr: failedCases(failedCase("beta", []string{"com.acme.CartTest"}, "totals")),
			want: &protocol.Rerun{Members: 5, Passed: 4, Failed: []string{"beta"}, Tests: []string{"com.acme.CartTest#totals"},
				Command: "jk test -S com.acme.CartTest#totals"}},
		{name: "a run-level failure blames no member", rec: func() *Record {
			r := five("build")
			r.Error = &protocol.ErrorObject{Message: "jk.toml: unknown key"}
			return r
		}()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Rerun(tc.rec, tc.tr)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Rerun:\n got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// The verdict's NEXT line and the results file's Next line say the same rerun, each in its
// reader's form of the call: the build tool's arguments, the command line.
func TestRerunWords(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		rec           *Record
		tr            *TestReport
		verdict, file string // "" wants no line
	}{
		{name: "failed tests", rec: five("test", "beta"), tr: failedCases(failedCase("beta", []string{"example.com/beta"}, "TestHalf")),
			verdict: "\nNEXT 4 of 5 members passed; failed: beta. Rerun only the failed tests: build(kind=test, tests=[\"example.com/beta#TestHalf\"]); " +
				"once they pass, run the same call again: passing members replay from the cache.\n",
			file: "\nNext: 4 of 5 members passed; failed: `beta`. Rerun only the failed tests: `jk test -S example.com/beta#TestHalf`; " +
				"once they pass, run the same call again: passing members replay from the cache.\n\n## Files"},
		{name: "no call", rec: five("test", "beta"),
			verdict: "\nNEXT 4 of 5 members passed; failed: beta. After the fix, run the same call again: passing members replay from the cache.\n",
			file:    "\nNext: 4 of 5 members passed; failed: `beta`. After the fix, run the same call again: passing members replay from the cache.\n"},
		{name: "none passed", rec: five("test", "alpha", "beta", "gamma", "delta", "epsilon"),
			verdict: "\nNEXT 0 of 5 members passed; failed: alpha, beta, gamma, delta, epsilon. After the fix, run the same call again.\n"},
		{name: "names are capped", rec: func() *Record {
			r := five("test", "alpha", "beta", "gamma", "delta", "epsilon")
			r.Members = append(r.Members, MemberRecord{Member: "zeta", Status: "failed"}, MemberRecord{Member: "eta", Status: "succeeded"})
			return r
		}(), verdict: "\nNEXT 1 of 7 members passed; failed: alpha, beta, gamma, delta, epsilon +1 more. After the fix"},
		{name: "one member", rec: func() *Record { r := five("test", "alpha"); r.Members = r.Members[:1]; return r }(),
			tr:      failedCases(failedCase("alpha", []string{"example.com/alpha"}, "TestA")),
			verdict: "\nNEXT Rerun only the failed tests: build(kind=test, tests=[\"example.com/alpha#TestA\"]); once they pass, run the same call again.\n"},
		{name: "a green run", rec: func() *Record {
			r := five("test")
			r.Status, r.ExitCode = protocol.JobSucceeded, 0
			return r
		}()},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := AgentVerdict(tc.rec, tc.tr, callform.MCP)
			md := Render(tc.rec, tc.tr, RenderOptions{})
			if tc.verdict == "" {
				if strings.Contains(v, "NEXT") || strings.Contains(md, "Next:") {
					t.Errorf("a next step on a run that wants none:\n%s\n%s", v, md)
				}
				return
			}
			if !strings.Contains(v, tc.verdict) {
				t.Errorf("verdict lacks %q:\n%s", tc.verdict, v)
			}
			// Read in a shell, the call is the results file's: jk's command line.
			cli, want := AgentVerdict(tc.rec, tc.tr, callform.CLI), v
			if r := Rerun(tc.rec, tc.tr); r != nil && r.Command != "" {
				want = strings.Replace(v, rerunCall(tc.rec, r, callform.MCP), r.Command, 1)
			}
			if cli != want || strings.Contains(cli, "build(") {
				t.Errorf("CLI form:\n%s\nwant:\n%s", cli, want)
			}
			if tc.file != "" && !strings.Contains(md, tc.file) {
				t.Errorf("results file lacks %q:\n%s", tc.file, md)
			}
		})
	}
}

// The call names the suites the run chose in each channel's form; the build tool takes suites by
// name only, so for a run of every suite its verdict names no call rather than one that finds
// nothing, while the command line has one.
func TestRerunWordsSuites(t *testing.T) {
	t.Parallel()
	tr := failedCases(failedCase("beta", []string{"com.acme.CartIT"}, "totals"))
	for _, tc := range []struct {
		name     string
		sel      protocol.TestSelection
		mcp, cli string
	}{
		{"a named suite", protocol.TestSelection{Suites: []string{"integration"}},
			`Rerun only the failed tests: build(kind=test, tests=["com.acme.CartIT#totals"], suites=["integration"]); once`,
			"Rerun only the failed tests: jk test -s integration -S com.acme.CartIT#totals; once"},
		{"every suite", protocol.TestSelection{AllSuites: true}, "failed: beta. After the fix, run the same call again",
			"Rerun only the failed tests: jk test -A -S com.acme.CartIT#totals; once"},
		{"the guard's suites", protocol.TestSelection{Guard: true}, "failed: beta. After the fix, run the same call again",
			"Rerun only the failed tests: jk test -g -S com.acme.CartIT#totals; once"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := inSuites(five("test", "beta"), tc.sel)
			if v := AgentVerdict(rec, tr, callform.MCP); !strings.Contains(v, tc.mcp) {
				t.Errorf("MCP verdict lacks %q:\n%s", tc.mcp, v)
			}
			if v := AgentVerdict(rec, tr, callform.CLI); !strings.Contains(v, tc.cli) {
				t.Errorf("CLI verdict lacks %q:\n%s", tc.cli, v)
			}
		})
	}
}

// The recorder answers the rerun before job-finished, from the events so far and the outcome
// about to be sent (the daemon puts it on that outcome), and nothing once the run is settled.
func TestRecorderRerun(t *testing.T) {
	t.Parallel()
	j, _, tmp := openTest(t, Options{})
	r, err := j.Begin(testMeta(tmp))
	if err != nil {
		t.Fatal(err)
	}
	seq := int64(0)
	feed := func(e protocol.JobEvent) {
		seq++
		protocol.Stamp(e, 3, seq)
		r.Consume(e)
	}
	feed(&protocol.JobStarted{Verb: "test", Dir: "/ws"})
	feed(&protocol.Plan{Members: []protocol.PlanMember{{Member: "alpha", Name: "example.com/alpha"}, {Member: "beta", Name: "example.com/beta"}}})
	for _, m := range []string{"alpha", "beta"} {
		ref := protocol.StepRef{Member: m, Step: "go:test"}
		feed(&protocol.StepStarted{StepRef: ref, Kind: "go:test"})
		status := "succeeded"
		if m == "beta" {
			status = "failed"
			feed(&protocol.TestCase{StepRef: ref, Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"example.com/beta"}, Case: "TestHalf"},
				Outcome: protocol.TestFailed}})
		}
		feed(&protocol.StepFinished{StepRef: ref, Status: status})
		feed(&protocol.MemberFinished{Member: m, Status: status})
	}
	out := protocol.JobOutcome{Job: 3, Status: protocol.JobFailed, ExitCode: 4}
	want := &protocol.Rerun{Members: 2, Passed: 1, Failed: []string{"beta"}, Tests: []string{"example.com/beta#TestHalf"},
		Command: "jk test -S example.com/beta#TestHalf"}
	if got := r.Rerun(out); !reflect.DeepEqual(got, want) {
		t.Errorf("before job-finished:\n got %+v\nwant %+v", got, want)
	}
	if got := r.Rerun(protocol.JobOutcome{Job: 3, Status: protocol.JobCancelled}); got != nil {
		t.Errorf("a cancelled outcome: %+v", got)
	}
	out.Rerun = want
	feed(&protocol.JobFinished{Outcome: out})
	if got := r.Rerun(out); got != nil {
		t.Errorf("after settling: %+v", got)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}
