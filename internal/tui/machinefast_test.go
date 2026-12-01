package tui

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
	"jumpkick.build/jk/protocol"
)

// TestMachineFastPathWritesTheSameLines: the -O jsonl line cut out of an event's bytes is the line
// the parsing path writes, for every shape of event; one that does not encode as job events do
// takes the parsing path.
func TestMachineFastPathWritesTheSameLines(t *testing.T) {
	ref := protocol.StepRef{Member: ".", Step: "app:java:test"}
	events := []protocol.JobEvent{
		&protocol.TestCase{StepRef: ref, Result: protocol.TestResult{Test: protocol.TestID{Container: []string{"A"}, Case: `q"uote <&>`}, Outcome: protocol.TestPassed, DurationMs: 3, ReplayedFrom: 7}},
		&protocol.TestContainer{StepRef: ref, Result: protocol.TestContainerResult{Container: []string{"A", "B"}, Tests: 5, Failed: 1}},
		&protocol.DiagnosticEvent{Member: ".", Step: "s", Diagnostic: protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "a \"ts\": inside"}},
		&protocol.Note{Text: "wrote jk-lock.toml"},
		&protocol.JobFinished{Outcome: protocol.JobOutcome{Status: protocol.JobSucceeded}},
	}
	clock := func() time.Time { return time.UnixMilli(1700000000000) }
	for i, e := range events {
		protocol.Stamp(e, 4, int64(10+i))
		raw, err := marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		slow, err := withoutKey(raw, "type")
		if err != nil {
			t.Fatal(err)
		}
		var a, b bytes.Buffer
		if err := output.NewPrinterClock(&a, clock).EmitObject(e.Header().Type, json.RawMessage(slow)); err != nil {
			t.Fatal(err)
		}
		fast, ok := withoutLeadingType(raw)
		if !ok {
			if bytes.Contains(raw, []byte(`"ts":`)) {
				continue // the envelope's key in a message: parsed
			}
			t.Fatalf("%T took the parsing path: %s", e, raw)
		}
		if err := output.NewPrinterClock(&b, clock).EmitRaw(e.Header().Type, fast); err != nil {
			t.Fatal(err)
		}
		if a.String() != b.String() {
			t.Errorf("%T:\nparsed %s\ncut    %s", e, a.String(), b.String())
		}
	}
	for _, odd := range []string{`{"type":"x","job":1,"seq":2}`, `{"job":1,"seq":2,"type":"a\"b"}`, `{"job":1,"seq":2,"type":"x","ts":3}`, `{"job":1}`} {
		if _, ok := withoutLeadingType([]byte(odd)); ok {
			t.Errorf("cut %s", odd)
		}
	}
	if got, ok := withoutLeadingType([]byte(`{"job":1,"seq":2,"type":"x"}`)); !ok || string(got) != `{"job":1,"seq":2}` {
		t.Errorf("type last: %s %v", got, ok)
	}
}
