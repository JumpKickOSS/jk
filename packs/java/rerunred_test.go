package javapack_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// TestJavaRedSuiteRunAgain proves a red suite run again under the same key runs whole and reports
// each case once: a class may fail on what one before it in its JVM left, so the failed one never
// runs alone with what passed replayed (0.73.0 did, and went green where a full run failed).
// Once with the suite split over JVMs of two classes each (with a heap of its own and a declared
// suite beside the default one), once over two JVMs, keeping its walls and split.
func TestJavaRedSuiteRunAgain(t *testing.T) {
	parallelRows(t)
	for _, tc := range []struct {
		name, test string
		walls      bool // the suite's class walls and split are written: the second run keeps them
	}{
		{"split", "\n[java.test]\nclasses-per-jvm = 2\njvm-args = [\"-Xmx256m\"]\n\n[java.test.suites.integration]\nclasses = [\"IT*\", \"*IT\"]\n", false},
		{"two JVMs", "\n[java.test]\nworkers = 2\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+tc.test)
			const passing = 5
			for i := range passing {
				name := "Passing" + strconv.Itoa(i) + "Test"
				write(t, filepath.Join(dir, "src/test/java/com/example/"+name+".java"), `package com.example;

import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

class `+name+` {
    @ParameterizedTest
    @ValueSource(ints = {1, 2, 3})
    void passes(int n) {}
}
`)
			}
			write(t, filepath.Join(dir, "src/test/java/com/example/BrokenTest.java"), `package com.example;

import static org.junit.jupiter.api.Assertions.fail;

import org.junit.jupiter.api.Test;

class BrokenTest {
    @Test
    void fails() {
        fail("broken on purpose");
    }

    @Test
    void passes() {}
}
`)
			state := filepath.Join(t.TempDir(), "state")
			b := newBuilder(t, f, dir, func(c *pack.Config) { c.StateRoot = state })
			type tally struct{ ran, replayed, failed int }
			count := func() (n tally, ranClasses map[string]int) {
				ranClasses = map[string]int{}
				for _, c := range b.cases() {
					if c.ReplayedFrom != 0 {
						n.replayed++
					} else {
						n.ran++
						ranClasses[c.Test.Container[0]]++
					}
					if c.Outcome == protocol.TestFailed {
						n.failed++
					}
				}
				return n, ranClasses
			}
			// GreeterTest's two, three a passing class, BrokenTest's two.
			const total = 2 + passing*3 + 2
			did, _ := b.build()
			expect(t, "first run", did, map[string]string{"test": "failed"})
			first, _ := count()
			if first.ran != total || first.replayed != 0 || first.failed != 1 {
				t.Fatalf("first run: %+v, want %d run, one failed", first, total)
			}
			walls, split := suiteMemory(t, f.stores.Home)
			if tc.walls && (len(walls) < passing+2 || split == "") {
				t.Fatalf("first run: walls %v, split %q: want every class's wall and a split", walls, split)
			}
			did, _ = b.build()
			expect(t, "second run", did, map[string]string{"test": "failed"})
			again, ran := count()
			if again.ran != total || again.replayed != 0 || again.failed != 1 || ran["com.example.BrokenTest"] != 2 {
				t.Errorf("second run: %+v, ran %v: want the suite whole, %d cases, one failed", again, ran, total)
			}
			if tc.walls {
				after, splitAfter := suiteMemory(t, f.stores.Home)
				for c := range walls {
					if !after[c] {
						t.Errorf("second run forgot the wall of %s (walls now %v)", c, after)
					}
				}
				if splitAfter != split {
					t.Errorf("second run moved the suite's split from %q to %q", split, splitAfter)
				}
			}
			for _, dg := range b.diagnostics() {
				if dg.Code == pack.CodeTestsNotRerun {
					t.Errorf("the second run says it left tests out: %s", dg.Message)
				}
			}
		})
	}
}

// suiteMemory is what the pack host remembers of the one suite under home: the classes its walls
// file names, and its split file's content.
func suiteMemory(t *testing.T, home string) (classes map[string]bool, split string) {
	t.Helper()
	classes = map[string]bool{}
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		switch {
		case strings.HasSuffix(p, ".class-walls"):
			b, _ := os.ReadFile(p)
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				if _, c, ok := strings.Cut(line, "\t"); ok {
					classes[c] = true
				}
			}
		case strings.HasSuffix(p, ".split"):
			b, _ := os.ReadFile(p)
			split = strings.TrimSpace(string(b))
		}
		return nil
	})
	return classes, split
}
