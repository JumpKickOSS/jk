package pack

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

func TestParsePoolMemory(t *testing.T) {
	tests := []struct {
		in   string
		want map[string]int64
		err  bool
	}{
		{"", map[string]int64{}, false},
		{"javac=4g", map[string]int64{"javac": 4 * proc.GiB}, false},
		{" java/javac = 512m , junit=1048576 ", map[string]int64{"java/javac": 512 * proc.MiB, "junit": 1 << 20}, false},
		{"javac=64k", map[string]int64{"javac": 64 << 10}, false},
		{"javac", nil, true},
		{"=4g", nil, true},
		{"javac=lots", nil, true},
		{"javac=0", nil, true},
		{"javac=-1g", nil, true},
	}
	for _, tt := range tests {
		got, err := ParsePoolMemory(tt.in)
		if (err != nil) != tt.err {
			t.Errorf("%q: err %v, want error %v", tt.in, err, tt.err)
			continue
		}
		if len(got) != len(tt.want) {
			t.Errorf("%q: %v, want %v", tt.in, got, tt.want)
		}
		for k, v := range tt.want {
			if got[k] != v {
				t.Errorf("%q: %s = %d, want %d", tt.in, k, got[k], v)
			}
		}
	}
}

func TestOfferFor(t *testing.T) {
	const G, M = proc.GiB, proc.MiB
	wide := protocol.WorkerLaunch{Concurrency: 8, Reuse: "warm",
		Memory: protocol.MemorySpec{DefaultBytes: G, PerSlotBytes: 256 * M, MinBytes: 512 * M}}
	plenty := proc.HostMemory{Total: 64 * G, Available: 48 * G}
	tests := []struct {
		name      string
		launch    protocol.WorkerLaunch
		base      int64
		cpus      int
		budget    int64
		running   int64
		capacity  int64
		host      proc.HostMemory
		wantSlots int
		wantSize  int64
		wantOK    bool
	}{
		{"every slot it asks for", wide, G, 24, 0, 0, 0, plenty, 8, G + 7*256*M, true},
		{"no more slots than cores", wide, G, 4, 0, 0, 0, plenty, 4, G + 3*256*M, true},
		{"a single-use pool gets one", func() protocol.WorkerLaunch { l := wide; l.Reuse = "single"; return l }(), G, 24, 0, 0, 0, plenty, 1, G, true},
		{"concurrency 0 is one", protocol.WorkerLaunch{Memory: protocol.MemorySpec{DefaultBytes: G}}, G, 24, 0, 0, 0, plenty, 1, G, true},
		{"held to maxBytes", func() protocol.WorkerLaunch { l := wide; l.Memory.MaxBytes = 2 * G; return l }(), G, 24, 0, 0, 0, plenty, 8, 2 * G, true},
		{"the pool budget pays for fewer slots", wide, G, 24, 2 * G, 0, 0, plenty, 5, 2 * G, true},
		{"less what the pool already runs", wide, G, 24, 3 * G, G + 256*M, 0, plenty, 4, G + 768*M, true},
		{"no room beside the running workers", wide, G, 24, 2 * G, 1536 * M, 0, plenty, 1, G, false},
		{"a budget below one slot still starts one", wide, G, 24, 512 * M, 0, 0, plenty, 1, G, false},
		{"the host's free memory less its reserve", wide, G, 24, 0, 0, 0, proc.HostMemory{Total: 16 * G, Available: 2*G + 1536*M}, 3, G + 512*M, true},
		{"a host with nothing free still starts one", wide, G, 24, 0, 0, 0, proc.HostMemory{Total: 8 * G, Available: G}, 1, G, true},
		{"unknown host memory is no bound", wide, G, 24, 0, 0, 0, proc.HostMemory{Total: -1, Available: -1}, 8, G + 7*256*M, true},
		{"a cost above the default is the base", wide, 3 * G, 2, 0, 0, 0, plenty, 2, 3*G + 256*M, true},
		{"half the ledger's capacity", wide, G, 24, 0, 0, 4 * G, plenty, 5, 2 * G, true},
		{"minBytes floors the size", wide, 128 * M, 1, 0, 0, 0, plenty, 1, 512 * M, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, ok := offerFor(tt.launch, tt.base, tt.cpus, tt.budget, tt.running, tt.capacity, 0, tt.host)
			if o.Slots != tt.wantSlots || o.Size != tt.wantSize || ok != tt.wantOK {
				t.Errorf("offer %d slots at %s, room %v; want %d at %s, %v",
					o.Slots, proc.FormatBytes(o.Size), ok, tt.wantSlots, proc.FormatBytes(tt.wantSize), tt.wantOK)
			}
		})
	}
}

