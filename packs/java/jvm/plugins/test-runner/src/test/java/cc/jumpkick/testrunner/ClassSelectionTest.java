// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import static org.assertj.core.api.Assertions.assertThat;

import java.io.IOException;
import java.io.InputStream;
import java.net.URL;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.platform.engine.TestEngine;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.core.LauncherConfig;
import org.junit.platform.launcher.core.LauncherFactory;

/**
 * A selection holds for an engine that ignores the Platform's class name filter ({@link
 * DeafEngineFixture}), and a run an engine takes beyond it says so.
 */
class ClassSelectionTest {

    private static final String JUPITER = PlainPassingFixture.class.getName();

    @TempDir
    Path tmp;

    private @Nullable ClassLoader before;
    private Path root = Path.of("");

    /** The tests' thread is one for the JVM and keeps the loader it starts with: not one of these tests'. */
    @BeforeAll
    static void theTestsThreadHasTheSuitesLoader() {
        LauncherPath.runClass(
                LauncherFactory.create(), Path.of(""), JUPITER, List.of(), TagFilters.NONE, 0, new Events());
    }

    @BeforeEach
    void theDeafEngineBesideJupiter() throws IOException {
        root = Files.createDirectories(tmp.resolve("classes"));
        for (String spec : DeafEngineFixture.SPECS) copy(spec);
        copy(JUPITER);
        Path service = Files.writeString(
                tmp.resolve("engines"),
                DeafEngineFixture.class.getName() + "\norg.junit.jupiter.engine.JupiterTestEngine\n");
        URL engines = service.toUri().toURL();
        before = Thread.currentThread().getContextClassLoader();
        ClassLoader loader = new ClassLoader(before) {
            @Override
            public Enumeration<URL> getResources(String name) throws IOException {
                return name.equals("META-INF/services/" + TestEngine.class.getName())
                        ? Collections.enumeration(List.of(engines))
                        : super.getResources(name);
            }

            /** JUnit 4 is on the class path, as a test library brings it. */
            @Override
            public @Nullable URL getResource(String name) {
                return name.equals("org/junit/Test.class") ? engines : super.getResource(name);
            }
        };
        Thread.currentThread().setContextClassLoader(loader);
    }

    /** The class file of {@code name}, a class of this package, under the root. */
    private void copy(String name) throws IOException {
        Path file = root.resolve(name.replace('.', '/') + ".class");
        Files.createDirectories(file.getParent());
        try (InputStream in =
                ClassSelectionTest.class.getResourceAsStream(file.getFileName().toString())) {
            Files.write(file, Objects.requireNonNull(in).readAllBytes());
        }
    }

    @AfterEach
    void theLoaderOfTheSuite() {
        Thread.currentThread().setContextClassLoader(before);
        DeafEngineFixture.stoneDeaf = false;
        DeafEngineFixture.mute = false;
        DeafEngineFixture.asked = Set.of();
    }

    @Test
    void anEngineThatIgnoresTheFilterRunsOnlyTheClassesNamed() {
        Events ran = run("^.*\\.OneSpec$", List.of());

        assertThat(ran.finished())
                .containsExactly("cc.jumpkick.testrunner.OneSpec adds", "cc.jumpkick.testrunner.OneSpec fails");
        assertThat(ran.warnings()).isEmpty();
    }

    @Test
    void theOtherEnginesKeepTheirPartOfTheSelection() {
        Events ran = run("^(.*\\.OneSpec|.*PlainPassingFixture)$", List.of());

        assertThat(ran.finished())
                .contains("cc.jumpkick.testrunner.OneSpec adds", JUPITER + " passes()")
                .noneMatch(t -> t.contains("Two"));
        assertThat(ran.discovered()).containsExactlyInAnyOrder("cc.jumpkick.testrunner.OneSpec", JUPITER);
    }

    @Test
    void aRunThatNamesNoClassTheEngineHasRunsNoneOfIts() {
        Events ran = run("^.*PlainPassingFixture$", List.of());

        assertThat(ran.finished()).containsExactly(JUPITER + " passes()");
        assertThat(ran.warnings()).isEmpty();
    }

    @Test
    void classesLeftOutStayOut() {
        Events ran = run("^(?!(?:.*\\.TwoSpec|.*\\.ThreeSpec)(?:\\$.*)?$).*$", List.of());

        assertThat(ran.discovered()).containsExactlyInAnyOrder("cc.jumpkick.testrunner.OneSpec", JUPITER);
    }

    @Test
    void theListOfASplitSuiteHoldsTheClassesNamed() {
        Events listed = new Events();
        LauncherPath.runListOnly(root, "^.*\\.(One|Two)Spec$", List.of(), TagFilters.NONE, 0, listed);

        assertThat(listed.discovered())
                .containsExactlyInAnyOrder("cc.jumpkick.testrunner.OneSpec", "cc.jumpkick.testrunner.TwoSpec");
    }

    @Test
    void anEngineThatIgnoresClassSelectorsTooIsNamedWithWhatItRan() {
        DeafEngineFixture.stoneDeaf = true;

        assertThat(run("^.*\\.OneSpec$", List.of()).warnings())
                .containsExactly("selection-ignored: the deaf engine does not keep to the selection: it also ran"
                        + " cc.jumpkick.testrunner.TwoSpec, cc.jumpkick.testrunner.ThreeSpec");
        Events pulled = new Events();
        Launcher launcher = LauncherFactory.create(LauncherConfig.builder()
                .enableTestEngineAutoRegistration(false)
                .addTestEngines(new DeafEngineFixture())
                .build());
        LauncherPath.runClass(
                launcher, Path.of(""), "cc.jumpkick.testrunner.OneSpec", List.of(), TagFilters.NONE, 1, pulled);
        assertThat(pulled.warnings())
                .as("a pull worker's class")
                .singleElement()
                .asString()
                .contains("cc.jumpkick.testrunner.TwoSpec");
    }

