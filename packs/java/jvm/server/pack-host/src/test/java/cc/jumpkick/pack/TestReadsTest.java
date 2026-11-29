// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteReads;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class TestReadsTest {

    @Test
    void theTestJvmGetsTheCallersValuesOfWhatItIsKeyedOnThenWhatJkFixes() {
        Map<String, String> env = CaseRun.childEnv(
                Map.of("PATH", "/bin", "STALE", "daemon's", "KEPT", "worker's", "TZ", "Europe/Paris"),
                Map.of("FOO", "caller's"),
                List.of("FOO", "STALE"),
                Map.of("TZ", "UTC", "JK_HOME", "/sandbox/home"),
                Path.of("/jdks/21"));
        assertThat(env)
                .containsEntry("FOO", "caller's")
                .doesNotContainKey("STALE") // keyed as unset: the caller has none
                .containsEntry("KEPT", "worker's")
                .containsEntry("TZ", "UTC")
                .containsEntry("JK_HOME", "/sandbox/home")
                .containsEntry("JAVA_HOME", "/jdks/21")
                .containsEntry("PATH", "/bin");
    }

    @Test
    void theProbesLookupsNameWhatWasReadLessWhatJkFixes(@TempDir Path dir) throws Exception {
        Files.writeString(
                dir.resolve("101.lookups"),
                "t.A\tt.A\tFOO\tset\nt.A\tt.A\tTZ\tset\nt.B\tlib.X\tBAR\tunset\nt.B\tlib.X\tSSH_CLIENT\tset\n");
        Files.writeString(dir.resolve("102.lookups"), "");
        SuiteEnvReads.Record r = TestReads.envReads(dir, Set.of("TZ"));
        assertThat(r.names()).containsExactlyInAnyOrder("FOO", "BAR");
        assertThat(r.listed()).isFalse();

        Files.writeString(dir.resolve("103.lookups"), "t.C\tlib.Y\t*\tset\n");
        assertThat(TestReads.envReads(dir, Set.of()).listed()).isTrue();
    }

    @Test
    void aSuiteThatListsStartsOrReachesOutIsNotCached() {
        var none = SuiteReads.Discovered.NONE;
        assertThat(TestInputs.uncacheable(none, false)).isNull();
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of("git status"), Set.of()), false))
                .contains("start programs");
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of(), Set.of("example.com")), false))
                .contains("example.com");
        assertThat(TestInputs.uncacheable(none.with(Set.of(), Set.of(), Set.of("example.com")), true))
                .isNull();
    }

    @org.junit.jupiter.api.Test
    void aDriverReadsAsManyRecordingsAtOnceAsItsHeapHolds() {
        long mib = 1L << 20;
        org.assertj.core.api.Assertions.assertThat(TestReads.readPermits(115 * mib))
                .isEqualTo(1);
        org.assertj.core.api.Assertions.assertThat(TestReads.readPermits(64 * mib + 3 * SuiteReads.READ_PEAK_BYTES))
                .isEqualTo(3);
        org.assertj.core.api.Assertions.assertThat(TestReads.readPermits(8L << 30))
                .isEqualTo(8);
    }
}
