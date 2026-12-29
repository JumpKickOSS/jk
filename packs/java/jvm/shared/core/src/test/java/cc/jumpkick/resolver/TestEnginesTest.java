// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.junit.jupiter.params.provider.Arguments.arguments;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.ArrayDeque;
import java.util.Deque;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.Arguments;
import org.junit.jupiter.params.provider.MethodSource;

/**
 * The roots jk adds to a test graph are read off the solved graph the way Maven Surefire reads the
 * resolved test classpath: a reached Jupiter API gets its engine, the launcher rides the resolved
 * Jupiter's Platform line, and the walk a lock-row reader runs names the same packages.
 */
class TestEnginesTest {

    private static final String API = key(JupiterLine.API);
    private static final String ENGINE = key(JupiterLine.ENGINE);
    private static final String JUPITER = key("org.junit.jupiter:junit-jupiter");
    private static final String LAUNCHER = key(JupiterLine.LAUNCHER);
    private static final String PLATFORM_ENGINE = key(JupiterLine.PLATFORM_ENGINE);
    private static final String VINTAGE = key("org.junit.vintage:junit-vintage-engine");

    @Test
    void a_declared_jupiter_api_alone_gets_its_engine_and_a_launcher_on_its_line() {
        JkBuild project = project(Map.of(Scope.TEST, List.of(dep(JupiterLine.API, "5.12.2"))));
        Graph graph = new Graph()
                .edge(API, key("org.junit.platform:junit-platform-commons"))
                .edge(LAUNCHER, PLATFORM_ENGINE)
                .at(JupiterLine.API, "5.12.2")
                .at(JupiterLine.PLATFORM_ENGINE, "6.1.0");

        assertThat(roots(project, graph))
                .containsExactly("org.junit.platform:junit-platform-launcher =1.12.2", JupiterLine.ENGINE + " =5.12.2");
        assertThat(keys(project, graph)).containsExactly(LAUNCHER, ENGINE);
    }

    @Test
    void a_jupiter_a_test_library_brings_in_moves_the_launcher_onto_its_platform_line() {
        JkBuild project = project(Map.of(Scope.TEST, List.of(dep("io.helidon:testing-junit5", "27.0.1"))));
        Graph graph = new Graph()
                .edge(key("io.helidon:testing-junit5"), API)
                .at(JupiterLine.API, "5.12.2")
                .at(JupiterLine.LAUNCHER, "6.1.0");

        assertThat(roots(project, graph))
                .containsExactly("org.junit.platform:junit-platform-launcher =1.12.2", JupiterLine.ENGINE + " =5.12.2");
    }

    @Test
    void an_engine_already_on_the_graph_sets_the_line_and_the_injected_engine_matches_it() {
        JkBuild project = project(Map.of(Scope.TEST, List.of(dep("org.junit.jupiter:junit-jupiter", "5.11.4"))));
        Graph graph = new Graph()
                .edge(key("org.junit.jupiter:junit-jupiter"), API, ENGINE)
                .edge(ENGINE, API)
                .at(JupiterLine.API, "5.11.4")
                .at(JupiterLine.ENGINE, "5.11.4");

        assertThat(roots(project, graph))
                .containsExactly("org.junit.platform:junit-platform-launcher =1.11.4", JupiterLine.ENGINE + " =5.11.4");
    }

    @Test
    void no_test_dependencies_is_jupiter_at_latest_and_a_launcher_on_its_line() {
        JkBuild project = project(Map.of());
        Graph graph = new Graph()
                .edge(key("org.junit.jupiter:junit-jupiter"), API, ENGINE)
                .at(JupiterLine.API, "6.1.0")
                .at(JupiterLine.ENGINE, "6.1.0");

        assertThat(roots(project, graph))
                .containsExactly(
                        "org.junit.platform:junit-platform-launcher =6.1.0",
                        "org.junit.jupiter:junit-jupiter latest",
                        JupiterLine.ENGINE + " =6.1.0");
    }

