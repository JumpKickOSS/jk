// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.run.TaskNames;
import org.junit.jupiter.api.Test;

/**
 * {@link TaskNames#PACKAGING_TAILS} names the steps that require only {@code package-jar} and so
 * run <em>beside</em> {@code run-tests} instead of after it. Two things read that set — the
 * scheduler's cost model prices {@code prefix + max(test, tail)} from it, and the reader of
 * {@code jk explain} believes the result — so a tail the set forgets is silently priced as if it
 * were serial with the suite, which is the exact mistake the level executor used to make for real.
 *
 * <p>The set cannot simply be derived from the planner, because {@code PlannerTails} adds its
 * leaves under per-module conditions ({@code assembly = true}, {@code [java.native] enabled}, …). What
 * can be checked is the property that puts a step in the set at all: its {@code requires()} is
 * {@code package-jar} and nothing more.
 */
class PackagingTailsRegistryTest {

    /**
     * {@code run-tests} and {@code package-jar} are deliberately NOT tails: the suite is the other
     * branch, and the jar is the prefix both branches wait on. Putting either in the set would
     * double-count it.
     */
    @Test
    void the_suite_and_the_jar_are_not_tails() {
        assertThat(TaskNames.PACKAGING_TAILS)
                .doesNotContain(TaskNames.RUN_TESTS, TaskNames.PACKAGE_JAR, TaskNames.COMPILE_TEST);
    }
}