// A host that serves pools on its own slots is sized as their worker would be; any other host
// keeps its declared size.
func TestHostMemory(t *testing.T) {
	plain := protocol.MemorySpec{DefaultBytes: 192 * proc.MiB}
	if got := hostMemory(plain, 24, 0, 0, proc.HostMemory{}); got != 192*proc.MiB {
		t.Errorf("a host without perSlotBytes: %d", got)
	}
	if got := hostMemory(protocol.MemorySpec{}, 24, 0, 0, proc.HostMemory{}); got != DefaultHostMemory {
		t.Errorf("a host with no memory: %d", got)
	}
	serving := protocol.MemorySpec{DefaultBytes: proc.GiB, MinBytes: 512 * proc.MiB, PerSlotBytes: 192 * proc.MiB}
	if got, want := hostMemory(serving, 24, 0, 0, proc.HostMemory{}), proc.GiB+23*192*proc.MiB; got != want {
		t.Errorf("a host serving pools on 24 cores: %d, want %d", got, want)
	}
	// Short of memory: fewer slots, never under the default.
	short := proc.HostMemory{Total: 16 * proc.GiB, Available: 3 * proc.GiB}
	if got := hostMemory(serving, 24, 0, 0, short); got != proc.GiB {
		t.Errorf("a host short of memory: %d, want the default %d", got, proc.GiB)
	}
}

// An action's declared locks reach the scheduler (two actions naming one never run at once);
// its memory and threads as before.
func TestNodeCarriesCostLocks(t *testing.T) {
	pa := &PlannedAction{Action: protocol.Action{ID: "a", Kind: "x:lint", Stage: "check",
		Cost: &protocol.Cost{MemoryBytes: 10, ChildBytes: 5, Threads: 2, Locks: []string{"x:tools"}}}}
	n := node(pa, protocol.Descriptor{})
	if got := n.Needs.Locks; len(got) != 1 || got[0] != "x:tools" {
		t.Fatalf("locks %v, want [x:tools]", got)
	}
	if n.Needs.Memory != 15 || n.Needs.Slots != 2 {
		t.Fatalf("needs %+v", n.Needs)
	}
}

// JK-91EC0: on the contention rig (a 10 GiB scope, 9 GiB held by another process) the Java pack's
// host, offered 4 GiB with the memory free, was launched at 1 GiB, the free memory, died of heap on
// its first large compile and ran again at 2 GiB. A host is launched at what it is remembered to
// need however little is free (never above what it is offered with the memory free); with nothing
// remembered, and on a quiet machine, its size is as before.
func TestASqueezedHostLaunchesAtItsRememberedNeed(t *testing.T) {
	const G, M = proc.GiB, proc.MiB
	const key = "java/jk-java"
	spec := protocol.MemorySpec{DefaultBytes: G, MinBytes: 512 * M, PerSlotBytes: 192 * M}
	free := int64(9 * G)
	leases := proc.NewLeases(proc.LeaseConfig{Capacity: func() int64 { return 8 * G }, Slots: func() int { return 24 }})
	book := &fakeBook{}
	m := New(Config{Memory: book, MemoryBudget: 8 * G, Leases: leases,
		HostMemory: func() proc.HostMemory { return proc.HostMemory{Total: 10 * G, Available: free} }})
	quiet := m.hostDeclared(key, spec)
	if quiet != 4*G {
		t.Fatalf("quiet: %s, want half the ledger's 8 GiB", proc.FormatBytes(quiet))
	}
	free = G
	if got := m.hostDeclared(key, spec); got != G {
		t.Errorf("squeezed, nothing remembered: %s, want the default 1 GiB as before", proc.FormatBytes(got))
	}
	book.Remember(key, journal.MemorySample{Peak: 2 * G, Ceiling: quiet})
	need := 2*G + 2*G*15/100
	if got := m.hostDeclared(key, spec); got != need {
		t.Errorf("squeezed, a 2 GiB peak remembered: %s, want %s", proc.FormatBytes(got), proc.FormatBytes(need))
	}
	free = 9 * G
	if got := m.hostDeclared(key, spec); got != quiet {
		t.Errorf("quiet, a 2 GiB peak remembered: %s, want %s as before", proc.FormatBytes(got), proc.FormatBytes(quiet))
	}
	book.Remember(key, journal.MemorySample{Peak: 6 * G, Ceiling: 8 * G})
	free = G
	if got := m.hostDeclared(key, spec); got != quiet {
		t.Errorf("squeezed, a 6 GiB peak remembered: %s, want no more than the quiet %s", proc.FormatBytes(got), proc.FormatBytes(quiet))
	}
}