    @Test
    void a_provided_jupiter_api_with_no_test_dependencies_puts_jupiter_engine_and_launcher_on_its_line() {
        JkBuild project = project(Map.of(Scope.PROVIDED, List.of(dep(JupiterLine.API, "5.12.2"))));
        Graph graph = new Graph()
                .edge(API, key("org.junit.platform:junit-platform-commons"))
                .at(JupiterLine.API, "5.12.2");

        assertThat(seeds(project))
                .as("the first solve already seeds Jupiter on the provided API's line")
                .containsExactly(
                        "org.junit.platform:junit-platform-launcher 1.12.2", "org.junit.jupiter:junit-jupiter 5.12.2");
        assertThat(roots(project, graph))
                .as("Surefire reads provided on the test classpath: the API it finds there sets the line")
                .containsExactly(
                        "org.junit.platform:junit-platform-launcher =1.12.2",
                        "org.junit.jupiter:junit-jupiter =5.12.2",
                        JupiterLine.ENGINE + " =5.12.2");
        assertThat(keys(project, graph)).containsExactly(LAUNCHER, key("org.junit.jupiter:junit-jupiter"), ENGINE);
    }

    @Test
    void a_jupiter_api_a_main_dependency_brings_in_gets_its_engine_beside_declared_test_dependencies() {
        JkBuild project = project(Map.of(
                Scope.MAIN, List.of(dep("io.helidon:testing-junit5", "27.0.1")),
                Scope.TEST, List.of(dep("org.hamcrest:hamcrest", "3.0"))));
        Graph graph = new Graph().edge(key("io.helidon:testing-junit5"), API).at(JupiterLine.API, "5.12.2");

        assertThat(roots(project, graph))
                .containsExactly("org.junit.platform:junit-platform-launcher =1.12.2", JupiterLine.ENGINE + " =5.12.2");
        assertThat(keys(project, graph)).containsExactly(LAUNCHER, ENGINE);
    }

    @Test
    void a_jupiter_engine_the_module_declares_in_main_is_not_injected_again() {
        JkBuild project = project(Map.of(
                Scope.PROVIDED, List.of(dep(JupiterLine.API, "5.12.2"), dep(JupiterLine.ENGINE, "5.12.2")),
                Scope.TEST, List.of(dep("org.hamcrest:hamcrest", "3.0"))));
        Graph graph =
                new Graph().edge(ENGINE, API).at(JupiterLine.API, "5.12.2").at(JupiterLine.ENGINE, "5.12.2");

        assertThat(roots(project, graph)).containsExactly("org.junit.platform:junit-platform-launcher =1.12.2");
        assertThat(keys(project, graph)).containsExactly(LAUNCHER);
    }

    @Test
    void a_declared_launcher_is_the_users_and_nothing_replaces_it() {
        JkBuild project = project(
                Map.of(Scope.TEST, List.of(dep(JupiterLine.API, "5.12.2"), dep(JupiterLine.LAUNCHER, "1.12.2"))));
        Graph graph = new Graph().at(JupiterLine.API, "5.12.2").edge(LAUNCHER).edge(API);

        assertThat(roots(project, graph)).containsExactly(JupiterLine.ENGINE + " =5.12.2");
        assertThat(keys(project, graph)).containsExactly(ENGINE);
    }

    @Test
    void a_declared_junit4_gets_vintage_on_the_resolved_jupiters_line_or_follows_the_platform_without_one() {
        JkBuild junit4 = project(Map.of(Scope.TEST, List.of(dep("junit:junit", "4.13.2"))));
        Graph alone = new Graph().edge(VINTAGE, PLATFORM_ENGINE).at(JupiterLine.PLATFORM_ENGINE, "6.1.0");

        assertThat(roots(junit4, alone))
                .as("no Jupiter: the launcher follows the junit-platform-engine Vintage carries")
                .containsExactly(
                        "org.junit.platform:junit-platform-launcher =6.1.0",
                        "org.junit.vintage:junit-vintage-engine latest");
        assertThat(keys(junit4, alone)).containsExactly(LAUNCHER, VINTAGE);

        JkBuild beside = project(
                Map.of(Scope.TEST, List.of(dep("junit:junit", "4.13.2"), dep("io.helidon:testing-junit5", "27.0.1"))));
        Graph withJupiter = new Graph()
                .edge(key("io.helidon:testing-junit5"), API)
                .at(JupiterLine.API, "5.12.2")
                .at(JupiterLine.PLATFORM_ENGINE, "6.1.0");

        assertThat(roots(beside, withJupiter))
                .containsExactly(
                        "org.junit.platform:junit-platform-launcher =1.12.2",
                        "org.junit.vintage:junit-vintage-engine =5.12.2",
                        JupiterLine.ENGINE + " =5.12.2");
    }

