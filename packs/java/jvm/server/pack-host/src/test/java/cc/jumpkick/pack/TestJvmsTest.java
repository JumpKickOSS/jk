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
}