// A worker's remembered need lifts only the bound free memory puts on it: its pool's budget and
// the ledger's capacity still hold it, and its slots are those the need pays for.
func TestOfferForRememberedNeed(t *testing.T) {
	const G, M = proc.GiB, proc.MiB
	wide := protocol.WorkerLaunch{Concurrency: 8, Reuse: "warm",
		Memory: protocol.MemorySpec{DefaultBytes: G, PerSlotBytes: 256 * M, MinBytes: 512 * M}}
	squeezed := proc.HostMemory{Total: 16 * G, Available: 2 * G}
	for _, c := range []struct {
		name             string
		budget, capacity int64
		need             int64
		wantSlots        int
		wantSize         int64
	}{
		{"nothing remembered: free memory sizes it", 0, 0, 0, 1, G},
		{"a need under the default changes nothing", 0, 0, 768 * M, 1, G},
		{"the need, with the slots it pays for", 0, 0, 2 * G, 5, 2 * G},
		{"between two slots' sizes", 0, 0, 2*G + 100*M, 5, 2*G + 100*M},
		{"never past every slot it asks for", 0, 0, 16 * G, 8, G + 7*256*M},
		{"never past the pool's budget", 2 * G, 0, 3 * G, 5, 2 * G},
		{"never past half the ledger", 0, 3 * G, 3 * G, 3, G + 512*M},
	} {
		o, _ := offerFor(wide, G, 24, c.budget, 0, c.capacity, c.need, squeezed)
		if o.Slots != c.wantSlots || o.Size != c.wantSize {
			t.Errorf("%s: %d slots at %s, want %d at %s", c.name, o.Slots, proc.FormatBytes(o.Size), c.wantSlots, proc.FormatBytes(c.wantSize))
		}
	}
}

// JK-91EC0: a pool's worker is shared by the daemon's workspaces, and so is the pack host that
// serves it. The rig's host, launched for assertj's tests, served jk's compiles too, but only the
// workspace that launched a host learnt its peak: assertj's book held a 195 MiB planning host,
// and the next host its job launched under a squeeze started at 1 GiB, served both builds' compiles
// and died of heap. A process's memory is the daemon's (HostSet), not a workspace's: whichever
// workspace's job launches the host next starts from what it held, phases too, and no workspace's
// own book holds it.
func TestAHostsMemoryIsTheDaemonsWhicheverWorkspaceLaunchesIt(t *testing.T) {
	const G, M = proc.GiB, proc.MiB
	const key = "java/jk-java"
	spec := protocol.MemorySpec{DefaultBytes: G, MinBytes: 512 * M, PerSlotBytes: 192 * M}
	leases := proc.NewLeases(proc.LeaseConfig{Capacity: func() int64 { return 8 * G }, Slots: func() int { return 24 }})
	squeezed := func() proc.HostMemory { return proc.HostMemory{Total: 10 * G, Available: G} }
	daemon, jkBook, ajBook := &fakeBook{}, &fakeBook{}, &fakeBook{}
	hosts := NewHostSet(0)
	hosts.SetMemory(daemon)
	jk := New(Config{Memory: jkBook, Hosts: hosts, MemoryBudget: 8 * G, Leases: leases, HostMemory: squeezed})
	aj := New(Config{Memory: ajBook, Hosts: hosts, MemoryBudget: 8 * G, Leases: leases, HostMemory: squeezed})
	daemon.Remember(key, journal.MemorySample{Peak: 195 * M, Ceiling: 4 * G})
	if got := aj.hostDeclared(key, spec); got != G {
		t.Fatalf("a host remembered planning only: %s, want 1 GiB", proc.FormatBytes(got))
	}
	// jk's job launched the host; it served assertj's compiles as well as jk's.
	mem, _ := jk.hostLease(key, 4*G, spec)
	if !jk.rememberPeak(mem, 1636*M) {
		t.Fatal("the peak was not remembered")
	}
	if s := daemon.Recall(key); len(s) == 0 || s[0].Peak != 1636*M {
		t.Errorf("the daemon's book: %+v, want the host's 1636 MiB peak", s)
	}
	for name, b := range map[string]*fakeBook{"jk's": jkBook, "assertj's": ajBook} {
		if s := b.Recall(key); len(s) != 0 {
			t.Errorf("%s own book learnt the host's peak: %+v", name, s)
		}
	}
	need := 1636*M + 1636*M*15/100
	if got := aj.hostDeclared(key, spec); got != need {
		t.Errorf("assertj's job launching the host next under the squeeze: %s, want %s", proc.FormatBytes(got), proc.FormatBytes(need))
	}
	// Its phases too.
	g, err := leases.Acquire(context.Background(), proc.Demand{Bytes: G, Ceiling: 4 * G, Owner: "host"})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Release()
	hp := newHostPhases(jk, g, key, G, 4*G, 512*M)
	hp.peaks["javac"] = 1500 * M
	hp.remember()
	if s := daemon.Recall(phaseMemoryKey(key, "javac")); len(s) != 1 || s[0].Peak != 1500*M {
		t.Errorf("the daemon's book, the compile phase: %+v", s)
	}
	if r := (&hostPhases{m: aj, key: key, base: 4 * G, ceiling: 4 * G}).reservationLocked("javac"); r >= 4*G {
		t.Errorf("assertj's host's compile phase reserves %s, want its remembered peak", proc.FormatBytes(r))
	}
}