    @Test
    void a_junit4_the_module_declares_as_a_main_dependency_gets_vintage_too() {
        // guava-testlib: junit:junit is a main dependency (its helpers are JUnit 4 code), and its
        // own JUnit 4 tests need the engine as much as a test-scope junit's would.
        JkBuild testlib = project(Map.of(
                Scope.MAIN, List.of(dep("junit:junit", "4.13.2")),
                Scope.TEST, List.of(dep("com.google.truth:truth", "1.4.5"))));
        Graph alone = new Graph().edge(VINTAGE, PLATFORM_ENGINE).at(JupiterLine.PLATFORM_ENGINE, "6.1.0");
        assertThat(keys(testlib, alone)).containsExactly(LAUNCHER, VINTAGE);
    }

    /**
     * What each test classpath needs, in the words of the lock and of the reader of its rows: the
     * declared dependencies, what each brings, and what jk adds beside the launcher.
     */
    static Stream<Arguments> frameworks() {
        String core = "org.jetbrains.kotlin:kotlin-test";
        String testng = "org.testng:testng";
        String vintage = "org.junit.vintage:junit-vintage-engine";
        String testngEngine = "org.junit.support:testng-engine";
        String jupiter = "org.junit.jupiter:junit-jupiter";
        Map<String, List<String>> brings = Map.of(
                core + "-junit",
                List.of(core, "junit:junit"),
                core + "-junit5",
                List.of(core, JupiterLine.API),
                core + "-testng",
                List.of(core, testng),
                jupiter,
                List.of(JupiterLine.API, JupiterLine.ENGINE),
                "org.spockframework:spock-core",
                List.of(JupiterLine.PLATFORM_ENGINE),
                "org.spockframework:spock-core-1",
                List.of("junit:junit"),
                "io.kotest:kotest-runner-junit5",
                List.of(JupiterLine.PLATFORM_ENGINE),
                "com.example:rules",
                List.of("junit:junit"),
                "com.example:ngrules",
                List.of(testng));
        return Stream.of(
                // Gradle's kotlin("test") without useJUnitPlatform(), and the same by hand or in a POM.
                arguments(List.of(core + "-junit"), brings, List.of(vintage)),
                arguments(List.of(core + "-junit", core), brings, List.of(vintage)),
                arguments(List.of(core + "-testng"), brings, List.of(testngEngine)),
                arguments(List.of(core + "-junit5"), brings, List.of(JupiterLine.ENGINE)),
                // kotlin.test.Test is in the library of the framework beside it.
                arguments(List.of(core), brings, List.of(jupiter, core + "-junit5", JupiterLine.ENGINE)),
                arguments(List.of(core, "junit:junit"), brings, List.of(vintage, core + "-junit")),
                arguments(List.of(core, testng), brings, List.of(testngEngine, core + "-testng")),
                arguments(List.of(core, jupiter), brings, List.of(core + "-junit5", JupiterLine.ENGINE)),
                arguments(List.of(core, "io.kotest:kotest-runner-junit5"), brings, List.of()),
                // A framework that comes with a library alone; the tests may be Jupiter's as well.
                arguments(List.of("com.example:rules"), brings, List.of(jupiter, vintage, JupiterLine.ENGINE)),
                arguments(List.of("com.example:ngrules"), brings, List.of(testngEngine)),
                arguments(
                        List.of("org.spockframework:spock-core-1"),
                        brings,
                        List.of(jupiter, vintage, JupiterLine.ENGINE)),
                // Beside a framework of the module's own a JUnit 4 may be a rule's or the tests', as
                // guava-testlib's suites are; kotlin-test follows the module's own.
                arguments(List.of("com.example:rules", jupiter), brings, List.of(vintage, JupiterLine.ENGINE)),
                arguments(List.of("com.example:rules", "org.spockframework:spock-core"), brings, List.of(vintage)),
                arguments(
                        List.of(core, "com.example:rules", "io.kotest:kotest-runner-junit5"), brings, List.of(vintage)),
                arguments(List.of("com.example:ngrules", jupiter), brings, List.of(JupiterLine.ENGINE)),
                // Named beside another framework, both run.
                arguments(List.of(core + "-junit", jupiter), brings, List.of(vintage, JupiterLine.ENGINE)),
                arguments(List.of("junit:junit", testng), brings, List.of(vintage, testngEngine)));
    }

