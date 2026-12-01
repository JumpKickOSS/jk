// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.EnabledOnOs;
import org.junit.jupiter.api.condition.OS;

class ChildPeakTest {

    /**
     * A test JVM's own reading of its peak, said as it ended, counts even when the JVM ended
     * between two reads (it was never read, or read before it grew): what jkd reserves next time
     * is no less than what it held.
     */
    @Test
    void aPeakAJvmReportsAsItEndsIsCounted() {
        try (ChildPeak peak = new ChildPeak()) {
            assertThat(peak.peakBytes()).isZero();
            peak.report(4242, 900L << 20);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
            // Another JVM's report after the first ended: each its own, not added to a gone one.
            peak.report(4343, 300L << 20);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
            peak.report(4242, 0);
            assertThat(peak.peakBytes()).isEqualTo(900L << 20);
        }
    }

    /**
     * A plugin step's processes are its worker and the tool the worker forks: read with its
     * descendants, a watched process's tree counts whole (the tool is a grandchild of the pack).
     */
    @Test
    @EnabledOnOs(OS.LINUX)
    void aWatchedProcessesDescendantsCountWhenAsked() throws Exception {
        Process p = new ProcessBuilder("sh", "-c", "sleep 30 & sleep 30 & wait").start();
        try (ChildPeak alone = new ChildPeak();
                ChildPeak tree = new ChildPeak(true)) {
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
            while (p.descendants().count() < 2 && System.nanoTime() < deadline) Thread.sleep(20);
            alone.watch(p);
            tree.watch(p);
            Thread.sleep(3 * ChildPeak.EVERY_MS);
            assertThat(alone.peakBytes()).isPositive();
            assertThat(tree.peakBytes()).isGreaterThan(alone.peakBytes());
        } finally {
            PluginFork.killTree(p);
        }
    }
}
