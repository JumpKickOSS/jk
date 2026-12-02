package javapack_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/protocol"
)

// bigTest holds 600 MiB.
const bigTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class BigTest {
    static byte[][] held;

    @Test
    void holdsSixHundredMiB() {
        held = new byte[600][];
        for (int i = 0; i < held.length; i++) held[i] = new byte[1 << 20];
        assertEquals(600, held.length);
    }
}
`

// midTest holds 500 MiB in arrays of 256 KiB, small enough for G1 to keep in ordinary regions (a
// 1 MiB array is humongous and takes two regions): it runs out at 384 MiB and fits in 768 MiB. The
// arrays are filled with random bytes: macOS's memory compressor keeps pages of zeros in next to
// nothing, and the footprint jk remembers there (phys_footprint) said 78 MiB for 500 MiB of them.
const midTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class BigTest {
    static byte[][] held;

    @Test
    void holdsFiveHundredMiB() {
        held = new byte[2000][];
        java.util.SplittableRandom random = new java.util.SplittableRandom(1);
        for (int i = 0; i < held.length; i++) {
            held[i] = new byte[256 << 10];
            for (int j = 0; j < held[i].length; j += 8) {
                long r = random.nextLong();
                for (int k = 0; k < 8; k++) held[i][j + k] = (byte) (r >>> (8 * k));
            }
        }
        assertEquals(2000, held.length);
    }
}
`

// smallTest fails when it runs a second time in one run (RUN names its marker in the suite's temp root).
const smallTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertFalse;

import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import org.junit.jupiter.api.Test;

