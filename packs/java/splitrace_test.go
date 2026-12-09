package javapack_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// raceTest writes its own name to a file the other race class writes too, relative to the working
// directory the split's test JVMs share, and reads it back, as assertj-core's two converter tests
// race on target/convert-junit-assertions-to-assertj-test-temp-file.txt. Between the write and the
// read it waits, bounded, until the other class has written too (its marker file), so whenever the
// two run in different JVMs of the same run they collide, however far apart those JVMs started:
// the second writer wins and the first fails. Waiting holds this class's JVM, so a JVM that started
// late still pulls the other class while this one waits. Alone (a rerun, a JVM of its own after
// the others) or after the other in the same JVM, the wait runs out and the class passes. Each
// removes the other's marker once it saw it, and its own when the wait ran out: the next run
// starts with none.
func raceTest(name string) string {
	other := "RaceTwoTest"
	if name == other {
		other = "RaceOneTest"
	}
	return fmt.Sprintf(`package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class %[1]s {
    @Test
    void readsBackWhatItWrote() throws Exception {
        Path dir = Path.of("target", "race");
        Files.createDirectories(dir);
        Path shared = dir.resolve("shared.txt");
        Path mine = dir.resolve("%[1]s.wrote");
        Path theirs = dir.resolve("%[2]s.wrote");
        Files.writeString(shared, "%[1]s");
        Files.writeString(mine, "");
        long until = System.nanoTime() + %[3]dL * 1_000_000_000L;
        while (!Files.exists(theirs) && System.nanoTime() < until) Thread.sleep(20);
        if (!Files.deleteIfExists(theirs)) Files.deleteIfExists(mine);
        assertEquals("%[1]s", Files.readString(shared));
    }
}
`, name, other, raceWaitSeconds)
}

// raceWaitSeconds bounds a race class's wait for the other: longer than a loaded machine takes to
// start the split's second test JVM (more than 3 s on a 4-vCPU CI runner), and paid in full by a
// class that runs alone.
const raceWaitSeconds = 15

