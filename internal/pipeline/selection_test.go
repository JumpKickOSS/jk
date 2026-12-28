package pipeline

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/callform"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

func TestUnappliedSelection(t *testing.T) {
	plan := &pack.Plan{Actions: map[string]*pack.PlannedAction{
		"a": {Pack: "java", Action: protocol.Action{Tests: &protocol.TestReporting{Results: "native"}}},
		"b": {Pack: "go", Action: protocol.Action{Tests: &protocol.TestReporting{Results: "native"}}},
		"c": {Pack: "toy", Action: protocol.Action{}},
	}, AppliedTests: map[string][]string{"go": {protocol.TestSelectionContainers, protocol.TestSelectionCases}}}
	cases := []struct {
		sel  *protocol.TestSelection
		want []string // fragments of the refusal; none: allowed
	}{
		{nil, nil},
		{&protocol.TestSelection{}, nil},
		{&protocol.TestSelection{Cases: []string{"x"}}, []string{"pack java does not apply the test selection's cases"}},
		{&protocol.TestSelection{IncludeTags: []string{"fast"}, Containers: []string{"p"}},
			[]string{"pack go does not apply the test selection's includeTags", "pack java does not apply the test selection's includeTags, containers"}},
		// -g: a pack that runs no guard lane says so, or every test runs and no guard does.
		{&protocol.TestSelection{Guard: true}, []string{"pack go does not apply the test selection's guard", "pack java does not apply the test selection's guard"}},
		// A suite that reads as a test container: the refusal says the selection that runs it.
		{&protocol.TestSelection{Suites: []string{"TestParse"}}, []string{"pack go does not apply the test selection's suites",
			`TestParse reads as a test container, which tests selects: build(kind=test, tests=["TestParse"]) (CLI: jk test -S TestParse)`}},
		{&protocol.TestSelection{Suites: []string{"guard"}}, []string{"pack go does not apply the test selection's suites",
			"guards are judged by the guard verb, not by a test suite: build(kind=guard) (CLI: jk guard)"}},
	}
	for _, c := range cases {
		got := unappliedSelection(plan, c.sel, callform.MCP)
		if (got == "") != (len(c.want) == 0) {
			t.Errorf("%+v: %q", c.sel, got)
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: %q lacks %q", c.sel, got, w)
			}
		}
		if strings.Contains(got, "toy") {
			t.Errorf("a pack that plans no tests is named: %q", got)
		}
	}
}

// Coverage asked of a pack that measures none does not stop the tests: the answer says for which
// members it does nothing, and nothing of a pack that measures it or plans no tests.
func TestUncovered(t *testing.T) {
	tests := &protocol.TestReporting{Results: "native"}
	plan := &pack.Plan{Actions: map[string]*pack.PlannedAction{
		"a": {Pack: "toy", Action: protocol.Action{Member: "web", Tests: tests}},
		"b": {Pack: "toy", Action: protocol.Action{Member: "app", Tests: tests}},
		"c": {Pack: "toy", Action: protocol.Action{Member: "app", Tests: tests}},
		"d": {Pack: "toy", Action: protocol.Action{Member: "lib"}},
		"e": {Pack: "go", Action: protocol.Action{Member: "srv", Tests: tests}},
	}, AppliedTests: map[string][]string{"go": {protocol.TestSelectionCoverage}}}
	if got := uncovered(plan, &protocol.TestSelection{Coverage: true}); got != "--coverage does nothing for the tests of pack toy, which measures none (app, web)" {
		t.Errorf("%q", got)
	}
	for _, sel := range []*protocol.TestSelection{nil, {}, {Cases: []string{"x"}}} {
		if got := uncovered(plan, sel); got != "" {
			t.Errorf("%+v: %q", sel, got)
		}
	}
	if got := unappliedSelection(plan, &protocol.TestSelection{Coverage: true}, callform.MCP); got != "" {
		t.Errorf("coverage refused: %q", got)
	}
}

func TestBinderPinFor(t *testing.T) {
	b := &binder{pins: []workspace.ToolchainPin{
		{Kind: "jdk", Toolchain: "toolchain:jdk:temurin-21.0.5", Version: "21.0.5", Members: []string{"legacy"}},
		{Kind: "jdk", Toolchain: "toolchain:jdk:temurin-25.0.1", Version: "25.0.1", Exact: true},
		{Kind: "go", Toolchain: "toolchain:go:1.25.3", Version: "1.25.3"},
	}}
	if p := b.pinFor("jdk", "legacy"); p == nil || p.Identity != "temurin-21.0.5" {
		t.Errorf("member pin: %+v", p)
	}
	if p := b.pinFor("jdk", "app"); p == nil || p.Identity != "temurin-25.0.1" || !p.Exact {
		t.Errorf("workspace pin: %+v", p)
	}
	if p := b.pinFor("node", "app"); p != nil {
		t.Errorf("no pin: %+v", p)
	}
}
