// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.compat.ImportProgress;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.mvn.PomImporter;
import cc.jumpkick.testing.FakePrograms;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.TimeUnit;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.condition.DisabledOnOs;
import org.junit.jupiter.api.condition.OS;
import org.junit.jupiter.api.io.TempDir;

/**
 * The model query runs the Gradle launcher it is handed in a fork with the init script, returns the
 * JSON the fork writes, and stops a fork whose output stands still for the stall window.
 */
@DisabledOnOs(OS.WINDOWS)
class GradleModelQueryTest {

    @Test
    void the_model_the_fork_writes_is_returned_and_the_scratch_directory_removed(@TempDir Path tmp) throws Exception {
        Path launcher = script(tmp, """
                #!/bin/sh
                for a in "$@"; do
                  case "$a" in -Pjk.import.out=*) out="${a#-Pjk.import.out=}";; esac
                done
                echo "> Configure project :"
                printf '{"gradle":"9.5.1","rootName":"fixture","settingsRepositories":[],"projects":[]}' > "$out"
                """);
        List<String> progress = new ArrayList<>();
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) ->
                        new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle 9.5.1 on JDK 25"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                60_000L);

        String json = query.read(tmp, List.of("java"), milestones(progress));

        assertThat(json).contains("\"rootName\":\"fixture\"");
        assertThat(progress)
                .anySatisfy(
                        p -> assertThat(p).contains("Gradle 9.5.1 on JDK 25").contains("evaluating"));
        try (Stream<Path> left = Files.list(tmp.resolve("tmp"))) {
            assertThat(left).as("the scratch directory is removed").isEmpty();
        }
    }

    @Test
    void the_init_script_the_task_and_the_probed_plugins_ride_the_command(@TempDir Path tmp) throws Exception {
        Path args = tmp.resolve("args.txt");
        Path launcher = script(tmp, """
                #!/bin/sh
                for a in "$@"; do
                  echo "$a" >> "%s"
                  case "$a" in -Pjk.import.out=*) out="${a#-Pjk.import.out=}";; esac
                done
                printf '{"projects":[]}' > "$out"
                """.formatted(args));
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) -> new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                60_000L);

        query.read(tmp, List.of("java", "org.springframework.boot"), ImportProgress.NONE);

        List<String> seen = Files.readAllLines(args);
        assertThat(seen).contains("--init-script", "--no-daemon", "--console=plain", ":jkImportModel");
        assertThat(seen).contains("-Pjk.import.plugins=java,org.springframework.boot");
        // Isolated Projects, which a build may turn on, refuses to go on without the configuration cache.
        assertThat(seen)
                .contains("-Dorg.gradle.configuration-cache=false", "-Dorg.gradle.unsafe.isolated-projects=false");
        // No Kotlin daemon left behind by a build whose logic compiles while it configures.
        assertThat(seen)
                .contains(
                        "-Pkotlin.compiler.execution.strategy=in-process",
                        "-Dkotlin.compiler.execution.strategy=in-process");
        assertThat(seen).anySatisfy(a -> assertThat(a).startsWith("-Pjk.import.out="));
        int init = seen.indexOf("--init-script");
        assertThat(seen.get(init + 1)).endsWith("jk-import-model.init.gradle");
    }

    @Test
    void a_failing_fork_is_refused_with_what_went_wrong(@TempDir Path tmp) throws Exception {
        Path launcher = script(tmp, """
                #!/bin/sh
                echo "> Configure project :"
                echo ""
                echo "FAILURE: Build failed with an exception."
                echo ""
                echo "* Where:"
                echo "Build file 'build.gradle' line: 7"
                echo ""
                echo "* What went wrong:"
                echo "Plugin [id: 'com.acme.house'] was not found in any of the following sources:"
                echo ""
                echo "* Try:"
                echo "> Run with --stacktrace option to get the stack trace."
                exit 1
                """);
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) ->
                        new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle 9.5.1 on JDK 25"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                60_000L);

        assertThatThrownBy(() -> query.read(tmp, List.of("java"), ImportProgress.NONE))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("Gradle exited 1")
                .hasMessageContaining("Plugin [id: 'com.acme.house'] was not found")
                .hasMessageNotContaining("--stacktrace");
    }

    /** The launcher is a script (gradle.bat on Windows): the JVM it started ends with it. */
    @Test
    void what_a_stopped_launcher_started_ends_with_it(@TempDir Path tmp) throws Exception {
        Path child = tmp.resolve("child.pid");
        Path launcher = script(tmp, """
                #!/bin/sh
                sleep 60 &
                echo $! > "%s"
                echo "started"
                wait
                """.formatted(child));
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) -> new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                1_500L);

        assertThatThrownBy(() -> query.read(tmp, List.of("java"), ImportProgress.NONE))
                .hasMessageStartingWith(PomImporter.BUDGET_EXCEEDED);
        long pid = Long.parseLong(Files.readString(child).strip());
        var orphan = ProcessHandle.of(pid);
        if (orphan.isPresent()) orphan.get().onExit().get(10, TimeUnit.SECONDS);
        assertThat(ProcessHandle.of(pid).filter(ProcessHandle::isAlive)).isEmpty();
    }

    @Test
    void a_fork_whose_output_stands_still_is_stopped_within_the_budget(@TempDir Path tmp) throws Exception {
        Path launcher = script(tmp, """
                #!/bin/sh
                echo "Download https://plugins.gradle.org/m2/com/acme/house/1.0/house-1.0.pom"
                sleep 60
                """);
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) ->
                        new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle 9.5.1 on JDK 25"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                400L);

        long started = System.nanoTime();
        assertThatThrownBy(() -> query.read(tmp, List.of("java"), ImportProgress.NONE))
                .isInstanceOf(IOException.class)
                .hasMessageStartingWith(PomImporter.BUDGET_EXCEEDED)
                .hasMessageContaining("no Gradle output for")
                .hasMessageContaining("Gradle 9.5.1 on JDK 25")
                .hasMessageContaining("house-1.0.pom");
        assertThat((System.nanoTime() - started) / 1_000_000_000L).isLessThan(20);
    }

    @Test
    void a_fork_that_writes_no_model_is_refused(@TempDir Path tmp) throws Exception {
        Path launcher = script(tmp, """
                #!/bin/sh
                echo "BUILD SUCCESSFUL in 1s"
                """);
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) -> new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                60_000L);

        assertThatThrownBy(() -> query.read(tmp, List.of("java"), ImportProgress.NONE))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("without writing the project model");
    }

    private static Path script(Path dir, String body) throws IOException {
        return FakePrograms.warmed(dir.resolve("gradle"), body);
    }

    @Test
    void the_init_scripts_project_lines_are_the_stages_units_and_detail(@TempDir Path tmp) throws Exception {
        Path launcher = script(tmp, """
                #!/bin/sh
                for a in "$@"; do
                  case "$a" in -Pjk.import.out=*) out="${a#-Pjk.import.out=}";; esac
                done
                echo "jk-import: projects 2"
                echo "jk-import: evaluated :"
                echo "jk-import: evaluated :core"
                echo "jk-import: described :core"
                echo "jk-import: described :"
                printf '{"gradle":"9.8.0","rootName":"fixture","settingsRepositories":[],"projects":[]}' > "$out"
                """);
        GradleModelQuery query = new GradleModelQuery(
                (root, notes) ->
                        new GradleModelQuery.Launch(List.of(launcher.toString()), null, "Gradle 9.8.0 on JDK 25"),
                tmp.resolve("tmp"),
                Clock.SYSTEM,
                60_000L);
        int[] units = new int[2];
        List<String> details = new ArrayList<>();

        query.read(tmp, List.of("java"), new ImportProgress() {
            @Override
            public void grow(int n) {
                units[0] += n;
            }

            @Override
            public void advance(int n) {
                units[1] += n;
            }

            @Override
            public void detail(String text) {
                details.add(text);
            }
        });

        assertThat(units).as("two units per project, all done").containsExactly(4, 4);
        assertThat(details).contains("configured :core (2/2)", "resolved :core (1/2)", "resolved : (2/2)");
    }

    /** Progress that keeps the milestone lines. */
    static ImportProgress milestones(List<String> lines) {
        return new ImportProgress() {
            @Override
            public void milestone(String line) {
                lines.add(line);
            }
        };
    }
}