// splitFixture is the fixture with enough test classes for the cold split's two JVMs (one per 40
// test sources) and the two race classes.
func splitFixture(t *testing.T) string {
	t.Helper()
	dir := fixture(t)
	for i := range 80 {
		name := fmt.Sprintf("Filler%02dTest", i)
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void passes() {}
}
`)
	}
	for _, name := range []string{"RaceOneTest", "RaceTwoTest"} {
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), raceTest(name))
	}
	return dir
}

// outcomesOf counts each class's cases by outcome ("RaceOneTest failed" → 1).
func outcomesOf(cases []protocol.TestResult) map[string]int {
	out := map[string]int{}
	for _, c := range cases {
		if len(c.Test.Container) == 0 {
			continue
		}
		cls := c.Test.Container[0]
		cls = cls[strings.LastIndex(cls, ".")+1:]
		out[cls+" "+string(c.Outcome)]++
	}
	return out
}

func diagnosticWith(ds []protocol.Diagnostic, code, text string) *protocol.Diagnostic {
	for i := range ds {
		if ds[i].Code == code && strings.Contains(ds[i].Message, text) {
			return &ds[i]
		}
	}
	return nil
}

// TestJavaSplitRaceRunsApart proves a split suite whose classes race on a file in the working
// directory its test JVMs share is green, honestly: the class that failed runs again alone (no
// other JVM of the module running) within the same step, its cases are reported passed on a
// rerun (attempt 2, its class container passedOnRerun) with an info diagnostic naming it. The
// next run keeps it together in a JVM of its own beside the others; here its partner (which won
// the first race and is not remembered) runs beside it at once, slowest first, so they race again
// and the one that failed passes alone again: a class that raced even so runs apart from then on,
// and the run after reruns nothing. A class that fails on its own is still red, reported once.
func TestJavaSplitRaceRunsApart(t *testing.T) {
	d, home := setup(t)
	dir := splitFixture(t)
	b := newBuilder(t, d, home, dir)

	did, _ := b.build()
	expect(t, "first build", did, map[string]string{"test": "ran"})
	got := outcomesOf(b.cases())
	if got["RaceOneTest passed"]+got["RaceTwoTest passed"] != 2 || got["RaceOneTest failed"]+got["RaceTwoTest failed"] != 0 {
		t.Errorf("first build: race classes %v, want both passed and none failed", got)
	}
	apart := diagnosticWith(b.diagnostics(), "java:test-run-apart", "passed when run apart")
	if apart == nil {
		t.Fatalf("first build: no java:test-run-apart diagnostic; diagnostics %v", b.diagnostics())
	}
	// A class that passes only apart shares state the suite's author should fix: a warning.
	if apart.Severity != protocol.SeverityWarning || !strings.Contains(apart.Message, "Race") {
		t.Errorf("first build: diagnostic %+v, want a warning naming the race class", apart)
	}
	var retried int
	for _, c := range b.cases() {
		if c.Attempt == 2 {
			retried++
			if c.Outcome != protocol.TestPassed || !strings.Contains(c.Test.Container[0], "Race") {
				t.Errorf("first build: attempt 2 on %v %s, want only the race class's passed case", c.Test, c.Outcome)
			}
		}
	}
	if retried != 1 {
		t.Errorf("first build: %d cases at attempt 2, want the one that failed in the split", retried)
	}
	var marked bool
	b.mu.Lock()
	for _, e := range b.events {
		if c, ok := e.(*protocol.TestContainer); ok && c.Result.PassedOnRerun && len(c.Result.Container) == 1 {
			marked = marked || strings.Contains(c.Result.Container[0], "Race")
		}
	}
	b.mu.Unlock()
	if !marked {
		t.Errorf("first build: no race class container marked passedOnRerun")
	}

	// The same tests again: the remembered class runs in a JVM of its own beside the others, its
	// partner among them, slowest first: they race again, and the loser passes alone again.
	b.force = true
	did, _ = b.build()
	expect(t, "second build", did, map[string]string{"test": "ran"})
	got = outcomesOf(b.cases())
	if got["RaceOneTest passed"]+got["RaceTwoTest passed"] != 2 {
		t.Errorf("second build: race classes %v, want both passed", got)
	}
	if diagnosticWith(b.diagnostics(), "java:test-run-apart", "kept together in one test JVM beside") == nil {
		t.Errorf("second build: no diagnostic saying which classes ran together beside the others; %v", b.diagnostics())
	}
	if diagnosticWith(b.diagnostics(), "java:test-run-apart", "run apart from now on") == nil &&
		diagnosticWith(b.diagnostics(), "java:test-run-apart", "passed when run apart") == nil {
		t.Errorf("second build: the race beside the others was not answered; %v", b.diagnostics())
	}

	// Once more: what raced even beside the others runs apart, or both run together; no rerun.
	did, _ = b.build()
	expect(t, "third build", did, map[string]string{"test": "ran"})
	got = outcomesOf(b.cases())
	if got["RaceOneTest passed"]+got["RaceTwoTest passed"] != 2 {
		t.Errorf("third build: race classes %v, want both passed", got)
	}
	if dg := diagnosticWith(b.diagnostics(), "java:test-run-apart", "passed "); dg != nil {
		t.Errorf("third build reran: %s", dg.Message)
	}
	if diagnosticWith(b.diagnostics(), "java:test-run-apart", "kept apart") == nil &&
		diagnosticWith(b.diagnostics(), "java:test-run-apart", "kept together") == nil {
		t.Errorf("third build: no diagnostic saying which classes ran apart or together; %v", b.diagnostics())
	}
	for _, c := range b.cases() {
		if c.Attempt > 1 {
			t.Errorf("third build: %v at attempt %d", c.Test, c.Attempt)
		}
	}

	// A class that fails on its own: red, its failure reported once.
	write(t, filepath.Join(dir, "src/test/java/com/example/BrokenTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Test;

class BrokenTest {
    @Test
    void breaks() {
        System.out.println("broken-test-output");
        fail("broken on its own");
    }
}
`)
	did, _ = b.build()
	expect(t, "fourth build", did, map[string]string{"test": "failed"})
	got = outcomesOf(b.cases())
	if got["BrokenTest failed"] != 1 || got["BrokenTest passed"] != 0 {
		t.Errorf("fourth build: BrokenTest %v, want one failed case", got)
	}
	if got["RaceOneTest failed"]+got["RaceTwoTest failed"] != 0 {
		t.Errorf("fourth build: race classes %v, want none failed", got)
	}
	if dg := diagnosticWith(b.diagnostics(), "java:test-run-apart", "passed when run apart"); dg != nil {
		t.Errorf("fourth build: a broken class was reported passed apart: %s", dg.Message)
	}
	var printed int
	b.mu.Lock()
	for _, e := range b.events {
		if o, ok := e.(*protocol.Output); ok && strings.Contains(o.Line, "broken-test-output") {
			printed++
		}
	}
	b.mu.Unlock()
	if printed > 1 {
		t.Errorf("fourth build: the broken test's output printed %d times, want once", printed)
	}
}