    @Test
    void aMethodSelectionTheEngineCannotHoldIsSaidAndTheFailureIsSelectedByItsClass() {
        Events ran = run("^.*\\.TwoSpec$", MethodSelection.parse(List.of("^.*\\.TwoSpec$#fails")));

        assertThat(ran.finished())
                .containsExactly("cc.jumpkick.testrunner.TwoSpec adds", "cc.jumpkick.testrunner.TwoSpec fails");
        assertThat(ran.warnings())
                .containsExactly("selection-ignored: the deaf engine runs whole classes, not the methods the"
                        + " selection names: every test of cc.jumpkick.testrunner.TwoSpec ran");
        assertThat(ran.selects()).as("the whole class").containsExactly("");
    }

    @Test
    void jUnit4ClassesNoEngineRunsBesideTestsThatRanAreNamed() throws IOException {
        copy(JUnit3StyleFixture.class.getName());

        assertThat(run(null, List.of()).warnings())
                .containsExactly("junit4-unrun: a JUnit 4 test class was not run: " + JUnit3StyleFixture.class.getName()
                        + "; no engine on the test class path runs JUnit 4 (jk add junit:junit --test brings it)");
        assertThat(run("^.*PlainPassingFixture$", List.of()).warnings())
                .as("a run that does not name it")
                .isEmpty();
        Events listed = new Events();
        LauncherPath.runListOnly(root, null, List.of(), TagFilters.NONE, 0, listed);
        assertThat(listed.warnings()).as("a split suite's list").hasSize(1);
    }

    /** Kotest 6.0's answers: nothing for the root, the spec for a class selector. */
    @Test
    void anEngineThatAnswersNoScanIsAskedForTheClassesNobodyClaimed() {
        DeafEngineFixture.mute = true;

        Events ran = run(null, List.of());

        assertThat(ran.discovered())
                .containsExactlyInAnyOrder(
                        JUPITER,
                        "cc.jumpkick.testrunner.OneSpec",
                        "cc.jumpkick.testrunner.TwoSpec",
                        "cc.jumpkick.testrunner.ThreeSpec");
        assertThat(ran.finished()).hasSize(7).doesNotHaveDuplicates();
        assertThat(ran.warnings()).isEmpty();
        assertThat(run("^.*\\.OneSpec$", List.of()).finished())
                .containsExactly("cc.jumpkick.testrunner.OneSpec adds", "cc.jumpkick.testrunner.OneSpec fails");
        Events listed = new Events();
        LauncherPath.runListOnly(root, null, List.of(), TagFilters.NONE, 0, listed);
        assertThat(listed.discovered()).as("a split suite's list").hasSize(4).doesNotHaveDuplicates();
    }

    /** Asked about it too, a second engine would run it a second time. */
    @Test
    void aClassAnotherEngineClaimedIsNotAskedForAgain() {
        DeafEngineFixture.mute = true;

        run(null, List.of());

        assertThat(DeafEngineFixture.asked)
                .contains("cc.jumpkick.testrunner.OneSpec")
                .doesNotContain(JUPITER);
    }

    @Test
    void aTestClassNoEngineClaimsBesideTestsThatRanIsNamed() throws IOException {
        copy(TestableOnlyFixture.class.getName());

        assertThat(run(null, List.of()).warnings())
                .containsExactly("tests-unclaimed: a test class was not run: " + TestableOnlyFixture.class.getName()
                        + "; no engine on the test class path finds a test in it");
        assertThat(run("^.*PlainPassingFixture$", List.of()).warnings())
                .as("a run that does not name it")
                .isEmpty();
    }

    private Events run(@Nullable String filter, List<MethodSelection> methods) {
        Events events = new Events();
        LauncherPath.runOneShot(root, filter, methods, TagFilters.NONE, 0, events, false);
        return events;
    }

    /** What a run wrote. */
    private static final class Events implements EventWriter {
        private final Map<EventType, List<Map<String, Object>>> written = new LinkedHashMap<>();

        @Override
        public void write(EventType type, Map<String, Object> payload) {
            written.computeIfAbsent(type, k -> new ArrayList<>()).add(new LinkedHashMap<>(payload));
        }

        @Override
        public void close() {}

        private List<Map<String, Object>> of(EventType type) {
            return written.getOrDefault(type, List.of());
        }

        List<String> discovered() {
            return of(EventType.DISCOVERED).stream()
                    .map(e -> String.valueOf(e.get("class")))
                    .toList();
        }

        /** Each finished test as {@code class name}. */
        List<String> finished() {
            return of(EventType.FINISHED).stream()
                    .filter(e -> "TEST".equals(e.get("type")))
                    .map(e -> String.valueOf(e.get("uniqueId")))
                    .map(id -> id.replaceAll("^.*\\[(?:spec|class):([^]]*)]/\\[(?:test|method):([^]]*)]$", "$1 $2"))
                    .toList();
        }

        List<String> warnings() {
            return of(EventType.WARNING).stream()
                    .map(e -> e.get("code") + ": " + e.get("message"))
                    .toList();
        }

        List<Object> selects() {
            return of(EventType.FINISHED).stream()
                    .filter(e -> e.containsKey("selects"))
                    .map(e -> e.get("selects"))
                    .toList();
        }
    }
}
