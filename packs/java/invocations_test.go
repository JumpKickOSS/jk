package javapack_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// TestJavaInvocationsOfOneNameAreCasesOfTheirOwn proves that the invocations of a parameterised, a
// repeated and a dynamic test that share a display name are a case each, whichever of them fails,
// in whatever order they end, in one JVM and pulled. They were one case: an invocation that failed
// and one that passed after it read as a test that passed on a rerun, and as flaky.
func TestJavaInvocationsOfOneNameAreCasesOfTheirOwn(t *testing.T) {
	parallelRows(t)
	for _, c := range []struct {
		name, mode string
		bad        int // the invocation that fails
		slow       int // the one that ends last when they run at once
	}{
		{"the first fails", "SAME_THREAD", 1, 1},
		{"the last fails", "SAME_THREAD", 2, 1},
		{"at once, the failure first", "CONCURRENT", 1, 2},
		{"at once, the failure last", "CONCURRENT", 1, 1},
	} {
		for mode, toml := range map[string]string{"one JVM": "", "pulled": "\n[java.test]\nclasses-per-jvm = 1\n"} {
			t.Run(c.name+", "+mode, func(t *testing.T) {
				f := setup(t)
				dir := fixture(t)
				write(t, filepath.Join(dir, "jk.toml"), fixtureToml+toml)
				write(t, filepath.Join(dir, "src/test/resources/junit-platform.properties"), "junit.jupiter.execution.parallel.enabled=true\n"+
					"junit.jupiter.execution.parallel.config.strategy=fixed\njunit.jupiter.execution.parallel.config.fixed.parallelism=2\n")
				write(t, filepath.Join(dir, "src/test/java/com/example/SameTest.java"), fmt.Sprintf(`package com.example;

import java.util.stream.Stream;
import org.junit.jupiter.api.DynamicTest;
import org.junit.jupiter.api.RepeatedTest;
import org.junit.jupiter.api.RepetitionInfo;
import org.junit.jupiter.api.TestFactory;
import org.junit.jupiter.api.parallel.Execution;
import org.junit.jupiter.api.parallel.ExecutionMode;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

@Execution(ExecutionMode.%s)
class SameTest {
    static void run(int i) throws Exception {
        if (i == %d) Thread.sleep(300);
        if (i == %d) throw new IllegalStateException("on purpose");
    }

    @ParameterizedTest(name = "same")
    @ValueSource(ints = {1, 2})
    void rows(int i) throws Exception {
        run(i);
    }

    @RepeatedTest(value = 2, name = "same")
    void again(RepetitionInfo r) throws Exception {
        run(r.getCurrentRepetition());
    }

    @TestFactory
    Stream<DynamicTest> made() {
        return Stream.of(1, 2).map(i -> DynamicTest.dynamicTest("same", () -> run(i)));
    }
}
`, c.mode, c.slow, c.bad))
				b := newBuilder(t, f, dir)
				did, _ := b.build()
				expect(t, "build", did, map[string]string{"test": "failed"})
				var got, want []string
				for _, k := range caseKeys(b.cases()) {
					if strings.Contains(k, "SameTest") {
						got = append(got, k)
					}
				}
				outcome := map[int]string{c.bad: "failed", 3 - c.bad: "passed"}
				for _, m := range []string{"rows(int)", "again(org.junit.jupiter.api.RepetitionInfo)", "made()"} {
					want = append(want, outcome[1]+" com.example.SameTest/"+m+"/same", outcome[2]+" com.example.SameTest/"+m+"/same (2)")
				}
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("cases\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
				}
				for _, tc := range b.cases() {
					if tc.Outcome != protocol.TestFailed {
						continue
					}
					method, _, _ := strings.Cut(tc.Test.Container[1], "(")
					if s := tc.Selector; s == nil || *s != (protocol.TestSelector{Container: "com.example.SameTest", Case: method}) {
						t.Errorf("%v is selected by %+v, want its method", tc.Test, s)
					}
				}
			})
		}
	}
}
