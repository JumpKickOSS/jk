//go:build bench && linux

package e2e

import (
	"strings"
	"testing"
)

// TestTestStepErrorsAreTheDeadJVMs proves what makes TestRuntimeHostsJkd fail a whole test suite:
// a test step's error diagnostic (a test JVM that ended before its suite, JK-AZ9ZS's 7 errors on
// 14 members), never a failed case, which the bench counts (the rewritten copy's known ones).
func TestTestStepErrorsAreTheDeadJVMs(t *testing.T) {
	out := strings.Join([]string{
		`{"schema":1,"type":"diagnostic","member":"server/pack-host","step":"java:test","diagnostic":{"severity":"error","message":"the test JVM exited 1: Exception in thread \"main\" java.util.ServiceConfigurationError\n\tat x"}}`,
		`{"schema":1,"type":"test-case","member":"server/guard","step":"java:test","result":{"test":{"container":["A"],"case":"b()"},"outcome":"failed","message":"\"severity\":\"error\" in a message"}}`,
		`{"schema":1,"type":"diagnostic","member":"clients/cli","step":"java:compile-test","diagnostic":{"severity":"error","message":"cannot find symbol"}}`,
		`{"schema":1,"type":"diagnostic","member":"shared/core","step":"java:test","diagnostic":{"severity":"warning","message":"slow"}}`,
	}, "\n")
	got := testStepErrors(out)
	want := `server/pack-host: the test JVM exited 1: Exception in thread "main" java.util.ServiceConfigurationError`
	if len(got) != 1 || got[0] != want {
		t.Errorf("testStepErrors = %q, want [%q]", got, want)
	}
}
