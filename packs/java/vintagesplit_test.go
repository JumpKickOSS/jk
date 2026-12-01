package javapack_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// caseKeys are the run's cases as "<outcome> <container path>/<case>", sorted.
func caseKeys(cases []protocol.TestResult) []string {
	var out []string
	for _, c := range cases {
		out = append(out, string(c.Outcome)+" "+strings.Join(c.Test.Container, "/")+"/"+c.Test.Case)
	}
	slices.Sort(out)
	return out
}

// TestJavaVintageSplitRunsWhatOneJvmRuns proves a suite of JUnit 3, JUnit 4 and Jupiter tests
// split over test JVMs reports exactly the cases one JVM reports. The split's list of classes
// names the test root's classes without discovering the JUnit 3 and 4 ones (a discovery runs every
// suite() once more before the first test: guava-tests' 66 s), and only them: a suite() builds its
// tests from a class the build's class filter leaves out (guava's @Ignore'd *Tester classes, in
// another module), which, queued as a class of its own, ran on its own and reported its tests
// skipped (guava: 1,032 extra skipped cases).
func TestJavaVintageSplitRunsWhatOneJvmRuns(t *testing.T) {
	d, home := setupJUnit4(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), junit4Toml+"\n[java.test]\nexclude-classes = [\"regex:.*Tester\"]\n")
	for i := range 40 {
		write(t, filepath.Join(dir, fmt.Sprintf("src/test/java/com/example/Three%02dTest.java", i)), fmt.Sprintf(`package com.example;

import junit.framework.TestCase;

public class Three%02dTest extends TestCase {
    public void testAdds() {
        assertEquals(2, 1 + 1);
    }
}
`, i))
		write(t, filepath.Join(dir, fmt.Sprintf("src/test/java/com/example/Four%02dTest.java", i)), fmt.Sprintf(`package com.example;

import static org.junit.Assert.assertEquals;

import org.junit.Ignore;
import org.junit.Test;

public class Four%02dTest {
    @Test
    public void adds() {
        assertEquals(2, 1 + 1);
    }

    @Ignore("not today")
    @Test
    public void skipped() {}
}
`, i))
	}
	write(t, filepath.Join(dir, "src/test/java/com/example/JupiterTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class JupiterTest {
    @Test
    void adds() {
        assertEquals(2, 1 + 1);
    }
}
`)
	// A tester: run inside a suite only (guava's AbstractTester classes are @Ignore'd for runners
	// that would run them on their own).
	write(t, filepath.Join(dir, "src/test/java/com/example/SizeTester.java"), `package com.example;

import junit.framework.TestCase;
import org.junit.Ignore;

@Ignore
public class SizeTester extends TestCase {
    public void testOne() {}

    public void testTwo() {}
}
`)
	write(t, filepath.Join(dir, "src/test/java/com/example/SizeSuiteTest.java"), `package com.example;

import junit.framework.Test;
import junit.framework.TestCase;
import junit.framework.TestSuite;

public class SizeSuiteTest extends TestCase {
    public static Test suite() {
        TestSuite outer = new TestSuite("sizes");
        TestSuite empty = new TestSuite("size: zero");
        empty.addTest(new TestSuite(SizeTester.class));
        outer.addTest(empty);
        return outer;
    }
}
`)
	b := newBuilder(t, d, home, dir)
	did, _ := b.build()
	expect(t, "split", did, map[string]string{"test": "ran"})
	var split int64
	for _, a := range b.plan.Actions {
		if a.Kind == "java:test" && a.Cost != nil {
			split = a.Cost.Scale
		}
	}
	if split < 2 {
		t.Fatalf("the suite was planned over %d test JVMs, want a split", split)
	}
	cases := caseKeys(b.cases())
	for _, c := range b.cases() {
		if len(c.Test.Container) > 0 && strings.HasSuffix(c.Test.Container[0], "Tester") {
			t.Errorf("split: the tester ran as a class of its own: %v %s", c.Test, c.Outcome)
		}
	}
	// 40 JUnit 3, 40 JUnit 4 (and 40 skipped), Jupiter's one, the suite's two and the fixture's
	// own GreeterTest's two.
	if len(cases) != 125 {
		t.Errorf("split: %d cases, want 125: %q", len(cases), cases)
	}

	write(t, filepath.Join(dir, "jk.toml"), junit4Toml+"\n[java.test]\nexclude-classes = [\"regex:.*Tester\"]\nworkers = 1\n")
	b.force = true
	did, _ = b.build()
	expect(t, "one JVM", did, map[string]string{"test": "ran"})
	if one := caseKeys(b.cases()); !slices.Equal(one, cases) {
		t.Errorf("one JVM and the split differ:\n one: %q\nsplit: %q", one, cases)
	}
}
