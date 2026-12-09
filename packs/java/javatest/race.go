package javatest

import "fmt"

// RaceClass is the source of test class name (package com.example) that races class other on a
// file in the working directory a split suite's test JVMs share, as assertj-core's two converter
// tests race on target/convert-junit-assertions-to-assertj-test-temp-file.txt: it writes its own
// name to the file and reads it back. Between the write and the read it waits, bounded by
// RaceWaitSeconds, until the other class has written too (its marker file), but only while another
// test JVM of the same run is alive (a sibling of its own JVM, started by the same parent from the
// same java): so whenever the two run in different JVMs of one run they collide, however far apart
// those JVMs started, and the second writer wins while the first fails. Waiting holds this class's
// JVM, so a JVM that started late still pulls the other class while this one waits. Alone (a rerun,
// a JVM of its own after the others) the class returns at once and passes; after the other in the
// same JVM it waits at most until the other JVMs end. Each removes the other's marker once it saw
// it, and its own when it stopped waiting: the next run starts with none.
//
// The packs/java tests and the e2e ones share it: a race the pack must answer is written once.
func RaceClass(name, other string) string {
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
        while (!Files.exists(theirs) && System.nanoTime() < until && othersAlive()) Thread.sleep(20);
        if (!Files.deleteIfExists(theirs)) Files.deleteIfExists(mine);
        assertEquals("%[1]s", Files.readString(shared));
    }

    /** Whether another test JVM of this run is alive: a sibling started from the same java. */
    private static boolean othersAlive() {
        ProcessHandle me = ProcessHandle.current();
        String java = me.info().command().orElse("");
        return me.parent()
                .map(p -> p.children()
                        .anyMatch(c -> c.pid() != me.pid() && c.isAlive()
                                && c.info().command().orElse("").equals(java)))
                .orElse(false);
    }
}
`, name, other, RaceWaitSeconds)
}

// RaceWaitSeconds bounds a race class's wait for the other: longer than a loaded machine takes to
// start a split's second test JVM (more than 3 s on a 4-vCPU CI runner). A class with no other
// test JVM alive beside it does not wait.
const RaceWaitSeconds = 15
