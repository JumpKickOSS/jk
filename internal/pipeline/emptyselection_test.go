package pipeline

import (
	"regexp"
	"slices"
	"testing"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

// The caller's selection, as the refusals name it: containers crossed with cases, as a selection
// runs them; a case alone; tags. A suite is asked for like
// a tag. A selection that names no test (excluded tags, a member filter) is none.
func TestAskedNames(t *testing.T) {
	for _, c := range []struct {
		name string
		sel  *protocol.TestSelection
		want []string // nil: no selection the rules hold
	}{
		{"none", nil, nil},
		{"suites", &protocol.TestSelection{Suites: []string{"it", "smokeTest"}}, []string{"suite it", "suite smokeTest"}},
		{"excluded tags name no test", &protocol.TestSelection{ExcludeTags: []string{"slow"}, OnlyMembers: []string{"a"}}, nil},
		{"a container", &protocol.TestSelection{Containers: []string{"example.com/a"}}, []string{"example.com/a"}},
		{"a container and its case", &protocol.TestSelection{Containers: []string{"a"}, Cases: []string{"TestX"}}, []string{"a#TestX"}},
		{"crossed", &protocol.TestSelection{Containers: []string{"a", "b"}, Cases: []string{"X", "Y"}}, []string{"a#X", "a#Y", "b#X", "b#Y"}},
		{"a case alone", &protocol.TestSelection{Cases: []string{"X"}}, []string{"#X"}},
		{"a tag", &protocol.TestSelection{Containers: []string{"a"}, IncludeTags: []string{"fast"}}, []string{"a", "tag fast"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			a := askedOf(c.sel)
			if a == nil {
				if c.want != nil {
					t.Fatalf("no selection, want %v", c.want)
				}
				return
			}
			if got := a.names(); !slices.Equal(got, c.want) {
				t.Errorf("names %v, want %v", got, c.want)
			}
		})
	}
}

// Before the run: a container every pack said names none of its tests refuses the job, naming
// it, even beside containers that match; one a pack might hold (not listed) never does; the
// containers a -m directory or the quarantine adds are not the caller's.
func TestUnmatchedSelection(t *testing.T) {
	const named = "A case is named after its container and a #, or after the # alone: build(kind=test, tests="
	for _, c := range []struct {
		name      string
		sel       *protocol.TestSelection
		unmatched []string
		want      string
	}{
		{"no selection", nil, []string{"x"}, ""},
		{"every container matched", &protocol.TestSelection{Containers: []string{"a", "b"}}, nil, ""},
		{"one of two matched nothing", &protocol.TestSelection{Containers: []string{"a", "nope"}}, []string{"nope"},
			"no test matches nope of the test selection; nothing was run. " + named + `["#nope"])`},
		{"a path is no case", &protocol.TestSelection{Containers: []string{"./nope", "x.y"}}, []string{"./nope", "x.y"},
			"no test matches ./nope, x.y of the test selection; nothing was run"},
		{"both", &protocol.TestSelection{Containers: []string{"x", "y"}, Cases: []string{"T"}}, []string{"x", "y"},
			"no test matches x, y of the test selection; nothing was run"},
		{"a container the caller did not name", &protocol.TestSelection{Containers: []string{"a"}}, []string{"./internal/cas"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := unmatchedSelection(askedOf(c.sel), c.unmatched, callform.MCP); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
	asked := askedOf(&protocol.TestSelection{Containers: []string{"a"}, Cases: []string{"TestNope"}})
	for _, c := range []struct {
		ev   protocol.JobEvent
		want string
	}{
		{&protocol.TestCase{Result: protocol.TestResult{Outcome: protocol.TestPassed}}, "no test ran: the test selection a#TestNope matches none"},
		{&protocol.TestCase{Result: protocol.TestResult{Outcome: protocol.TestSkipped, Message: "no database\nat x"}},
			"no test ran: every test the selection a#TestNope matches was skipped: no database"},
		{&protocol.TestContainer{Result: protocol.TestContainerResult{Tests: 2, Skipped: 2}},
			"no test ran: every test the selection a#TestNope matches was skipped"},
	} {
		if got := noTestRan(asked, skippedTest(c.ev)); got != c.want {
			t.Errorf("noTestRan: %q, want %q", got, c.want)
		}
	}
}

// A case ran when it passed, failed or aborted, here or replayed from the cache (as a case, or as
// a container's counts); a skipped one did not, nor a container of none.
func TestRanTest(t *testing.T) {
	cs := func(o protocol.TestOutcome, from int64) protocol.JobEvent {
		return &protocol.TestCase{Result: protocol.TestResult{Outcome: o, ReplayedFrom: from}}
	}
	for _, c := range []struct {
		name string
		ev   protocol.JobEvent
		want bool
	}{
		{"passed", cs(protocol.TestPassed, 0), true},
		{"failed", cs(protocol.TestFailed, 0), true},
		{"aborted", cs(protocol.TestAborted, 0), true},
		{"replayed from the cache", cs(protocol.TestPassed, 7), true},
		{"skipped", cs(protocol.TestSkipped, 0), false},
		{"a container's counts", &protocol.TestContainer{Result: protocol.TestContainerResult{Tests: 3, Skipped: 1, ReplayedFrom: 7}}, true},
		{"a container of skipped cases", &protocol.TestContainer{Result: protocol.TestContainerResult{Tests: 2, Skipped: 2}}, false},
		{"a container of none", &protocol.TestContainer{}, false},
		{"another event", &protocol.Note{Text: "x"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ranTest(c.ev); got != c.want {
				t.Errorf("ranTest %v, want %v", got, c.want)
			}
		})
	}
}

func TestRunsTests(t *testing.T) {
	for _, c := range []struct {
		verb string
		skip bool
		want bool
	}{
		{"test", false, true},
		{"build", false, true},
		{"build", true, false},
		{"compile", false, false},
		{"run", false, false},
	} {
		if got := runsTests(c.verb, &protocol.BuildRequest{SkipTests: c.skip}); got != c.want {
			t.Errorf("runsTests(%s, skip %v) = %v, want %v", c.verb, c.skip, got, c.want)
		}
	}
}

// A suite every pack said no member has refuses the job, naming the suites that exist (at most
// maxSuitesSaid); a name that reads as a test container or case says the selection that runs it,
// in the build tool's and the CLI's words.
func TestUnknownSuites(t *testing.T) {
	many := []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "b1", "b2", "b3", "b4", "b5"}
	for _, c := range []struct {
		name           string
		unknown, known []string
		want           string
	}{
		{"none unknown", nil, []string{"test"}, ""},
		{"a typo", []string{"integation"}, []string{"integration", "test"},
			"unknown test suite integation; the suites are integration, test; nothing was run"},
		{"a test class", []string{"StringUtilsContainsTest"}, []string{"integration", "test"},
			`unknown test suite StringUtilsContainsTest; the suites are integration, test; StringUtilsContainsTest reads as a test container, which tests selects: build(kind=test, tests=["StringUtilsContainsTest"]) (CLI: jk test -S StringUtilsContainsTest); nothing was run`},
		{"two, one a path", []string{"slow", "./internal/cas"}, nil,
			`unknown test suites slow, ./internal/cas; no member here has a named suite; ./internal/cas reads as a test container, which tests selects: build(kind=test, tests=["./internal/cas"]) (CLI: jk test -S ./internal/cas); nothing was run`},
		{"two containers", []string{"a.FooTest", "parser_test"}, []string{"test"},
			`unknown test suites a.FooTest, parser_test; the suites are test; a.FooTest, parser_test read as test containers, which tests selects: build(kind=test, tests=["a.FooTest","parser_test"]) (CLI: jk test -S a.FooTest,parser_test); nothing was run`},
		// The suite name a pack reserves for guards: a test run takes none.
		{"the guard", []string{"guard"}, []string{"integration", "test"},
			"unknown test suite guard; the suites are integration, test; guards are judged by the guard verb, not by a test suite: build(kind=guard) (CLI: jk guard); nothing was run"},
		{"many suites, bounded", []string{"x"}, many,
			"unknown test suite x; the suites are a1, a2, a3, a4, a5, a6, a7, a8, a9, b1, b2, b3 and 2 more; nothing was run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := unknownSuites(c.unknown, c.known, callform.MCP); got != c.want {
				t.Errorf("got  %q\nwant %q", got, c.want)
			}
			// Asked from a shell, the same refusal names the command line alone.
			want := regexp.MustCompile(`build\([^)]*\) \(CLI: ([^)]*)\)`).ReplaceAllString(c.want, "$1")
			if got := unknownSuites(c.unknown, c.known, callform.CLI); got != want {
				t.Errorf("from a shell, got  %q\nwant %q", got, want)
			}
		})
	}
}

func TestReadsAsContainer(t *testing.T) {
	for s, want := range map[string]bool{
		"test": false, "integration": false, "slow": false, "e2e": false, "unit-fast": false,
		"StringUtilsContainsTest": true, "org.acme.FooTest": true, "./pkg/x": true, "TestParse": true,
		"parser_test": true, "integrationTest": false, "smoke-Test": false, "Foo#bar": true, "login.spec": true, "web-spec": true,
	} {
		if got := readsAsContainer(s); got != want {
			t.Errorf("readsAsContainer(%q) = %v, want %v", s, got, want)
		}
	}
}
