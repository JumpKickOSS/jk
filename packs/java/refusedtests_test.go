package javapack_test

import (
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaTestsJUnitRefusesAreWarned proves a test method Jupiter will not run for how it is
// declared (it returns a value, it is private) is a warning, said once however many JVMs the suite
// is listed for, that a green run says and a replay of it says again.
func TestJavaTestsJUnitRefusesAreWarned(t *testing.T) {
	parallelRows(t)
	const pay = `package com.example;

import org.junit.jupiter.api.Test;

class PayTest {
    @Test
    void pays() {}

    @Test
    int returns() {
        return 1;
    }

    @Test
    private void hidden() {}
}
`
	for _, c := range []struct{ name, toml string }{
		{"one JVM", ""},
		{"a JVM a class", "\n[java.test]\nclasses-per-jvm = 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := setup(t)
			dir := fixture(t)
			write(t, filepath.Join(dir, "jk.toml"), fixtureToml+c.toml)
			write(t, filepath.Join(dir, "src/test/java/com/example/PayTest.java"), pay)
			b := newBuilder(t, f, dir)
			for _, step := range []string{"ran", "cached"} {
				did, _ := b.build()
				expect(t, step, did, map[string]string{"test": step})
				said := map[string]int{}
				for _, d := range b.diagnostics() {
					if d.Code != "java:tests-refused" {
						continue
					}
					if d.Severity != protocol.SeverityWarning {
						t.Errorf("%s: a refused test is %s, want a warning", step, d.Severity)
					}
					for _, m := range []string{"returns()", "hidden()"} {
						if strings.Contains(d.Message, m) && strings.Contains(d.Message, "will not be executed") {
							said[m]++
						}
					}
				}
				if len(said) != 2 || said["returns()"] != 1 || said["hidden()"] != 1 {
					t.Errorf("%s: refused tests said %v, want each once: %v", step, said, b.diagnostics())
				}
			}
		})
	}
}
