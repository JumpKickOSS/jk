// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.PluginTuning;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PreferIpv4;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class JvmOptionsTest {

    /** Install worker tuning onto the current session (mirrors what the CLI composition root does). */
    private static void installTuning(PluginTuning tuning) {
        SessionContext.install(SessionContext.current().withJvm(tuning));
    }

    /** {@code -XX:ActiveProcessorCount} scales with this host's core count, divided by concurrency. */
    private static int cores(int concurrency) {
        return Math.max(1, Runtime.getRuntime().availableProcessors() / concurrency);
    }

    /**
     * The hardening flags a batch fork gets, absent a user override, for the given concurrency. The
     * CPU share comes only with a named collector, so it never makes HotSpot pick SerialGC.
     */
    private static List<String> hardening(int concurrency, boolean namedCollector) {
        List<String> out = new ArrayList<>(List.of("-XX:MaxMetaspaceSize=256m"));
        if (namedCollector) out.add("-XX:ActiveProcessorCount=" + cores(concurrency));
        out.addAll(List.of("-Xss512k", PreferIpv4.JVM_FLAG));
        if (TMPDIR != null) out.add(TMPDIR);
        out.add("-XX:+ExitOnOutOfMemoryError");
        return out;
    }

    /** jk's own forks keep their temporary files on disk ({@link HostTemp}); null off Linux. */
    private static final @Nullable String TMPDIR = HostTemp.jvmFlag();

    @Test
    void default_flags_are_50_percent_and_the_parallel_collector() {
        List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=50", "-XX:+UseParallelGC"));
        expected.addAll(hardening(1, true));
        assertThat(JvmOptions.flags(PluginTuning.NONE, 1)).containsExactlyElementsOf(expected);
    }

    @Test
    void a_batch_fork_with_the_jvm_default_collector_gets_no_cpu_share() {
        // ActiveProcessorCount=1 makes HotSpot pick SerialGC, so a share on a fork whose collector
        // jk leaves to the JVM would choose its GC. A named collector, jk's or the user's, keeps it.
        PluginTuning jvmDefault = new PluginTuning(null, "default", null, List.of());
        assertThat(JvmOptions.flags(jvmDefault, 64)).noneMatch(f -> f.startsWith("-XX:ActiveProcessorCount"));
        assertThat(JvmOptions.batchFlags(64)).contains("-XX:+UseParallelGC", "-XX:ActiveProcessorCount=" + cores(64));
        PluginTuning userGc = new PluginTuning(null, "default", null, List.of("-XX:+UseShenandoahGC"));
        assertThat(JvmOptions.flags(userGc, 64)).contains("-XX:ActiveProcessorCount=" + cores(64));
    }

    @Test
    void a_heap_pinned_in_the_jvm_table_args_leaves_out_the_ram_percentage() {
        PluginTuning pinned = new PluginTuning(null, null, null, List.of("-Xmx2g"));
        assertThat(JvmOptions.flags(pinned, 1)).noneMatch(f -> f.startsWith("-XX:MaxRAMPercentage"));
    }

    @Test
    void heap_cap_is_divided_across_concurrent_jvms() {
        // 4 concurrent test workers → each gets a quarter of the base cap.
        assertThat(JvmOptions.flags(PluginTuning.NONE, 4)).contains("-XX:MaxRAMPercentage=12.5");
    }

    @Test
    void a_ram_percent_outside_what_hotspot_accepts_is_clamped() {
        // HotSpot accepts (0, 100]; MaxRAMPercentage=104.8 stops the JVM before it starts.
        assertThat(JvmOptions.flags(new PluginTuning(104.8, null, null, List.of()), 1))
                .contains("-XX:MaxRAMPercentage=100")
                .noneMatch(f -> f.equals("-XX:MaxRAMPercentage=104.8"));
        assertThat(JvmOptions.flags(new PluginTuning(150.0, null, null, List.of()), 4))
                .contains("-XX:MaxRAMPercentage=25");
        assertThat(JvmOptions.flags(new PluginTuning(0.0, null, null, List.of()), 1))
                .contains("-XX:MaxRAMPercentage=50");
        assertThat(JvmOptions.flags(new PluginTuning(-5.0, null, null, List.of()), 1))
                .contains("-XX:MaxRAMPercentage=50");
    }

    @Test
    void explicit_settings_win_and_extra_args_append() {
        PluginTuning s = new PluginTuning(70.0, "g1", false, List.of("-XX:+AlwaysPreTouch"));
        List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=70", "-XX:+UseG1GC"));
        expected.addAll(hardening(1, true));
        expected.add("-XX:+AlwaysPreTouch");
        assertThat(JvmOptions.flags(s, 1)).containsExactlyElementsOf(expected);
        // string-dedup=false → no dedup flag; gc=g1 → G1, not ZGC.
    }

    @Test
    void gc_none_emits_no_collector_and_no_dedup() {
        PluginTuning s = new PluginTuning(null, "none", true, List.of());
        List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=50"));
        expected.addAll(hardening(1, false));
        assertThat(JvmOptions.flags(s, 1)).containsExactlyElementsOf(expected);
    }

    @Test
    void hardening_flags_skip_anything_the_caller_already_pinned() {
        PluginTuning s = new PluginTuning(
                null,
                "none",
                null,
                List.of(
                        "-XX:MaxMetaspaceSize=1g",
                        "-XX:ActiveProcessorCount=2",
                        "-Xss2m",
                        PreferIpv4.JVM_FLAG,
                        "-Djava.io.tmpdir=/scratch",
                        "-XX:+CrashOnOutOfMemoryError"));
        assertThat(JvmOptions.flags(s, 1))
                .containsExactly(
                        "-XX:MaxRAMPercentage=50",
                        "-XX:MaxMetaspaceSize=1g",
                        "-XX:ActiveProcessorCount=2",
                        "-Xss2m",
                        PreferIpv4.JVM_FLAG,
                        "-Djava.io.tmpdir=/scratch",
                        "-XX:+CrashOnOutOfMemoryError");
    }

    @Test
    void batch_flags_acknowledge_jep498_unsafe_memory_access() {
        // Compilers host Lombok / KSP and friends; without allow, HotSpot dumps a four-line
        // terminal-deprecation banner on every compile.
        // Flag only exists on JDK 23+ — gate by host feature so older pins do not abort.
        assumeTrue(
                Runtime.version().feature() >= JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE,
                "running JDK must be ≥ 23 for the default overload to emit the flag");
        assertThat(JvmOptions.batchFlags(1)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
    }

    @Test
    void the_unsafe_memory_flag_goes_only_to_a_jvm_that_knows_it() {
        assertThat(JvmOptions.batchFlags(1, 17)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 22)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 23)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 25)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
    }

    @Test
    void a_jdk_s_feature_is_read_from_its_release_file(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("release"), "JAVA_VERSION=\"17.0.13\"\n");
        assertThat(JvmOptions.hostFeature(tmp)).isEqualTo(17);
        Files.writeString(tmp.resolve("release"), "JAVA_VERSION=\"25.0.1\"\n");
        assertThat(JvmOptions.hostFeature(tmp)).isEqualTo(25);
    }

    @Test
    void gc_parallel_and_serial_are_recognized_names() {
        assertThat(JvmOptions.flags(new PluginTuning(null, "parallel", false, List.of()), 1))
                .contains("-XX:+UseParallelGC");
        assertThat(JvmOptions.flags(new PluginTuning(null, "serial", false, List.of()), 1))
                .contains("-XX:+UseSerialGC");
    }

    @Test
    void session_tuning_drives_worker_flags() {
        try {
            // The CLI carries resolved tuning on the session; worker forks read it back.
            installTuning(new PluginTuning(80.0, "g1", false, List.of()));
            List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=80", "-XX:+UseG1GC"));
            expected.addAll(hardening(1, true));
            assertThat(JvmOptions.batchFlags(1, 17)).containsExactlyElementsOf(expected);
            // Concurrency still divides the resolved cap.
            assertThat(JvmOptions.batchFlags(4, 17)).contains("-XX:MaxRAMPercentage=20");
        } finally {
            SessionContext.reset(); // don't leak into other tests
        }
    }

    @Test
    void reads_jvm_table_from_toml(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                name = "y"
                version = "1"

                [java]
                group = "x"

                [java.jvm]
                max-ram-percent = 33
                gc = "g1"
                string-dedup = false
                args = ["-XX:+AlwaysPreTouch"]
                """);
        PluginTuning s = JkBuildParser.jvmTuning(toml);
        assertThat(s.maxRamPercent()).isEqualTo(33.0);
        assertThat(s.gc()).isEqualTo("g1");
        assertThat(s.stringDedup()).isFalse();
        assertThat(s.extraArgs()).containsExactly("-XX:+AlwaysPreTouch");
    }

    @Test
    void missing_jvm_table_is_empty(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, "name=\"y\"\nversion=\"1\"\n\n[java]\ngroup=\"x\"\n");
        assertThat(JkBuildParser.jvmTuning(toml)).isEqualTo(PluginTuning.NONE);
    }

    /**
     * {@code [java.jvm]} is read by the manifest owner, so the owner's interpolation whitelist decides
     * what a {@code [java.jvm]} value may contain. A JVM flag sourced from the environment is exactly
     * what {@link cc.jumpkick.config.Interpolation} exists to refuse: it feeds a worker fork
     * without feeding the action key.
     */
    @Test
    void jvm_table_interpolation_is_rejected(@TempDir Path dir) throws Exception {
        Path toml = dir.resolve("jk.toml");
        Files.writeString(toml, """
                [java.jvm]
                gc = "${MY_GC}"
                """);
        assertThatThrownBy(() -> JkBuildParser.jvmTuning(toml))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jvm.gc");
    }
}