class ASmallTest {
    @Test
    void runsOncePerRun() throws Exception {
        Path ran = Path.of(System.getProperty("java.io.tmpdir")).resolve("small-ran-RUN");
        assertFalse(Files.exists(ran), "ASmallTest ran again after it passed");
        Files.writeString(ran, "x", StandardOpenOption.CREATE_NEW);
    }
}
`

// smallBudget is a memory budget whose first test heap is 384 MiB (a quarter of it), on a ledger
// with room for the ladder's rungs.
func smallBudget(book pack.MemoryBook) func(*pack.Config) {
	return func(c *pack.Config) {
		c.Memory = book
		c.MemoryBudget = 1536 << 20
		c.Leases = proc.NewLeases(proc.LeaseConfig{Capacity: func() int64 { return 8 << 30 }, Slots: func() int { return 8 }})
	}
}

// TestJavaTestHeapLadder proves a test JVM that runs out of the heap the pack planned (384 MiB on
// a 1.5 GiB budget) runs again on twice the heap, up to three times, as jk's engine climbs its
// heap ladder: a suite that holds 600 MiB passes on the second try, the first try's failure does
// not count, the class the JVM finished green before it ran out does not run again, and the run
// says it climbed. jkd remembers where the ladder ended (and what the test JVM held): the next run
// of the suite starts there, with no climb.
func TestJavaTestHeapLadder(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	write(t, dir+"/src/test/java/com/example/BigTest.java", bigTest)
	write(t, dir+"/src/test/java/com/example/ASmallTest.java", strings.ReplaceAll(smallTest, "RUN", "1"))
	// ASmallTest first, so it has passed when BigTest runs out.
	write(t, dir+"/src/test/resources/junit-platform.properties", "junit.jupiter.testclass.order.default=org.junit.jupiter.api.ClassOrderer$ClassName\n")
	b := newBuilder(t, d, home, dir, smallBudget(book))
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	did, _ := b.build()
	if did["test"] != "ran" {
		t.Fatalf("a suite that needs 600 MiB on a 384 MiB heap: %v; diagnostics %v", did, b.diagnostics())
	}
	var climbed bool
	ended := "384 MiB"
	for _, dg := range b.diagnostics() {
		if strings.Contains(dg.Message, "ran out of heap at 384 MiB; running it again at 768 MiB") {
			climbed = true
		}
		// The rung the ladder ended on (G1 keeps each 1 MiB array as a humongous object, so the
		// suite may run out at 768 MiB too).
		if _, at, ok := strings.Cut(dg.Message, "; running it again at "); ok {
			ended = at
		}
	}
	if !climbed {
		t.Errorf("the run did not say it climbed: %v", b.diagnostics())
	}
	var kept bool
	for _, dg := range b.diagnostics() {
		kept = kept || strings.Contains(dg.Message, "(1 classes it finished green are kept)")
	}
	if !kept {
		t.Errorf("the climb did not keep ASmallTest, which passed before BigTest ran out: %v", b.diagnostics())
	}
	for _, c := range b.cases() {
		if c.Outcome != protocol.TestPassed && c.Outcome != protocol.TestSkipped {
			t.Errorf("case %v: %s %s", c.Test, c.Outcome, c.Message)
		}
	}

	var peak int64
	for k, v := range book.all() {
		if strings.Contains(k, "/children/") && len(v) > 0 {
			peak = v[0].Peak
			if !v[0].Raised || v[0].Ceiling < 768<<20 {
				t.Errorf("remembered for %s: %+v, want the raised ceiling", k, v[0])
			}
		}
	}
	// Read every 200 ms while it runs: at least the 384 MiB heap the first JVM filled before it
	// ran out (the last JVM may exit between two readings of its own peak).
	if peak < 384<<20 {
		t.Errorf("the test JVMs' peak remembered: %d MiB, want at least the 384 MiB heap the first filled", peak>>20)
	}

	// A marker of its own: the suite's temp root outlives a run.
	write(t, dir+"/src/test/java/com/example/ASmallTest.java", strings.ReplaceAll(smallTest, "RUN", "2"))
	b.force = true
	did, _ = b.build()
	if did["test"] != "ran" {
		t.Fatalf("the second run: %v; diagnostics %v", did, b.diagnostics())
	}
	var started bool
	for _, dg := range b.diagnostics() {
		if strings.Contains(dg.Message, "ran out of heap") {
			t.Errorf("the second run climbed again: %s", dg.Message)
		}
		// Where the first ended, or 1.3 times what its JVM held there when that is more (TestHeaps).
		started = started || startedAtLeast(dg.Message, ended)
	}
	if !started {
		t.Errorf("the second run did not start at %s or above, where the first ended: %v", ended, b.diagnostics())
	}
}

// startedAtLeast says whether msg says the test JVMs start on a heap of at least rung ("768 MiB",
// "1.5 GiB").
func startedAtLeast(msg, rung string) bool {
	_, at, ok := strings.Cut(msg, "the test JVMs start at ")
	if !ok {
		return false
	}
	at, _, _ = strings.Cut(at, " of heap")
	return heapMiB(at) >= heapMiB(rung)
}

func heapMiB(s string) float64 {
	var v float64
	var unit string
	if _, err := fmt.Sscanf(s, "%g %s", &v, &unit); err != nil {
		return 0
	}
	if unit == "GiB" {
		return v * 1024
	}
	return v
}

// memoryBook is a pack.MemoryBook in memory.
type memoryBook struct {
	mu sync.Mutex
	m  map[string][]journal.MemorySample
}

func (b *memoryBook) Recall(key string) []journal.MemorySample {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]journal.MemorySample(nil), b.m[key]...)
}

func (b *memoryBook) Remember(key string, s journal.MemorySample) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string][]journal.MemorySample{}
	}
	b.m[key] = append([]journal.MemorySample{s}, b.m[key]...)
}

func (b *memoryBook) all() map[string][]journal.MemorySample {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := map[string][]journal.MemorySample{}
	for k, v := range b.m {
		out[k] = append([]journal.MemorySample(nil), v...)
	}
	return out
}

// TestJavaSplitSuiteRemembersItsRung (JK-3ZXF3): a suite run a JVM per class whose class ran out
// of heap runs that class again on twice the heap, and jkd remembers where the ladder ended: the
// next run's JVMs start there (or on 1.3 times what the JVM held there, when that is more).
func TestJavaSplitSuiteRemembersItsRung(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	write(t, dir+"/jk.toml", fixtureToml+"\n[java.test]\nclasses-per-jvm = 1\n")
	write(t, dir+"/src/test/java/com/example/BigTest.java", midTest)
	b := newBuilder(t, d, home, dir, smallBudget(book))
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	did, _ := b.build()
	if did["test"] != "ran" {
		t.Fatalf("first run: %v; diagnostics %v", did, b.diagnostics())
	}
	ended := ""
	for _, dg := range b.diagnostics() {
		if _, at, ok := strings.Cut(dg.Message, "; running it again at "); ok {
			ended = at
		}
	}
	if ended == "" {
		t.Fatalf("the run did not climb: %v", b.diagnostics())
	}
	if ended != "768 MiB" {
		t.Fatalf("the ladder ended at %s, want 768 MiB (the case where the re-run fits in what the split held)", ended)
	}
	// One JVM (the suite's one class) of 544 MiB was leased; one of 768 MiB needs 928: what is
	// remembered is what the worker said its JVM needs at the rung, raised past the declared.
	var raised bool
	for k, v := range book.all() {
		if strings.Contains(k, "/children/") && len(v) > 0 && v[0].Raised && v[0].Ceiling == 928<<20 {
			raised = true
		}
	}
	if !raised {
		t.Errorf("jkd remembered no raised ceiling of one 768 MiB JVM (928 MiB) for the suite: %v", book.all())
	}
	b.force = true
	if did, _ = b.build(); did["test"] != "ran" {
		t.Fatalf("second run: %v; diagnostics %v", did, b.diagnostics())
	}
	var started bool
	for _, dg := range b.diagnostics() {
		if strings.Contains(dg.Message, "ran out of heap") {
			t.Errorf("the second run climbed again: %s", dg.Message)
		}
		started = started || startedAtLeast(dg.Message, ended)
	}
	if !started {
		t.Errorf("the second run did not start at %s or above, where the first ended: %v", ended, b.diagnostics())
	}
}

// TestJavaTestFirstHeapIsTheMachines (JK-PTRFF): with nothing remembered a suite that sets no heap
// starts where jk's engine starts one (a quarter of the budget, at most 2 GiB: 1 GiB on the
// default 4 GiB), so a suite that holds 500 MiB runs once, never climbing; and the peak jkd
// remembers for its JVM is the JVM's own reading as it ended (JK-GJRWK), at least what it held.
func TestJavaTestFirstHeapIsTheMachines(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	write(t, dir+"/src/test/java/com/example/BigTest.java", midTest)
	b := newBuilder(t, d, home, dir, func(c *pack.Config) { c.Memory = book })
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	did, _ := b.build()
	if did["test"] != "ran" {
		t.Fatalf("a suite that needs 500 MiB on the first heap: %v; diagnostics %v", did, b.diagnostics())
	}
	for _, dg := range b.diagnostics() {
		if strings.Contains(dg.Message, "ran out of heap") {
			t.Errorf("the first run climbed: %s", dg.Message)
		}
	}
	var peak int64
	for k, v := range book.all() {
		if strings.Contains(k, "/children/") && len(v) > 0 {
			peak = v[0].Peak
		}
	}
	if peak < 500<<20 {
		t.Errorf("the test JVM's peak remembered: %d MiB, want at least the 500 MiB it held", peak>>20)
	}
}

// bigChildren remembers, for every execution's children, a peak far past any budget: the
// reservation is their whole ceiling.
type bigChildren struct{ memoryBook }

func (b *bigChildren) Recall(key string) []journal.MemorySample {
	if strings.Contains(key, "/children/") {
		return []journal.MemorySample{{Peak: 64 << 30, Scale: 1}}
	}
	return b.memoryBook.Recall(key)
}

// TestJavaTestRunsNarrowerOnAClampedLease proves a suite split over test JVMs whose remembered
// memory is more than the budget leaves beside the host that drives them runs at once, on fewer
// JVMs (jkd's ExecuteParams.scale), and says so: never a wait for room the host holds, never more
// JVMs than the lease pays for.
func TestJavaTestRunsNarrowerOnAClampedLease(t *testing.T) {
	d, home := setup(t)
	dir := fixture(t)
	// Eighty classes of 80 ms: after the first run their walls (6.4 s) split the suite.
	for i := range 80 {
		write(t, fmt.Sprintf("%s/src/test/java/com/example/Many%02dTest.java", dir, i), fmt.Sprintf(`package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class Many%02dTest {
    @Test
    void adds() throws Exception {
        Thread.sleep(80);
        assertEquals(2, 1 + 1);
    }
}
`, i))
	}
	var capacity atomic.Int64
	capacity.Store(8 << 30)
	leases := proc.NewLeases(proc.LeaseConfig{Capacity: capacity.Load, Slots: func() int { return 8 }, WaitAtMost: 20 * time.Second})
	b := newBuilder(t, d, home, dir, func(c *pack.Config) {
		c.Memory = &bigChildren{}
		c.MemoryBudget = 1536 << 20
		c.Leases = leases
	})
	if did, r := b.build(); !r.Success {
		t.Fatalf("build: %v; diagnostics %v", did, b.diagnostics())
	}
	// Room for what is held now and little more: the split's JVMs, reserved whole, do not fit
	// beside the host.
	capacity.Store(leases.Snapshot().Charged + 256<<20)
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	b.rerunTests = true // the build's result replays now; the split run is what is measured
	did, r := b.build()
	if did["test"] != "ran" {
		for _, n := range r.Failed {
			t.Logf("%s: %v", n, r.Nodes[n].Err)
		}
		t.Fatalf("test: %v; diagnostics %v", did, b.diagnostics())
	}
	var narrower bool
	for _, dg := range b.diagnostics() {
		narrower = narrower || strings.Contains(dg.Message, "test JVMs at once, not ")
	}
	if !narrower {
		t.Errorf("the run did not say it ran narrower: %v", b.diagnostics())
	}
	if n := len(b.cases()); n < 81 {
		t.Errorf("%d cases ran, want every class's", n)
	}
}
