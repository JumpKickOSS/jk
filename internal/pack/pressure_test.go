package pack

import (
	"bytes"
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
)

type testPressure struct{ level atomic.Int32 }

func (p *testPressure) Level() proc.PressureLevel { return proc.PressureLevel(p.level.Load()) }

// Under memory pressure idle hosts and workers exit (those idle a minute under a warning, every
// idle one when critical); a busy host is left alone; the reap loop reads the pressure itself.
func TestShedForPressure(t *testing.T) {
	pressure := &testPressure{}
	w := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pressure = pressure; c.PressureEvery = 20 * time.Millisecond }))
	lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	if r := w.run(context.Background(), w.plan(lib)); !r.Success {
		t.Fatal("run failed")
	}
	if n := w.m.ShedFor(proc.PressureWarn); n != 0 {
		t.Fatalf("a warning shed %d processes idle for less than a minute", n)
	}
	h := w.m.hosts["toy"].current()
	h.mu.Lock()
	h.inflight++ // busy
	h.mu.Unlock()
	if n := w.m.ShedFor(proc.PressureCritical); n != 1 {
		t.Fatalf("critical pressure shed %d, want the idle worker only (the host is busy)", n)
	}
	if !w.m.Status()[0].Running {
		t.Fatal("a busy host was stopped")
	}
	h.mu.Lock()
	h.inflight--
	h.mu.Unlock()

	pressure.level.Store(int32(proc.PressureCritical))
	deadline := time.Now().Add(10 * time.Second)
	for w.m.Status()[0].Running {
		if time.Now().After(deadline) {
			t.Fatal("the reap loop did not shed the idle host under critical pressure")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if idle, busy := w.m.Workers(); idle+busy != 0 {
		t.Fatalf("workers left: %d idle %d busy", idle, busy)
	}
}

// Two workspaces' managers sharing the daemon's pools run their actions on one worker process.
// The pools are the daemon's: they outlive every manager's shutdown, so a workspace whose manager
// is made after the others went (one retired when its output tree moved) runs on them, and they
// go with the daemon's Pools.Shutdown.
func TestTwoWorkspacesShareOneWorker(t *testing.T) {
	shared := NewPools()
	a := newWS(t, []string{"toy"}, withConfig(func(c *Config) { c.Pools = shared }))
	b := newWS(t, nil, withConfig(func(c *Config) { c.Pools = shared }))
	// One daemon loads a pack from one directory for every workspace.
	desc, err := ReadDescriptor(filepath.Join(a.root, "packs", "toy", DescriptorFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.m.Register(desc); err != nil {
		t.Fatal(err)
	}
	for _, w := range []*ws{a, b} {
		lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
		if r := w.run(context.Background(), w.plan(lib)); !r.Success {
			t.Fatal("run failed")
		}
	}
	if idle, busy := shared.Workers(); idle != 1 || busy != 0 {
		t.Fatalf("workers after two workspaces: %d idle %d busy, want one shared", idle, busy)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = a.m.Shutdown(ctx)
	if idle, _ := shared.Workers(); idle != 1 {
		t.Fatalf("the first workspace's shutdown took the shared worker: %d idle", idle)
	}
	_ = b.m.Shutdown(ctx)
	if idle, busy := shared.Workers(); idle != 1 || busy != 0 {
		t.Fatalf("workers after every manager shut down: %d idle %d busy, want the daemon's one", idle, busy)
	}
	c := newWS(t, nil, withConfig(func(c *Config) { c.Pools = shared }))
	if err := c.m.Register(desc); err != nil {
		t.Fatal(err)
	}
	lib := c.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	if r := c.run(context.Background(), c.plan(lib)); !r.Success {
		t.Fatalf("a manager made after the others shut down: run failed: %+v", r.Nodes)
	}
	_ = c.m.Shutdown(ctx)
	shared.Shutdown()
	if idle, busy := shared.Workers(); idle+busy != 0 {
		t.Fatalf("workers after the daemon shut its pools down: %d", idle+busy)
	}
	d := newWS(t, nil, withConfig(func(c *Config) { c.Pools = shared }))
	if err := d.m.Register(desc); err != nil {
		t.Fatal(err)
	}
	lib = d.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
	if r := d.run(context.Background(), d.plan(lib)); r.Success {
		t.Fatal("a run on pools shut down succeeded")
	}
}

// Under memory pressure a worker that ShedFor leaves running (idle less than a minute under a
// warning, or busy) gives back what it keeps warm (worker/trim with memoryWanted), once per
// pressureGiveBackEvery however often the reap loop reads the pressure; under normal pressure none.
func TestPressureAsksTheWorkersLeftRunningToGiveBack(t *testing.T) {
	for _, tc := range []struct {
		name  string
		level proc.PressureLevel
		want  int32
	}{
		{"normal", proc.PressureNormal, 0},
		{"warning", proc.PressureWarn, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pressure := &testPressure{}
			var wanted atomic.Int32
			w := newWS(t, []string{"toy"}, withConfig(func(c *Config) {
				c.Pressure = pressure
				c.PressureEvery = 10 * time.Millisecond
				c.ReapEvery = 10 * time.Millisecond
				c.TrimAfter = time.Hour
				c.Tap = func(_ string, fromJkd bool, line []byte) {
					if fromJkd && bytes.Contains(line, []byte(`"worker/trim"`)) && bytes.Contains(line, []byte(`"memoryWanted":true`)) {
						wanted.Add(1)
					}
				}
			}))
			lib := w.member("lib", "toy", `{}`, map[string]string{"src/a.txt": "x\n"})
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatal("run failed")
			}
			pressure.level.Store(int32(tc.level))
			deadline := time.Now().Add(5 * time.Second)
			for tc.want > 0 && wanted.Load() < tc.want && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			time.Sleep(30 * time.Millisecond) // three more reads of the pressure
			if n := wanted.Load(); n != tc.want {
				t.Fatalf("%d memory-wanted trims under %s pressure, want %d", n, tc.level, tc.want)
			}
			if idle, busy := w.m.Workers(); idle+busy != 1 {
				t.Fatalf("workers: %d idle %d busy, want the one left running", idle, busy)
			}
		})
	}
}
