// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.Proxy;
import java.net.URL;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;

/**
 * An engine whose tests lie in files ({@link FeatureEngineFixture}) runs them as often as Surefire
 * and Gradle do, which select classes: not at all where no class selector finds them, once where
 * each does, in one JVM as in a split suite's.
 */
class OutsideClassesTest {

    private static final String JUPITER = PlainPassingFixture.class.getName();
    private static final String OTHER = TagEmptiedFixture.class.getName();

    @TempDir
    Path tmp;

    private @Nullable ClassLoader before;
    private Path root = Path.of("");

    @BeforeEach
    void theFeatureEngineBesideJupiter() throws IOException {
        root = Files.createDirectories(tmp.resolve("classes"));
        for (String name : List.of(JUPITER, OTHER)) {
            Path file = root.resolve(name.replace('.', '/') + ".class");
            Files.createDirectories(file.getParent());
            try (InputStream in = OutsideClassesTest.class.getResourceAsStream(
                    file.getFileName().toString())) {
                Files.write(file, Objects.requireNonNull(in).readAllBytes());
            }
        }
        URL engines = Files.writeString(
                        tmp.resolve("engines"),
                        FeatureEngineFixture.class.getName() + "\norg.junit.jupiter.engine.JupiterTestEngine\n")
                .toUri()
                .toURL();
        before = Thread.currentThread().getContextClassLoader();
        useLoader(new ClassLoader(before) {
            @Override
            public Enumeration<URL> getResources(String name) throws IOException {
                return name.equals("META-INF/services/" + TestEngine.class.getName())
                        ? Collections.enumeration(List.of(engines))
                        : super.getResources(name);
            }
        });
    }

    @AfterEach
    void theLoaderOfTheSuite() {
        useLoader(before);
        FeatureEngineFixture.configured = false;
    }

    /** On this thread and on the one the runner runs tests on, which another class's test may have started. */
    private static void useLoader(@Nullable ClassLoader loader) {
        Thread.currentThread().setContextClassLoader(loader);
        Launcher sets = (Launcher) Proxy.newProxyInstance(
                OutsideClassesTest.class.getClassLoader(), new Class<?>[] {Launcher.class}, (proxy, method, args) -> {
                    Thread.currentThread().setContextClassLoader(loader);
                    return null;
                });
        TestThread.execute(sets, LauncherDiscoveryRequestBuilder.request().build(), new TestExecutionListener() {});
    }

    @Test
    void filesNoClassSelectsAreNotRunAndSaid() {
        Events ran = run(null);

        assertThat(ran.features()).isEmpty();
        assertThat(ran.finished()).anyMatch(id -> id.contains("passes()"));
        assertThat(ran.warnings())
                .singleElement()
                .asString()
                .startsWith("tests-unselected: the features engine found 2 tests in no class, and no test class selects"
                        + " them: not run, as under Maven and Gradle");
    }

    @Test
    void filesEveryClassSelectorFindsRunOnce() {
        FeatureEngineFixture.configured = true;

        Events ran = run(null);

        assertThat(ran.features()).containsExactlyInAnyOrder("one.feature", "two.feature");
        assertThat(ran.warnings()).isEmpty();
    }

    @Test
    void aRunThatNamesItsClassesRunsNoFile() {
        FeatureEngineFixture.configured = true;

        Events ran = run("^.*PlainPassingFixture$");

        assertThat(ran.features()).isEmpty();
        assertThat(ran.warnings()).isEmpty();
    }

    /** Each class's turn finds the files again: they are run in one of their own. */
    @Test
    void aSplitSuiteRunsThemInATurnOfTheirOwn() {
        FeatureEngineFixture.configured = true;
        Events listed = new Events();
        LauncherPath.runListOnly(root, null, List.of(), TagFilters.NONE, 0, listed);

        assertThat(listed.discovered()).containsExactlyInAnyOrder(JUPITER, OTHER, "engine:features");

        Events ran = new Events();
        Launcher launcher = LauncherFactory.create();
        for (String turn : listed.discovered()) {
            LauncherPath.runClass(launcher, root, turn, List.of(), TagFilters.NONE, 1, ran);
        }
        assertThat(ran.features()).containsExactlyInAnyOrder("one.feature", "two.feature");
        assertThat(ran.finished()).anyMatch(id -> id.contains("passes()"));
    }

    /** With a launcher hook each class is discovered again as it runs. */
    @Test
    void aRunClassByClassRunsThemOnce() {
        FeatureEngineFixture.configured = true;
        Events ran = new Events();
        LauncherPath.runOneShot(root, null, List.of(), TagFilters.NONE, 0, ran, true);

        assertThat(ran.features()).containsExactlyInAnyOrder("one.feature", "two.feature");
    }

    private Events run(@Nullable String filter) {
        Events events = new Events();
        LauncherPath.runOneShot(root, filter, List.of(), TagFilters.NONE, 0, events, false);
        return events;
    }

    /** What a run wrote. */
    private static final class Events implements EventWriter {
        private final List<Map.Entry<EventType, Map<String, Object>>> written = new ArrayList<>();

        @Override
        public void write(EventType type, Map<String, Object> payload) {
            written.add(Map.entry(type, Map.copyOf(payload)));
        }

        @Override
        public void close() {}

        private List<Map<String, Object>> of(EventType type) {
            return written.stream()
                    .filter(e -> e.getKey() == type)
                    .map(Map.Entry::getValue)
                    .toList();
        }

        List<String> discovered() {
            return of(EventType.DISCOVERED).stream()
                    .map(e -> String.valueOf(e.get("class")))
                    .toList();
        }

        List<String> finished() {
            return of(EventType.FINISHED).stream()
                    .filter(e -> "TEST".equals(e.get("type")))
                    .map(e -> String.valueOf(e.get("uniqueId")))
                    .toList();
        }

        List<String> features() {
            return finished().stream()
                    .filter(id -> id.contains("[feature:"))
                    .map(id -> id.replaceAll("^.*\\[feature:([^]]*)]$", "$1"))
                    .toList();
        }

        List<String> warnings() {
            return of(EventType.WARNING).stream()
                    .map(e -> e.get("code") + ": " + e.get("message"))
                    .toList();
        }
    }
}
