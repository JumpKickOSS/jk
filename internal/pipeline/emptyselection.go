package pipeline

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/protocol"
)

// A test selection that matches no test is never a green answer. The caller asked for tests
// (jk test -S, --case, -I, -s; the build tool's tests): when none of them ran, "passed" would answer
// a question nobody put, and a red tree would read as green. Two rules, both the core's, so every
// pack is held to them:
//
//   - Before anything runs: a container no pack holds a test for (each plan/actions call lists
//     the containers it found no test for, PlanResult.UnmatchedTests; one listed by every call)
//     refuses the job, naming it, even when the other selectors match: the caller asked for
//     something that does not exist, most often a typo, and the run of the rest would come back
//     green beside it. A pack that cannot tell lists none, so this rule never refuses a selector
//     one of its members might hold.
//   - After the run: when the job otherwise passed and no test case ran (passed, failed or
//     aborted; skipped ones did not run) in any member, it fails, naming the selection, and why
//     the first case was skipped when all it matched were. Cases replayed from the action cache
//     ran. This rule holds every pack, including one that cannot
//     say which container it found, and case names, which only each runner matches.
//
// A selector that matches in one member and not in the others is not refused: a case lives in
// one member. Both failures exit as bad input (protocol.ExitConfig), as an unknown -m member does.
// The selection is the caller's own words: the containers a -m directory adds and the quarantine's
// are not in it.

// askedTests is the caller's test selection, as the rules above name it: the containers, cases,
// included tags and suites it names (nil when it names none).
type askedTests struct {
	containers, cases, tags, suites []string
}

func askedOf(t *protocol.TestSelection) *askedTests {
	if t == nil || len(t.Containers)+len(t.Cases)+len(t.IncludeTags)+len(t.Suites) == 0 {
		return nil
	}
	return &askedTests{containers: slices.Clone(t.Containers), cases: slices.Clone(t.Cases), tags: slices.Clone(t.IncludeTags), suites: slices.Clone(t.Suites)}
}

// names are the selection as the caller wrote it: each container with each case
// ("<container>#<case>", as a selection crosses them), a case alone as "#<case>", a tag as
// "tag <tag>", a suite as "suite <suite>".
func (a *askedTests) names() []string {
	var out []string
	switch {
	case len(a.containers) > 0 && len(a.cases) > 0:
		for _, c := range a.containers {
			for _, k := range a.cases {
				out = append(out, c+"#"+k)
			}
		}
	case len(a.containers) > 0:
		out = append(out, a.containers...)
	default:
		for _, k := range a.cases {
			out = append(out, "#"+k)
		}
	}
	for _, t := range a.tags {
		out = append(out, "tag "+t)
	}
	for _, s := range a.suites {
		out = append(out, "suite "+s)
	}
	return out
}

// runsTests reports whether verb's job runs the tests a selection narrows.
func runsTests(verb string, req *protocol.BuildRequest) bool {
	return verb == "test" || verb == "build" && !req.SkipTests
}

// unmatchedSelection is why the job must not run ("" when it may): the caller's containers that
// every pack said name none of its tests (unmatched: pack.Plan.UnmatchedTests). One
// named without a case, by a word that is no path, may be a case itself: the call that runs it is said,
// as form writes it.
func unmatchedSelection(a *askedTests, unmatched []string, form callform.Form) string {
	if a == nil {
		return ""
	}
	var none []string
	for _, c := range a.containers {
		if slices.Contains(unmatched, c) {
			none = append(none, c)
		}
	}
	if len(none) == 0 {
		return ""
	}
	msg := "no test matches " + strings.Join(none, ", ") + " of the test selection; nothing was run"
	var cases []string
	if len(a.cases) == 0 {
		for _, c := range none {
			if !strings.ContainsAny(c, `./\:$`) {
				cases = append(cases, "#"+c)
			}
		}
	}
	if len(cases) > 0 {
		msg += ". A case is named after its container and a #, or after the # alone: " + form.Tests(cases, callform.Suites{})
	}
	return msg
}

// maxSuitesSaid is how many of the suites that exist a refusal names.
const maxSuitesSaid = 12

