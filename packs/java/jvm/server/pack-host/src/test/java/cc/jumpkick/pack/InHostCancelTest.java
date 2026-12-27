// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.jsonl.JsonFields;
import cc.jumpkick.plugin.Plugin;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * A plugin step run in the pack host that jkd cancels leaves nothing behind: its tool and what the
 * tool started are killed, a tool it starts after the cancel is killed as it starts, and the step's
 * thread comes back even when the plugin's own code would wait on (no thread of the host held, no
 * lease kept). The plugin is a fixture loaded as {@link InHostPlugins} loads jk's lint and Quarkus
 * plugins: its own jars, its own class loader over the platform loader.
 */
@DisabledOnOs(OS.WINDOWS)
class InHostCancelTest {

    /** How long a cancelled step may take to be gone: three of the watch's polls and some slack. */
    private static final long BOUND_MS = 5_000;

    private static final ExecutorService STEPS = Executors.newCachedThreadPool();

    @TempDir
    static Path dir;

    private static InHostPlugins.Loaded loaded;

    @BeforeAll
    static void layDownTheFixture() throws Exception {
        Path jars = Files.createDirectories(dir.resolve("plugin"));
        // The plugin SDK and the host floor it needs, as jars (a build's classpath may hold class directories).
        Set<Path> sources = new LinkedHashSet<>();
        for (Class<?> c : List.of(Plugin.class, ChildEnv.class, JsonFields.class, Nullable.class)) {
            sources.add(ToolJars.codeSource(c));
        }
        List<Path> cp = new ArrayList<>();
        Path fixture = jars.resolve("cancel-fixture.jar");
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(fixture))) {
            String cls = CancelFixturePlugin.class.getName().replace('.', '/') + ".class";
            j.putNextEntry(new JarEntry(cls));
            try (InputStream in = CancelFixturePlugin.class.getClassLoader().getResourceAsStream(cls)) {
                assertThat(in).isNotNull();
                in.transferTo(j);
            }
            j.putNextEntry(new JarEntry("META-INF/services/" + Plugin.class.getName()));
            j.write((CancelFixturePlugin.class.getName() + "\n").getBytes(StandardCharsets.UTF_8));
        }
        cp.add(fixture);
        int n = 0;
        for (Path src : sources) cp.add(asJar(src, jars.resolve("lib-" + n++ + ".jar")));
        loaded = InHostPlugins.loaded("cancel-fixture-test", () -> cp);
        assertThat(loaded.loader().loadClass(Plugin.class.getName()))
                .as("the fixture has its own copy of the SDK, as an in-host plugin does")
                .isNotSameAs(Plugin.class);
    }

    @AfterAll
    static void stop() {
        STEPS.shutdownNow();
    }

    @ParameterizedTest
    @ValueSource(strings = {"tool", "again", "stubborn", "executor", "pool", "zero"})
    void aCancelledInHostStepLeavesNoProcessAndNoThread(String mode) throws Exception {
        Path spec = dir.resolve(mode + ".spec");
        Files.writeString(spec, mode + " 600\n");
        Path pids = Path.of(spec + ".pids");
        AtomicBoolean cancelled = new AtomicBoolean();
        AtomicBoolean interruptedAfter = new AtomicBoolean();
        ChildPeak peak = new ChildPeak(true);
        Future<PluginFork.Result> step = STEPS.submit(() -> {
            try {
                return InHostPlugins.run(
                        loaded, "cancel-fixture", "", spec, new PluginFork.Lines("", null, null), cancelled::get, peak);
            } finally {
                interruptedAfter.set(Thread.currentThread().isInterrupted());
            }
        });

        // The tool runs, with its two children, and nothing stops it while the step is not cancelled.
        ProcessHandle tool = firstTool(pids);
        List<ProcessHandle> started = waitForChildren(tool, 2);
        Thread.sleep(3 * PluginFork.CANCEL_POLL_MS);
        assertThat(tool.isAlive()).as("not cancelled: left running").isTrue();
        assertThat(step.isDone()).isFalse();

        long t0 = System.nanoTime();
        cancelled.set(true);
        PluginFork.Result r = step.get(BOUND_MS, TimeUnit.MILLISECONDS);
        assertThat(r.exit()).as("a cancelled step does not succeed").isNotZero();
        assertThat(interruptedAfter.get())
                .as("the watch's interrupt does not outlive the run on the step's thread")
                .isFalse();

        // Every tool the run started (a second one too, in mode again), and everything below each.
        List<ProcessHandle> all = new ArrayList<>(started);
        all.add(tool);
        for (String line : Files.readAllLines(pids)) {
            ProcessHandle.of(Long.parseLong(line.strip())).ifPresent(all::add);
        }
        for (ProcessHandle h : all) {
            long left = BOUND_MS - TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0);
            h.onExit().get(Math.max(1, left), TimeUnit.MILLISECONDS);
            assertThat(h.isAlive())
                    .as("process %d of the cancelled step", h.pid())
                    .isFalse();
        }
        assertThat(ProcessHandle.current()
                        .descendants()
                        .filter(d -> all.stream().anyMatch(a -> a.pid() == d.pid())))
                .isEmpty();
        assertThat(TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - t0)).isLessThan(BOUND_MS);
        // The tool, whichever thread started it, was read for the step's memory.
        assertThat(peak.peakBytes()).as("the step's child peak").isPositive();
        peak.close();
    }

    /**
     * A plugin that calls {@code System.exit} or {@code Runtime.halt} in the pack host fails its
     * step; the JVM it runs in (this test's) lives on.
     */
    @ParameterizedTest
    @ValueSource(strings = {"exit", "halt"})
    void aPluginCannotEndTheHost(String mode) throws Exception {
        Path spec = dir.resolve(mode + ".spec");
        Files.writeString(spec, mode + " 0\n");
        PluginFork.Result r = InHostPlugins.run(
                loaded, "cancel-fixture", "", spec, new PluginFork.Lines("", null, null), () -> false, null);
        assertThat(r.exit()).isNotZero();
        assertThat(String.valueOf(r.error())).contains("refused");
    }

    /** The rewrite leaves a class that ends nothing untouched, and refuses a method handle to exit. */
    @Test
    void onlyCallsThatEndTheJvmAreRewritten() throws Exception {
        assertThat(InHostPlugins.NoExit.exits("java/lang/System", "exit", "(I)V"))
                .isTrue();
        assertThat(InHostPlugins.NoExit.exits("java/lang/Runtime", "halt", "(I)V"))
                .isTrue();
        assertThat(InHostPlugins.NoExit.exits("java/lang/Runtime", "exit", "(I)V"))
                .isTrue();
        assertThat(InHostPlugins.NoExit.exits("java/lang/System", "exitCode", "(I)V"))
                .isFalse();
        byte[] plain;
        try (InputStream in = InHostCancelTest.class.getResourceAsStream("InHostCancelTest.class")) {
            plain = in.readAllBytes();
        }
        assertThat(InHostPlugins.NoExit.rewrite(plain, InHostCancelTest.class.getClassLoader()))
                .isNull();
        byte[] fixture;
        try (InputStream in = CancelFixturePlugin.class.getResourceAsStream("CancelFixturePlugin.class")) {
            fixture = in.readAllBytes();
        }
        byte[] safe = InHostPlugins.NoExit.rewrite(fixture, CancelFixturePlugin.class.getClassLoader());
        assertThat(safe).isNotNull();
        assertThat(InHostPlugins.NoExit.rewrite(safe, CancelFixturePlugin.class.getClassLoader()))
                .isNull();
    }

    /** A step not cancelled runs to its end and keeps its tool's exit. */
    @Test
    void aStepNotCancelledRunsToItsEnd() throws Exception {
        Path spec = dir.resolve("short.spec");
        Files.writeString(spec, "tool 0\n");
        PluginFork.Result r = InHostPlugins.run(
                loaded, "cancel-fixture", "", spec, new PluginFork.Lines("", null, null), () -> false, null);
        assertThat(r.exit()).isZero();
        assertThat(Thread.currentThread().isInterrupted()).isFalse();
    }

    /**
     * Only jk's own plugins whose workers only fork a tool load into the pack host; any other id, a
     * third party's or a workspace's included, is forked into a worker of its own.
     */
    @Test
    void onlyJksOwnLintAndQuarkusPluginsMayRunInTheHost() {
        assertThat(InHostPlugins.IDS).containsExactlyInAnyOrder("lint", "quarkus");
        assertThat(InHostPlugins.allowed("lint")).isTrue();
        assertThat(InHostPlugins.allowed("quarkus")).isTrue();
        for (String other : List.of("spring-boot", "test-runner", "cancel-fixture", "com.acme.lint", "", "LINT")) {
            assertThat(InHostPlugins.allowed(other)).as(other).isFalse();
            assertThat(InHostPlugins.runsHere(other)).as(other).isFalse();
        }
        assertThatThrownBy(() -> InHostPlugins.run(
                        "spring-boot", "", dir.resolve("x"), new PluginFork.Lines("", null, null), () -> false, null))
                .isInstanceOf(IllegalArgumentException.class);
    }

    private static ProcessHandle firstTool(Path pids) throws Exception {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
        while (System.nanoTime() < deadline) {
            if (Files.exists(pids)) {
                List<String> lines = Files.readAllLines(pids);
                if (!lines.isEmpty()) {
                    return ProcessHandle.of(Long.parseLong(lines.getFirst().strip()))
                            .orElseThrow();
                }
            }
            Thread.sleep(20);
        }
        throw new AssertionError("the fixture started no tool in 10 s");
    }

    private static List<ProcessHandle> waitForChildren(ProcessHandle tool, int n) throws InterruptedException {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
        while (tool.descendants().count() < n && System.nanoTime() < deadline) Thread.sleep(20);
        List<ProcessHandle> out = tool.descendants().toList();
        assertThat(out).hasSize(n);
        return out;
    }

    /** {@code src} as a jar: itself, or its class directory packed into {@code target}. */
    private static Path asJar(Path src, Path target) throws IOException {
        if (Files.isRegularFile(src)) return src;
        try (JarOutputStream j = new JarOutputStream(Files.newOutputStream(target));
                Stream<Path> files = Files.walk(src)) {
            for (Path f : (Iterable<Path>) files.filter(Files::isRegularFile)::iterator) {
                j.putNextEntry(new JarEntry(src.relativize(f).toString().replace('\\', '/')));
                Files.copy(f, j);
            }
        }
        return target;
    }
}
