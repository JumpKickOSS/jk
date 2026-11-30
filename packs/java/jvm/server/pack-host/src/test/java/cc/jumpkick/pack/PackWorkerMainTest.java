// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class PackWorkerMainTest {

    @ParameterizedTest
    @CsvSource({
        "javac, 24, 24, 24",
        "javac, 24, 8, 8",
        "javac, 4, 24, 4",
        "javac, 0, 24, 1",
        "javac, 4, 0, 1",
        "junit, 24, 24, 24",
        "junit, 24, 8, 8",
    })
    void acceptsWhatItIsOfferedUpToACompilePerCore(String pool, int offered, int cores, int want) {
        assertThat(PackWorkerMain.accepted(pool, offered, cores)).isEqualTo(want);
    }

    @Test
    void procNoneLoadsNoProcessorAndTheLastProcFlagWins() {
        assertThat(PackWorkerMain.processingOff(List.of("-Xlint:all", "-proc:none")))
                .isTrue();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:none", "-proc:full")))
                .isFalse();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:full", "-proc:none")))
                .isTrue();
        assertThat(PackWorkerMain.processingOff(List.of("-proc:only"))).isFalse();
        assertThat(PackWorkerMain.processingOff(List.of())).isFalse();
    }

    @Test
    @SuppressWarnings("unchecked")
    void theCompilerPoolRunsManyCompilesInOneJvmWithItsWarningsOffStdout() {
        Map<String, Object> javac = ((List<Map<String, Object>>)
                        PackHostMain.PackHost.descriptor().get("workers"))
                .stream()
                        .filter(w -> PackWorkerMain.POOL_JAVAC.equals(w.get("pool")))
                        .findFirst()
                        .orElseThrow();
        assertThat((int) javac.get("concurrency")).isGreaterThan(64);
        assertThat((Map<String, Object>) javac.get("memory")).containsKeys("defaultBytes", "perSlotBytes");
        List<Object> argv = (List<Object>) javac.get("argv");
        assertThat(argv).contains("-XX:MaxRAM=${memoryBytes}", "-XX:+UseG1GC", "-XX:+ExitOnOutOfMemoryError");
        // stdout carries the protocol: the JVM's own log output is moved to stderr before anything.
        assertThat(argv.indexOf("-Xlog:disable")).isLessThan(argv.indexOf("-Xlog:all=warning:stderr"));
    }

    @Test
    @SuppressWarnings("unchecked")
    void theTestPoolDrivesManySuitesInOneSmallJvmWhoseSuitesLeaseTheirJvmsApart() {
        Map<String, Object> junit = ((List<Map<String, Object>>)
                        PackHostMain.PackHost.descriptor().get("workers"))
                .stream()
                        .filter(w -> PackWorkerMain.POOL_JUNIT.equals(w.get("pool")))
                        .findFirst()
                        .orElseThrow();
        assertThat((int) junit.get("concurrency")).isGreaterThan(64);
        Map<String, Object> memory = (Map<String, Object>) junit.get("memory");
        assertThat(memory)
                .containsEntry("defaultBytes", TestJvms.WORKER_BYTES)
                .containsEntry("perSlotBytes", TestJvms.WORKER_SLOT_BYTES);
        assertThat((List<Object>) junit.get("argv")).contains("-XX:MaxRAM=${memoryBytes}", "-XX:+UseSerialGC");
    }
}
