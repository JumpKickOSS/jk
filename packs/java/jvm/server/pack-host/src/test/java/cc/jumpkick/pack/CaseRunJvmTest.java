// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.ToolJars;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.plugin.process.CommandChannel;
import cc.jumpkick.runtime.base.TestEnv;
import cc.jumpkick.testrunner.JsonEventWriter;
import cc.jumpkick.util.TestHomes;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFilePermissions;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** A split suite whose JVMs end badly, over a stand-in for the test JVM ({@link StandInTestJvm}). */
@DisabledOnOs(value = OS.WINDOWS, disabledReason = "the stand-in JDK's java is a shell script")
@Timeout(120)
class CaseRunJvmTest {

    @TempDir
    Path dir;

    private final ByteArrayOutputStream wire = new ByteArrayOutputStream();
    private final Rpc.Call call = new Rpc.Call(1, true);

    /** A JVM that ends before it asks for a class would end so again: it is not started for ever. */
    @Test
    void jvms_that_die_at_startup_are_not_started_again_and_again() throws Exception {
        PackWorkerMain.Outcome o = run("dies-at-start", Map.of());
        assertThat(o.status()).isEqualTo("failed");
        assertThat(starts("run")).hasSize(1);
        assertThat(said()).contains("2 test classes were never run", "Address already in use");
    }

    @Test
    void a_listing_that_hangs_is_stopped_and_said() throws Exception {
        PackWorkerMain.Outcome o = run("hang-listing", Map.of("idleTimeoutMs", 1_000));
        assertThat(o.status()).isEqualTo("failed");
        assertThat(said())
                .contains("java:test-hung", "listing the suite's test classes", "printed nothing for 1 s", "killed");
        assertThat(starts("run")).as("the suite is not started to hang again").isEmpty();
        assertEnded(starts("list"));
    }

    /** A class's initializer that exits 0 cuts the list short: the suite runs whole, in one JVM. */
    @Test
    void a_listing_that_ends_before_its_runner_returned_is_not_taken() throws Exception {
        PackWorkerMain.Outcome o = run("listing-exits", Map.of("classesPerJvm", 1));
        assertThat(starts("list")).hasSize(1);
        assertThat(starts("run")).as("one JVM scans the suite itself").hasSize(1);
        assertThat(o.status()).as("the stand-in runs no class of a scan").isEqualTo("failed");
    }

    @Test
    void a_cancel_ends_the_listing() throws Exception {
        try (ExecutorService job = Executors.newSingleThreadExecutor()) {
            Future<PackWorkerMain.Outcome> suite = job.submit(() -> run("hang-listing", Map.of()));
            while (starts("list").isEmpty() && !suite.isDone()) Thread.sleep(20);
            // The poll alone: the interrupt that comes with a cancel does not end a read of a pipe.
            call.cancelled = true;
            suite.get(60, TimeUnit.SECONDS);
        }
        assertThat(starts("run")).isEmpty();
        assertEnded(starts("list"));
    }

    /** A test that catches the error and blocks: the hang is what ended it, the memory is why. */
    @Test
    void a_hung_jvm_that_had_run_out_of_metaspace_says_both() throws Exception {
        PackWorkerMain.Outcome o = run("metaspace-hang", Map.of("idleTimeoutMs", 1_000));
        assertThat(o.status()).isEqualTo("failed");
        assertThat(said()).contains("printed nothing for 1 s", "it had run out of Metaspace");
    }

    /** A JVM that dies of memory with its classes run holds none: it is still named, and why. */
    @ParameterizedTest
    @CsvSource({
        "metaspace-at-end, ran out of Metaspace",
        "heap-at-end, 'ran out of heap, with no class of its own to run again'"
    })
    void a_jvm_that_dies_of_memory_holding_no_class_is_named(String mode, String why) throws Exception {
        PackWorkerMain.Outcome o = run(mode, Map.of("classesPerJvm", 2));
        assertThat(o.status()).isEqualTo("failed");
        assertThat(said()).contains("test JVM 1, its classes run, " + why);
    }

    /** An argument java would read garbled is said by name, and no JVM is started on it. */
    @Test
    void a_suite_whose_arguments_java_cannot_read_is_refused() throws Exception {
        String saved = System.getProperty("sun.jnu.encoding");
        System.setProperty("sun.jnu.encoding", "Cp1252");
        try {
            assertThatThrownBy(() -> run("green", Map.of("jvmArgs", List.of("-Ddata=/\u65e5\u672c/x"))))
                    .isInstanceOf(IOException.class)
                    .hasMessageContaining("/\u65e5\u672c/x: java cannot read it in the system encoding windows-1252");
        } finally {
            System.setProperty("sun.jnu.encoding", saved);
        }
        assertThat(starts("list")).isEmpty();
    }

    /** What the dead JVMs never handed out climbs with them: a green run ran every class. */
    @Test
    void classes_not_handed_out_run_on_the_larger_heap() throws Exception {
        PackWorkerMain.Outcome o = run("heap-at-start", Map.of());
        assertThat(o.status()).as(said()).isEqualTo("succeeded");
        assertThat(said()).contains("2 classes were not handed out yet", "running it again at");
        assertThat(Files.readString(dir.resolve("results").resolve(CaseReport.FILE)))
                .contains("a.OneTest", "a.TwoTest");
    }

