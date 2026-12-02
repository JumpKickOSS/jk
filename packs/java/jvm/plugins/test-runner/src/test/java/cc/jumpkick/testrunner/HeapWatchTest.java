// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.lang.management.MemoryUsage;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;

class HeapWatchTest {

    private static final long MIB = 1L << 20;

    /**
     * A collection counts the heap pools only (not metaspace or the code cache): the fullest is what
     * they held before it, the live figure what it left, the committed figure their sum.
     */
    @Test
    void aCollectionCountsTheHeapPoolsBeforeAndAfter() {
        HeapWatch.reset();
        Set<String> heap = Set.of("Eden", "Old");
        HeapWatch.record(
                heap,
                Map.of("Eden", usage(300, 320), "Old", usage(200, 400), "Metaspace", usage(90, 100)),
                Map.of("Eden", usage(0, 320), "Old", usage(220, 400), "Metaspace", usage(90, 100)));
        HeapWatch.record(
                heap,
                Map.of("Eden", usage(100, 100), "Old", usage(220, 400)),
                Map.of("Eden", usage(0, 100), "Old", usage(150, 400)));
        assertThat(HeapWatch.fullest()).isGreaterThanOrEqualTo(500 * MIB);
        assertThat(HeapWatch.live()).isEqualTo(220 * MIB);
        assertThat(HeapWatch.committed()).isGreaterThanOrEqualTo(720 * MIB);
    }

    /** Started in a real JVM, a collection is heard and the readings are positive. */
    @Test
    void aRealCollectionIsHeard() throws Exception {
        HeapWatch.reset();
        HeapWatch.start();
        byte[][] junk = new byte[64][];
        for (int i = 0; i < junk.length; i++) junk[i] = new byte[1 << 20];
        assertThat(junk[63]).hasSize(1 << 20);
        System.gc();
        long until = System.nanoTime() + 5_000_000_000L;
        while (HeapWatch.live() == 0 && System.nanoTime() < until) Thread.sleep(20);
        assertThat(HeapWatch.fullest()).isPositive();
        assertThat(HeapWatch.committed()).isGreaterThanOrEqualTo(HeapWatch.fullest() / 2);
    }

    private static MemoryUsage usage(long usedMiB, long committedMiB) {
        return new MemoryUsage(0, usedMiB * MIB, committedMiB * MIB, -1);
    }
}
