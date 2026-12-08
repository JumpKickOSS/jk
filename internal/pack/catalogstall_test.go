package pack

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// A group root's first build from an empty home (ticket JK-ZTP8N): every workspace's job warms
// the kind's pack catalog beside its plan, and the binds of the plans read it. With room for
// fewer hosts than workspaces, one warm-up asked the catalog of its own workspace's host, which
// was not started and waited for a memory lease, while holding the kind's catalog lock; the other
// workspaces' plans held their started hosts (a plan holds every host it calls) and waited on that
// lock, so the hosts asked to yield never went idle and the lease was never granted. The ask of a
// catalog must not hold its lock across a host start: here the plans' selects find the catalog
// with their own running hosts, end, and let go of their hosts, and the warm-up's host then starts.
func TestCatalogWarmUpsOfManyWorkspacesUnderASmallLeaseBudgetFinish(t *testing.T) {
	const hostBytes = 32 << 20 // the toy host's declared memory (ws.register)
	for _, tc := range []struct {
		name       string
		workspaces int
		room       int // hosts the budget holds
	}{
		{"three workspaces, room for two hosts", 3, 2},
		{"five workspaces, room for two hosts", 5, 2},
		{"four workspaces, room for three hosts", 4, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logMu sync.Mutex
			var lines []string
			leases := proc.NewLeases(proc.LeaseConfig{
				Capacity: func() int64 { return int64(tc.room) * hostBytes }, Slots: func() int { return 16 },
				WaitAtMost: 5 * time.Minute,
				Log: func(s string) {
					logMu.Lock()
					lines = append(lines, s)
					logMu.Unlock()
				},
			})
			tools, err := toolchain.New(toolchain.Config{Root: filepath.Join(t.TempDir(), "toolchains"), HomeDir: t.TempDir(),
				Getenv: func(string) string { return "" }})
			if err != nil {
				t.Fatal(err)
			}
			if err := tools.Register(toolchain.Descriptor{Kind: "toyrt", Level: protocol.ToolchainLevel{Components: 1},
				Identity: "{vendor}-{version}", Catalog: protocol.ToolchainCatalog{FromPack: true}}); err != nil {
				t.Fatal(err)
			}
			hosts := make([]*Host, tc.workspaces)
			members := make([]Member, tc.workspaces)
			for i := range hosts {
				w := newWS(t, nil, withConfig(func(c *Config) { c.Leases = leases }))
				w.register("toy", 600_000)
				members[i] = w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
				if hosts[i], err = w.m.Host("toy"); err != nil {
					t.Fatal(err)
				}
			}
			index := func(h *Host) toolchain.PackIndex { return hostIndex(h, "toyrt", tools.Platform()) }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			// The plans that came first hold their hosts (member/read), filling the budget.
			holds := make([]*planHolds, tc.workspaces)
			for i := tc.workspaces - tc.room; i < tc.workspaces; i++ {
				holds[i] = &planHolds{}
				pctx := withPlanHolds(ctx, holds[i])
				if _, err := hosts[i].ReadMember(pctx, protocol.MemberReadParams{Member: members[i].ID, Dir: members[i].Dir, Tables: members[i].Tables}); err != nil {
					t.Fatal(err)
				}
			}
			// The warm-ups of the workspaces whose hosts have no room yet ask first.
			done := make(chan string, 2*tc.workspaces)
			for i := 0; i < tc.workspaces-tc.room; i++ {
				go func() {
					err := tools.WarmPackCatalog(ctx, "toyrt", index(hosts[i]))
					done <- fmt.Sprintf("warm-up %d: %v", i, err)
				}()
			}
			for deadline := time.Now().Add(10 * time.Second); leases.Snapshot().Queued == 0; time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("no warm-up's host waits for a lease")
				}
			}
			// Then the plans holding hosts bind: a select that reads the pack's catalog, after which
			// the plan ends and lets go of its host.
			for i := tc.workspaces - tc.room; i < tc.workspaces; i++ {
				go func() {
					pctx := withPlanHolds(ctx, holds[i])
					sel, err := tools.Select(pctx, toolchain.Request{Kind: "toyrt", Requirement: "1", Index: index(hosts[i]), NoDiscover: true})
					holds[i].end()
					if err == nil && sel.Download == nil {
						err = fmt.Errorf("selection %+v", sel)
					}
					done <- fmt.Sprintf("plan %d: %v", i, err)
				}()
			}
			timeout := time.After(30 * time.Second)
			for range tc.workspaces {
				select {
				case got := <-done:
					if !strings.HasSuffix(got, ": <nil>") {
						t.Error(got)
					}
				case <-timeout:
					logMu.Lock()
					t.Fatalf("the warm-ups and binds still wait after 30 s (the catalog lock held across a host start); ledger: %+v; log: %q",
						leases.Snapshot(), lines)
				}
			}
		})
	}
}

func hostIndex(h *Host, kind string, plat protocol.Platform) toolchain.PackIndex {
	return CatalogIndex(func() (*Host, error) { return h, nil }, kind, plat)
}
