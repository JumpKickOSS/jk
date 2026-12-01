// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestJvmsTest {

    private static final long MIB = 1L << 20;

    /** A suite a plugin holds an application for (Quarkus's tests): one JVM, the suite's own heap kept. */
    @Test
    void aSuiteThatMustRunInOneJvmGetsOne() {
        TestJvms.Plan one = TestJvms.one(List.of(), 1024 * MIB);
        assertThat(one.jvms()).isEqualTo(1);
        assertThat(one.heapBytes()).isEqualTo(1024 * MIB);
        assertThat(TestJvms.one(List.of("-Xmx2g"), 1024 * MIB).heapBytes()).isEqualTo(-1);
    }

    /** {@code [test] workers}: the suite's JVMs pinned, whatever its walls say. */
    @Test
    void aPinnedSuiteRunsInThatManyJvms() {
        assertThat(TestJvms.pinned(3, List.of(), 512 * MIB).jvms()).isEqualTo(3);
        assertThat(TestJvms.pinned(3, List.of(), 512 * MIB).childBytes())
                .isEqualTo(3 * TestJvms.perJvm(512 * MIB));
        assertThat(TestJvms.pinned(0, List.of(), 512 * MIB).jvms()).isEqualTo(1);
    }

    @Test
    void aSuiteWithNoHistoryRunsInOneJvmPerFortyClassesUpToTwoAsJksLauncherForksColdOnes() {
        assertThat(TestJvms.plan(List.of(), Map.of(), 10, 24).jvms()).isEqualTo(1);
        assertThat(TestJvms.plan(List.of(), Map.of(), 80, 24).jvms()).isEqualTo(2);
        assertThat(TestJvms.plan(List.of(), Map.of(), 1500, 24).jvms()).isEqualTo(2);
        assertThat(TestJvms.plan(List.of(), Map.of(), 1500, 4).jvms()).isEqualTo(2); // a suite alone: the cores
        assertThat(TestJvms.plan(List.of(), Map.of(), 1500, 1).jvms()).isEqualTo(1);
    }

    /**
     * A suite's share of the cores is jk's launcher's: the cores over the suites the plan runs, never
     * below a quarter of them (commons-text on 7 cores: two JVMs, where a quarter gave it one).
     */
    @Test
    void aSuitesShareIsTheCoresOverThePlansSuitesNeverBelowAQuarter() {
        assertThat(TestJvms.share(7, 1)).isEqualTo(7);
        assertThat(TestJvms.share(24, 1)).isEqualTo(24);
        assertThat(TestJvms.share(24, 3)).isEqualTo(8);
        assertThat(TestJvms.share(24, 40)).isEqualTo(6);
        assertThat(TestJvms.share(4, 9)).isEqualTo(1);
        assertThat(TestJvms.planSplit(List.of(), 0, 99, 7, 1, 2048 * MIB).jvms())
                .isEqualTo(2);
        assertThat(TestJvms.planSplit(List.of(), 5, 0, 24, 40, 2048 * MIB).jvms())
                .isEqualTo(5);
        assertThat(TestJvms.planSplit(List.of(), 9, 0, 24, 40, 2048 * MIB).jvms())
                .as("the plan's share caps a recorded split")
                .isEqualTo(6);
        assertThat(TestJvms.planSplit(List.of(), 9, 0, 24, 1, 2048 * MIB).jvms())
                .isEqualTo(9);
    }

    @Test
    void aShortSuiteStaysInOneJvmAndALongOneSplitsByItsWalls() {
        Map<String, Long> quick = Map.of("a.A", 2_000L, "a.B", 2_000L);
        assertThat(TestJvms.plan(List.of(), quick, 0, 24).jvms()).isEqualTo(1);
        // commons-text's walls: 22 s, its slowest 10 s: three JVMs, as jk's launcher splits it.
        Map<String, Long> text = new LinkedHashMap<>();
        text.put("a.ExtendedMessageFormat", 10_000L);
        text.put("a.Interpolator", 4_000L);
        text.put("a.FilterReader", 3_000L);
        text.put("a.DoubleFormat", 2_500L);
        for (int i = 0; i < 100; i++) text.put("a.T" + i, 25L);
        assertThat(TestJvms.plan(List.of(), text, 0, 24).jvms()).isEqualTo(3);
        Map<String, Long> slow = new LinkedHashMap<>();
        for (int i = 0; i < 30; i++) slow.put("a.T" + i, 20_000L);
        assertThat(TestJvms.plan(List.of(), slow, 0, 24).jvms()).isBetween(2, 24);
    }

    @Test
    void aRunBoundByItsSlowestClassKeepsItsJvmCount() {
        // commons-lang's walls as the pack recorded them: three slow classes, many fast ones.
        Map<String, Long> walls = new LinkedHashMap<>();
        walls.put("a.Locking", 78_000L);
        walls.put("a.TimeZones", 62_000L);
        walls.put("a.Parser", 50_000L);
        for (int i = 0; i < 300; i++) walls.put("a.T" + i, 60L);
        // The walls alone ask for three (fewer on a host short of memory: TestWorkers.clampByHeap).
        int byWalls = TestJvms.splitOf(walls, 24);
        assertThat(byWalls).isBetween(1, 3);
        // Two JVMs ran it in 85 s, within its slowest class and a quarter: a third would not help.
        assertThat(TestJvms.splitAfter(walls, 24, 2, 85_000)).isEqualTo(Math.min(byWalls, 2));
        // Two JVMs that took 150 s were bound by their count: the walls' split stands.
        assertThat(TestJvms.splitAfter(walls, 24, 2, 150_000)).isEqualTo(byWalls);
        // A run in more JVMs than the walls ask for records the walls' split.
        assertThat(TestJvms.splitAfter(walls, 24, 6, 80_000)).isEqualTo(byWalls);
    }

    @Test
    void aSuiteLeasedMoreThanPlannedStartsOnTheRungThatPaysFor() {
        long perJvm384 = TestJvms.perJvm(384 * MIB);
        // What the plan leased: the planned heap.
        assertThat(TestJvms.startHeap(384 * MIB, 1, perJvm384, 0)).isZero();
        // Where an earlier run's ladder ended (768 MiB: 768 + 160 MiB leased).
        assertThat(TestJvms.startHeap(384 * MIB, 1, TestJvms.perJvm(768 * MIB), 0))
                .isEqualTo(768 * MIB);
        // Two JVMs need it twice; three doublings at most; never past the ceiling.
        assertThat(TestJvms.startHeap(384 * MIB, 2, TestJvms.perJvm(768 * MIB), 0))
                .isZero();
        assertThat(TestJvms.startHeap(384 * MIB, 1, 64L << 30, 0)).isEqualTo(3072 * MIB);
        assertThat(TestJvms.startHeap(384 * MIB, 1, 64L << 30, 1024 * MIB)).isEqualTo(768 * MIB);
    }

    @Test
    void aSuiteLeasedForFewerJvmsThanPlannedRunsNarrower() {
        List<String> notes = new ArrayList<>();
        // jkd said nothing: the plan's JVMs.
        assertThat(TestJvms.leased(6, 0, notes::add)).isEqualTo(6);
        // Never more than planned, never fewer than one.
        assertThat(TestJvms.leased(2, 5, notes::add)).isEqualTo(2);
        assertThat(TestJvms.leased(6, -1, notes::add)).isEqualTo(6);
        assertThat(notes).isEmpty();
        // The budget paid for five of the six (ExecuteParams.scale): said.
        assertThat(TestJvms.leased(6, 5, notes::add)).isEqualTo(5);
        assertThat(notes)
                .containsExactly(
                        "runs 5 test JVMs at once, not 6: the memory budget leaves them less than 6 are expected to hold");
    }

    @Test
    void eachJvmIsLeasedItsHeapAndJksOverheadBesideTheWorkerAndReservedWhatItIsExpectedToHold() {
        TestJvms.Plan p = TestJvms.planSplit(List.of(), 0, 120, 24, 1, 2048 * MIB);
        assertThat(p.heapBytes()).isEqualTo(2048 * MIB);
        // The ceiling: the heap and jk's overhead per JVM; the reservation: jk's prior per JVM.
        assertThat(p.childBytes()).isEqualTo(2 * (2048 * MIB + 256 * MIB));
        assertThat(p.reserveBytes()).isEqualTo(2 * TestJvms.EXPECTED_PER_JVM);
        assertThat(p.slots()).isEqualTo(2 * TestJvms.SLOTS_PER_JVM);
        TestJvms.Plan own = TestJvms.planSplit(List.of("-Xmx2g"), 0, 10, 24, 1, 512 * MIB);
        assertThat(own.heapBytes()).isEqualTo(-1); // the suite's own flag stands
        assertThat(own.childBytes()).isEqualTo(2048 * MIB + 256 * MIB);
        // A small heap is reserved no more than its ceiling.
        TestJvms.Plan small = TestJvms.planSplit(List.of("-Xmx64m"), 0, 10, 24, 1, 2048 * MIB);
        assertThat(small.reserveBytes()).isEqualTo(small.childBytes()).isEqualTo(64 * MIB + 160 * MIB);
    }

    /**
     * A suite that sets no heap starts where jk's engine starts a test JVM it has not seen
     * (LearnedHeaps.firstHeap under its testCeiling): a quarter of the budget, at most 2 GiB, in
     * whole 64 MiB, at least 256 MiB, never past a quarter of the RAM. commons-text's suite, which
     * ran out at 384 and 768 MiB and passed at 1.5 GiB, runs once on this box's 2 GiB.
     */
    @Test
    void theFirstHeapIsShapedByTheMachineAsJksEnginesWas() {
        long gib = 1024 * MIB;
        assertThat(TestJvms.firstHeap(27 * gib, 30 * gib)).isEqualTo(2 * gib); // this box
        assertThat(TestJvms.firstHeap(6 * gib, 8 * gib)).isEqualTo(1536 * MIB); // 8 GiB, 2 GiB reserve
        assertThat(TestJvms.firstHeap(2 * gib + 100 * MIB, 4 * gib)).isEqualTo(512 * MIB); // whole 64 MiB
        assertThat(TestJvms.firstHeap(512 * MIB, gib)).isEqualTo(TestJvms.HEAP_FLOOR);
        assertThat(TestJvms.firstHeap(64 * gib, 4 * gib)).isEqualTo(gib); // a quarter of the RAM
        assertThat(TestJvms.firstHeap(0, 0)).isEqualTo(TestJvms.FIRST_CAP); // nothing known
        assertThat(TestJvms.firstHeap()).isBetween(TestJvms.HEAP_FLOOR, TestJvms.FIRST_CAP);
        // jk's engine's flags for that heap: it starts small and stays under 512 MiB while it can.
        assertThat(TestJvms.heapFlags(2 * gib)).containsExactly("-Xms64m", "-Xmx2048m", "-XX:SoftMaxHeapSize=512m");
        assertThat(TestJvms.heapFlags(48 * MIB)).containsExactly("-Xms48m", "-Xmx48m", "-XX:SoftMaxHeapSize=48m");
        // -XX:SoftMaxHeapSize is JDK 13's; no test JVM runs below the runner's JDK.
        assertThat(TestJdk.RUNNER_FLOOR).isGreaterThanOrEqualTo(13);
    }

    @Test
    void wallsRoundTripAndTheSlowestClassesGoFirst(@TempDir Path dir) throws Exception {
        Path f = TestJvms.wallsFile(dir.resolve("reads.txt"));
        TestJvms.writeWalls(f, Map.of("a.Fast", 10L, "a.Slow", 900L));
        Map<String, Long> walls = TestJvms.readWalls(f);
        assertThat(walls).containsEntry("a.Fast", 10L).containsEntry("a.Slow", 900L);
        assertThat(TestJvms.order(List.of("a.New", "a.Fast", "a.Slow"), walls))
                .containsExactly("a.Slow", "a.Fast", "a.New");
        assertThat(TestJvms.readWalls(dir.resolve("absent"))).isEmpty();
    }

    @Test
    void aJvmPerClassRunsHalfTheCoresAtOnce() {
        // commons-io: -Xmx25M per class, 260 classes, 7 cores: three JVMs, not the cold split's two.
        TestJvms.Plan cold = TestJvms.planSplit(List.of("-Xmx25M"), 0, 260, 7, 1, 2048 * MIB);
        assertThat(cold.jvms()).isEqualTo(2);
        TestJvms.Plan p = TestJvms.perClass(cold, List.of("-Xmx25M"), 260, 7, 2048 * MIB);
        assertThat(p.jvms()).isEqualTo(3);
        assertThat(p.heapBytes()).isEqualTo(-1);
        assertThat(p.childBytes()).isEqualTo(3 * TestJvms.perJvm(25L << 20));
        assertThat(TestJvms.perClass(cold, List.of(), 2, 24, 2048 * MIB).jvms()).isEqualTo(2);
        assertThat(TestJvms.perClass(
                                TestJvms.planSplit(List.of(), 6, 0, 24, 1, 2048 * MIB), List.of(), 400, 8, 2048 * MIB)
                        .jvms())
                .isEqualTo(6);
    }

    /** Every test JVM sizes its heap for footprint, unless the suite set a free ratio itself. */
    @Test
    void aTestJvmGrowsItsHeapOnlyWhenCollectingCostsAndGivesBackWhatIsFree() {
        assertThat(TestJvms.footprintFlags(List.of()))
                .containsExactly("-XX:GCTimeRatio=4", "-XX:MinHeapFreeRatio=10", "-XX:MaxHeapFreeRatio=30");
        assertThat(TestJvms.footprintFlags(List.of("-Xmx1536M", "-XX:+EnableDynamicAgentLoading")))
                .contains("-XX:MaxHeapFreeRatio=30");
        assertThat(TestJvms.footprintFlags(List.of("-XX:MinHeapFreeRatio=40"))).containsExactly("-XX:GCTimeRatio=4");
    }
}
