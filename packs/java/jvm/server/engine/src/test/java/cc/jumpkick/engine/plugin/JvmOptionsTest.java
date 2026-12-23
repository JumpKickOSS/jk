// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import cc.jumpkick.config.AvailableCpus;
import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.PluginTuning;
import cc.jumpkick.config.PluginTunings;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.HostProcessors;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.PreferIpv4;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JdkFingerprint;
import com.sun.management.OperatingSystemMXBean;
import java.lang.management.ManagementFactory;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Tag;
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

    private static boolean collectorFlag(String flag) {
        return flag.startsWith("-XX:+Use") && flag.endsWith("GC");
    }

    @Test
    void default_flags_are_50_percent_and_the_jvms_own_collector() {
        // No -XX:+Use*GC and no dedup by default: workers ride the JVM's default collector
        // (G1 on server-class machines) — see the DEFAULT_GC javadoc for why ZGC was abandoned.
        List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=50"));
        expected.addAll(hardening(1, false));
        assertThat(JvmOptions.flags(PluginTuning.NONE, 1)).containsExactlyElementsOf(expected);
    }

    @Test
    void suite_flags_keep_the_platform_thread_stack_metaspace_and_out_of_memory_handling() {
        // Test suites run on the JVM's default stack, metaspace and IP stacks, as Surefire's and
        // Gradle's forks do; the batch reserve, the metaspace cap, the IPv4 preference and
        // exit-on-OOM are for compilers and plugin tools. A test may provoke an OutOfMemoryError
        // and catch it.
        List<String> suite = JvmOptions.suiteFlags(1, List.of());
        assertThat(suite)
                .noneMatch(f -> f.startsWith("-Xss"))
                .noneMatch(f -> f.startsWith("-XX:MaxMetaspaceSize"))
                .noneMatch(f -> f.contains("OnOutOfMemoryError"));
        List<String> expected = new ArrayList<>(JvmOptions.workerFlags(1));
        expected.remove("-Xss512k");
        expected.remove("-XX:MaxMetaspaceSize=256m");
        expected.remove("-XX:+ExitOnOutOfMemoryError");
        expected.remove(PreferIpv4.JVM_FLAG);
        if (TMPDIR != null) expected.remove(TMPDIR);
        assertThat(suite).containsExactlyElementsOf(expected);
    }

    @Test
    void a_suite_jvm_survives_a_caught_out_of_memory_error_and_a_batch_worker_exits_on_it(@TempDir Path dir)
            throws Exception {
        Path program = dir.resolve("CatchesOom.java");
        Files.writeString(program, """
                public class CatchesOom {
                    public static void main(String[] args) {
                        try {
                            long[] huge = new long[Integer.MAX_VALUE];
                            System.exit(huge.length == 0 ? 1 : 2);
                        } catch (OutOfMemoryError e) {
                            System.exit(0);
                        }
                    }
                }
                """);
        assertThat(fork(JvmOptions.suiteFlags(1, List.of()), program)).isZero();
        assertThat(fork(JvmOptions.workerFlags(1), program)).isEqualTo(WorkerFate.EXIT_ON_OUT_OF_MEMORY);
    }

    private static int fork(List<String> flags, Path program) throws Exception {
        List<String> command = new ArrayList<>();
        command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
        command.addAll(flags);
        command.add(program.toString());
        Process process = new ProcessBuilder(command)
                .redirectErrorStream(true)
                .redirectOutput(ProcessBuilder.Redirect.DISCARD)
                .start();
        return process.waitFor();
    }

    @Test
    void a_batch_fork_with_the_jvm_default_collector_gets_no_cpu_share() {
        // ActiveProcessorCount=1 makes HotSpot pick SerialGC, so a share on a fork whose collector
        // jk leaves to the JVM would choose its GC. A named collector, jk's or the user's, keeps it.
        assertThat(JvmOptions.flags(PluginTuning.NONE, 64)).noneMatch(f -> f.startsWith("-XX:ActiveProcessorCount"));
        assertThat(JvmOptions.batchFlags(64)).contains("-XX:+UseParallelGC", "-XX:ActiveProcessorCount=" + cores(64));
        PluginTuning userGc = new PluginTuning(null, null, null, List.of("-XX:+UseShenandoahGC"));
        assertThat(JvmOptions.flags(userGc, 64)).contains("-XX:ActiveProcessorCount=" + cores(64));
    }

    @Test
    void a_suite_jvm_names_no_collector_and_no_cpu_share_whatever_the_jvm_table_says() {
        try {
            installTuning(new PluginTuning(null, "parallel", true, List.of()));
            assertThat(JvmOptions.suiteFlags(8, List.of()))
                    .noneMatch(JvmOptionsTest::collectorFlag)
                    .noneMatch(f -> f.startsWith("-XX:ActiveProcessorCount"))
                    .noneMatch(f -> f.equals("-XX:+UseStringDeduplication"));
            HeapPlan.Plan plan = new HeapPlan.Plan(8, 64L << 20, 512L << 20, 800L << 20, null);
            PluginTuning zgc = new PluginTuning(null, "zgc", true, List.of());
            assertThat(JvmOptions.suiteAbsoluteFlags(plan, zgc, List.of()))
                    .containsExactly("-Xms64m", "-Xmx800m", "-XX:SoftMaxHeapSize=512m");
        } finally {
            SessionContext.reset();
        }
    }

    /**
     * A test JVM keeps both IP stacks, as Surefire's and Gradle's do: under {@code
     * java.net.preferIPv4Stack} a Micronaut test's call to the {@code HOSTNAME} the shell exports
     * never connected where that name resolves to IPv6 alone. jk's batch forks keep the preference,
     * and the module's own flag still reaches its test JVM.
     */
    @Test
    void a_suite_jvm_keeps_both_ip_stacks_and_a_batch_fork_prefers_ipv4() {
        HeapPlan.Plan plan = new HeapPlan.Plan(2, 64L << 20, 512L << 20, 800L << 20, null);
        assertThat(JvmOptions.suiteFlags(2, List.of())).noneMatch(f -> f.contains(PreferIpv4.PROPERTY));
        assertThat(JvmOptions.suiteAbsoluteFlags(plan, PluginTuning.NONE, List.of()))
                .noneMatch(f -> f.contains(PreferIpv4.PROPERTY));
        assertThat(JvmOptions.flags(PluginTuning.NONE, 2)).contains(PreferIpv4.JVM_FLAG);
        assertThat(JvmOptions.batchFlags(2)).contains(PreferIpv4.JVM_FLAG);
        PluginTuning own = new PluginTuning(null, null, null, List.of(PreferIpv4.JVM_FLAG));
        assertThat(JvmOptions.suiteAbsoluteFlags(plan, own, List.of()))
                .as("the module's [java.jvm] args still pass")
                .containsOnlyOnce(PreferIpv4.JVM_FLAG);
    }

    @Test
    void a_suite_jvm_whose_test_jvm_args_pin_a_heap_gets_no_heap_flag_from_jk() {
        HeapPlan.Plan plan = new HeapPlan.Plan(1, 64L << 20, 512L << 20, 521L << 20, null);
        for (String pin : List.of("-Xmx6g", "-XX:MaxHeapSize=6g", "-XX:MaxRAMPercentage=40", "-Xms1g")) {
            assertThat(JvmOptions.suiteAbsoluteFlags(plan, PluginTuning.NONE, List.of(pin)))
                    .as(pin)
                    .isEmpty();
            assertThat(JvmOptions.suiteFlags(1, List.of("-ea", pin))).as(pin).noneMatch(JvmOptions::pinsHeap);
        }
        assertThat(JvmOptions.suiteAbsoluteFlags(plan, PluginTuning.NONE, List.of("-Dprobe=1")))
                .contains("-Xms64m", "-Xmx521m", "-XX:SoftMaxHeapSize=512m");
    }

    @Test
    void a_heap_pinned_in_the_jvm_table_args_leaves_out_the_ram_percentage() {
        PluginTuning pinned = new PluginTuning(null, null, null, List.of("-Xmx2g"));
        assertThat(JvmOptions.flags(pinned, 1)).noneMatch(f -> f.startsWith("-XX:MaxRAMPercentage"));
    }

    /**
     * A suite JVM forked with jk's planned flags runs the JVM's own default collector: G1 on a host
     * with at least two CPUs and the memory HotSpot calls server-class.
     */
    @Test
    @Tag("integration")
    void a_forked_suite_jvm_runs_g1(@TempDir Path dir) throws Exception {
        // This JVM's own count may be pinned by whoever forked it; the child sees the host and its quota.
        int quota = AvailableCpus.quota();
        int cpus = quota > 0 ? Math.min(quota, HostProcessors.count()) : HostProcessors.count();
        assumeTrue(cpus >= 2, "HotSpot picks SerialGC on one CPU");
        long total = ((OperatingSystemMXBean) ManagementFactory.getOperatingSystemMXBean()).getTotalMemorySize();
        assumeTrue(total >= 2L << 30, "HotSpot picks SerialGC below about 1.8 GiB");
        Path program = dir.resolve("NamesCollectors.java");
        Files.writeString(program, """
                import java.lang.management.ManagementFactory;
                public class NamesCollectors {
                    public static void main(String[] args) {
                        for (var gc : ManagementFactory.getGarbageCollectorMXBeans()) System.out.println(gc.getName());
                    }
                }
                """);
        List<String> command = new ArrayList<>();
        command.add(Path.of(System.getProperty("java.home"), "bin", "java").toString());
        command.addAll(JvmOptions.suiteFlags(4, List.of()));
        command.add(program.toString());
        Processes.Captured run = Processes.capture(command, Duration.ofMinutes(1));
        String out = run.output();
        assertThat(run.exit()).as(out).isZero();
        assertThat(out).contains("G1 Young Generation");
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

    @org.junit.jupiter.api.BeforeEach
    void resetSharedPlan() {
        // Earlier tests in this JVM run real plans whose test step may size the shared heap
        // plan (JvmOptions.planAndApply); these assertions compare against unplanned defaults.
        JvmOptions.resetSharedPlanForTests();
    }

    @Test
    void launcher_flags_prefix_every_batch_flag_with_dash_j() {
        assertThat(JvmOptions.launcherFlags(1))
                .allMatch(f -> f.startsWith("-J-"))
                .hasSameSizeAs(JvmOptions.batchFlags(1))
                .contains("-J-XX:+UseParallelGC");
        // JEP 498 allow is host-feature gated; pin ≥ 23 so this assertion is stable on any runner.
        assertThat(JvmOptions.launcherFlags(1, 25)).contains("-J" + JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
    }

    @Test
    void host_feature_reads_release_file(@TempDir Path tmp) throws Exception {
        Path home = tmp.resolve("jdk-17");
        Files.createDirectories(home);
        Files.writeString(home.resolve("release"), "JAVA_VERSION=\"17.0.13\"\n");
        assertThat(JvmOptions.hostFeature(home)).isEqualTo(17);

        Path j25 = tmp.resolve("jdk-25");
        Files.createDirectories(j25);
        Files.writeString(j25.resolve("release"), "JAVA_VERSION=\"25.0.1\"\n");
        assertThat(JvmOptions.hostFeature(j25)).isEqualTo(25);
        // A JDK is named by its home here: the feature major comes from that home's release file
        // and the launcher from JdkFingerprint. No caller recovers a home from an executable.
        assertThat(JvmOptions.javaCommand(j25, 1, List.of("-version")).getFirst())
                .isEqualTo(JdkFingerprint.java(j25).toString());
    }

    @Test
    void batch_flags_default_to_parallel_gc_but_worker_flags_do_not() {
        // jk-owned batch forks (compilers, plugin tools) pin the throughput collector; test
        // workers ride the JVM's own default so user code sees the GC every other runner gives it.
        assertThat(JvmOptions.batchFlags(1)).contains("-XX:+UseParallelGC");
        assertThat(JvmOptions.workerFlags(1)).noneMatch(f -> f.startsWith("-XX:+Use") && f.endsWith("GC"));
    }

    @Test
    void batch_flags_acknowledge_jep498_unsafe_memory_access() {
        // Compilers host Lombok / KSP and friends; without allow, HotSpot dumps a four-line
        // terminal-deprecation banner on every compile. Test workers stay strict (user code).
        // Flag only exists on JDK 23+ — gate by host feature so older pins do not abort.
        assumeTrue(
                Runtime.version().feature() >= JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_MIN_FEATURE,
                "running JDK must be ≥ 23 for the default overload to emit the flag");
        assertThat(JvmOptions.batchFlags(1)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.workerFlags(1)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
    }

    @Test
    void jep498_allow_is_gated_by_host_feature() {
        assertThat(JvmOptions.batchFlags(1, 17)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 21)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 22)).doesNotContain(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 23)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.batchFlags(1, 25)).contains(JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.launcherFlags(1, 17)).doesNotContain("-J" + JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
        assertThat(JvmOptions.launcherFlags(1, 25)).contains("-J" + JvmOptions.JEP498_UNSAFE_MEMORY_ACCESS_ALLOW);
    }

    @Test
    void gc_parallel_and_serial_are_recognized_names() {
        assertThat(JvmOptions.flags(new PluginTuning(null, "parallel", false, List.of()), 1))
                .contains("-XX:+UseParallelGC");
        assertThat(JvmOptions.flags(new PluginTuning(null, "serial", false, List.of()), 1))
                .contains("-XX:+UseSerialGC");
    }

    @Test
    void explicit_gc_pin_overrides_the_batch_default() {
        HeapPlan.Plan plan = new HeapPlan.Plan(1, 64L << 20, 256L << 20, 256L << 20, null);
        PluginTuning g1 = new PluginTuning(null, "g1", false, List.of());
        assertThat(JvmOptions.absoluteFlags(plan, g1, JvmOptions.BATCH_DEFAULT_GC))
                .contains("-XX:+UseG1GC")
                .doesNotContain("-XX:+UseParallelGC");
    }

    @Test
    void session_tuning_drives_worker_flags() {
        try {
            // The CLI carries resolved tuning on the session; worker forks read it back.
            installTuning(new PluginTuning(80.0, "g1", false, List.of()));
            List<String> expected = new ArrayList<>(List.of("-XX:MaxRAMPercentage=80", "-XX:+UseG1GC"));
            expected.addAll(hardening(1, true));
            assertThat(JvmOptions.workerFlags(1)).containsExactlyElementsOf(expected);
            // Concurrency still divides the resolved cap.
            assertThat(JvmOptions.workerFlags(4)).contains("-XX:MaxRAMPercentage=20");
        } finally {
            SessionContext.reset(); // don't leak into other tests
        }
    }

    @Test
    void absolute_flags_emit_xms_softmax_xmx_and_no_collector_by_default() {
        HeapPlan.Plan plan = new HeapPlan.Plan(4, 64L << 20, 512L << 20, 800L << 20, null);
        List<String> expected = new ArrayList<>(List.of("-Xms64m", "-Xmx800m", "-XX:SoftMaxHeapSize=512m"));
        expected.addAll(hardening(4, false)); // plan.parallelism() == 4; no collector, so no CPU share
        assertThat(JvmOptions.absoluteFlags(plan, PluginTuning.NONE)).containsExactlyElementsOf(expected);
    }

    @Test
    void absolute_flags_pin_zgc_with_uncommit_when_asked() {
        HeapPlan.Plan plan = new HeapPlan.Plan(4, 64L << 20, 512L << 20, 800L << 20, null);
        PluginTuning zgc = new PluginTuning(null, "zgc", null, List.of());
        List<String> expected = new ArrayList<>(List.of(
                "-Xms64m",
                "-Xmx800m",
                "-XX:SoftMaxHeapSize=512m",
                "-XX:+UseZGC",
                "-XX:+ZUncommit",
                "-XX:ZUncommitDelay=10",
                "-XX:+UseStringDeduplication"));
        expected.addAll(hardening(4, true)); // plan.parallelism() == 4
        assertThat(JvmOptions.absoluteFlags(plan, zgc)).containsExactlyElementsOf(expected);
    }

    @Test
    void absolute_flags_skip_softmax_for_serial_gc() {
        HeapPlan.Plan plan = new HeapPlan.Plan(1, 64L << 20, 256L << 20, 256L << 20, null);
        PluginTuning serial = new PluginTuning(null, "none", false, List.of());
        List<String> expected = new ArrayList<>(List.of("-Xms64m", "-Xmx256m"));
        expected.addAll(hardening(1, false)); // plan.parallelism() == 1; no SoftMaxHeapSize, no collector
        assertThat(JvmOptions.absoluteFlags(plan, serial)).containsExactlyElementsOf(expected);
    }

    /**
     * A command whose fork is its only worker must not get one of {@code jobs} parallel builds'
     * cores: the process-wide plan divides them by the job cap, which leaves a lone formatter on
     * one core of twenty. Its heap is learned, not part of these flags.
     */
    @Test
    void sole_worker_cpu_flags_claim_every_core() {
        assertThat(JvmOptions.soleWorkerCpuFlags())
                .containsExactly("-XX:ActiveProcessorCount="
                        + Math.max(1, Runtime.getRuntime().availableProcessors()));
    }

    @Test
    void auto_heap_disabled_when_user_pins_a_heap_flag() {
        try {
            installTuning(new PluginTuning(null, null, null, List.of("-Xmx2g")));
            assertThat(JvmOptions.autoHeapEnabled()).isFalse();
            installTuning(new PluginTuning(50.0, null, null, List.of()));
            assertThat(JvmOptions.autoHeapEnabled()).isFalse();
            installTuning(PluginTuning.NONE);
            assertThat(JvmOptions.autoHeapEnabled()).isTrue();
        } finally {
            SessionContext.reset();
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

    @Test
    void cli_overrides_toml(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name="y"
                version="1"

                [java]
                group="x"
                [java.jvm]
                max-ram-percent = 30
                """);
        // CLI maxRam is non-null → wins over the toml layer regardless of env.
        PluginTuning cli = new PluginTuning(80.0, null, null, List.of());
        PluginTuning eff = PluginTunings.resolve(cli, dir);
        assertThat(eff.maxRamPercent()).isEqualTo(80.0);
    }

    @Test
    void a_resident_worker_runs_a_collector_that_gives_its_heap_back_while_idle() {
        List<String> batch = List.of("java", "-Xmx2g", "-XX:+UseParallelGC", "-XX:MaxMetaspaceSize=256m", "Main");
        assertThat(JvmOptions.residentCollector(batch))
                .containsExactly(
                        "java",
                        "-Xmx2g",
                        "-XX:+UseG1GC",
                        "-XX:G1PeriodicGCInterval=5000",
                        "-XX:MaxMetaspaceSize=256m",
                        "Main");
        List<String> named = List.of("java", "-XX:+UseZGC", "Main");
        assertThat(JvmOptions.residentCollector(named))
                .as("a collector already chosen is kept")
                .isSameAs(named);
    }

    /**
     * jk's own forks keep their temporary files where the engine does (HostTemp: /var/tmp on Linux,
     * where /tmp is often RAM); a test JVM keeps the per-run directory jk gives it.
     */
    @Test
    void jk_forks_take_the_hosts_disk_temp_dir_and_test_jvms_do_not() {
        String flag = HostTemp.jvmFlag();
        List<String> suite = JvmOptions.suiteFlags(1, List.of());
        assertThat(suite).noneMatch(f -> f.startsWith("-Djava.io.tmpdir="));
        if (flag == null) {
            assertThat(JvmOptions.batchFlags(1)).noneMatch(f -> f.startsWith("-Djava.io.tmpdir="));
            return;
        }
        assertThat(JvmOptions.batchFlags(1)).contains(flag);
        assertThat(JvmOptions.compilerWorkerFlags()).contains(flag);
        assertThat(JvmOptions.launcherFlags(1)).contains("-J" + flag);
    }
}
