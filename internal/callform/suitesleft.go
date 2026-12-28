package callform

import (
	"fmt"
	"strings"

	"jumpkick.build/jk/protocol"
)

// lineColumns is what a line of a person's terminal holds beside the label a note is led by
// (tui.HintBudget).
const lineColumns = 70

// SuitesLeft says which test suites a run left out, what they hold and the call in form f that
// runs them: "suite not run: integration (102 tests): jk test -s integration"; "" for none. Short
// keeps it to a line of a person's terminal, naming fewer when they do not fit: the outcome and
// the results list them all.
func SuitesLeft(left []protocol.SuiteLeft, f Form, short bool) string {
	if len(left) == 0 {
		return ""
	}
	var named, said []string
	sum := protocol.SuiteLeft{}
	for _, s := range left {
		named = append(named, s.Suite)
		said = append(said, s.Suite+holding(s))
		sum.Tests += s.Tests
		sum.Containers += s.Containers
	}
	what := "suite"
	if len(left) > 1 {
		what = "suites"
	}
	line := what + " not run: " + strings.Join(said, ", ") + ": " + f.suites(named)
	if !short || len(line) <= lineColumns {
		return line
	}
	line = fmt.Sprintf("%d %s not run%s: %s", len(left), what, holding(sum), f.suites(named))
	if len(line) <= lineColumns {
		return line
	}
	return fmt.Sprintf("%d %s not run%s; jk results names them", len(left), what, holding(sum))
}

// holding is what s holds, in parentheses after a space; "" when it is not known.
func holding(s protocol.SuiteLeft) string {
	var parts []string
	if s.Tests > 0 {
		parts = append(parts, count(s.Tests, "test"))
	}
	if s.Containers > 0 {
		parts = append(parts, count(s.Containers, "test container"))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// suites is the call that runs every test of the suites named.
func (f Form) suites(named []string) string {
	if f == CLI {
		return "jk test -s " + Word(strings.Join(named, ","))
	}
	return "build(kind=test, suites=" + mcpValue(named) + ")"
}
