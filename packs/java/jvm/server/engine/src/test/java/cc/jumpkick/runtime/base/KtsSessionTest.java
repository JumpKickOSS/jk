// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import cc.jumpkick.engine.plugin.HostPressure;
import cc.jumpkick.engine.plugin.WarmLinger;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.run.BuildPlan;
import cc.jumpkick.run.BuildPlanResult;
import cc.jumpkick.run.Task;
import cc.jumpkick.run.TaskKind;
import cc.jumpkick.testing.Symlinks;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.AfterAll;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * The guarantees that only hold because {@code .kts} scripts share one JVM and one compiled-script
 * cache. Tagged {@code integration}: each of these provisions Kotlin and compiles a script.
 *
 * <p>{@code BuildLogicScriptLanguageTest} covers a script running at all. This covers what the
 * shared session buys and what it costs.
 */
@Tag("integration")
class KtsSessionTest {

    @BeforeEach
    void normalHostPressure() {
        HostPressure.forTests(HostPressure.Level.NORMAL);
    }

    @AfterEach
    void hostPressureFromTheHost() {
        HostPressure.forTests(null);
    }

    @TempDir
    static Path cacheDir;

    /**
     * Point the compiled-script cache at a temp dir. Counting jars in the developer's real cache
     * would be both a pollution of it and a race against whatever else is building. The class
     * shares one cache and one warm host; a test that needs a host born under its own conditions
     * shuts the resident one down first.
     */
    @AfterEach
    void defaultGrace() {
        KtsSession.cancelGraceForTests(null);
    }

    @BeforeAll
    static void isolateCompiledScriptCache() {
        System.setProperty("jk.env.JK_CACHE_DIR", cacheDir.toString());
        KtsSession.shutdown(); // a session started under a different cache must not be reused
    }

    @AfterAll
    static void restoreCache() {
        KtsSession.shutdown();
    }

    /**
     * The point of declaring bindings instead of injecting them. The same script text run against
     * two projects must compile once: its content hash cannot vary by project, because the paths
     * arrive at evaluation time. The forked host it replaced wrote the absolute {@code projectDir}
     * into the source, so this produced two compilations of two different files.
     */
    @Test
    void one_compiled_jar_serves_two_projects(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("shared.kts");
        Files.writeString(script, """
                Files.writeString(outDir.resolve("who.txt"), projectDir.fileName.toString())
                """);
        Path cache = KtsSession.compiledScriptCache();
        Files.createDirectories(cache);
        long before = jarCount(cache);

        for (String name : List.of("alpha", "beta")) {
            Path project = Files.createDirectories(dir.resolve(name));
            Path out = Files.createDirectories(dir.resolve("out-" + name));
            BuildLogicKtsHost.evaluate(script, project, out);
            assertEquals(name, Files.readString(out.resolve("who.txt")).trim());
        }

        assertEquals(before + 1, jarCount(cache), "two projects, one script, one compilation");
    }

