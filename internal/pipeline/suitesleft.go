package pipeline

import (
	"encoding/json"
	"maps"
	"slices"

	"jumpkick.build/jk/protocol"
)

// A run that names no suite runs the default one, and the tests another suite claims stay out of
// it. That is never silent: a run that left tests out and says only how many passed reads as the
// whole of the project's tests. The packs say what they left, per member
// (protocol.CodeSuiteLeft), the outcome holds the sum, and one line of the verdict says it on every
// channel (callform.SuitesLeft).

// suitesLeft is what the job's members left to suites it did not run, by suite.
type suitesLeft map[string]*protocol.SuiteLeft

// suiteLeft takes a member's CodeSuiteLeft diagnostic; false when it carries none.
func (r *run) suiteLeft(member string, d protocol.Diagnostic) bool {
	var one protocol.SuiteLeft
	if len(d.Data) == 0 || json.Unmarshal(d.Data, &one) != nil || one.Suite == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.left == nil {
		r.left = suitesLeft{}
	}
	sum := r.left[one.Suite]
	if sum == nil {
		sum = &protocol.SuiteLeft{Suite: one.Suite}
		r.left[one.Suite] = sum
	}
	sum.Tests += one.Tests
	sum.Containers += one.Containers
	if member != "" && !slices.Contains(sum.Members, member) {
		sum.Members = append(sum.Members, member)
	}
	return true
}

// sorted is the suites by name, their members sorted; nil when there is none.
func (l suitesLeft) sorted() []protocol.SuiteLeft {
	var out []protocol.SuiteLeft
	for _, name := range slices.Sorted(maps.Keys(l)) {
		one := *l[name]
		one.Members = slices.Sorted(slices.Values(one.Members))
		out = append(out, one)
	}
	return out
}
