package pipeline

import (
	"testing"

	"jumpkick.build/jk/protocol"
)

// A job runs anything early only online, with JK_EARLY not 0, and with earlyMinCPUs to use: jkd's
// slots, or the job's -j when fewer. Below that the resolve is CPU-bound and an early compile
// slows it more than it saves (e2e/BENCH.md).
func TestRunsEarlyOnlyOnlineWithCPUsToSpare(t *testing.T) {
	for _, tc := range []struct {
		name  string
		slots int
		req   protocol.BuildRequest
		env   string
		want  bool
	}{
		{"online, many cpus", 24, protocol.BuildRequest{}, "", true},
		{"at the floor", earlyMinCPUs, protocol.BuildRequest{}, "", true},
		{"offline", 24, protocol.BuildRequest{Offline: true}, "", false},
		{"switched off", 24, protocol.BuildRequest{}, "0", false},
		{"few cpus", earlyMinCPUs - 1, protocol.BuildRequest{}, "", false},
		{"-j below the floor", 24, protocol.BuildRequest{Workers: earlyMinCPUs - 1}, "", false},
		{"-j above the slots", earlyMinCPUs - 1, protocol.BuildRequest{Workers: 32}, "", false},
		{"forced on few cpus", 2, protocol.BuildRequest{}, "1", true},
		{"forced on, offline", 24, protocol.BuildRequest{Offline: true}, "1", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EarlyEnv, tc.env)
			p := &Pipeline{cfg: Config{Slots: tc.slots}}
			if got := p.runsEarly(tc.req); got != tc.want {
				t.Fatalf("runsEarly = %v, want %v", got, tc.want)
			}
		})
	}
}
