package pack

import (
	"strings"
	"testing"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

const mib = proc.MiB

func TestReservation(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		declared, ceiling, floor int64
		samples                  []journal.MemorySample
		scale                    int64
		want                     int64
	}{
		{"nothing remembered: what was declared", 5 << 30, 5 << 30, 0, nil, 0, 5 << 30},
		{"a peak without a size: the peak and the 64 MiB floor margin", 1024 * mib, 1024 * mib, 0,
			[]journal.MemorySample{{Peak: 300 * mib}}, 0, 364 * mib},
		{"a large peak: 15 % margin", 5 << 30, 5 << 30, 0,
			[]journal.MemorySample{{Peak: 2000 * mib}}, 0, 2300 * mib},
		{"the largest of the samples", 5 << 30, 5 << 30, 0,
			[]journal.MemorySample{{Peak: 1000 * mib}, {Peak: 2000 * mib}, {Peak: 1500 * mib}}, 0, 2300 * mib},
		{"never above the ceiling", 1024 * mib, 1024 * mib, 0,
			[]journal.MemorySample{{Peak: 1000 * mib}}, 0, 1024 * mib},
		{"never below the floor", 1024 * mib, 1024 * mib, 512 * mib,
			[]journal.MemorySample{{Peak: 100 * mib}}, 0, 512 * mib},
		{"a run twice the size predicts twice the peak", 8 << 30, 8 << 30, 0,
			[]journal.MemorySample{{Peak: 1000 * mib, Scale: 10}}, 20, 2300 * mib},
		{"a smaller run keeps the peak", 8 << 30, 8 << 30, 0,
			[]journal.MemorySample{{Peak: 1000 * mib, Scale: 20}}, 10, 1150 * mib},
		{"a run measured at this scale is not predicted from a smaller one", 8 << 30, 8 << 30, 0,
			[]journal.MemorySample{{Peak: 900 * mib, Scale: 6}, {Peak: 1000 * mib, Scale: 1}}, 6, 1150 * mib},
		{"a larger run measured: the smaller one's peak still counts, unscaled", 8 << 30, 8 << 30, 0,
			[]journal.MemorySample{{Peak: 600 * mib, Scale: 8}, {Peak: 1000 * mib, Scale: 2}}, 6, 1150 * mib},
		{"samples with no peak are not evidence", 700 * mib, 700 * mib, 0,
			[]journal.MemorySample{{Ceiling: 1 << 30, Raised: true}}, 0, 700 * mib},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := reservation(tt.declared, tt.ceiling, tt.floor, tt.samples, tt.scale); got != tt.want {
				t.Errorf("reservation = %d MiB, want %d MiB", got/mib, tt.want/mib)
			}
		})
	}
}

func TestNextCeiling(t *testing.T) {
	cur := int64(512 * mib)
	var seen []int64
	for retries := 0; ; retries++ {
		next, ok := nextCeiling(cur, 0, retries)
		if !ok {
			break
		}
		seen = append(seen, next)
		cur = next
	}
	if len(seen) != MemoryRetries || seen[0] != 1024*mib || seen[2] != 4096*mib {
		t.Fatalf("ladder from 512 MiB: %v (want three doublings)", seen)
	}
	if next, ok := nextCeiling(3<<30, 4<<30, 0); !ok || next != 4<<30 {
		t.Errorf("held to the limit: %d %v", next, ok)
	}
	if _, ok := nextCeiling(4<<30, 4<<30, 0); ok {
		t.Error("at the limit already: a retry gives nothing more")
	}
	if _, ok := nextCeiling(0, 0, 0); ok {
		t.Error("an unknown ceiling is not doubled")
	}
}

func TestRaisedCeiling(t *testing.T) {
	if got := raisedCeiling([]journal.MemorySample{{Ceiling: 2 << 30, Raised: true}, {Ceiling: 1 << 30}}); got != 2<<30 {
		t.Errorf("newest raised: %d", got)
	}
	if got := raisedCeiling([]journal.MemorySample{{Ceiling: 1 << 30}, {Ceiling: 2 << 30, Raised: true}}); got != 0 {
		t.Errorf("a newer unraised sample ends it: %d", got)
	}
}

