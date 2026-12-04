// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class CheckBesideTestsTest {

    private static Map<String, Object> step(String stage) {
        return J.obj(
                "id",
                "m:java:plugin:" + stage,
                "kind",
                Plugins.KIND_STEP,
                "stage",
                stage,
                "cost",
                J.obj("childBytes", 7L));
    }

    /** In a verb that runs the tests, every check step holds the one lock; other steps are left alone. */
    @Test
    void checkStepsHoldOneLockWhereTheVerbRunsTheTests() {
        Map<String, Object> check = step("check");
        Map<String, Object> generate = step("generate");
        CheckBesideTests.locked(List.of(check, generate), true);
        assertThat(J.map(check, "cost")).containsEntry("locks", List.of(CheckBesideTests.LOCK));
        assertThat(J.map(check, "cost")).containsEntry("childBytes", 7L);
        assertThat(J.map(generate, "cost")).doesNotContainKey("locks");
    }

    /** Where the verb runs no tests (jk build -S) the check steps run together, as before. */
    @Test
    void checkStepsRunTogetherWhereTheVerbRunsNoTests() {
        Map<String, Object> check = step("check");
        CheckBesideTests.locked(List.of(check), false);
        assertThat(J.map(check, "cost")).doesNotContainKey("locks");
    }
}
