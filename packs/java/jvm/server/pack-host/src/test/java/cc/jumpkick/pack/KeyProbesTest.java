// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.plugin.build.KeyProbe;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** A step's key probe: planned ahead of the step as an input of it, and forked for real. */
class KeyProbesTest {

    @TempDir
    Path dir;

    private static final String PROBE = """
            class Probe {
                public static void main(String[] a) throws Exception {
                    switch (a[0]) {
                        case "answer" -> { System.out.println("connecting"); System.out.println("abc123"); System.err.println("a log line"); }
                        case "fail" -> { System.err.println("no such schema"); System.exit(3); }
                        case "silent" -> { }
                        case "long" -> System.out.println("x".repeat(1 << 20));
                        case "hang" -> { System.out.println("abc123"); Thread.sleep(600_000); }
                        case "endless" -> { while (true) System.out.println("more"); }
                    }
                }
            }
            """;

    @ParameterizedTest
    @CsvSource({
        "answer,,abc123",
        "fail,failed: exit 3\\nno such schema,",
        "silent,printed no answer,",
        "long,answered with a line over 65536 characters,",
    })
    void theLastLineItPrintsIsItsAnswer(String mode, String problem, String line) throws Exception {
        KeyProbes.Answer answer = KeyProbes.ask(probe(mode), 120_000, () -> false, null);
        if (problem == null) assertThat(answer.problem()).isNull();
        else assertThat(answer.problem()).isEqualTo(problem.replace("\\n", "\n"));
        if (line != null) assertThat(answer.line()).isEqualTo(line);
    }

    /** One that never ends, silent with its output open or printing for ever, is stopped at its deadline. */
    @ParameterizedTest
    @CsvSource({"hang", "endless"})
    @Timeout(60)
    void oneThatNeverEndsIsStoppedAtItsDeadline(String mode) throws Exception {
        KeyProbes.Answer answer = KeyProbes.ask(probe(mode), 3_000, () -> false, null);
        assertThat(answer.problem()).isEqualTo("did not answer within 3 s; it was stopped");
        assertThat(running(dir)).isZero();
    }

    @Test
    @Timeout(60)
    void aCancelStopsIt() throws Exception {
        AtomicBoolean cancelled = new AtomicBoolean();
        Thread.ofPlatform().daemon().start(() -> {
            try {
                Thread.sleep(Duration.ofSeconds(1));
            } catch (InterruptedException e) {
                return;
            }
            cancelled.set(true);
        });
        assertThat(KeyProbes.ask(probe("hang"), 120_000, cancelled::get, null).problem())
                .isEqualTo("was cancelled");
        assertThat(running(dir)).isZero();
    }

    /**
     * Nothing jkd sees says when a database's schema moved, so the probe is never cached, and the
     * step reads what it answers as an input: without that, a schema change was a hit on stale classes.
     */
    @Test
    void theStepReadsTheAnswerOfAnActionThatIsNeverCached() throws Exception {
        List<Object> inputs = J.list();
        var action = requireNonNull(planned(new KeyProbe("p.Main", List.of("codegen"), List.of("--digest")), inputs));
        assertThat(action).containsEntry("cacheable", false).containsEntry("kind", KeyProbes.KIND);
        assertThat(inputs)
                .containsExactly(J.obj("role", KeyProbes.ROLE, "action", action.get("id"), "output", KeyProbes.ROLE));
        var spec = J.map(J.map(J.map(action, "run"), "worker"), "spec");
        assertThat(spec).containsEntry("main", "p.Main").containsEntry("tools", List.of("/store/codegen"));
    }

    @Test
    void aStepWithoutAProbeHasNoSuchAction() throws Exception {
        List<Object> inputs = J.list();
        assertThat(planned(null, inputs)).isNull();
        assertThat(inputs).isEmpty();
    }

    @Test
    void aProbeThatNeedsAToolTheStepLacksIsRefused() {
        assertThatThrownBy(() -> planned(new KeyProbe("p.Main", List.of("driver"), List.of()), J.list()))
                .hasMessageContaining("needs driver");
    }

    private Map<String, Object> planned(@Nullable KeyProbe probe, List<Object> inputs) throws Exception {
        Path member = Files.createDirectories(dir.resolve("db"));
        Files.writeString(member.resolve("jk.toml"), "name = \"db\"\n[java]\nversion = 25\ngroup = \"g\"\n");
        Members members = new Members(() -> "s");
        members.read(J.obj("member", "db", "dir", member.toString(), "version", "1.0"));
        return KeyProbes.plan(
                requireNonNull(members.get("db")),
                "jooq",
                new PluginConfig("jooq", Map.of()),
                new PluginCode(List.of(member), "sha256:c0de", null),
                PluginsTest.probed(probe),
                Map.of("codegen", "/store/codegen"),
                inputs,
                "toolchain:jdk:25",
                System.getProperty("java.home"),
                "sha256:pack");
    }

    private ProcessBuilder probe(String mode) throws Exception {
        Path source = Files.writeString(dir.resolve("Probe.java"), PROBE);
        return new ProcessBuilder(
                Path.of(System.getProperty("java.home"), "bin", "java").toString(), source.toString(), mode);
    }

    /** The processes still running the probe of {@code dir}; a killed one may take a moment to go. */
    private static long running(Path dir) throws InterruptedException {
        long left = 0;
        for (int i = 0; i < 50; i++) {
            left = ProcessHandle.current()
                    .descendants()
                    .filter(p -> p.info().commandLine().orElse("").contains(dir.toString()))
                    .count();
            if (left == 0) return 0;
            Thread.sleep(100);
        }
        return left;
    }
}