    @ParameterizedTest
    @MethodSource("frameworks")
    void every_framework_of_the_test_classpath_has_what_runs_it(
            List<String> declared, Map<String, List<String>> brings, List<String> added) {
        JkBuild project = project(
                Map.of(Scope.TEST, declared.stream().map(ga -> dep(ga, "7.5.1")).toList()));
        Graph graph = new Graph()
                .edge(key(JupiterLine.ENGINE), key(JupiterLine.API), PLATFORM_ENGINE)
                .edge(VINTAGE, key("junit:junit"), PLATFORM_ENGINE)
                .at(JupiterLine.API, "6.1.0")
                .at("org.jetbrains.kotlin:kotlin-test", "7.5.1");
        brings.forEach((from, to) ->
                graph.edge(key(from), to.stream().map(TestEnginesTest::key).toArray(String[]::new)));

        Set<String> wanted = Stream.concat(Stream.of(LAUNCHER), added.stream().map(TestEnginesTest::key))
                .collect(Collectors.toSet());
        assertThat(TestEngines.injectedRoots(project, graph::reach, graph.versions::get, ga -> null))
                .extracting(Dependency::packageKey)
                .containsExactlyInAnyOrderElementsOf(wanted);
        assertThat(keys(project, graph)).containsExactlyInAnyOrderElementsOf(wanted);

        // The same when a workspace sibling passes the dependencies on: its rows are read apart.
        JkBuild member = project(Map.of(Scope.TEST, List.of(dep("com.example:fixtures", "1"))));
        Set<String> passed = declared.stream().map(TestEnginesTest::key).collect(Collectors.toSet());
        Set<String> kotlinTest = Set.of(key("org.jetbrains.kotlin:kotlin-test"));
        if (!passed.containsAll(kotlinTest)) {
            assertThat(TestEngines.injectedKeys(
                            member, TestEngines.declaredTestKeys(member), Set.of(), () -> passed, graph::reach))
                    .containsExactlyInAnyOrderElementsOf(wanted);
        }
    }

    @Test
    void kotlin_tests_library_for_the_framework_is_at_kotlin_tests_version() {
        JkBuild project = project(Map.of(Scope.TEST, List.of(dep("org.jetbrains.kotlin:kotlin-test", "2.4.20"))));
        Graph graph = new Graph().at("org.jetbrains.kotlin:kotlin-test", "2.4.20");
        assertThat(roots(project, graph)).contains("org.jetbrains.kotlin:kotlin-test-junit5 =2.4.20");
    }

    @Test
    void a_junit4_too_old_for_vintage_that_main_holds_through_a_library_adds_no_engine() {
        // json-simple 1.1.1 brings junit 4.10 to the program: no test root moves main's version.
        JkBuild project = project(Map.of(Scope.MAIN, List.of(dep("com.googlecode.json-simple:json-simple", "1.1.1"))));
        Graph graph = new Graph()
                .edge(key("com.googlecode.json-simple:json-simple"), key("junit:junit"))
                .at("junit:junit", "4.10");
        assertThat(TestEngines.injectedRoots(project, graph::reach, graph.versions::get, graph.versions::get))
                .extracting(Dependency::module)
                .doesNotContain("org.junit.vintage:junit-vintage-engine");
        assertThat(TestEngines.injectedRoots(project, graph::reach, graph.versions::get, ga -> null))
                .as("a test library's old JUnit gives way to the one the engine needs")
                .extracting(Dependency::module)
                .contains("org.junit.vintage:junit-vintage-engine");
    }

    @Test
    void a_module_whose_test_dependencies_bring_no_framework_keeps_the_jupiter_it_had_with_none() {
        JkBuild project = project(Map.of(
                Scope.MAIN, List.of(dep("com.google.guava:guava", "33.5.0")),
                Scope.TEST, List.of(dep("org.mockito:mockito-core", "5.20.0"), dep(JupiterLine.LAUNCHER, "6.1.0"))));
        Graph graph = new Graph()
                .edge(key("org.mockito:mockito-core"), key("net.bytebuddy:byte-buddy"))
                .edge(LAUNCHER, PLATFORM_ENGINE)
                .edge(JUPITER, API, ENGINE);

        assertThat(seeds(project))
                .as("what declared dependencies bring only their graph says")
                .containsExactly("org.junit.platform:junit-platform-launcher latest");
        assertThat(roots(project, graph))
                .as("a declared launcher is no framework")
                .contains("org.junit.jupiter:junit-jupiter latest");
        assertThat(keys(project, graph)).containsExactly(JUPITER, ENGINE);
    }

