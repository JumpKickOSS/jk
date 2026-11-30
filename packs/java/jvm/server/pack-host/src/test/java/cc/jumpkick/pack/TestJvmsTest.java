// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestJvmsTest {

    private static final long MIB = 1L << 20;

    @Test
    void aSuiteWithNoHistoryRunsInOneJvmPerFortyClassesUpToTwoAsJksLauncherForksColdOnes() {
        assertThat(TestJvms.plan(List.of(), Map.of(), 10, 24).jvms()).isEqualTo(1);
        assertThat(TestJvms.plan(List.of(), Map.of(), 80, 24).jvms()).isEqualTo(2);
        assertThat(TestJvms.plan(List.of(), Map.of(), 1500, 24).jvms()).isEqualTo(2);
        assertThat(TestJvms.plan(List.of(), Map.of(), 1500, 4).jvms()).isEqualTo(1); // a quarter of the cores
    }

    @Test
    void aShortSuiteStaysInOneJvmAndALongOneSplitsByItsWalls() {
        Map<String, Long> quick = Map.of("a.A", 2_000L, "a.B", 3_000L);
        assertThat(TestJvms.plan(List.of(), quick, 0, 24).jvms()).isEqualTo(1);
        Map<String, Long> slow = new LinkedHashMap<>();
        for (int i = 0; i < 30; i++) slow.put("a.T" + i, 20_000L);
        assertThat(TestJvms.plan(List.of(), slow, 0, 24).jvms()).isBetween(2, 6);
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
    void eachJvmIsLeasedItsHeapAndJksOverheadBesideTheWorker() {
        TestJvms.Plan p = TestJvms.plan(List.of(), Map.of(), 120, 24);
        assertThat(p.heapBytes()).isEqualTo(TestJvms.DEFAULT_HEAP);
        assertThat(p.childBytes()).isEqualTo(2 * (384 * MIB + 160 * MIB));
        assertThat(p.slots()).isEqualTo(2 * TestJvms.SLOTS_PER_JVM);
        TestJvms.Plan own = TestJvms.plan(List.of("-Xmx2g"), Map.of(), 10, 24);
        assertThat(own.heapBytes()).isEqualTo(-1); // the suite's own flag stands
        assertThat(own.childBytes()).isEqualTo(2048 * MIB + 256 * MIB);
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
        // commons-io: -Xmx25M per class, 260 classes, 7 cores: three JVMs, not the cold split's one.
        TestJvms.Plan cold = TestJvms.planSplit(List.of("-Xmx25M"), 0, 260, 7);
        assertThat(cold.jvms()).isEqualTo(1);
        TestJvms.Plan p = TestJvms.perClass(cold, List.of("-Xmx25M"), 260, 7);
        assertThat(p.jvms()).isEqualTo(3);
        assertThat(p.heapBytes()).isEqualTo(-1);
        assertThat(p.childBytes()).isEqualTo(3 * TestJvms.perJvm(25L << 20));
        assertThat(TestJvms.perClass(cold, List.of(), 2, 24).jvms()).isEqualTo(2);
        assertThat(TestJvms.perClass(TestJvms.planSplit(List.of(), 6, 0, 24), List.of(), 400, 8)
                        .jvms())
                .isEqualTo(6);
    }
}
