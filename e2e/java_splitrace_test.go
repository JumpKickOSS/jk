package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// A Java suite split over two test JVMs whose classes race on a file in the working directory the
// JVMs share (assertj-core's converter tests, both of which fail when they overlap): jk test is
// green, says which classes passed only when run apart, counts them in the summary ("passed on a
// rerun") and in the run's record; a second run keeps them together in one test JVM of their own
// beside the others, where they no longer overlap, and reruns nothing.
func TestJavaSplitRaceSaidAndCounted(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	for i := range 80 {
		name := fmt.Sprintf("Filler%02dTest", i)
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"),
			"package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass "+name+" {\n    @Test\n    void passes() {}\n}\n")
	}
	for _, name := range []string{"RaceOneTest", "RaceTwoTest"} {
		// Each appends its name to a log, waits and expects to find only its own: two at once both fail.
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.List;
import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void seesOnlyItself() throws Exception {
        Path log = Path.of("target", "race-log.txt");
        Files.createDirectories(log.getParent());
        try {
            Files.writeString(log, "`+name+`\n", StandardOpenOption.CREATE, StandardOpenOption.APPEND);
            Thread.sleep(3000);
            assertEquals(List.of("`+name+`"), Files.readAllLines(log));
        } finally {
            Files.deleteIfExists(log);
        }
    }
}
`)
	}
	r := firstJavaBuild(t, e, dir, "test")
	out := r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	for _, want := range []string{"passed when run apart from the other test JVMs", "com.example.RaceOneTest", "com.example.RaceTwoTest", "2 test containers passed only on a rerun"} {
		if !strings.Contains(out, want) {
			t.Errorf("jk test output lacks %q:\n%s", want, out)
		}
	}
	if r = e.jk(dir, "-O", "jsonl", "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, `"passedOnRerun":2`) {
		t.Errorf("history show 1 -O jsonl does not count the rerun: %s", r)
	}
	if r = e.jk(dir, "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, "2 passed on a rerun") {
		t.Errorf("history show 1 does not say the rerun: %s", r)
	}

	r = e.jk(dir, "test", "--rerun")
	out = r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk test --rerun: %s", r)
	}
	if strings.Contains(out, "passed when run apart") || strings.Contains(out, "on a rerun") {
		t.Errorf("the second run reran the class:\n%s", out)
	}
	if !strings.Contains(out, "kept together in one test JVM beside the others") {
		t.Errorf("the second run does not say which classes it kept together:\n%s", out)
	}
}
