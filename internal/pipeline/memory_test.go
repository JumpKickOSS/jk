package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// Containment, the shared lease ledger and heap admission are switched on (review C12): the
// ledger publishes this daemon's leases in the home's lease file, where a successor or a
// draining predecessor reads them, status says how processes are contained, and jobs pass
// admission.
func TestMemoryControlsAreSwitchedOn(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	contain := proc.InstallContainment(nil)
	p, err := New(Config{Home: home, Packs: []string{}, Containment: contain, HeapLimit: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(context.Background())

	g, err := p.leases.Acquire(context.Background(), proc.Demand{Bytes: 64 << 20, Owner: "test"})
	if err != nil {
		t.Fatal(err)
	}
	// The line is published off the lease's path: wait for it to say the bytes held.
	line := func(bytes int64) {
		t.Helper()
		var f []string
		for deadline := time.Now().Add(hungAfter); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			b, _ := os.ReadFile(filepath.Join(transport.Paths(home).Dir, proc.HostLeaseFile))
			if f = strings.Fields(string(b)); len(f) >= 4 && f[0] == proc.CurrentOwner().String() && f[3] == strconv.FormatInt(bytes, 10) {
				return
			}
		}
		t.Fatalf("lease file never said %d bytes for this process: %q: %s", bytes, f, hung("line"))
	}
	line(64 << 20)
	g.Release()
	line(0)

	var st protocol.StatusResult
	p.Status(&st)
	if st.Memory.Containment == "" || st.Memory.Containment != contain.Report().String() {
		t.Errorf("status containment %q, want %q", st.Memory.Containment, contain.Report())
	}
	if p.admit == nil {
		t.Fatal("no heap admission")
	}
	if v := p.admit.Admit(context.Background(), proc.Job{ID: 1, Kind: "build"}, nil, nil); v != proc.Admitted {
		t.Fatalf("an empty daemon did not admit a job: %s", v)
	}
	p.admit.Release(1)
}

type pipePressure struct{ level proc.PressureLevel }

func (p pipePressure) Level() proc.PressureLevel { return p.level }

type pipeMemory struct{ avail int64 }

func (m pipeMemory) Read() proc.HostMemory {
	return proc.HostMemory{Total: 16 << 30, Available: m.avail}
}

// A job is admitted against the machine: under critical pressure it waits (and says so), and a
// cancelled wait ends the job; with room it goes at once. Leases may overbook only with room.
func TestMachineAdmissionIsWired(t *testing.T) {
	for _, c := range []struct {
		name  string
		level proc.PressureLevel
		avail int64
		waits bool
	}{
		{"room", proc.PressureNormal, 8 << 30, false},
		{"critical pressure", proc.PressureCritical, 8 << 30, true},
		{"under the reserve", proc.PressureNormal, 100 << 20, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, err := New(Config{Home: filepath.Join(t.TempDir(), "home"), Packs: []string{},
				Pressure: pipePressure{c.level}, Memory: pipeMemory{c.avail}})
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close(context.Background())
			// A wait ends when it says so: the note is the sign it waits, the cancel ends it.
			ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
			defer cancel()
			var notes []string
			_, err = p.machine.Wait(ctx, p.shedIdle, func(s string) {
				notes = append(notes, s)
				if strings.Contains(s, "waiting for memory") {
					cancel()
				}
			})
			if waited := err != nil; waited != c.waits {
				t.Fatalf("waited %v (notes %q), want %v", waited, notes, c.waits)
			}
			if c.waits && (len(notes) == 0 || !strings.Contains(notes[len(notes)-1], "waiting for memory")) {
				t.Fatalf("notes %q", notes)
			}
			if r := p.leases.Snapshot(); r.Budget <= 0 {
				t.Fatalf("snapshot %+v", r)
			}
		})
	}
}

// Status says what holds leased memory past the budget, and nothing when it is within it (ticket
// JK-4FR0Y: "47.6 GiB of 27.4 GiB budget leased" with no word why).
func TestOverBudgetSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name string
		snap proc.Snapshot
		want string
	}{
		{name: "within the budget", snap: proc.Snapshot{Budget: 8 << 30, Charged: 4 << 30}},
		{name: "overbooked", snap: proc.Snapshot{Budget: 8 << 30, Charged: 10 << 30, Overbooked: 2 << 30, OverbookedLeases: 3, OverbookedBytes: 3 << 30},
			want: "2.0 GiB past it: 3 lease(s) of 3.0 GiB granted past it while the machine had the memory free"},
		{name: "every cause", snap: proc.Snapshot{Budget: 8 << 30, Charged: 12 << 30, Overbooked: 4 << 30, OverbookedLeases: 1, OverbookedBytes: 1 << 30, Excess: 1 << 30, Others: 2 << 30},
			want: "4.0 GiB past it: 1 lease(s) of 1.0 GiB granted past it while the machine had the memory free; 1.0 GiB resident above leases; 2.0 GiB leased by other daemons"},
		{name: "no cause recorded", snap: proc.Snapshot{Budget: 8 << 30, Charged: 9 << 30, Overbooked: 1 << 30}, want: "1.0 GiB past it"},
	} {
		if got := overBudget(c.snap); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
