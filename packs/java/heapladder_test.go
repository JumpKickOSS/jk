package javapack_test

import (
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaTestHeapLadder proves a test JVM that runs out of the heap the pack planned (384 MiB)
// runs again on twice the heap, up to three times, as jk's engine climbs its heap ladder: a suite
// that holds 600 MiB passes on the second try, the first try's failure does not count, and the run
// says it climbed.
func TestJavaTestHeapLadder(t *testing.T) {
	d, home := setup(t)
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
	b := newBuilder(t, d, home, dir)
	b.verb = "test"
	b.request = &protocol.BuildRequest{}
	did, _ := b.build()
	if did["test"] != "ran" {
		t.Fatalf("a suite that needs 600 MiB on a 384 MiB heap: %v; diagnostics %v", did, b.diagnostics())
	}
	var climbed bool
	for _, dg := range b.diagnostics() {
		if strings.Contains(dg.Message, "ran out of heap at 384 MiB; running it again at 768 MiB") {
			climbed = true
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
}
