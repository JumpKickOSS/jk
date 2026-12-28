// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Processes;
import cc.jumpkick.jdk.JdkFingerprint;
import java.io.InputStream;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What the JDK settles once per JVM (its logger finder, {@code java.util.logging}'s configuration,
 * the default time zone, the common pool) is still open when the project's first test class loads: {@link
 * FirstUseFixture} runs in a test JVM whose zone was asked for before the runner began, as under the
 * flight recorder that lists what a suite reads.
 */
class FirstUseTest {

    @Test
    void the_runner_settles_nothing_the_projects_tests_may_set(@TempDir Path dir) throws Exception {
        Path services = Files.createDirectories(dir.resolve("cp/META-INF/services"));
        Files.writeString(
                services.resolve("java.lang.System$LoggerFinder"), FirstUseFixture.Finder.class.getName() + "\n");
        Path logging = Files.writeString(
                dir.resolve("logging.properties"), "handlers=" + FirstUseFixture.OwnHandler.class.getName() + "\n");
        Path results = dir.resolve("results.jsonl");
        for (Class<?> type :
                List.of(FirstUseFixture.class, FirstUseFixture.Finder.class, FirstUseFixture.OwnHandler.class)) {
            String file = type.getName().replace('.', '/') + ".class";
            Path copy = dir.resolve("cp").resolve(file);
            Files.createDirectories(copy.getParent());
            try (InputStream in = type.getResourceAsStream("/" + file)) {
                Files.write(copy, Objects.requireNonNull(in).readAllBytes());
            }
        }

        Processes.Captured run = Processes.capture(
                List.of(
                        JdkFingerprint.java(Path.of(System.getProperty("java.home")))
                                .toString(),
                        "-D" + FirstUseFixture.OWN_JVM + "=true",
                        "-Djava.util.logging.config.file=" + logging,
                        "-cp",
                        dir.resolve("cp") + Classpaths.SEPARATOR + System.getProperty("java.class.path"),
                        FirstUseFixture.Started.class.getName(),
                        "--scan-classpath=" + dir.resolve("cp"),
                        "--results=" + results,
                        "--filter=^" + FirstUseFixture.class.getName().replace(".", "\\.") + "$"),
                Duration.ofMinutes(2));

        String events = Files.exists(results) ? Files.readString(results) : "";
        assertThat(run.exit()).as("%s%n%s", run, events).isZero();
        for (String test : List.of(
                "the_logger_finder_is_not_made_before_the_project_asks",
                "the_projects_logging_configuration_stands",
                "the_time_zone_set_as_the_class_loads_is_the_default",
                "the_common_pool_takes_the_width_set_as_the_class_loads")) {
            assertThat(events).contains(test);
        }
    }
}
