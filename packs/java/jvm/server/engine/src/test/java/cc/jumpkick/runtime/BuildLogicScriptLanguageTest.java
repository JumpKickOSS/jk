// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.runtime.base.BuildLogicGroovyHost;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicReference;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A Groovy build-logic script runs in a child JVM: its exit is the step's, and a cancel ends it.
 */
@Tag("integration")
class BuildLogicScriptLanguageTest {

    /**
     * The Groovy host forks a JVM per script; a step cancelled mid-script — a sibling's failure or
     * Ctrl-C — kills that child and reports the run as cancelled, not as a script failure, instead
     * of waiting for a script nobody wants to finish.
     */
    @Test
    void a_cancelled_step_kills_its_running_groovy_script(@TempDir Path dir) throws Exception {
        Path script = dir.resolve("slow.groovy");
        Files.writeString(script, """
                outDir.resolve('started').toFile().text = '1'
                Thread.sleep(60000)
                outDir.resolve('done').toFile().text = '1'
                """);
        Path project = Files.createDirectories(dir.resolve("p"));
        Path out = Files.createDirectories(dir.resolve("o"));

        AtomicBoolean cancelled = new AtomicBoolean();
        AtomicReference<Throwable> outcome = new AtomicReference<>();
        Thread build = new Thread(() -> {
            try {
                BuildLogicGroovyHost.evaluate(
                        script,
                        project,
                        out,
                        WorkerEnv.strict().environment(),
                        cancelled::get,
                        () -> RepoGroupBuilder.buildDefault(JkStores.storeCas()));
            } catch (Throwable t) {
                outcome.set(t);
            }
        });
        build.start();
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(120);
        while (!Files.exists(out.resolve("started")) && System.nanoTime() < deadline) Thread.sleep(20);
        assertThat(out.resolve("started")).as("the script is running").exists();

        long cancelledAt = System.nanoTime();
        cancelled.set(true);
        build.join(TimeUnit.SECONDS.toMillis(30));
        Duration untilCancelled = Duration.ofNanos(System.nanoTime() - cancelledAt);

        assertThat(outcome.get())
                .as("the run reports as cancelled, not as a script failure")
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("slow.groovy")
                .hasMessageContaining("cancelled with its build");
        assertThat(untilCancelled).isLessThan(Duration.ofSeconds(10));
        assertThat(out.resolve("done")).doesNotExist();
    }

    /** The script runs in a JVM of its own, so its {@code System.exit} ends that one alone. */
    @Test
    void a_script_that_exits_zero_has_run_and_this_jvm_goes_on(@TempDir Path dir) throws Exception {
        Path out = Files.createDirectories(dir.resolve("o"));

        evaluate(dir, """
                outDir.resolve('survived.txt').toFile().text = 'ok'
                System.exit(0)
                """, out);

        assertThat(out.resolve("survived.txt")).hasContent("ok");
    }

    @Test
    void a_script_that_exits_non_zero_fails_the_step_with_what_it_printed(@TempDir Path dir) throws Exception {
        Path out = Files.createDirectories(dir.resolve("o"));

        assertThatThrownBy(() -> evaluate(dir, "System.exit(1)\n", out)).isInstanceOf(IllegalStateException.class);
        assertThatThrownBy(() -> evaluate(dir, "println 'the schema is missing'\nSystem.exit(1)\n", out))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("the schema is missing");
    }

    private static void evaluate(Path dir, String body, Path out) throws Exception {
        Path script = Files.writeString(dir.resolve("after-resources.groovy"), body);
        BuildLogicGroovyHost.evaluate(
                script,
                dir,
                out,
                WorkerEnv.strict().environment(),
                () -> false,
                () -> RepoGroupBuilder.buildDefault(JkStores.storeCas()));
    }
}
