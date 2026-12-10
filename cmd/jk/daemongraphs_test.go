package main

import (
	"testing"
	"time"

	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/protocol"
)

// jk daemon status says what the graphs hold against their budget, each loaded graph's share, and
// background work waiting for graph memory.
func TestDaemonStatusGraphLines(t *testing.T) {
	now := time.UnixMilli(1767225600000)
	for _, tc := range []struct {
		name string
		g    protocol.GraphsMemory
		want string
	}{
		{"a budget and a TTL", protocol.GraphsMemory{BudgetBytes: 1 << 30, HeldBytes: 180 << 20, TTLMs: 120000, Loaded: make([]protocol.GraphMemory, 2)},
			"2 loaded, 180 MiB of 1.0 GiB budget, unloaded after 2m0s unused"},
		{"no budget, a count", protocol.GraphsMemory{HeldBytes: 40 << 20, MaxLoaded: 3, Loaded: make([]protocol.GraphMemory, 1)},
			"1 loaded, 40 MiB, no budget, at most 3"},
		{"none between requests", protocol.GraphsMemory{BudgetBytes: 512 << 20, MaxLoaded: -1},
			"0 loaded, 0 MiB of 512 MiB budget, none kept between requests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := graphsLine(&tc.g); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		name string
		g    protocol.GraphMemory
		want string
	}{
		{"loaded twice, mapped pages", protocol.GraphMemory{Dir: "/w", HeapBytes: 100 << 20, MappedBytes: 20 << 20, UsedAt: now.UnixMilli() - 12000, Loads: 2},
			"   /w 120 MiB (20 MiB mapped), used 12s ago, loaded 2 times"},
		{"working and waiting", protocol.GraphMemory{Dir: "/v", HeapBytes: 8 << 20, Working: true, Waiting: true},
			"   /v 8 MiB, exact pass running, waiting for graph memory"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := graphMemLine(tui.Theme{}, tc.g, now); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	b := protocol.BackgroundWork{Kind: "graph-refresh", Dir: "/w", State: "waiting"}
	if got, want := backgroundLine(b, now), "graph refresh of /w, waiting for graph memory"; got != want {
		t.Errorf("background: got %q, want %q", got, want)
	}
}

// A graph answer's -O jsonl summary carries how long its refresh waited for graph memory.
func TestAnswerSummaryCarriesTheMemoryWait(t *testing.T) {
	for _, tc := range []struct {
		wait int64
		has  bool
	}{{0, false}, {1200, true}} {
		m := withTier(map[string]any{}, "", protocol.GraphAnswerTier{Tier: "exact", MemoryWaitMs: tc.wait})
		if v, ok := m["memoryWaitMs"]; ok != tc.has || ok && v != tc.wait {
			t.Errorf("wait %d: memoryWaitMs %v (present %v)", tc.wait, v, ok)
		}
	}
}
