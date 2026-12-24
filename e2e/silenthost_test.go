package e2e

import (
	"strings"
	"testing"
)

// TestSilentHostReport: a failed test prints jkd's log from the line a pack host says its silence
// with, bounded, and nothing when no host went silent.
func TestSilentHostReport(t *testing.T) {
	record := func(msg string) string { return `{"level":"INFO","msg":"` + msg + `"}` + "\n" }
	const said = "host: pack-host: deps/resolve has sent jkd nothing for 1 minute; this host's threads:"
	frame := record(`host: \tat a.B.c(B.java:1)`)
	for _, c := range []struct{ name, log, want string }{
		{"no log", "", ""},
		{"no silence", record("started") + record("stopped"), ""},
		{"from the silence on", record("started") + record(said) + frame, said + "\nhost: \tat a.B.c(B.java:1)"},
		{"a line that is no record", record(said) + "panic: x\n", said + "\npanic: x"},
		{"bounded", record(said) + strings.Repeat(frame, silentHostLines),
			said + strings.Repeat("\nhost: \tat a.B.c(B.java:1)", silentHostLines-1)},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := silentHost(c.log); got != c.want {
				t.Errorf("silentHost = %d bytes, want %d:\n%.300s", len(got), len(c.want), got)
			}
		})
	}
}
