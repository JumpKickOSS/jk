// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.within;

import cc.jumpkick.host.time.Clock;
import cc.jumpkick.testing.Await;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import org.junit.jupiter.api.Assumptions;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;

/** A wall measured under one external load is priced for a run under another. */
class HostBusyTest {

    @Test
    void a_replay_under_more_load_than_its_sample_is_priced_higher_by_the_elasticity() {
        assertThat(HostBusy.factor(0.5, 0)).isCloseTo(Math.pow(1.5, HostBusy.ELASTICITY), within(1e-9));
        assertThat(HostBusy.factor(0.6, 0.3))
                .as("twice its sample's load")
                .isCloseTo(Math.pow(1.6 / 1.3, HostBusy.ELASTICITY), within(1e-9))
                .isGreaterThan(1.0);
        assertThat(HostBusy.factor(0, 0.5))
                .as("a quieter host than the sample's")
                .isLessThan(1.0);
        assertThat(HostBusy.factor(-1, 0.5)).as("load unknown now").isEqualTo(1.0);
        assertThat(HostBusy.factor(0.5, -1))
                .as("a sample from before load was recorded")
                .isEqualTo(1.0);
        assertThat(HostBusy.factor(5, 0))
                .as("a share past every core reads as every core")
                .isEqualTo(HostBusy.factor(1, 0));
    }

    @Test
    void a_proc_stat_cpu_line_reads_as_total_and_busy_jiffies() {
        // user nice system idle iowait irq softirq steal guest guest_nice
        long[] t = HostBusy.parse("cpu  100 5 50 800 40 3 2 0 7 0");
        assertThat(t[0]).isEqualTo(100 + 5 + 50 + 800 + 40 + 3 + 2);
        assertThat(t[1])
                .as("idle and iowait are not busy; guest time is inside user")
                .isEqualTo(160);
    }

    @Test
    void a_proc_pid_stat_line_reads_as_its_own_and_reaped_childrens_ticks() {
        String line = "4242 (java (main) x) S 1 4242 4242 0 -1 4194560 100 0 0 0 70 30 500 200 20 0 41 0 9 0 0";
        assertThat(HostBusy.parseStat(line))
                .as("utime + stime + cutime + cstime")
                .isEqualTo(70 + 30 + 500 + 200);
        assertThat(HostBusy.statTicks(Path.of("/proc/self/stat-that-is-not-there")))
                .isEqualTo(-1);
    }

    @Test
    @Timeout(60)
    void an_idle_engine_stops_sampling_and_its_next_read_still_has_an_interval() throws Exception {
        Assumptions.assumeTrue(Files.isReadable(Path.of("/proc/stat")), "Linux only");
        HostBusy.forTests(null);
        HostBusy.periodForTests(Duration.ofMillis(50));
        HostBusy.keepWarmForTests(Duration.ofMillis(150));
        try {
            HostBusy.jobStarted(-42);
            long atStart = HostBusy.SAMPLED.get();
            // A loaded host stretches every beat, so each step waits for what it means, not for a wall.
            Await.until(
                    Duration.ofSeconds(10),
                    () -> HostBusy.SAMPLED.get() - atStart >= 2,
                    () -> "samples while a job runs: " + (HostBusy.SAMPLED.get() - atStart));
            HostBusy.jobEnded(-42);
            Await.until(
                    Duration.ofSeconds(10),
                    () -> !HostBusy.sampling(),
                    () -> "still sampling past the last job and the keep-warm");
            long idle = HostBusy.SAMPLED.get();
            // A pause can only hide a sample here, never invent one: load cannot make this fail.
            Thread.sleep(250);
            assertThat(HostBusy.SAMPLED.get())
                    .as("samples taken by an idle engine")
                    .isEqualTo(idle);

            // A period the read never outlasts, so the only samples are the waking one and the short read's.
            HostBusy.periodForTests(Duration.ofSeconds(5));
            long sampledBefore = HostBusy.SAMPLED.get();
            long before = Clock.SYSTEM.nanos();
            double read = HostBusy.external();
            long tookMs = (Clock.SYSTEM.nanos() - before) / 1_000_000;
            assertThat(read).as("the first read after idle").isBetween(0.0, 1.0);
            assertThat(HostBusy.SAMPLED.get() - sampledBefore)
                    .as("the first read after idle waits out its short interval, not a period")
                    .isEqualTo(2);
            assertThat(tookMs).isGreaterThanOrEqualTo(HostBusy.SHORT_READ.toMillis() - 20);
        } finally {
            HostBusy.keepWarmForTests(null);
            HostBusy.periodForTests(null);
        }
    }
}