// unknownSuites is why the job must not run ("" when it may): the caller's suites every pack said
// no member of its has (pack.Plan.UnknownSuites), the suites the members have (known, at most
// maxSuitesSaid of them), and for a name that reads as a test container or case, the selection
// that runs it.
func unknownSuites(unknown, known []string, form callform.Form) string {
	if len(unknown) == 0 {
		return ""
	}
	msg := "unknown test suite"
	if len(unknown) > 1 {
		msg += "s"
	}
	msg += " " + strings.Join(unknown, ", ")
	switch {
	case len(known) > maxSuitesSaid:
		msg += "; the suites are " + strings.Join(known[:maxSuitesSaid], ", ") + fmt.Sprintf(" and %d more", len(known)-maxSuitesSaid)
	case len(known) > 0:
		msg += "; the suites are " + strings.Join(known, ", ")
	default:
		msg += "; no member here has a named suite"
	}
	return msg + suiteHints(unknown, form) + "; nothing was run"
}

// guardSuite is the suite name a pack reserves for guards written as tests, which no verb runs: the
// guard verb judges the declared ones.
const guardSuite = "guard"

// suiteHints is what a refusal of suites adds for those that are not suites a test run takes: the
// selection that runs a test container, and the verb that judges the guards, as form says
// them (a tool call says the command line beside it, for a person reading the run).
func suiteHints(suites []string, form callform.Form) string {
	h := containerHint(suites, form)
	if slices.Contains(suites, guardSuite) {
		h += "; guards are judged by the guard verb, not by a test suite: " + form.Guard()
		if form == callform.MCP {
			h += " (CLI: " + callform.CLI.Guard() + ")"
		}
	}
	return h
}

// containerHint is, when some of the suites asked for read as test containers or cases (a class,
// file, package or test function's name), the selection that runs them: "" when none does.
func containerHint(suites []string, form callform.Form) string {
	var named []string
	for _, s := range suites {
		if readsAsContainer(s) {
			named = append(named, s)
		}
	}
	if len(named) == 0 {
		return ""
	}
	what := "a test container"
	if len(named) > 1 {
		what = "test containers"
	}
	call := form.Tests(named, callform.Suites{})
	if form == callform.MCP {
		call += " (CLI: " + callform.CLI.Tests(named, callform.Suites{}) + ")"
	}
	return fmt.Sprintf("; %s %s, which tests selects: %s",
		strings.Join(named, ", "), map[bool]string{true: "reads as " + what, false: "read as " + what}[len(named) == 1], call)
}

// readsAsContainer reports whether a suite name reads as a test container or case rather than a
// suite: suites are words (test, integration, smokeTest), while a test container is a path, a
// qualified or capitalized type name, or a test function or file's name.
func readsAsContainer(s string) bool {
	if strings.ContainsAny(s, "./#\\:$") {
		return true
	}
	if first, _ := utf8.DecodeRuneInString(s); unicode.IsUpper(first) {
		return true
	}
	for _, suf := range []string{"_test", "_spec", "-test", "-spec"} {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

// noTestRan is why a job that otherwise passed fails: its selection ran no test case. skipped is
// what the first case it did find was skipped for, nil when it found none.
func noTestRan(a *askedTests, skipped *string) string {
	names := strings.Join(a.names(), ", ")
	if skipped == nil {
		return "no test ran: the test selection " + names + " matches none"
	}
	msg := "no test ran: every test the selection " + names + " matches was skipped"
	if why, _, _ := strings.Cut(strings.TrimSpace(*skipped), "\n"); why != "" {
		msg += ": " + why
	}
	return msg
}

// skippedTest is why the case e tells of was skipped ("" when it gives no reason, as a container's
// counts do not); nil when e tells of none.
func skippedTest(e protocol.JobEvent) *string {
	switch ev := e.(type) {
	case *protocol.TestCase:
		if ev.Result.Outcome == protocol.TestSkipped {
			return &ev.Result.Message
		}
	case *protocol.TestContainer:
		if ev.Result.Skipped > 0 {
			return new(string)
		}
	}
	return nil
}

// ranTest reports whether a test event says a case ran: a case that passed, failed or aborted,
// or a container counting one that was not skipped (a replay that streams counts, not cases).
func ranTest(e protocol.JobEvent) bool {
	switch ev := e.(type) {
	case *protocol.TestCase:
		return ev.Result.Outcome != protocol.TestSkipped
	case *protocol.TestContainer:
		return ev.Result.Tests-ev.Result.Skipped > 0
	}
	return false
}
