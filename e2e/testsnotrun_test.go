package e2e

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestJavaKotlinTestsNotRunAreNotGreen: a Kotlin @Nested class without inner runs, and its failing
// test fails the run; a class with a suspend test and no kotlin-reflect, which Jupiter cannot
// discover, fails the run by its name and the cause. Both were green.
func TestJavaKotlinTestsNotRunAreNotGreen(t *testing.T) {
	parallel(t, jvmSlots) // the rows make the envs, one after another in this slot
	const head = "package com.example\n\nimport org.junit.jupiter.api.*\n\n"
	for _, c := range []struct {
		name, source string
		want         []string
	}{
		{"nested without inner", `class CartTest {
    @Test fun top() {}
    @Nested class WhenEmpty { @Test fun total(): Unit = throw AssertionError("broken") }
}
`, []string{"CartTest$WhenEmpty.total()", "broken"}},
		{"suspend", `class CartTest {
    @Test fun ordinary(): Unit = throw AssertionError("broken")
    @Test suspend fun waits() {}
}
`, []string{"test discovery failed", "class: com.example.CartTest", "kotlin-reflect"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := langEnv(t)
			dir := fixture(t, "langmixed")
			write(t, filepath.Join(dir, "src/test/kotlin/com/example/CartTest.kt"), head+c.source)
			r := e.jk(dir, "--no-ansi", "test")
			if r.code == 0 {
				t.Fatalf("jk test passed: %s", r)
			}
			for _, want := range c.want {
				if !strings.Contains(r.stdout+r.stderr, want) {
					t.Errorf("jk test does not say %q: %s", want, r)
				}
			}
		})
	}
}
