package packsdk

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
	"jumpkick.build/jk/protocol/validate"
)

// What ReportWriter writes is jk:jsonl: each line satisfies the contract's ReportLine.
func TestReportWriterLinesAreReportLines(t *testing.T) {
	var b bytes.Buffer
	w := NewReportWriter(&b)
	_ = w.TestCase(protocol.TestResult{Test: protocol.TestID{Container: []string{"suite"}, Case: "adds"}, Outcome: protocol.TestPassed, DurationMs: 3})
	_ = w.TestContainer(protocol.TestContainerResult{Container: []string{"suite"}, Tests: 1})
	_ = w.Diagnostic(protocol.Diagnostic{Severity: protocol.SeverityWarning, Message: "unused"})
	v, err := validate.New()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines: %q", b.String())
	}
	for _, l := range lines {
		if err := v.ValidateJSON("worker.schema.json#/$defs/ReportLine", []byte(l)); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
}

// Execution.Environ applies the action's activation, then its keyed variables, then removes the
// keyed-unset ones.
func TestExecutionEnviron(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PATH is ;-separated there")
	}
	x := &Execution{Params: protocol.ExecuteParams{
		Activate: &protocol.EnvActivation{Path: []string{"/tc/node/bin"}, Set: map[string]string{"NODE_HOME": "/tc/node", "KEEP": "act"}, Unset: []string{"NODE_OPTIONS"}},
		Env:      map[string]string{"KEEP": "keyed"},
		Unset:    []string{"SECRETISH"},
	}}
	got := strings.Join(x.Environ([]string{"PATH=/usr/bin:/tc/node/bin", "NODE_OPTIONS=--x", "SECRETISH=1", "HOME=/h"}), " ")
	for _, want := range []string{"PATH=/tc/node/bin:/usr/bin", "NODE_HOME=/tc/node", "KEEP=keyed", "HOME=/h"} {
		if !strings.Contains(got, want) {
			t.Errorf("environ %q lacks %q", got, want)
		}
	}
	for _, gone := range []string{"NODE_OPTIONS", "SECRETISH"} {
		if strings.Contains(got, gone) {
			t.Errorf("environ %q keeps %s", got, gone)
		}
	}
	for _, v := range []string{"", "pack/1", "pack/2.1"} {
		if err := CheckContract(v); err == nil {
			t.Errorf("%q accepted", v)
		}
	}
	if err := CheckContract(protocol.ContractVersion); err != nil {
		t.Error(err)
	}
}
