package pipeline

import (
	"testing"

	"jumpkick.build/jk/protocol"
)

// A job runs anything early only online and with JK_EARLY not 0, however few CPUs it has: early
// runs gained on assertj down to one CPU (e2e/BENCH.md).
func TestRunsEarlyOnlyOnlineAndNotSwitchedOff(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slots int
		req   protocol.BuildRequest
		env   string
		want  bool
	}{
		{"online", 24, protocol.BuildRequest{}, "", true},
		{"one cpu", 1, protocol.BuildRequest{Workers: 1}, "", true},
		{"offline", 24, protocol.BuildRequest{Offline: true}, "", false},
		{"switched off", 24, protocol.BuildRequest{}, "0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{EarlyEnv: tc.env}
			p := &Pipeline{cfg: Config{Slots: tc.slots, LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }}}
			if got := p.runsEarly(tc.req); got != tc.want {
				t.Fatalf("runsEarly = %v, want %v", got, tc.want)
			}
		})
	}
}
