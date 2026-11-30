package javapack_test

import (
	"strings"
	"sync"
	"testing"

	"jumpkick.build/jk/internal/journal"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaTestHeapLadder proves a test JVM that runs out of the heap the pack planned (384 MiB)
// runs again on twice the heap, up to three times, as jk's engine climbs its heap ladder: a suite
// that holds 600 MiB passes on the second try, the first try's failure does not count, and the run
// says it climbed. jkd remembers where the ladder ended (and what the test JVM held): the next run
// of the suite starts there, with no climb.
func TestJavaTestHeapLadder(t *testing.T) {
	d, home := setup(t)
	book := &memoryBook{}
	dir := fixture(t)
	write(t, dir+"/src/test/java/com/example/BigTest.java", `package com.example;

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
`)
	b := newBuilder(t, d, home, dir, func(c *pack.Config) { c.Memory = book })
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
		if strings.Contains(dg.Message, "the test JVMs start at "+ended+" of heap") {
			started = true
		}
	}
	if !started {
		t.Errorf("the second run did not start at %s, where the first ended: %v", ended, b.diagnostics())
	}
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
