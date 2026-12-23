// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.engine.plugin.JvmOptions;
import org.junit.jupiter.api.Test;

/**
 * Every JVM the launcher forks — discovery, pull workers, the single suite runner — starts with
 * {@code -ea}, as Surefire's and Gradle's test JVMs do; {@code [java.test] assertions = false} removes it
 * from all three. The shared worker flags other jk forks start from never carry it.
 */
class JUnitLauncherAssertionsFlagTest {

    @Test
    void the_shared_worker_flags_never_carry_it() {
        assertThat(JvmOptions.workerFlags(1)).doesNotContain("-ea");
        assertThat(JvmOptions.batchFlags(2)).doesNotContain("-ea");
    }
}
