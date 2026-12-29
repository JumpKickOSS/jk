package testjson

import (
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/secrets"
)

// A secret in a subtest's name is masked in the stream, so two subtests named after different secrets
// have one name there. Each is a test of its own all the same, with its own outcome and reason: the second
// is called "*** (2)", as the runners that number names do. Which of those that run at once an event
// belongs to is in no stream: the one that began or went on last, and a failure's is one that said why.

// of is the test ev is about; nil for one not seen before.
func (p *pkgState) of(ev *Event) *testState {
	same := p.named[ev.Test]
	if len(same) == 0 || ev.Action == "run" && strings.Contains(ev.Test, secrets.Mask) {
		return nil
	}
	if len(same) == 1 {
		return same[0]
	}
	running := func(t *testState) bool { return t.action == "" && !t.paused }
	var likely []func(*testState) bool
	switch ev.Action {
	case "cont":
		likely = append(likely, func(t *testState) bool { return t.paused })
	case "fail":
		likely = append(likely, func(t *testState) bool { return running(t) && t.troubled() })
	case "pass", "skip":
		likely = append(likely, func(t *testState) bool { return running(t) && !t.troubled() })
	}
	at := len(same) - 1
	for _, is := range append(likely, running, func(t *testState) bool { return t.action == "" }) {
		if i := lastIndex(same, is); i >= 0 {
			at = i
			break
		}
	}
	t := same[at]
	p.named[ev.Test] = append(slices.Delete(same, at, at+1), t)
	return t
}

// troubled reports whether t said what failed it, or a subtest of it failed.
func (t *testState) troubled() bool {
	return len(t.errLines) > 0 || slices.ContainsFunc(t.children, func(c *testState) bool { return c.action == "fail" })
}

func lastIndex(ts []*testState, is func(*testState) bool) int {
	for i := len(ts) - 1; i >= 0; i-- {
		if is(ts[i]) {
			return i
		}
	}
	return -1
}

// add makes the test the stream calls printed, a subtest of parent unless that is nil.
func (p *pkgState) add(printed, name string, parent *testState, order int) *testState {
	t := &testState{name: name, parent: parent, order: order}
	for n := 2; p.tests[t.name] != nil; n++ {
		t.name = fmt.Sprintf("%s (%d)", name, n)
	}
	p.tests[t.name] = t
	p.named[printed] = append(p.named[printed], t)
	if parent == nil {
		p.roots = append(p.roots, t)
	} else {
		parent.children = append(parent.children, t)
	}
	return t
}

// last is the test the stream called printed last; nil for none.
func (p *pkgState) last(printed string) *testState {
	if same := p.named[printed]; len(same) > 0 {
		return same[len(same)-1]
	}
	return nil
}
