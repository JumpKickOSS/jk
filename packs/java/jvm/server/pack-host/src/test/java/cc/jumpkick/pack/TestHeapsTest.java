// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class TestHeapsTest {

    private static final long MIB = 1L << 20;
    private static final long GIB = 1L << 30;

    /**
     * The learned heap is jk's engine's: 1.3 times the fullest the suite's JVMs held, whole 64 MiB,
     * at least 256 MiB, at most a quarter of RAM.
     */
    @Test
    void theLearnedHeapIsTheFullestTimesThirteenTenthsInWholeStepsBetweenTheFloorAndTheCeiling() {
        assertThat(TestHeaps.learned(0, 4 * GIB)).as("nothing remembered").isZero();
        assertThat(TestHeaps.learned(822 * MIB, 4 * GIB)).isEqualTo(1088 * MIB); // 1068.6 → 1088
        assertThat(TestHeaps.learned(500 * MIB, 4 * GIB)).isEqualTo(704 * MIB); // 650 → 704
        assertThat(TestHeaps.learned(40 * MIB, 4 * GIB)).as("the floor").isEqualTo(256 * MIB);
        assertThat(TestHeaps.learned(6 * GIB, 4 * GIB)).as("a quarter of RAM").isEqualTo(4 * GIB);
        assertThat(TestHeaps.learned(6 * GIB, 0)).as("no ceiling known").isEqualTo(8000 * MIB);
    }

    /** A suite with a remembered demand starts on the learned heap, said once; nothing remembered, the plan's. */
    @Test
    void aSuiteStartsOnItsLearnedHeapAndSaysSo() {
        List<String> said = new ArrayList<>();
        long first = 2 * GIB;
        long granted = 2 * TestJvms.perJvm(first);
        assertThat(TestHeaps.start(first, 0, 2, 2, granted, 5 * GIB, said::add))
                .as("nothing remembered")
                .isZero();
        assertThat(said).isEmpty();
        assertThat(TestHeaps.start(first, 150 * MIB, 2, 2, granted, 5 * GIB, said::add))
                .isEqualTo(256 * MIB);
        assertThat(said)
                .singleElement()
                .asString()
                .contains("start at 256 MiB of heap")
                .contains("150 MiB");
        assertThat(TestHeaps.start(first, 1700 * MIB, 2, 2, granted, 5 * GIB, s -> {}))
                .as("a suite that needs more than the first heap starts above it")
                .isEqualTo(2240 * MIB);
    }

    /** A suite that sets its own heap is left alone, whatever is remembered. */
    @Test
    void aSuitesOwnHeapIsLeftAlone() {
        List<String> said = new ArrayList<>();
        assertThat(TestHeaps.start(0, 300 * MIB, 1, 1, 4 * GIB, 5 * GIB, said::add))
                .isZero();
        assertThat(said).isEmpty();
        assertThat(TestHeaps.demand(0, 300 * MIB, 0))
                .as("nothing to remember for it")
                .isZero();
    }

    /**
     * After a climb, the demand puts the next run on the rung that sufficed (its heap less the
     * headroom), so it does not run out again; with no climb, the fullest the JVMs held.
     */
    @Test
    void aClimbRaisesWhatTheNextRunStartsOn() {
        assertThat(TestHeaps.demand(256 * MIB, 180 * MIB, 0)).isEqualTo(180 * MIB);
        long demand = TestHeaps.demand(256 * MIB, 256 * MIB, 512 * MIB);
        assertThat(demand).isLessThan(512 * MIB);
        assertThat(TestHeaps.learned(demand, 5 * GIB))
                .as("the next run starts on the rung that sufficed")
                .isEqualTo(512 * MIB);
        assertThat(TestHeaps.demand(256 * MIB, 700 * MIB, 512 * MIB))
                .as("more measured than the rung")
                .isEqualTo(700 * MIB);
    }

    /** A rung an earlier climb past the first heap ended on wins over a smaller learned heap. */
    @Test
    void aRungPastTheFirstHeapWinsOverASmallerLearnedOne() {
        long first = 1 * GIB;
        long granted = TestJvms.perJvm(2 * GIB); // jkd remembered the raised ceiling of one 2 GiB JVM
        List<String> said = new ArrayList<>();
        assertThat(TestHeaps.start(first, 300 * MIB, 1, 1, granted, 5 * GIB, said::add))
                .isEqualTo(2 * GIB);
        assertThat(said).singleElement().asString().contains("where an earlier run's ran enough");
    }

    /** The test JVMs' own readings: the most one heap held is kept apart from their resident sum. */
    @Test
    void theHeapReadingsKeepTheMostOneJvmHeld() {
        try (ChildPeak peak = new ChildPeak()) {
            peak.report(1, Map.of("bytes", 300 * MIB, "heapBytes", 120 * MIB));
            peak.report(2, Map.of("bytes", 900 * MIB, "heapBytes", 700 * MIB));
            peak.report(3, Map.of("bytes", 200 * MIB));
            assertThat(peak.heapBytes()).isEqualTo(700 * MIB);
        }
    }
}
