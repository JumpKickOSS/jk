// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import org.junit.jupiter.api.Test;

class TestPickTest {

    @Test
    void containersAndCasesAreClassPatterns() {
        assertThat(TestPick.classPatterns(List.of("FooTest", "Bar#baz"), List.of("a", "b")))
                .containsExactly("FooTest#a", "FooTest#b", "Bar#baz");
        assertThat(TestPick.classPatterns(List.of(), List.of("a"))).containsExactly("*#a");
        assertThat(TestPick.classPatterns(List.of("com.x.*IT"), List.of())).containsExactly("com.x.*IT");
    }

    @Test
    void aRequestWithoutTestsSelectsNothing() {
        TestPick p = TestPick.of(J.obj("profile", "ci"));
        assertThat(p.given).isFalse();
        assertThat(p.profile).isEqualTo("ci");
        TestPick q = TestPick.of(J.obj("tests", J.obj("suites", List.of("slow"), "coverage", true)));
        assertThat(q.given).isTrue();
        assertThat(q.selection.suites()).containsExactly("slow");
        // jk test -T: coverage is honoured (the JaCoCo agent on the test JVMs), not refused.
        assertThat(q.unsupported).isEmpty();
        assertThat(q.coverage).isTrue();
    }
}
