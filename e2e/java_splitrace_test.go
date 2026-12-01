package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// A Java suite split over two test JVMs whose classes race on a file in the working directory the
// JVMs share (assertj-core's converter tests): jk test is green, says which class passed only when
// run apart, counts it in the summary ("passed on a rerun") and in the run's record; a second run
// keeps it apart from the start and reruns nothing.
func TestJavaSplitRaceSaidAndCounted(t *testing.T) {
	e := javaEnv(t)
	dir := fixture(t, "javaapp")
	for i := range 80 {
		name := fmt.Sprintf("Filler%02dTest", i)
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"),
			"package com.example;\n\nimport org.junit.jupiter.api.Test;\n\nclass "+name+" {\n    @Test\n    void passes() {}\n}\n")
	}
	for _, name := range []string{"RaceOneTest", "RaceTwoTest"} {
		write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;

class `+name+` {
    @Test
    void readsBackWhatItWrote() throws Exception {
        Path shared = Path.of("target", "race-file.txt");
        Files.createDirectories(shared.getParent());
        Files.writeString(shared, "`+name+`");
        Thread.sleep(3000);
        assertEquals("`+name+`", Files.readString(shared));
    }
}
`)
	}
	r := firstJavaBuild(t, e, dir, "test")
	out := r.stdout + r.stderr
	if r.code != 0 {
		t.Fatalf("jk test: %s", r)
	}
	for _, want := range []string{"passed when run apart from the other test JVMs", "com.example.Race", "1 test container passed only on a rerun"} {
		if !strings.Contains(out, want) {
			t.Errorf("jk test output lacks %q:\n%s", want, out)
		}
	}
	if r = e.jk(dir, "-O", "jsonl", "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, `"passedOnRerun":1`) {
		t.Errorf("history show 1 -O jsonl does not count the rerun: %s", r)
	}
	if r = e.jk(dir, "history", "show", "1"); r.code != 0 || !strings.Contains(r.stdout, "1 passed on a rerun") {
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
	if !strings.Contains(out, "kept apart from the other test JVMs") {
		t.Errorf("the second run does not say which classes it kept apart:\n%s", out)
	}
}
