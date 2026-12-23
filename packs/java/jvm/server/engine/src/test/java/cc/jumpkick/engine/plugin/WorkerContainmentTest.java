// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;

/** The host-memory budget, and a real fork's oom score. */
class WorkerContainmentTest {

    private static final long GIB = 1024L * 1024L * 1024L;

    @Test
    void budget_reserves_the_larger_of_two_gib_and_ten_percent() {
        assertThat(WorkerContainment.budget(16 * GIB)).isEqualTo(14 * GIB);
        assertThat(WorkerContainment.budget(30 * GIB)).isEqualTo(27 * GIB);
        assertThat(WorkerContainment.budget(GIB)).isEqualTo(-1);
        assertThat(WorkerContainment.budget(-1)).isEqualTo(-1);
    }

    @Test
    @EnabledOnOs(OS.LINUX)
    void a_forked_child_gets_the_raised_oom_score_and_this_process_does_not() throws Exception {
        int before = Integer.parseInt(
                readProc(ProcessHandle.current().pid(), "oom_score_adj").trim());
        Process child = JobWorkers.start(new ProcessBuilder("sleep", "30"));
        try {
            assertThat(Integer.parseInt(readProc(child.pid(), "oom_score_adj").trim()))
                    .isEqualTo(WorkerContainment.OOM_SCORE_ADJ);
            assertThat(Integer.parseInt(readProc(ProcessHandle.current().pid(), "oom_score_adj")
                            .trim()))
                    .isEqualTo(before);
        } finally {
            child.destroyForcibly();
            child.waitFor(5, TimeUnit.SECONDS);
        }
    }

    private static String readProc(long pid, String name) throws Exception {
        return Files.readString(Path.of("/proc", Long.toString(pid), name));
    }
}
