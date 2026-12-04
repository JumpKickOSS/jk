package javapack_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// heapTest writes the heap its JVM runs on (Runtime.maxMemory, the -Xmx jk gave it) to heap-RUN.txt
// in the member's directory, then holds HOLD MiB in arrays of 256 KiB.
const heapTest = `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class HeapTest {
    static byte[][] held;

    @Test
    void holds() throws Exception {
        Files.writeString(Path.of(System.getProperty("user.dir"), "heap-RUN.txt"), Long.toString(Runtime.getRuntime().maxMemory()));
        held = new byte[HOLD * 4][];
        for (int i = 0; i < held.length; i++) held[i] = new byte[256 << 10];
        assertEquals(HOLD * 4, held.length);
    }
}
`

// heapRun writes HeapTest for run n holding hold MiB, runs the tests and returns the heap the test
// JVM ran on, in MiB, and the run's diagnostics.
func heapRun(t *testing.T, b *builder, dir string, n, hold int) (int64, []protocol.Diagnostic) {
	t.Helper()
	src := strings.ReplaceAll(strings.ReplaceAll(heapTest, "RUN", strconv.Itoa(n)), "HOLD", strconv.Itoa(hold))
	write(t, filepath.Join(dir, "src/test/java/com/example/HeapTest.java"), src)
	did, r := b.build()
	if did["test"] != "ran" {
		for _, f := range r.Failed {
			t.Logf("%s: %v", f, r.Nodes[f].Err)
		}
		// The test JVMs' own lines, whole: the step's message keeps only the last eight.
		for _, o := range b.output() {
			t.Logf("%s %s: %s", o.Step, o.Stream, o.Line)
		}
		t.Fatalf("run %d: %v; diagnostics %v", n, did, b.diagnostics())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "heap-"+strconv.Itoa(n)+".txt"))
	if err != nil {
		t.Fatalf("run %d wrote no heap: %v", n, err)
	}
	max, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return max >> 20, b.diagnostics()
}

// demands are the childDemandBytes jkd remembered for the suite's JVMs, newest first.
func demands(book *memoryBook) []int64 {
	var out []int64
	for k, v := range book.all() {
		if strings.Contains(k, "/children/") && strings.HasSuffix(k, ":java:test") {
			for _, s := range v {
				out = append(out, s.Demand)
			}
		}
	}
	return out
}

func said(ds []protocol.Diagnostic, text string) int {
	n := 0
	for _, d := range ds {
		if strings.Contains(d.Message, text) {
			n++
		}
	}
	return n
}

// TestJavaTestHeapIsLearned (JK-RM596): a test JVM's heap is learned as jk's engine learned it. The
// first run, with nothing remembered, starts on the first heap (1 GiB on the default 4 GiB budget);
// jkd remembers what the JVM's heap held at its fullest (childDemandBytes) and the second run starts
// on 1.3 times that, at least 256 MiB, saying so. A suite that then needs more than the learned heap
// runs out once, climbs one rung and passes (one retry, no failure), and the remembered demand is
// raised so the run after starts on the rung that sufficed, with no climb.
func TestJavaTestHeapIsLearned(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	b := newBuilder(t, d, home, dir, func(c *pack.Config) { c.Memory = book })
	b.verb = "test"
	b.request = &protocol.BuildRequest{}

	first, ds := heapRun(t, b, dir, 1, 0)
	if first < 900 {
		t.Fatalf("the first run's heap: %d MiB, want the first heap (1 GiB on the default budget)", first)
	}
	if n := said(ds, "of heap"); n != 0 {
		t.Errorf("the first run said where it started: %v", ds)
	}
	if dm := demands(book); len(dm) == 0 || dm[0] <= 0 || dm[0] > 256<<20 {
		t.Fatalf("remembered demand %v, want the little a JVM that holds nothing filled", dm)
	}

	second, ds := heapRun(t, b, dir, 2, 0)
	if second > 300 || second >= first {
		t.Fatalf("the second run's heap: %d MiB, want the learned 256 MiB (the floor), below the first's %d", second, first)
	}
	if said(ds, "the test JVMs start at 256 MiB of heap") != 1 {
		t.Errorf("the second run did not say it started on the learned heap: %v", ds)
	}

	// 320 MiB on a 256 MiB heap: one climb to 512 MiB, and the run passes.
	third, ds := heapRun(t, b, dir, 3, 320)
	for _, d := range ds {
		if d.Code == "java:test-heap" {
			t.Logf("run 3: %s", d.Message)
		}
	}
	// A climb read from the JVM's words (JK-PW64Q: HotSpot left no heap mark): its lines, whole.
	if said(ds, "it left no heap mark") > 0 {
		for _, o := range b.output() {
			t.Logf("run 3 %s: %s", o.Stream, o.Line)
		}
	}
	if n := said(ds, "ran out of heap at 256 MiB; running it again at 512 MiB"); n != 1 {
		t.Fatalf("the run that needs more climbed %d times from 256 MiB, want once: %v", n, ds)
	}
	if said(ds, "ran out of heap at 512 MiB") != 0 {
		t.Errorf("the run ran out again at 512 MiB: %v", ds)
	}
	if third < 500 {
		t.Errorf("the test that passed ran on %d MiB, want the 512 MiB rung", third)
	}
	for _, c := range b.cases() {
		if c.Outcome != protocol.TestPassed {
			t.Errorf("case %v: %s %s", c.Test, c.Outcome, c.Message)
		}
	}
	if dm := demands(book); len(dm) == 0 || dm[0] < 390<<20 {
		t.Fatalf("remembered demand after the climb %v, want at least the 512 MiB rung less the headroom", dm)
	}

	b.force = true
	fourth, ds := heapRun(t, b, dir, 4, 320)
	if said(ds, "ran out of heap") != 0 {
		t.Errorf("the run after the climb climbed again: %v", ds)
	}
	if fourth < 500 {
		t.Errorf("the run after the climb started on %d MiB, want at least the 512 MiB that sufficed", fourth)
	}
}

// TestJavaTestOwnHeapIsLeftAlone: a suite that sets its own -Xmx runs on it every time; nothing is
// learned for it and no heap is said.
func TestJavaTestOwnHeapIsLeftAlone(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), fixtureToml+"\n[java.test]\njvm-args = [\"-Xmx200m\"]\n")
	b := newBuilder(t, d, home, dir, func(c *pack.Config) { c.Memory = book })
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	for n := 1; n <= 2; n++ {
		got, ds := heapRun(t, b, dir, n, 0)
		if got < 180 || got > 210 {
			t.Errorf("run %d's heap: %d MiB, want the suite's own 200 MiB", n, got)
		}
		if said(ds, "of heap") != 0 {
			t.Errorf("run %d said a heap of its own: %v", n, ds)
		}
	}
	for _, dm := range demands(book) {
		if dm != 0 {
			t.Errorf("a demand was remembered for a suite's own heap: %v", demands(book))
		}
	}
}
