package pipeline

import (
	"encoding/json"
	"reflect"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestSuitesLeftAreSummed: what each member left to a suite reaches the outcome as one sum per
// suite, and not as a diagnostic beside it.
func TestSuitesLeftAreSummed(t *testing.T) {
	var emitted []protocol.JobEvent
	r := &run{steps: map[string]stepRef{}, emit: func(e protocol.JobEvent) { emitted = append(emitted, e) }}
	say := func(member string, s protocol.SuiteLeft) {
		data, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		r.packEvent(&protocol.DiagnosticEvent{Member: member, Step: "t", Diagnostic: protocol.Diagnostic{
			Severity: protocol.SeverityInfo, Code: protocol.CodeSuiteLeft, Message: "left", Data: data}})
	}
	say("b", protocol.SuiteLeft{Suite: "integration", Tests: 2})
	say("a", protocol.SuiteLeft{Suite: "integration", Tests: 100, Containers: 1})
	say("a", protocol.SuiteLeft{Suite: "e2e"})
	want := []protocol.SuiteLeft{
		{Suite: "e2e", Members: []string{"a"}},
		{Suite: "integration", Tests: 102, Containers: 1, Members: []string{"a", "b"}},
	}
	if got := r.left.sorted(); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if len(emitted) != 0 {
		t.Errorf("said beside the outcome: %+v", emitted)
	}
	if got := suitesLeft(nil).sorted(); got != nil {
		t.Errorf("nothing left: %+v", got)
	}
}
