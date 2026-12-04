package javapack_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaActionsWeighTheirSources: the compiles and the suite declare what they are expected to
// run for (cost.weight, milliseconds from the member's sources: Weights in the pack host), which
// jkd orders a first build's ready steps by and judges a chain far longer than the rest from.
func TestJavaActionsWeighTheirSources(t *testing.T) {
	d, home := setupJUnit4(t)
	dir := fixture(t)
	write(t, filepath.Join(dir, "jk.toml"), junit4Toml)
	for i := range 9 {
		write(t, filepath.Join(dir, fmt.Sprintf("src/test/java/com/example/More%dTest.java", i)), fmt.Sprintf(`package com.example;

import static org.junit.Assert.assertEquals;

import org.junit.Test;

public class More%dTest {
    @Test
    public void adds() {
        assertEquals(2, 1 + 1);
    }
}
`, i))
	}
	b := newBuilder(t, d, home, dir)
	b.verb = "test"
	b.build()
	want := map[string]int64{"java:compile": 4, "java:compile-test": 40, "java:test": 40} // 1 main source, 10 test sources, 4 ms each
	for step, w := range want {
		var found bool
		for id, a := range b.plan.Actions {
			if !strings.HasSuffix(id, ":"+step) {
				continue
			}
			found = true
			if a.Cost == nil || a.Cost.Weight != w {
				t.Errorf("%s: cost %+v, want weight %d", id, a.Cost, w)
			}
		}
		if !found {
			t.Errorf("no %s in the plan", step)
		}
	}
}
