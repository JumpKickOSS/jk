// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;

/** The test runner's warnings keep their code, and the one that means no test ran fails the run. */
class RunnerWarningsTest {

    private final List<String> said = new ArrayList<>();
    private final RunnerWarnings warnings = new RunnerWarnings((sev, code, m) -> said.add(sev + " " + code + " " + m));

    @Test
    void classesWithTestsNoEngineFindsFailTheRun() {
        warnings.event(J.obj("event", "warning", "code", "no-tests-discovered", "message", "no tests in 2 classes"));
        assertThat(said).as("not said before the run settles").isEmpty();
        assertThat(warnings.refusal()).isTrue();
        assertThat(said).containsExactly("error java:no-tests-discovered no tests in 2 classes");
    }

    @Test
    void anyOtherWarningIsSaidOnceAndFailsNothing() {
        for (int jvm = 0; jvm < 2; jvm++) {
            warnings.event(J.obj("code", "tag-excluded", "message", "the tags leave out 1 class -S names"));
            warnings.event(J.obj("code", "no-test-classes", "message", "no test classes: a.Main"));
        }
        assertThat(warnings.refusal()).isFalse();
        assertThat(said).containsExactly("info java:no-test-classes no test classes: a.Main");
        assertThat(warnings.reported())
                .as("in the report, which a cached run reads again")
                .containsExactly(J.obj(
                        "severity",
                        "warning",
                        "code",
                        "java:tag-excluded",
                        "message",
                        "the tags leave out 1 class -S names"));
    }
}