    /** A second run of an unchanged script must not compile it again. */
    @Test
    void an_unchanged_script_is_not_recompiled(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("stable.kts");
        Files.writeString(script, "Files.writeString(outDir.resolve(\"a.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));
        Path cache = KtsSession.compiledScriptCache();
        Files.createDirectories(cache);

        BuildLogicKtsHost.evaluate(script, project, out);
        long after = jarCount(cache);
        BuildLogicKtsHost.evaluate(script, project, out);
        assertEquals(after, jarCount(cache));
    }

    /** The retention sweep ages compiled scripts by mtime, so a hit must move it. */
    @Test
    void a_cache_hit_stamps_the_compiled_jar_with_its_use(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("used.kts");
        Files.writeString(script, "Files.writeString(outDir.resolve(\"u.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));
        Path cache = KtsSession.compiledScriptCache();
        Files.createDirectories(cache);
        Set<Path> before;
        try (Stream<Path> s = Files.list(cache)) {
            before = s.collect(Collectors.toSet());
        }

        BuildLogicKtsHost.evaluate(script, project, out);
        Path jar;
        try (Stream<Path> s = Files.list(cache)) {
            jar = s.filter(p -> !before.contains(p)).findFirst().orElseThrow();
        }
        FileTime old = FileTime.fromMillis(
                System.currentTimeMillis() - Duration.ofDays(40).toMillis());
        Files.setLastModifiedTime(jar, old);

        BuildLogicKtsHost.evaluate(script, project, out);

        assertThat(Files.getLastModifiedTime(jar).toMillis())
                .as("a hit stamps the jar it served")
                .isGreaterThan(old.toMillis() + Duration.ofDays(39).toMillis());
    }

    /**
     * The cache tier is rebuildable by contract: {@code jk cache nuke} removes {@code cache/kts/}
     * whole while a host is resident. The next script recompiles into a directory the host
     * recreates — the same host, no restart — rather than failing on the write into one that is
     * gone.
     */
    @Test
    void a_script_whose_compiled_jar_was_nuked_with_its_cache_directory_is_recompiled(@TempDir Path dir)
            throws Exception {
        Path script = dir.resolve("nuked.kts");
        Files.writeString(script, "Files.writeString(outDir.resolve(\"a.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));
        Path cache = KtsSession.compiledScriptCache();

        BuildLogicKtsHost.evaluate(script, project, out);
        long pid = KtsSession.hostPid();
        PathUtil.deleteRecursivelyOrThrow(cache);
        Files.delete(out.resolve("a.txt"));

        BuildLogicKtsHost.evaluate(script, project, out);
        assertEquals("1", Files.readString(out.resolve("a.txt")).trim());
        assertThat(KtsSession.hostPid())
                .as("the resident host served it; no restart")
                .isEqualTo(pid);
        assertEquals(1, jarCount(cache), "the compiled script is back in a recreated cache directory");
    }

    /**
     * The cache directory is every daemon's of this home, so a compiled jar takes its place whole: it
     * is never written under its own name, where another host could copy half of it. Shown by a link
     * at that name, which a write in place would follow.
     */
    @Test
    void a_compiled_jar_takes_its_place_whole(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("whole.kts");
        Files.writeString(script, "Files.writeString(outDir.resolve(\"a.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));
        Path cache = KtsSession.compiledScriptCache();
        PathUtil.deleteRecursivelyOrThrow(cache);
        BuildLogicKtsHost.evaluate(script, project, out);
        Path jar;
        try (Stream<Path> s = Files.list(cache)) {
            jar = s.findFirst().orElseThrow();
        }
        Files.delete(jar);
        Path elsewhere = dir.resolve("elsewhere.jar");
        Symlinks.create(jar, elsewhere);

        BuildLogicKtsHost.evaluate(script, project, out);

        assertThat(elsewhere).doesNotExist();
        assertThat(Files.isRegularFile(jar, LinkOption.NOFOLLOW_LINKS)).isTrue();
        assertEquals(1, jarCount(cache), "nothing but the jar is left");
    }

    /**
     * {@code @file:Import} is how a large script splits across files without paying to compile
     * several: the imports become one compilation unit and one cached jar. It is also the reason
     * jk's Kotlin floor is 2.4.10 — 2.4.0's K2 frontend cannot compile it at all.
     */
    @Test
    void file_import_pulls_in_a_sibling_script(@TempDir Path dir) throws Exception {
        Files.writeString(dir.resolve("helper.kts"), "fun greet(who: String) = \"hello, \" + who\n");
        Path script = dir.resolve("uses-import.kts");
        Files.writeString(script, """
                @file:Import("helper.kts")
                Files.writeString(outDir.resolve("greeting.txt"), greet(projectDir.fileName.toString()))
                """);
        Path project = Files.createDirectories(dir.resolve("world"));
        Path out = Files.createDirectories(dir.resolve("o"));

        BuildLogicKtsHost.evaluate(script, project, out);
        assertEquals(
                "hello, world", Files.readString(out.resolve("greeting.txt")).trim());
    }

    /** A compile error names the script and reaches the caller, rather than a bare non-zero exit. */
    @Test
    void a_compile_error_is_reported_against_the_script(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("broken.kts");
        Files.writeString(script, "this is not kotlin\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));

        IllegalStateException ex =
                assertThrows(IllegalStateException.class, () -> BuildLogicKtsHost.evaluate(script, project, out));
        assertThat(ex.getMessage()).contains("broken.kts");
    }

    /**
     * The cost of sharing a JVM: a script calling {@code System.exit} takes the host with it, where
     * a forked-per-script host would have lost only that script. What must not happen is the engine
     * dying too, or every later script inheriting the corpse — so the failure is reported against
     * the script that caused it and the next script gets a fresh session.
     */
    @Test
    void a_script_that_exits_kills_only_its_own_run(@TempDir Path dir) throws Exception {
        Path suicide = dir.resolve("suicide.kts");
        Files.writeString(suicide, "kotlin.system.exitProcess(0)\n");
        Path survivor = dir.resolve("survivor.kts");
        Files.writeString(survivor, "Files.writeString(outDir.resolve(\"alive.txt\"), \"yes\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));

        assertThrows(IllegalStateException.class, () -> BuildLogicKtsHost.evaluate(suicide, project, out));

        // The engine is still here, and the next script gets a working session.
        BuildLogicKtsHost.evaluate(survivor, project, out);
        assertEquals("yes", Files.readString(out.resolve("alive.txt")).trim());
    }

    /** With no script for the linger the host is shut down; the next script starts a fresh one. */
    @Test
    void an_idle_host_is_shut_down_and_a_later_script_starts_a_fresh_one(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("idle.kts");
        Files.writeString(script, "Files.writeString(outDir.resolve(\"a.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));

        KtsSession.shutdown(); // the shortened timeout applies to a host started after it
        WarmLinger.forTests(300);
        try {
            BuildLogicKtsHost.evaluate(script, project, out);
            long first = KtsSession.hostPid();
            long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30);
            while (KtsSession.hostAlive() && System.nanoTime() < deadline) Thread.sleep(50);
            assertThat(KtsSession.hostAlive())
                    .as("the reaper ends an idle host")
                    .isFalse();

            BuildLogicKtsHost.evaluate(script, project, out);
            assertThat(KtsSession.hostPid()).isNotEqualTo(first);
        } finally {
            WarmLinger.forTests(-1);
        }
    }

    /**
     * A build cancelled mid-script cancels the script, not just the build waiting on it. The host
     * interrupts the script, answers, and stays: the next build's script runs on the same host at
     * once instead of waiting out a sleep nobody asked for.
     */
    @Test
    void a_cancelled_build_cancels_its_running_script_and_the_next_script_reuses_the_host(@TempDir Path dir)
            throws Exception {
        // A loaded host may answer the cancel slowly; this test is about the answer, not its speed.
        KtsSession.cancelGraceForTests(Duration.ofSeconds(30));
        Path slow = dir.resolve("slow.kts");
        Files.writeString(slow, """
                Files.writeString(outDir.resolve("started"), "1")
                Thread.sleep(60_000)
                Files.writeString(outDir.resolve("done"), "1")
                """);
        Path quick = dir.resolve("quick.kts");
        Files.writeString(quick, "Files.writeString(outDir.resolve(\"quick.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path outA = Files.createDirectories(dir.resolve("a"));
        Path outB = Files.createDirectories(dir.resolve("b"));
        // Compiled ahead, so the run after the cancel measures the host's readiness, not kotlinc.
        BuildLogicKtsHost.evaluate(quick, project, outB);
        long pid = KtsSession.hostPid();

        AtomicBoolean cancelled = new AtomicBoolean();
        AtomicReference<Throwable> outcome = new AtomicReference<>();
        Thread build = new Thread(() -> {
            try {
                KtsSession.run(slow, project, outA, WorkerEnv.strict().environment(), cancelled::get, waits -> {});
            } catch (Throwable t) {
                outcome.set(t);
            }
        });
        build.start();
        awaitFile(outA.resolve("started"));

        cancelled.set(true);
        build.join(TimeUnit.SECONDS.toMillis(30));
        Files.deleteIfExists(outB.resolve("quick.txt"));
        BuildLogicKtsHost.evaluate(quick, project, outB);

        assertThat(outcome.get())
                .as("the run reports as cancelled, not as a script failure")
                .isInstanceOf(KtsSession.Cancelled.class)
                .hasMessageContaining("slow.kts")
                .hasMessageContaining("cancelled");
        assertThat(outA.resolve("done"))
                .as("the script stopped where the interrupt found it")
                .doesNotExist();
        assertThat(outB.resolve("quick.txt")).exists();
        assertThat(KtsSession.hostPid())
                .as("a script that honours the interrupt leaves the host standing")
                .isEqualTo(pid);
    }

    /**
     * A sibling step's failure cancels the plan, and the plan's cancel — a different signal from
     * the session's Ctrl-C — reaches the script in flight through the step's own probe. Left
     * running, the script would hold the shared host, and its lock, for the next build.
     */
    @Test
    void a_sibling_steps_failure_cancels_the_running_script_through_the_plans_cancel(@TempDir Path dir)
            throws Exception {
        KtsSession.cancelGraceForTests(Duration.ofSeconds(30));
        Path slow = dir.resolve("slow.kts");
        Files.writeString(slow, """
                Files.writeString(outDir.resolve("started"), "1")
                Thread.sleep(60_000)
                Files.writeString(outDir.resolve("done"), "1")
                """);
        Path quick = dir.resolve("quick.kts");
        Files.writeString(quick, "Files.writeString(outDir.resolve(\"quick.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path outA = Files.createDirectories(dir.resolve("a"));
        Path outB = Files.createDirectories(dir.resolve("b"));
        // Compiled ahead, so the run after the cancel measures the host's readiness, not kotlinc.
        BuildLogicKtsHost.evaluate(quick, project, outB);
        long pid = KtsSession.hostPid();

        AtomicReference<Throwable> outcome = new AtomicReference<>();
        BuildPlan plan = BuildPlan.builder("sibling-failure")
                .addTask(Task.builder("script")
                        .kind(TaskKind.IO)
                        .execute(ctx -> {
                            try {
                                BuildLogicKtsHost.evaluate(
                                        slow,
                                        project,
                                        outA,
                                        WorkerEnv.strict().environment(),
                                        ctx::cancelled,
                                        waits -> {});
                            } catch (Throwable t) {
                                outcome.set(t);
                                throw t;
                            }
                        })
                        .build())
                .addTask(Task.builder("boom")
                        .kind(TaskKind.IO)
                        .execute(ctx -> {
                            awaitFile(outA.resolve("started"));
                            throw new IllegalStateException("a sibling step failed");
                        })
                        .build())
                .build();

        BuildPlanResult result = plan.run();
        Files.deleteIfExists(outB.resolve("quick.txt"));
        BuildLogicKtsHost.evaluate(quick, project, outB);

        assertThat(result.success()).isFalse();
        assertThat(result.cancelled())
                .as("the sibling's failure cancelled the plan")
                .isTrue();
        assertThat(outcome.get())
                .as("the plan's cancel reached the script, which reports as cancelled")
                .isInstanceOf(KtsSession.Cancelled.class)
                .hasMessageContaining("slow.kts")
                .hasMessageContaining("cancelled");
        assertThat(outA.resolve("done"))
                .as("the script stopped where the interrupt found it")
                .doesNotExist();
        assertThat(outB.resolve("quick.txt")).exists();
        assertThat(KtsSession.hostPid())
                .as("a script that honours the interrupt leaves the host standing")
                .isEqualTo(pid);
    }

    /**
     * A script that swallows the interrupt would hold the host, and its lock, for every later build.
     * The engine gives it the cancel grace and then kills the host; the next script starts a fresh
     * one rather than waiting on a script nobody can stop.
     */
    @Test
    void a_script_that_ignores_the_interrupt_is_killed_with_its_host_and_the_next_script_starts_fresh(@TempDir Path dir)
            throws Exception {
        Path stubborn = dir.resolve("stubborn.kts");
        Files.writeString(stubborn, """
                Files.writeString(outDir.resolve("started"), "1")
                while (true) {
                    try {
                        Thread.sleep(100)
                    } catch (e: InterruptedException) {
                        // ignored: the loop is the point
                    }
                }
                """);
        Path quick = dir.resolve("quick.kts");
        Files.writeString(quick, "Files.writeString(outDir.resolve(\"quick.txt\"), \"1\")\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path outA = Files.createDirectories(dir.resolve("a"));
        Path outB = Files.createDirectories(dir.resolve("b"));
        // Starts the host whose pid the assertion below compares against; the seams take the
        // session lock, which the run in flight holds, so the pid is read before it starts.
        BuildLogicKtsHost.evaluate(quick, project, outB);
        long pid = KtsSession.hostPid();

        KtsSession.cancelGraceForTests(Duration.ofMillis(300));
        AtomicBoolean cancelled = new AtomicBoolean();
        AtomicReference<Throwable> outcome = new AtomicReference<>();
        Thread build = new Thread(() -> {
            try {
                KtsSession.run(stubborn, project, outA, WorkerEnv.strict().environment(), cancelled::get, waits -> {});
            } catch (Throwable t) {
                outcome.set(t);
            }
        });
        build.start();
        awaitFile(outA.resolve("started"));

        long cancelledAt = System.nanoTime();
        cancelled.set(true);
        build.join(TimeUnit.SECONDS.toMillis(30));
        Duration untilCancelled = Duration.ofNanos(System.nanoTime() - cancelledAt);

        assertThat(outcome.get()).isInstanceOf(KtsSession.Cancelled.class);
        assertThat(untilCancelled)
                .as("the build is released once the grace runs out")
                .isLessThan(KtsSession.CANCEL_GRACE.plusSeconds(10));
        assertThat(KtsSession.hostAlive())
                .as("the host that would not stop its script is gone")
                .isFalse();

        Files.deleteIfExists(outB.resolve("quick.txt"));
        BuildLogicKtsHost.evaluate(quick, project, outB);
        assertThat(outB.resolve("quick.txt")).exists();
        assertThat(KtsSession.hostPid()).as("the next script got a fresh host").isNotEqualTo(pid);
    }

    private static void awaitFile(Path file) throws Exception {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(60);
        while (!Files.exists(file) && System.nanoTime() < deadline) Thread.sleep(20);
        assertThat(file).as("the script is running").exists();
    }

    private static long jarCount(Path cache) throws Exception {
        try (var s = Files.list(cache)) {
            return s.filter(p -> p.getFileName().toString().endsWith(".jar")).count();
        }
    }

    /**
     * One script runs at a time, so a build whose script waits for another build's must still end
     * when it is cancelled, and say meanwhile what it waits for. The script that runs goes on.
     */
    @Test
    void a_build_cancelled_while_its_script_waits_returns_and_the_running_script_goes_on(@TempDir Path dir)
            throws Exception {
        KtsSession.cancelGraceForTests(Duration.ofSeconds(30));
        Path slow = dir.resolve("slow.kts");
        Files.writeString(slow, """
                Files.writeString(outDir.resolve("started"), "1")
                while (!Files.exists(outDir.resolve("go"))) Thread.sleep(20)
                Files.writeString(outDir.resolve("done"), "1")
                """);
        Path quick = Files.writeString(dir.resolve("quick.kts"), "println(1)\n");
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("a"));
        Map<String, String> env = WorkerEnv.strict().environment();
        try (ExecutorService builds = Executors.newFixedThreadPool(2)) {
            // The slow script ends with the test, whatever the test finds.
            AtomicBoolean over = new AtomicBoolean();
            Future<String> first = builds.submit(() -> KtsSession.run(slow, project, out, env, over::get, w -> {}));
            try {
                awaitFile(out.resolve("started"));

                List<String> said = new CopyOnWriteArrayList<>();
                // Cancelled once it has said what it waits for.
                Future<String> second =
                        builds.submit(() -> KtsSession.run(quick, project, out, env, () -> !said.isEmpty(), said::add));
                assertThatThrownBy(() -> second.get(60, TimeUnit.SECONDS))
                        .hasCauseInstanceOf(KtsSession.Cancelled.class);
                assertThat(said).singleElement().asString().contains("quick.kts", "waits for", "slow.kts");
                assertThat(KtsSession.shedIdle(Duration.ZERO))
                        .as("a host with a script in flight is not idle, and is not waited for")
                        .isZero();
                assertThat(first.isDone()).isFalse();

                Files.createFile(out.resolve("go"));
                first.get(60, TimeUnit.SECONDS);
            } finally {
                over.set(true);
            }
        }
        assertThat(out.resolve("done")).exists();
    }

    /** What a script reads from its environment is its own build's, though the host outlives builds. */
    @Test
    void a_script_sees_its_own_builds_environment(@TempDir Path dir) throws Exception {
        Path script = Files.writeString(
                dir.resolve("env.kts"),
                "Files.writeString(outDir.resolve(\"env.txt\"), System.getenv(\"RELEASE\") ?: \"unset\")\n");
        Path out = Files.createDirectories(dir.resolve("out"));
        for (String release : List.of("one", "two")) {
            Map<String, String> env =
                    WorkerEnv.strict().with(Map.of("RELEASE", release)).environment();
            KtsSession.run(script, dir, out, env, () -> false, waits -> {});
            assertThat(out.resolve("env.txt")).hasContent(release);
        }
        long pid = KtsSession.hostPid();
        Map<String, String> tab =
                WorkerEnv.strict().with(Map.of("RELEASE", "two", "SHLVL", "7")).environment();
        KtsSession.run(script, dir, out, tab, () -> false, waits -> {});
        assertThat(KtsSession.hostPid())
                .as("another terminal of the same shell keeps the host")
                .isEqualTo(pid);
        KtsSession.shutdown();
    }

    /** A JVM that dies says why on stderr, which the failure quotes. */
    @Test
    void a_host_that_dies_is_quoted_from_stderr(@TempDir Path dir) throws Exception {
        Path script = Files.writeString(dir.resolve("dies.kts"), """
                java.io.FileOutputStream(java.io.FileDescriptor.err).write("no more metaspace for you\\n".toByteArray())
                Runtime.getRuntime().halt(3)
                """);
        assertThatThrownBy(() -> BuildLogicKtsHost.evaluate(script, dir, Files.createDirectories(dir.resolve("out"))))
                .hasMessageContaining("dies.kts")
                .hasMessageContaining("no more metaspace for you");
    }

    /** A cancelled script's own programs end with it, though the host stays for the next script. */
    @Test
    @DisabledOnOs(OS.WINDOWS)
    void a_cancelled_scripts_programs_end_too(@TempDir Path dir) throws Exception {
        KtsSession.cancelGraceForTests(Duration.ofSeconds(30));
        Path script = Files.writeString(dir.resolve("forks.kts"), """
                val child = ProcessBuilder("sleep", "600").start()
                Files.writeString(outDir.resolve("pid.tmp"), child.pid().toString())
                Files.move(outDir.resolve("pid.tmp"), outDir.resolve("pid"))
                child.waitFor()
                """);
        Path out = Files.createDirectories(dir.resolve("out"));
        Path pid = out.resolve("pid");
        Map<String, String> env = WorkerEnv.strict().environment();
        assertThatThrownBy(() -> KtsSession.run(script, dir, out, env, () -> Files.exists(pid), waits -> {}))
                .isInstanceOf(KtsSession.Cancelled.class);
        assertEnds(Long.parseLong(Files.readString(pid)));
    }

    private static void assertEnds(long pid) throws Exception {
        Optional<ProcessHandle> child = ProcessHandle.of(pid);
        if (child.isPresent()) child.get().onExit().get(60, TimeUnit.SECONDS);
    }
}
