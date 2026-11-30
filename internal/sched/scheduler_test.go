package sched

import (
	"runtime"
	"testing"
)

// TestDefaultSlotsAreTheCPUsThisProcessMayUse: with no Slots set, a scheduler has
// runtime.GOMAXPROCS(0) slots, which the Go runtime takes from a cgroup's CPU quota (a 7-CPU
// container on a 20-CPU host), not runtime.NumCPU, which counts every CPU the host shows.
func TestDefaultSlotsAreTheCPUsThisProcessMayUse(t *testing.T) {
	prev := runtime.GOMAXPROCS(3)
	defer runtime.GOMAXPROCS(prev)
	cases := []struct {
		name string
		cfg  Config
		want int
	}{
		{"unset", Config{}, 3},
		{"given", Config{Slots: 5}, 5},
	}
	for _, c := range cases {
		if got := New(c.cfg).Usage().Slots; got != c.want {
			t.Errorf("%s: %d slots, want %d", c.name, got, c.want)
		}
	}
}
