package pack

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// A pool declared scope "workspace" runs a process per workspace, each learning its memory under
// its own key; a pool of the daemon's (no scope) serves both workspaces from one process
// under one key. Both workspaces reach the same host identity (one descriptor), so the scope is
// all that tells them apart.
func TestWorkspaceScopedPoolRunsAProcessPerWorkspace(t *testing.T) {
	for _, c := range []struct {
		scope     string
		processes int
	}{
		{"", 1},
		{"workspace", 2},
	} {
		t.Run(fmt.Sprintf("scope=%q", c.scope), func(t *testing.T) {
			hosts, pools := NewHostSet(2), NewPools()
			shared := withConfig(func(cfg *Config) { cfg.Hosts, cfg.Pools = hosts, pools })
			a := newWS(t, []string{"toy"}, shared, withEnv("JK_TOY_SCOPE="+c.scope))
			b := newWS(t, nil, shared)
			desc, err := ReadDescriptor(filepath.Join(a.root, "packs", "toy", DescriptorFile))
			if err != nil {
				t.Fatal(err)
			}
			if err := b.m.Register(desc); err != nil {
				t.Fatal(err)
			}
			libA := a.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "a\n"})
			libB := b.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "b\n"})
			ctx := context.Background()
			for i := range 2 {
				a.write("lib", "src/a.txt", fmt.Sprintf("a%d\n", i))
				b.write("lib", "src/a.txt", fmt.Sprintf("b%d\n", i))
				if r := a.run(ctx, a.plan(libA)); !r.Success {
					t.Fatalf("round %d: workspace a: %v", i, statuses(r))
				}
				if r := b.run(ctx, b.plan(libB)); !r.Success {
					t.Fatalf("round %d: workspace b: %v", i, statuses(r))
				}
			}
			if idle, busy := pools.Workers(); idle+busy != c.processes {
				t.Fatalf("%d worker processes for two workspaces, want %d", idle+busy, c.processes)
			}
			// What each process learns of its memory is remembered under its key.
			var keys []string
			pools.live.Range(func(k, _ any) bool {
				keys = append(keys, k.(*worker).mem.key)
				return true
			})
			want := []string{"toy/toyc"}
			if c.scope != "" {
				want = []string{workspaceMemoryKey("toy", "toyc", a.cfg.WorkspaceRoot), workspaceMemoryKey("toy", "toyc", b.cfg.WorkspaceRoot)}
			}
			if !sameSet(keys, want) {
				t.Fatalf("memory remembered under %q, want %q", keys, want)
			}
		})
	}
}

// The action's estimate (cost.reserveBytes) is what a worker started for it reserves while
// nothing of the pool's process is remembered; its ceiling stays the pool's size.
func TestActionEstimateIsAWorkersFirstReservation(t *testing.T) {
	for _, c := range []struct {
		table, want string
	}{
		{`{}`, "at 64 MiB, 64 MiB reserved"},
		{`{"reserveMiB":16}`, "at 64 MiB, 16 MiB reserved"},
		{`{"reserveMiB":512}`, "at 64 MiB, 64 MiB reserved"}, // never past the ceiling
	} {
		var mu sync.Mutex
		var lines []string
		w := newWS(t, []string{"toy"}, withConfig(func(cfg *Config) {
			cfg.Logf = func(f string, a ...any) {
				mu.Lock()
				lines = append(lines, fmt.Sprintf(f, a...))
				mu.Unlock()
			}
		}))
		lib := w.member("lib", "toy", c.table, map[string]string{"src/a.txt": "a\n"})
		if r := w.run(context.Background(), w.plan(lib)); !r.Success {
			t.Fatalf("%s: %v", c.table, statuses(r))
		}
		mu.Lock()
		var started string
		for _, l := range lines {
			if strings.HasPrefix(l, "worker toy/toyc started") {
				started = l
			}
		}
		mu.Unlock()
		if !strings.Contains(started, c.want) {
			t.Errorf("%s: %q, want %q", c.table, started, c.want)
		}
	}
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		if seen[s] == 0 {
			return false
		}
		seen[s]--
	}
	return true
}
