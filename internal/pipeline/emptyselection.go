package pipeline

import (
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// A test selection that matches no test is never a green answer. The caller asked for tests
// (jk test -S, --case, -I; the build tool's tests): when none of them ran, "passed" would answer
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
//     aborted; skipped ones did not run) in any member, it fails, naming the selection. Cases
//     replayed from the action cache ran. This rule holds every pack, including one that cannot
//     say which container it found, and case names, which only each runner matches.
//
// A selector that matches in one member and not in the others is not refused: a case lives in
// one member. Both failures exit as bad input (protocol.ExitConfig), as an unknown -m member does.
// The selection is the caller's own words: the containers a -m directory adds and the quarantine's
// are not in it.

// askedTests is the caller's test selection, as the rules above name it: the containers, cases
// and included tags it names (nil when it names none).
type askedTests struct {
	containers, cases, tags []string
}

func askedOf(t *protocol.TestSelection) *askedTests {
	if t == nil || len(t.Containers)+len(t.Cases)+len(t.IncludeTags) == 0 {
		return nil
	}
	return &askedTests{containers: slices.Clone(t.Containers), cases: slices.Clone(t.Cases), tags: slices.Clone(t.IncludeTags)}
}

// names are the selection as the caller wrote it: each container with each case
// ("<container>#<case>", as a selection crosses them), a case alone as "#<case>", a tag as
// "tag <tag>".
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
	return out
}

// runsTests reports whether verb's job runs the tests a selection narrows.
func runsTests(verb string, req *protocol.BuildRequest) bool {
	return verb == "test" || verb == "build" && !req.SkipTests
}

// unmatchedSelection is why the job must not run ("" when it may): the caller's containers that
// every pack said name none of its tests (unmatched: pack.Plan.UnmatchedTests).
func unmatchedSelection(a *askedTests, unmatched []string) string {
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
	return "no test matches " + strings.Join(none, ", ") + " of the test selection; nothing was run"
}

// noTestRan is why a job that otherwise passed fails: its selection ran no test case.
func noTestRan(a *askedTests) string {
	return "no test ran: the test selection " + strings.Join(a.names(), ", ") + " matches none"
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