// squeezedMachine is the machine's memory as a launch's wait reads it: what is available, which a
// test frees while a launch waits.
type squeezedMachine struct{ avail atomic.Int64 }

func (s *squeezedMachine) Read() proc.HostMemory {
	return proc.HostMemory{Total: 4 * proc.GiB, Available: s.avail.Load()}
}

// A worker remembered to need more than the machine has available beside its reserve is not
// launched under that need, nor into the squeeze: its launch waits for the memory (saying so, and
// holding its step as a lease's wait does), then starts at its size; one the memory never comes
// for starts at that size after the gate's bound, saying why. With room it never waits. What it
// waits for is its remembered need held to its size (the toy pool's fixed 64 MiB: its process
// cannot grow past it), and the reserve beside it.
func TestALaunchWaitsForWhatItIsRememberedToNeed(t *testing.T) {
	const M = proc.MiB
	for _, c := range []struct {
		name     string
		avail    int64
		freed    bool
		wantLine string
	}{
		{"room: no wait", 3 * proc.GiB, false, ""},
		{"room for the reserve, not for the need", 540 * M, true, "under the 64 MiB it needs"},
		{"squeezed, then freed", 300 * M, true, "worker toy/toyc: waiting for memory: the machine has 300 MiB available, under the 64 MiB it needs and its 512 MiB reserve"},
		{"squeezed for good: starts at its need after the bound", 300 * M, false, "worker toy/toyc: starting after"},
	} {
		t.Run(c.name, func(t *testing.T) {
			book := &fakeBook{}
			book.Remember("toy/toyc", journal.MemorySample{Peak: 512 * M, Ceiling: 64 * M})
			machine := &squeezedMachine{}
			machine.avail.Store(c.avail)
			var mu sync.Mutex
			var lines []string
			waiting := make(chan struct{}, 1)
			w := newWS(t, []string{"toy"}, withConfig(func(cfg *Config) {
				cfg.Memory = book
				cfg.Machine = &proc.MachineGate{Memory: machine, Poll: 5 * time.Millisecond, MaxWait: 300 * time.Millisecond}
				cfg.ShedIdle = func() int { return 0 }
				logf := cfg.Logf
				cfg.Logf = func(f string, a ...any) {
					logf(f, a...)
					line := fmt.Sprintf(f, a...)
					mu.Lock()
					lines = append(lines, line)
					mu.Unlock()
					if strings.Contains(line, "waiting for memory") {
						select {
						case waiting <- struct{}{}:
						default:
						}
					}
				}
			}))
			if c.freed {
				go func() {
					<-waiting
					machine.avail.Store(3 * proc.GiB)
				}()
			}
			lib := w.member("lib", "toy", `{"op":"compile"}`, map[string]string{"src/a.txt": "pub fn a\n"})
			if r := w.run(context.Background(), w.plan(lib)); !r.Success {
				t.Fatalf("run: %v", statuses(r))
			}
			mu.Lock()
			all := strings.Join(lines, "\n")
			mu.Unlock()
			if c.wantLine == "" && strings.Contains(all, "waiting for memory") {
				t.Errorf("waited with room:\n%s", all)
			}
			if c.wantLine != "" && !strings.Contains(all, c.wantLine) {
				t.Errorf("the log lacks %q:\n%s", c.wantLine, all)
			}
			// Whether it waited or not, it started at its size, never under it.
			if !strings.Contains(all, "worker toy/toyc started") || !strings.Contains(all, "offered at 64 MiB") {
				t.Errorf("not started at its size (64 MiB):\n%s", all)
			}
		})
	}
}
