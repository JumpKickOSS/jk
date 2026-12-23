// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.engine.plugin.JvmOptions;
import org.junit.jupiter.api.Test;

/**
 * The JDWP agent belongs to the one JVM that runs the tests. The launcher forks three kinds of JVM
 * — discovery, pull-mode shard workers, and the single suite runner — and only the last one's
 * flag list may carry it; the shared worker flags every other jk fork starts from never do.
 */
class JUnitLauncherDebugFlagsTest {

    /** The worker flags every jk-forked JVM starts from — compilers, plugin tools — know nothing of JDWP. */
    @Test
    void the_shared_worker_flags_never_carry_jdwp() {
        assertThat(JvmOptions.workerFlags(1)).noneMatch(JUnitLauncherDebugFlagsTest::jdwp);
        assertThat(JvmOptions.batchFlags(2)).noneMatch(JUnitLauncherDebugFlagsTest::jdwp);
    }

    private static boolean jdwp(String flag) {
        return flag.contains("jdwp");
    }
}