func TestDiedOfMemory(t *testing.T) {
	jvm := &protocol.OutOfMemory{ExitCodes: []int{3}, Signals: []string{"killed"}, Lines: []string{"java.lang.OutOfMemoryError"}}
	node := &protocol.OutOfMemory{Signals: []string{"aborted"}, Lines: []string{"JavaScript heap out of memory"}}
	for _, tt := range []struct {
		name string
		spec *protocol.OutOfMemory
		exit *proc.Exit
		tail []string
		want bool
	}{
		{"no spec", nil, &proc.Exit{Code: 3}, nil, false},
		{"ExitOnOutOfMemoryError", jvm, &proc.Exit{Code: 3}, nil, true},
		{"the JVM's words", jvm, &proc.Exit{Code: 1}, []string{"Terminating due to java.lang.OutOfMemoryError: Java heap space"}, true},
		{"an OOM kill", jvm, &proc.Exit{Code: -1, Signal: "killed"}, nil, true},
		{"another exit", jvm, &proc.Exit{Code: 1}, []string{"error: cannot find symbol"}, false},
		{"Node's heap limit", node, &proc.Exit{Code: -1, Signal: "aborted"}, []string{"FATAL ERROR: Reached heap limit Allocation failed - JavaScript heap out of memory"}, true},
		{"Node's other death", node, &proc.Exit{Code: 1}, []string{"TypeError: x is undefined"}, false},
	} {
		if got := diedOfMemory(tt.spec, tt.exit, tt.tail); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// A death a limit apart from the ceiling names is that limit's, whatever the exit or the
// runtime's general words; the rest is read as diedOfMemory reads it.
func TestReadMemoryDeath(t *testing.T) {
	spec := &protocol.OutOfMemory{ExitCodes: []int{3}, Signals: []string{"killed"}, Lines: []string{"out of memory"},
		Limits: []protocol.MemoryLimit{
			{Name: "stack", Lines: []string{"out of memory: stack"}, Arg: "-stack="},
			{Name: "handles", Lines: []string{"no handle left", "handle table full"}},
		}}
	for _, tt := range []struct {
		name    string
		spec    *protocol.OutOfMemory
		exit    *proc.Exit
		tail    []string
		ceiling bool
		limit   string
	}{
		{"no spec", nil, &proc.Exit{Code: 3}, []string{"out of memory: stack"}, false, ""},
		{"its exit code alone", spec, &proc.Exit{Code: 3}, nil, true, ""},
		{"the general words", spec, &proc.Exit{Code: 1}, []string{"fatal: out of memory"}, true, ""},
		{"a kill", spec, &proc.Exit{Code: -1, Signal: "killed"}, nil, true, ""},
		{"a limit's words win over its exit code", spec, &proc.Exit{Code: 3}, []string{"x", "Terminating: out of memory: stack"}, false, "stack"},
		{"any of a limit's texts", spec, &proc.Exit{Code: 1}, []string{"handle table full"}, false, "handles"},
		{"another death", spec, &proc.Exit{Code: 1}, []string{"error: cannot find symbol"}, false, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d := readMemoryDeath(tt.spec, tt.exit, proc.MemoryKill{}, tt.tail)
			got := ""
			if d.limit != nil {
				got = d.limit.Name
			}
			if d.ceiling != tt.ceiling || got != tt.limit {
				t.Errorf("ceiling %v limit %q, want %v %q", d.ceiling, got, tt.ceiling, tt.limit)
			}
		})
	}
}

// Who sent a SIGKILL decides what it says of the ceiling: one nobody can tell reads as the pack
// declares it, one at the cap is never retried, and one that came of something else than the
// process's own memory is no death of its ceiling, unless its own last words say so.
func TestReadMemoryDeathOfAKill(t *testing.T) {
	spec := &protocol.OutOfMemory{Signals: []string{"killed"}, Lines: []string{"out of memory"}}
	exit := &proc.Exit{Code: -1, Signal: "killed"}
	for _, tt := range []struct {
		name string
		spec *protocol.OutOfMemory
		kill proc.KillCause
		tail []string
		want memoryDeath
	}{
		{"not known", spec, proc.KillUnknown, nil, memoryDeath{ceiling: true}},
		{"at its cap", spec, proc.KillAtCap, nil, memoryDeath{atCap: true}},
		{"at its cap, saying it ran out", spec, proc.KillAtCap, []string{"out of memory"}, memoryDeath{atCap: true}},
		{"at its cap, with nothing declared", nil, proc.KillAtCap, nil, memoryDeath{atCap: true}},
		{"the host ran out", spec, proc.KillByKernel, nil, memoryDeath{killed: true}},
		{"somebody's kill", spec, proc.KillOutside, nil, memoryDeath{killed: true}},
		{"killed as it ran out", spec, proc.KillByKernel, []string{"out of memory"}, memoryDeath{ceiling: true, killed: true}},
		{"the signal not declared", &protocol.OutOfMemory{}, proc.KillByKernel, nil, memoryDeath{}},
	} {
		if got := readMemoryDeath(tt.spec, exit, proc.MemoryKill{Cause: tt.kill}, tt.tail); got != tt.want {
			t.Errorf("%s: %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

// A limit is jk's to raise only when one argument of the launch sets it and its size reads.
func TestLimitArg(t *testing.T) {
	for _, tt := range []struct {
		name string
		argv []string
		arg  string
		at   int
		size int64
		ok   bool
	}{
		{"MiB", []string{"run", "-meta=1024m", "-x"}, "-meta=", 1, 1 << 30, true},
		{"GiB, upper case", []string{"-meta=2G"}, "-meta=", 0, 2 << 30, true},
		{"KiB", []string{"-meta=512k"}, "-meta=", 0, 512 << 10, true},
		{"bytes", []string{"-meta=4096"}, "-meta=", 0, 4096, true},
		{"not set", []string{"run", "-x"}, "-meta=", 0, 0, false},
		{"a person's beside the launch's", []string{"-meta=1024m", "-meta=2g"}, "-meta=", 0, 0, false},
		{"no argument declared", []string{"-meta=1024m"}, "", 0, 0, false},
		{"not a size", []string{"-meta=lots"}, "-meta=", 0, 0, false},
		{"zero", []string{"-meta=0"}, "-meta=", 0, 0, false},
		{"overflow", []string{"-meta=99999999999t"}, "-meta=", 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			at, size, ok := limitArg(tt.argv, tt.arg)
			if ok != tt.ok || ok && (at != tt.at || size != tt.size) {
				t.Errorf("limitArg = %d %d %v, want %d %d %v", at, size, ok, tt.at, tt.size, tt.ok)
			}
		})
	}
	for n, want := range map[int64]string{2 << 30: "2g", 1536 << 20: "1536m", 3 << 10: "3k", 1000: "1000", 1 << 40: "1t"} {
		if got := formatSize(n); got != want {
			t.Errorf("formatSize(%d) = %q, want %q", n, got, want)
		}
		if back, ok := parseSize(formatSize(n)); !ok || back != n {
			t.Errorf("parseSize(formatSize(%d)) = %d %v", n, back, ok)
		}
	}
}

// A raised limit sets the launch's own argument, never one a person added beside it, and never
// another key's.
func TestWithRaisedLimits(t *testing.T) {
	var r raised
	r.raise(limitKey("p/w", "-meta="), 2<<30)
	r.raise(limitKey("p/other", "-meta="), 8<<30)
	argv := []string{"run", "-meta=1024m"}
	got := withRaisedLimits(argv, "p/w", &r)
	if strings.Join(got, " ") != "run -meta=2g" || argv[1] != "-meta=1024m" {
		t.Errorf("raised: %q (launch %q)", got, argv)
	}
	if got := withRaisedLimits([]string{"run", "-meta=1024m", "-meta=4g"}, "p/w", &r); strings.Join(got, " ") != "run -meta=1024m -meta=4g" {
		t.Errorf("a person's argument beside it: %q", got)
	}
	if got := withRaisedLimits([]string{"-meta=4g"}, "p/w", &r); got[0] != "-meta=4g" {
		t.Errorf("lowered: %q", got)
	}
	if got := withRaisedLimits(argv, "p", &r); got[1] != "-meta=1024m" {
		t.Errorf("another key's raise applied: %q", got)
	}
}

func TestRetryLines(t *testing.T) {
	got := retryLine("worker java/javac", "app:java:compile", 1<<30, 2<<30, 1)
	if !strings.Contains(got, "ran out of memory at 1.0 GiB running app:java:compile; ran it again at 2.0 GiB (retry 1 of 3)") {
		t.Errorf("retry line: %q", got)
	}
	got = spentLine("worker java/javac", "app:java:compile", []int64{1 << 30, 2 << 30}, 2<<30)
	if !strings.Contains(got, "the most this machine's memory budget leases is 2.0 GiB") {
		t.Errorf("spent at the limit: %q", got)
	}
	got = spentLine("w", "a", []int64{1, 2, 3, 4}, 0)
	if !strings.Contains(got, "the retries are spent (3)") {
		t.Errorf("spent retries: %q", got)
	}
}

// A raised ceiling is the least a worker starts at, its slots' memory not added again: a
// 5.3 GiB worker of 24 slots that died starts again at 10.6 GiB, not 14.9.
func TestARaisedCeilingIsAFloorOnTheWholeWorker(t *testing.T) {
	launch := protocol.WorkerLaunch{Concurrency: 24, Reuse: "warm",
		Memory: protocol.MemorySpec{DefaultBytes: 1 << 30, PerSlotBytes: 192 * mib}}
	host := proc.HostMemory{Total: 64 << 30, Available: 60 << 30}
	o, _ := offerFor(launch, 1<<30, 24, 0, 0, 0, 0, host)
	if o.Slots != 24 || o.Size != (1<<30)+23*192*mib {
		t.Fatalf("declared offer: %+v", o)
	}
	launch.Memory.MinBytes = 2 * o.Size
	r, _ := offerFor(launch, 1<<30, 24, 0, 0, 0, 0, host)
	if r.Slots != 24 || r.Size != 2*o.Size {
		t.Fatalf("raised offer: %d slots at %s, want 24 at %s", r.Slots, proc.FormatBytes(r.Size), proc.FormatBytes(2*o.Size))
	}
}

// A host that died of memory is reaped (closed) by its watcher, which may come before the
// execution it served asks how it ended: that close is not one on purpose. One closed while it
// still ran was.
func TestAPeerClosedAfterItDiedStillDiedOfMemory(t *testing.T) {
	spec := &protocol.OutOfMemory{ExitCodes: []int{3}}
	gone := &endpoint{done: make(chan struct{}), stop: func() {}}
	gone.exit = &proc.Exit{Code: 3}
	gone.finish("exited with code 3")
	gone.close()
	if !gone.memoryDeath(spec).ceiling {
		t.Error("a peer reaped after it exited 3 did not die of memory")
	}
	stopped := &endpoint{done: make(chan struct{}), stop: func() {}}
	stopped.close()
	stopped.exit = &proc.Exit{Code: 3}
	stopped.finish("exited with code 3")
	if d := stopped.memoryDeath(spec); d.ceiling || d.limit != nil {
		t.Error("a peer closed on purpose while it ran died of memory")
	}
}

func TestChildDemand(t *testing.T) {
	b := basisDigest("jdk17 -Xss1m")
	for _, tt := range []struct {
		name    string
		samples []journal.MemorySample
		size    int64
		basis   string
		want    int64
	}{
		{"nothing remembered: none", nil, 10, b, 0},
		{"samples with no demand are not evidence", []journal.MemorySample{{Peak: 900 * mib, Basis: b}}, 10, b, 0},
		{"the largest of the window", []journal.MemorySample{
			{Demand: 200 * mib, Size: 10, Basis: b}, {Demand: 300 * mib, Size: 10, Basis: b}, {Demand: 250 * mib, Size: 10, Basis: b},
		}, 10, b, 300 * mib},
		{"another basis (another JDK line, other flags) is dropped", []journal.MemorySample{
			{Demand: 300 * mib, Size: 10, Basis: basisDigest("jdk21 -Xss1m")}, {Demand: 200 * mib, Size: 10, Basis: b},
		}, 10, b, 200 * mib},
		{"every sample under another basis: none", []journal.MemorySample{{Demand: 300 * mib, Size: 10, Basis: basisDigest("jdk21")}}, 10, b, 0},
		{"a larger suite grows it by its size", []journal.MemorySample{{Demand: 200 * mib, Size: 100, Basis: b}}, 150, b, 300 * mib},
		{"a smaller suite keeps it", []journal.MemorySample{{Demand: 200 * mib, Size: 100, Basis: b}}, 40, b, 200 * mib},
		{"a suite more than twice as large is not predicted from it", []journal.MemorySample{{Demand: 200 * mib, Size: 100, Basis: b}}, 201, b, 0},
		{"no size said: no growth", []journal.MemorySample{{Demand: 200 * mib, Basis: b}}, 150, b, 200 * mib},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := childDemand(tt.samples, tt.size, tt.basis); got != tt.want {
				t.Errorf("childDemand = %d MiB, want %d MiB", got/mib, tt.want/mib)
			}
		})
	}
	if basisDigest("") != "" || basisDigest("a") == basisDigest("b") || basisDigest("a") != basisDigest("a") {
		t.Error("basisDigest: empty stays empty, the same words the same digest, other words another")
	}
}
