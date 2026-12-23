// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.BuildPlanResult;
import cc.jumpkick.run.TestFailureInfo;
import cc.jumpkick.run.TestSummary;
import java.util.List;
import org.junit.jupiter.api.Test;

/** A test failure keeps its source context from the wire record to the diagnostic. */
class TestFailureRenderingTest {

    /**
     * A summary failure <em>is</em> the wire record {@link TestFailureInfo}, so its file, line and
     * snippet reach a plan diagnostic.
     */
    @Test
    void a_summary_failure_carries_source_context_into_a_diagnostic() {
        var f = new TestFailureInfo(
                "cc.jumpkick:jk-core",
                "junit-jupiter",
                "demo.ZTest",
                "d()",
                "java.lang.AssertionError",
                "nope",
                "java.lang.AssertionError: nope\n\tat demo.ZTest.d(ZTest.java:7)",
                3,
                "src/test/java/demo/ZTest.java",
                7,
                5,
                List.of("void d() {", "    fail();", "}"));
        var summary = new TestSummary(1, 0, 1, 0, List.of(f));

        var diag = new BuildPlanResult.Diagnostic(
                "run-tests", "test-failure", f.message(), summary.failures().getFirst());

        assertThat(diag.file()).isEqualTo("src/test/java/demo/ZTest.java");
        assertThat(diag.line()).isEqualTo(7);
        assertThat(diag.snippetStart()).isEqualTo(5);
        assertThat(diag.snippet()).containsExactly("void d() {", "    fail();", "}");
        assertThat(requireNonNull(diag.testFailure()).worker()).isEqualTo(3);
        assertThat(f.label()).isEqualTo("cc.jumpkick:jk-core :: d()  [w3]");
    }
}
