package pack

import (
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

// Two workspaces' managers sharing the daemon's pools run their actions on one worker process;
// the pools outlive the first manager's shutdown and go with the last.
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
	if idle, busy := shared.Workers(); idle+busy != 0 {
		t.Fatalf("workers after the last shutdown: %d", idle+busy)
	}
}