    @Test
    void a_framework_the_test_dependencies_reach_is_the_modules_own() {
        // Spock, Kotest, Cucumber: an engine of their own, written against the Platform's API.
        JkBuild spock = project(Map.of(Scope.TEST, List.of(dep("org.spockframework:spock-core", "2.4"))));
        Graph engine = new Graph().edge(key("org.spockframework:spock-core"), PLATFORM_ENGINE);
        assertThat(keys(spock, engine)).containsExactly(LAUNCHER);

        JkBuild starter = project(Map.of(Scope.TEST, List.of(dep("org.springframework.boot:test", "4.0.0"))));
        Graph jupiter =
                new Graph().edge(key("org.springframework.boot:test"), API).at(JupiterLine.API, "5.12.2");
        assertThat(roots(starter, jupiter))
                .containsExactly("org.junit.platform:junit-platform-launcher =1.12.2", JupiterLine.ENGINE + " =5.12.2");
    }

    @Test
    void a_framework_a_workspace_sibling_passes_on_is_the_modules_own() {
        JkBuild member = project(Map.of(Scope.TEST, List.of(dep("org.mockito:mockito-core", "5.20.0"))));
        String support = key("org.junit.jupiter:junit-jupiter-api");

        assertThat(TestEngines.injectedKeys(
                        member,
                        TestEngines.declaredTestKeys(member),
                        TestEngines.declaredClasspathKeys(member),
                        () -> Set.of(support),
                        new Graph()::reach))
                .as("and the API it passes on gets the engine the lock has for it")
                .containsExactly(LAUNCHER, ENGINE);
    }

    @Test
    void a_jupiter_api_outside_the_modules_own_reach_brings_no_engine() {
        JkBuild member = project(Map.of(Scope.TEST, List.of(dep("org.testng:testng", "7.12.0"))));
        Graph workspace = new Graph()
                .edge(key("com.example:siblings-lib"), API)
                .edge(key("org.junit.support:testng-engine"), key("org.testng:testng"), PLATFORM_ENGINE)
                .at(JupiterLine.API, "5.12.2");

        assertThat(keys(member, workspace))
                .as("another member's Jupiter is in the rows, not in this member's test graph")
                .containsExactly(LAUNCHER, key("org.junit.support:testng-engine"));
    }

    /** Each injected root as {@code group:artifact selector}. */
    private static List<String> roots(JkBuild project, Graph graph) {
        return TestEngines.injectedRoots(project, graph::reach, graph.versions::get, ga -> null).stream()
                .map(d -> d.module() + " " + d.version().raw())
                .toList();
    }

    /** Each seed root as {@code group:artifact selector}. */
    private static List<String> seeds(JkBuild project) {
        return TestEngines.seedRoots(project).stream()
                .map(d -> d.module() + " " + d.version().raw())
                .toList();
    }

    /** The injected keys a lock-row reader walks to, from the module's test and classpath declarations. */
    private static List<String> keys(JkBuild project, Graph graph) {
        return TestEngines.injectedKeys(
                project,
                TestEngines.declaredTestKeys(project),
                TestEngines.declaredClasspathKeys(project),
                Set::of,
                graph::reach);
    }

    private static String key(String ga) {
        return new Dependency(ga, VersionSelector.parse("latest")).packageKey();
    }

    private static Dependency dep(String ga, String version) {
        return new Dependency(ga, VersionSelector.parse("=" + version));
    }

    private static JkBuild project(Map<Scope, List<Dependency>> deps) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(deps);
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }

    /** A solved test graph: package-key edges and resolved versions by {@code group:artifact}. */
    private static final class Graph {
        final Map<String, List<String>> edges = new HashMap<>();
        final Map<String, String> versions = new HashMap<>();

        Graph edge(String from, String... to) {
            edges.put(from, List.of(to));
            return this;
        }

        Graph at(String ga, String version) {
            versions.put(ga, version);
            return this;
        }

        Set<String> reach(Set<String> roots) {
            Set<String> seen = new HashSet<>();
            Deque<String> queue = new ArrayDeque<>(roots);
            while (!queue.isEmpty()) {
                String next = queue.poll();
                if (seen.add(next)) queue.addAll(edges.getOrDefault(next, List.of()));
            }
            return seen;
        }
    }
}
