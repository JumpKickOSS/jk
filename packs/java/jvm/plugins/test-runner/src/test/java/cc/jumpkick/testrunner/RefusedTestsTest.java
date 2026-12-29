// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.platform.engine.DiscoveryIssue;
import org.junit.platform.engine.DiscoveryIssue.Severity;
import org.junit.platform.engine.UniqueId;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;

/**
 * A test Jupiter refuses to run for how it is declared is a warning, once, in one JVM as in a split
 * suite's list. The class is compiled here: one of this module's own would be refused in its suite.
 */
class RefusedTestsTest {

    private static final String SOURCE = """
            import org.junit.jupiter.api.Nested;
            import org.junit.jupiter.api.Test;

            class RefusedTest {
                @Test void runs() {}
                @Test int returnsAValue() { return 1; }
                @Test private void hidden() {}
                @Nested class Inner { @Test String nested() { return ""; } }
                static class Fixture { @Test int launchedByATest() { return 1; } }
            }
            """;

    @Test
    void eachRefusedTestIsAWarning(@TempDir Path tmp) throws Exception {
        Path root = compiled(tmp);

        List<String> ran = new ArrayList<>();
        List<String> listed = new ArrayList<>();
        ClassLoader before = Thread.currentThread().getContextClassLoader();
        try (URLClassLoader loader = new URLClassLoader(new URL[] {root.toUri().toURL()}, before)) {
            Thread.currentThread().setContextClassLoader(loader);
            LauncherPath.runOneShot(root, null, List.of(), TagFilters.NONE, 0, warningsTo(ran), false);
            LauncherPath.runListOnly(root, null, List.of(), TagFilters.NONE, 0, warningsTo(listed));
        } finally {
            Thread.currentThread().setContextClassLoader(before);
        }

        assertThat(ran).hasSize(4).allMatch(w -> w.startsWith("tests-refused: "));
        assertThat(ran)
                .anyMatch(w -> w.contains("returnsAValue()")
                        && w.contains("must not return a value. It will not be" + " executed. Declare it void"))
                .anyMatch(w -> w.contains("hidden()") && w.endsWith("must not be private. It will not be executed."))
                .anyMatch(w -> w.contains("nested()"))
                .anyMatch(w -> w.startsWith("tests-refused: a nested test class was not run: RefusedTest$Fixture;"));
        assertThat(listed).containsExactlyInAnyOrderElementsOf(ran);
    }

    /** An issue is kept by its severity and what it is about; its words, a release's own, say nothing. */
    @Test
    void anIssueIsKeptByWhatItIsAbout() {
        RefusedTests refused = new RefusedTests();
        UniqueId engine = UniqueId.forEngine("junit-jupiter");
        ClassSource type = ClassSource.from("a.B");
        refused.issueEncountered(engine, DiscoveryIssue.create(Severity.WARNING, "a deprecated setting"));
        refused.issueEncountered(
                engine,
                DiscoveryIssue.builder(Severity.INFO, "will not be executed")
                        .source(type)
                        .build());
        assertThat(refused.said()).isEmpty();
        assertThat(refused.speaksOf("a.B")).isFalse();

        refused.issueEncountered(
                engine,
                DiscoveryIssue.builder(Severity.WARNING, "any words")
                        .source(type)
                        .build());
        refused.issueEncountered(
                engine,
                DiscoveryIssue.builder(Severity.ERROR, "others")
                        .source(MethodSource.from("a.C", "t", "int, java.lang.String"))
                        .build());
        assertThat(refused.said())
                .containsEntry(new RefusedTests.Place("a.B", null, null), Set.of("any words"))
                .containsEntry(new RefusedTests.Place("a.C", "t", "int,java.lang.String"), Set.of("others"));
        assertThat(refused.speaksOf("a.C")).isTrue();
    }

    /** {@code junit.platform.discovery.issue.severity.critical} fails the run, in one line with the first issue. */
    @Test
    void aCriticalIssueIsInTheLineThatSaysWhatEndedTheRunner() {
        assertThat(
                        TestRunner.header(
                                new IllegalStateException(
                                        "a critical issue during test discovery:\n\n(1) [WARNING] hidden() must not be private\n  Source: x")))
                .startsWith("jk-test-runner: java.lang.IllegalStateException: a critical issue during test discovery:"
                        + " (1) [WARNING] hidden() must not be private\n");
    }

    private static Path compiled(Path tmp) throws IOException {
        Path source = Files.writeString(tmp.resolve("RefusedTest.java"), SOURCE);
        Path root = Files.createDirectories(tmp.resolve("classes"));
        int exit = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler())
                .run(
                        null,
                        null,
                        null,
                        "-d",
                        root.toString(),
                        "-cp",
                        System.getProperty("java.class.path"),
                        source.toString());
        assertThat(exit).isZero();
        return root;
    }

    private static EventWriter warningsTo(List<String> out) {
        return new EventWriter() {
            @Override
            public void write(EventType type, Map<String, Object> payload) {
                if (type == EventType.WARNING) out.add(payload.get("code") + ": " + payload.get("message"));
            }

            @Override
            public void close() {}
        };
    }
}
