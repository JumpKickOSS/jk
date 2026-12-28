package callform

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestSuitesLeft(t *testing.T) {
	integration := protocol.SuiteLeft{Suite: "integration", Tests: 102}
	many := []protocol.SuiteLeft{integration, {Suite: "acceptance", Tests: 1}, {Suite: "contract", Containers: 3}, {Suite: "performance"}}
	tooMany := append(append([]protocol.SuiteLeft{}, many...), protocol.SuiteLeft{Suite: "compatibility"})
	for _, c := range []struct {
		name  string
		left  []protocol.SuiteLeft
		form  Form
		short bool
		want  string
	}{
		{"none", nil, CLI, true, ""},
		{"one", []protocol.SuiteLeft{integration}, CLI, true, "suite not run: integration (102 tests): jk test -s integration"},
		{"a tool call", []protocol.SuiteLeft{integration}, MCP, false, `suite not run: integration (102 tests): build(kind=test, suites=["integration"])`},
		{"a count not known", []protocol.SuiteLeft{{Suite: "perf"}}, CLI, true, "suite not run: perf: jk test -s perf"},
		{"two", []protocol.SuiteLeft{{Suite: "e2e", Tests: 1, Containers: 1}, {Suite: "slow", Tests: 2}}, CLI, true,
			"2 suites not run (3 tests, 1 test container): jk test -s e2e,slow"},
		{"more than a line", many, CLI, true, "4 suites not run (103 tests, 3 test containers); jk results names them"},
		{"whole for an agent", many, CLI, false,
			"suites not run: integration (102 tests), acceptance (1 test), contract (3 test containers), performance: jk test -s integration,acceptance,contract,performance"},
		{"more yet", tooMany, CLI, true, "5 suites not run (103 tests, 3 test containers); jk results names them"},
	} {
		got := SuitesLeft(c.left, c.form, c.short)
		if got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
		if c.short && len(strings.TrimSpace(got)) > lineColumns {
			t.Errorf("%s: %d columns, over %d: %q", c.name, len(got), lineColumns, got)
		}
	}
}