    /**
     * A test that started and never reported its end is red by name, and is not run again apart:
     * that would find it passing, and call a lost result a flaky test.
     */
    @Test
    void a_start_with_no_end_is_red_and_never_rerun() throws Exception {
        PackWorkerMain.Outcome o = run("loses-an-end", Map.of("jvms", 2));
        assertThat(o.status()).as(said()).isEqualTo("failed");
        assertThat(Files.readAllLines(dir.resolve("starts")).stream().filter(l -> l.startsWith("class ")))
                .as("no class is run again")
                .containsExactlyInAnyOrder("class a.OneTest", "class a.TwoTest");
        assertThat(said())
                .contains("java:test-results-lost", "never reported its end")
                .doesNotContain(SplitRerun.CODE);
        assertThat(Files.readString(dir.resolve("results").resolve(CaseReport.FILE)))
                .contains("\"outcome\":\"aborted\"")
                .doesNotContain("passedOnRerun");
    }

    /** The suite's sandbox is there while its JVMs run, and a green run leaves none. */
    @Test
    void a_green_runs_sandbox_goes_with_it() throws Exception {
        Path home = TestHomes.pathFor(dir);
        PackWorkerMain.Outcome o = run("green", Map.of());
        assertThat(o.status()).as(said()).isEqualTo("succeeded");
        assertThat(home).doesNotExist();
        run("dies-at-start", Map.of());
        assertThat(home).as("a red run's stays, to look at").isDirectory();
        TestHomes.discard(dir);
    }

    private String said() {
        return wire.toString(StandardCharsets.UTF_8);
    }

    private List<Long> starts(String what) throws Exception {
        Path log = dir.resolve("starts");
        if (!Files.exists(log)) return List.of();
        return Files.readAllLines(log).stream()
                .filter(l -> l.startsWith(what + " "))
                .map(l -> Long.parseLong(l.substring(what.length() + 1)))
                .toList();
    }

    private static void assertEnded(List<Long> pids) {
        assertThat(pids).isNotEmpty();
        for (long pid : pids) {
            assertThat(ProcessHandle.of(pid).filter(ProcessHandle::isAlive)).isEmpty();
        }
    }

    /** The stand-in's classes, and those of the channels it speaks through. */
    private static String standInPath() {
        return Stream.of(
                        StandInTestJvm.class,
                        CommandChannel.class,
                        ProcessEnv.class,
                        JsonEventWriter.class,
                        MiniJson.class)
                .map(c -> ToolJars.codeSource(c).toString())
                .distinct()
                .collect(Collectors.joining(File.pathSeparator));
    }

    private PackWorkerMain.Outcome run(String mode, Map<String, Object> also) throws Exception {
        Path jdk = dir.resolve("jdk");
        Path java = jdk.resolve("bin/java");
        if (!Files.exists(java)) {
            Files.createDirectories(jdk.resolve("bin"));
            Files.writeString(jdk.resolve("release"), "JAVA_VERSION=\"25\"\n");
            Files.writeString(
                    java,
                    "#!/bin/sh\nexec '" + Path.of(System.getProperty("java.home"), "bin", "java")
                            + "' -Xshare:auto -Dstand.in='" + dir + "' -cp '"
                            + standInPath() + "' " + StandInTestJvm.class.getName()
                            + " \"$@\"\n");
            Files.setPosixFilePermissions(java, PosixFilePermissions.fromString("rwxr-xr-x"));
        }
        Files.deleteIfExists(dir.resolve("starts"));
        Path classes = Files.createDirectories(dir.resolve("target/test-classes"));
        Path toml = Files.writeString(dir.resolve("jk.toml"), "name = \"m\"\nversion = \"1\"\n[java]\ngroup = \"g\"\n");
        JkBuild b = JkBuildParser.parse(toml);
        Map<String, Object> env = new LinkedHashMap<>(
                TestEnv.forModule(b, dir, BuildLayout.of(dir, b)).extras());
        Files.writeString(dir.resolve("mode"), mode);
        Map<String, Object> spec = new LinkedHashMap<>(Map.of(
                "env",
                env,
                "javaHome",
                jdk.toString(),
                "jvms",
                1,
                "classesPerJvm",
                1,
                "heapBytes",
                64L << 20,
                "readsFile",
                dir.resolve("reads.json").toString()));
        spec.putAll(also);
        Rpc rpc = new Rpc(
                InputStream.nullInputStream(),
                wire,
                new PrintStream(new ByteArrayOutputStream(), true, StandardCharsets.UTF_8));
        PackWorkerMain.Exec x = new PackWorkerMain.Exec(
                rpc,
                "e1",
                J.obj(
                        "cwd",
                        dir.toString(),
                        // Room for the climb: no lease is asked for.
                        "childBytes",
                        64L << 30,
                        "inputs",
                        J.list(J.obj("role", "test-classes", "path", classes.toString())),
                        "outputs",
                        J.list(J.obj(
                                "name",
                                "test-results",
                                "path",
                                dir.resolve("results").toString()))));
        CaseRun suite = new CaseRun(x, spec, call);
        suite.bootMs = 1_000;
        return suite.run();
    }
}
