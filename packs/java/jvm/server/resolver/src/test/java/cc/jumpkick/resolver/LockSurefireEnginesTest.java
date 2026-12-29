// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * The lock settles the JUnit Platform the way Maven Surefire does over the solved test graph: a
 * Jupiter API reached without an engine, declared or brought in by a test library, gets the engine
 * at the API's version, and the launcher rides the resolved Jupiter's Platform line instead of
 * {@code latest}. The JUnit artifacts are served in the shape Central serves them: Jupiter 5.12.2 on
 * Platform 1.12.2, and Jupiter 6.1.0 on Platform 6.1.0 as the newest of each.
 */
class LockSurefireEnginesTest {

    private static final String API = "org.junit.jupiter:junit-jupiter-api:jar:";
    private static final String ENGINE = "org.junit.jupiter:junit-jupiter-engine:jar:";
    private static final String LAUNCHER = "org.junit.platform:junit-platform-launcher:jar:";
    private static final String PLATFORM_ENGINE = "org.junit.platform:junit-platform-engine:jar:";
    private static final String VINTAGE = "org.junit.vintage:junit-vintage-engine:jar:";

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void serveJunit() {
        String platform = "org.junit.platform";
        String jupiter = "org.junit.jupiter";
        upstream.metadata(platform, "junit-platform-commons", "1.12.2", "6.1.0");
        upstream.metadata(platform, "junit-platform-engine", "1.12.2", "6.1.0");
        upstream.metadata(platform, "junit-platform-launcher", "1.12.2", "6.1.0");
        upstream.metadata(jupiter, "junit-jupiter-api", "5.12.2", "6.1.0");
        upstream.metadata(jupiter, "junit-jupiter-engine", "5.12.2", "6.1.0");
        upstream.metadata(jupiter, "junit-jupiter", "5.12.2", "6.1.0");
        upstream.metadata("org.junit.vintage", "junit-vintage-engine", "5.12.2", "6.1.0");
        for (String[] line : new String[][] {{"5.12.2", "1.12.2"}, {"6.1.0", "6.1.0"}}) {
            String j = line[0];
            String p = line[1];
            upstream.pom(
                    platform, "junit-platform-commons", p, MavenStub.emptyPom(platform, "junit-platform-commons", p));
            upstream.pom(
                    platform,
                    "junit-platform-engine",
                    p,
                    pom(platform, "junit-platform-engine", p, platform + ":junit-platform-commons:" + p));
            upstream.pom(
                    platform,
                    "junit-platform-launcher",
                    p,
                    pom(platform, "junit-platform-launcher", p, platform + ":junit-platform-engine:" + p));
            upstream.pom(
                    jupiter,
                    "junit-jupiter-api",
                    j,
                    pom(jupiter, "junit-jupiter-api", j, platform + ":junit-platform-commons:" + p));
            upstream.pom(
                    jupiter,
                    "junit-jupiter-engine",
                    j,
                    pom(
                            jupiter,
                            "junit-jupiter-engine",
                            j,
                            jupiter + ":junit-jupiter-api:" + j,
                            platform + ":junit-platform-engine:" + p));
            upstream.pom(
                    jupiter,
                    "junit-jupiter",
                    j,
                    pom(
                            jupiter,
                            "junit-jupiter",
                            j,
                            jupiter + ":junit-jupiter-api:" + j,
                            jupiter + ":junit-jupiter-engine:" + j));
            upstream.pom(
                    "org.junit.vintage",
                    "junit-vintage-engine",
                    j,
                    pom(
                            "org.junit.vintage",
                            "junit-vintage-engine",
                            j,
                            platform + ":junit-platform-engine:" + p,
                            "junit:junit:4.13.2"));
        }
        upstream.leaf("junit", "junit", "4.13.2");
        upstream.metadata("io.helidon.webserver.testing.junit5", "helidon-webserver-testing-junit5", "27.0.1");
        upstream.pom(
                "io.helidon.webserver.testing.junit5",
                "helidon-webserver-testing-junit5",
                "27.0.1",
                pom(
                        "io.helidon.webserver.testing.junit5",
                        "helidon-webserver-testing-junit5",
                        "27.0.1",
                        jupiter + ":junit-jupiter-api:5.12.2"));
        upstream.metadata("org.testcontainers", "testcontainers", "1.21.3");
        upstream.pom(
                "org.testcontainers",
                "testcontainers",
                "1.21.3",
                pom("org.testcontainers", "testcontainers", "1.21.3", "junit:junit:4.13.2"));
        upstream.leaf("com.foo", "truth", "1.0");
    }

    @Test
    void a_declared_jupiter_api_alone_locks_its_engine_and_a_launcher_on_its_line(@TempDir Path tempDir)
            throws Exception {
        Lockfile lock = lock(tempDir, project(test("org.junit.jupiter:junit-jupiter-api", "=5.12.2")));

        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(versions(lock, PLATFORM_ENGINE)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
    }

    @Test
    void a_jupiter_api_at_latest_locks_the_newest_engine_and_launcher(@TempDir Path tempDir) throws Exception {
        Lockfile lock = lock(tempDir, project(test("org.junit.jupiter:junit-jupiter-api", "latest")));

        assertThat(versions(lock, API)).containsExactly("6.1.0");
        assertThat(versions(lock, ENGINE)).containsExactly("6.1.0");
        assertThat(versions(lock, LAUNCHER)).containsExactly("6.1.0");
    }

    @Test
    void a_jupiter_a_test_library_brings_in_locks_without_a_launcher_pin(@TempDir Path tempDir) throws Exception {
        Lockfile lock = lock(
                tempDir,
                project(test("io.helidon.webserver.testing.junit5:helidon-webserver-testing-junit5", "=27.0.1")));

        assertThat(versions(lock, API)).containsExactly("5.12.2");
        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER))
                .as("Surefire's alignment: the launcher follows the resolved Platform, not latest")
                .containsExactly("1.12.2");
        assertThat(versions(lock, PLATFORM_ENGINE)).containsExactly("1.12.2");
    }

    @Test
    void a_declared_jupiter_keeps_its_line_and_no_test_dependencies_is_the_newest(@TempDir Path tempDir)
            throws Exception {
        Lockfile declared = lock(tempDir, project(test("org.junit.jupiter:junit-jupiter", "=5.12.2")));
        assertThat(versions(declared, LAUNCHER)).containsExactly("1.12.2");
        assertThat(versions(declared, ENGINE)).containsExactly("5.12.2");

        Lockfile none = lock(tempDir, project());
        assertThat(versions(none, "org.junit.jupiter:junit-jupiter:jar:")).containsExactly("6.1.0");
        assertThat(versions(none, LAUNCHER)).containsExactly("6.1.0");
    }

    @Test
    void a_provided_jupiter_api_with_no_test_dependencies_locks_jupiter_engine_and_launcher_on_its_line(
            @TempDir Path tempDir) throws Exception {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.PROVIDED, List.of(test("org.junit.jupiter:junit-jupiter-api", "=5.12.2")));
        JkBuild project = new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));

        Lockfile lock = lock(tempDir, project);

        assertThat(versions(lock, "org.junit.jupiter:junit-jupiter:jar:"))
                .as("the Jupiter jk adds rides the provided API's line, not latest")
                .containsExactly("5.12.2");
        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(versions(lock, PLATFORM_ENGINE)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
    }

    @Test
    void a_bom_managed_provided_jupiter_api_with_no_test_dependencies_locks_the_boms_jupiter_line(@TempDir Path tempDir)
            throws Exception {
        String bom = "org.junit:junit-bom:5.12.2";
        junitBom();
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.PLATFORM,
                List.of(Dependency.of("junit-bom", "org.junit:junit-bom", VersionSelector.parse("=5.12.2"))));
        byScope.put(
                Scope.PROVIDED,
                List.of(Dependency.platformManaged("junit-jupiter-api", "org.junit.jupiter:junit-jupiter-api")));
        JkBuild project = new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));

        Lockfile lock = lock(tempDir, project);

        assertThat(versions(lock, API)).containsExactly("5.12.2");
        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
        assertThat(row(lock, LAUNCHER).pinnedBy()).isEqualTo(bom);
    }

    @Test
    void a_jupiter_api_a_main_dependency_brings_in_gets_its_engine_beside_declared_test_dependencies(
            @TempDir Path tempDir) throws Exception {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(test("io.helidon.webserver.testing.junit5:helidon-webserver-testing-junit5", "=27.0.1")));
        byScope.put(Scope.TEST, List.of(test("com.foo:truth", "=1.0")));
        JkBuild project = new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));

        Lockfile lock = lock(tempDir, project);

        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
    }

    /**
     * groovy-all's shape: a main dependency's own dependency brings a Jupiter and its engine, older
     * than the one the tests declare. One JUnit runs the tests, the declared, as under Maven.
     */
    @Test
    void the_older_jupiter_a_main_dependency_brings_is_raised_to_the_tests(@TempDir Path tempDir) throws Exception {
        groovyAll("org.junit.jupiter:junit-jupiter-engine:5.12.2", "org.junit.jupiter:junit-jupiter-api:5.12.2");

        Lockfile lock = lock(
                tempDir,
                mainAndTests(
                        List.of(test("org.apache.groovy:groovy-all", "=4.0.24")),
                        List.of(test("org.junit.jupiter:junit-jupiter", "=6.1.0"))));

        for (String key : List.of(API, ENGINE, LAUNCHER, PLATFORM_ENGINE)) {
            assertThat(versions(lock, key)).as(key).containsExactly("6.1.0");
        }
        assertThat(row(lock, API).scopes()).contains(Scope.MAIN);
    }

    /** groovy-test-junit5 excludes a library of the API's; the raise opens no path past that. */
    @Test
    void a_raised_jupiter_keeps_its_exclusions_and_locks_the_same_again(@TempDir Path tempDir) throws Exception {
        String excluding = "</version><exclusions><exclusion><groupId>org.junit.platform</groupId><artifactId>"
                + "junit-platform-commons</artifactId></exclusion></exclusions></dependency>";
        groovyAll("org.junit.jupiter:junit-jupiter-api:5.12.2");
        upstream.pom(
                "org.apache.groovy",
                "groovy-test-junit5",
                "4.0.24",
                pom("org.apache.groovy", "groovy-test-junit5", "4.0.24", "org.junit.jupiter:junit-jupiter-api:5.12.2")
                        .replace("</version></dependency>", excluding));
        JkBuild project = mainAndTests(
                List.of(test("org.apache.groovy:groovy-all", "=4.0.24")),
                List.of(test("org.junit.jupiter:junit-jupiter", "=6.1.0")));

        Lockfile lock = lock(tempDir, project);
        Lockfile again = new LockOrchestrator(repoGroup(tempDir))
                .lockConservative(project, lock, List.of(), true, ResolveObserver.NOOP);

        assertThat(versions(lock, API)).containsExactly("6.1.0");
        assertThat(row(lock, "org.junit.platform:junit-platform-commons:jar:").scopes())
                .containsExactly(Scope.TEST);
        assertThat(again.artifacts()).isEqualTo(lock.artifacts());
    }

    @Test
    void a_newer_jupiter_a_main_dependency_brings_is_the_tests_as_it_is(@TempDir Path tempDir) throws Exception {
        groovyAll("org.junit.jupiter:junit-jupiter-engine:6.1.0");

        Lockfile lock = lock(
                tempDir,
                mainAndTests(
                        List.of(test("org.apache.groovy:groovy-all", "=4.0.24")),
                        List.of(test("org.junit.jupiter:junit-jupiter-api", "=5.12.2"))));

        assertThat(versions(lock, ENGINE)).containsExactly("6.1.0");
        assertThat(versions(lock, LAUNCHER)).containsExactly("6.1.0");
    }

    /** A main that declares its own Jupiter keeps it, and the tests run on that release whole. */
    @Test
    void a_jupiter_main_declares_is_the_tests_and_the_lock_says_so(@TempDir Path tempDir) throws Exception {
        groovyAll("org.junit.jupiter:junit-jupiter-engine:5.12.2");
        JkBuild project = mainAndTests(
                List.of(
                        test("org.apache.groovy:groovy-all", "=4.0.24"),
                        test("org.junit.jupiter:junit-jupiter-api", "=5.12.2")),
                List.of(test("org.junit.jupiter:junit-jupiter", "=6.1.0")));
        List<String> overrides = new ArrayList<>();

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, List.of(), true, new ResolveObserver() {
            @Override
            public void onOverride(String line) {
                overrides.add(line);
            }

            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}
        });

        assertThat(versions(lock, API)).containsExactly("5.12.2");
        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(versions(lock, PLATFORM_ENGINE)).containsExactly("1.12.2");
        assertThat(overrides)
                .contains("org.junit.jupiter:junit-jupiter: test pin ignored, tests use 5.12.2, of the JUnit release"
                        + " the main dependencies bring; declare that one");
    }

    /** What main asks for exactly cannot be raised, and the message says what jk tried and why. */
    @Test
    void a_conflict_over_a_raised_jupiter_names_both_versions(@TempDir Path tempDir) {
        groovyAll("org.junit.jupiter:junit-jupiter-api:[5.12.2]");
        JkBuild project = mainAndTests(
                List.of(test("org.apache.groovy:groovy-all", "=4.0.24")),
                List.of(test("org.junit.jupiter:junit-jupiter", "=6.1.0")));

        assertThatThrownBy(() -> lock(tempDir, project))
                .hasMessageContaining("jk adds org.junit.jupiter:junit-jupiter-api 6.1.0 (the line of the Jupiter"
                        + " [java.test-dependencies] declares; [java.dependencies] brings 5.12.2, through"
                        + " org.apache.groovy:groovy-all 4.0.24 > org.apache.groovy:groovy-test-junit5 4.0.24)");
    }

    /** {@code groovy-all 4.0.24}, whose {@code groovy-test-junit5} depends on each {@code g:a:v} of {@code junit}. */
    private void groovyAll(String... junit) {
        String group = "org.apache.groovy";
        upstream.metadata(group, "groovy-all", "4.0.24");
        upstream.metadata(group, "groovy-test-junit5", "4.0.24");
        upstream.pom(
                group,
                "groovy-all",
                "4.0.24",
                pom(group, "groovy-all", "4.0.24", group + ":groovy-test-junit5:4.0.24"));
        upstream.pom(group, "groovy-test-junit5", "4.0.24", pom(group, "groovy-test-junit5", "4.0.24", junit));
    }

    private static JkBuild mainAndTests(List<Dependency> main, List<Dependency> tests) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, main);
        byScope.put(Scope.TEST, tests);
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }

    @Test
    void a_declared_launcher_on_another_line_is_still_refused(@TempDir Path tempDir) {
        JkBuild project = project(
                test("org.junit.jupiter:junit-jupiter-api", "=5.12.2"),
                test("org.junit.platform:junit-platform-launcher", "=6.1.0"));

        assertThatThrownBy(() -> lock(tempDir, project))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("junit-platform-launcher 6.1.0 does not run junit-jupiter 5.12.2")
                .hasMessageContaining("pin the launcher to 1.12.2");
    }

    @Test
    void a_declared_junit4_gets_vintage_and_a_launcher_on_one_platform_line(@TempDir Path tempDir) throws Exception {
        Lockfile alone = lock(tempDir, project(test("junit:junit", "=4.13.2")));
        assertThat(versions(alone, VINTAGE)).containsExactly("6.1.0");
        assertThat(versions(alone, LAUNCHER)).containsExactly("6.1.0");
        assertThat(versions(alone, ENGINE)).isEmpty();

        Lockfile beside = lock(
                tempDir,
                project(
                        test("junit:junit", "=4.13.2"),
                        test("io.helidon.webserver.testing.junit5:helidon-webserver-testing-junit5", "=27.0.1")));
        assertThat(versions(beside, VINTAGE))
                .as("Vintage rides the resolved Jupiter's line")
                .containsExactly("5.12.2");
        assertThat(versions(beside, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(beside, LAUNCHER)).containsExactly("1.12.2");
    }

    @Test
    void a_junit4_only_a_test_library_brings_in_gets_vintage_beside_the_jupiter_jk_adds(@TempDir Path tempDir)
            throws Exception {
        Lockfile lock = lock(tempDir, project(test("org.testcontainers:testcontainers", "=1.21.3")));

        assertThat(versions(lock, "junit:junit:jar:")).containsExactly("4.13.2");
        assertThat(versions(lock, VINTAGE)).as("the tests may be either's").containsExactly("6.1.0");
        assertThat(versions(lock, ENGINE)).containsExactly("6.1.0");
    }

    @Test
    void kotlin_tests_library_for_junit4_gets_vintage_alone(@TempDir Path tempDir) throws Exception {
        kotlinTest();
        Lockfile lock = lock(tempDir, project(test(KOTLIN_TEST + "-junit", "=2.5.0")));

        assertThat(versions(lock, "junit:junit:jar:")).containsExactly("4.13.2");
        assertThat(versions(lock, VINTAGE)).containsExactly("6.1.0");
        assertThat(versions(lock, LAUNCHER)).containsExactly("6.1.0");
        assertThat(versions(lock, ENGINE)).isEmpty();
    }

    @Test
    void kotlin_test_alone_gets_its_library_for_the_framework_of_the_tests(@TempDir Path tempDir) throws Exception {
        kotlinTest();
        Dependency kotlinTest = test(KOTLIN_TEST, "=2.5.0");

        Lockfile beside = lock(tempDir, project(kotlinTest, test("junit:junit", "=4.13.2")));
        assertThat(versions(beside, KOTLIN_TEST + "-junit:jar:")).containsExactly("2.5.0");
        assertThat(versions(beside, VINTAGE)).containsExactly("6.1.0");
        assertThat(versions(beside, KOTLIN_TEST + "-junit5:jar:")).isEmpty();

        Lockfile alone = lock(tempDir, project(kotlinTest));
        assertThat(versions(alone, KOTLIN_TEST + "-junit5:jar:")).containsExactly("2.5.0");
        assertThat(versions(alone, ENGINE)).containsExactly("6.1.0");
        assertThat(versions(alone, VINTAGE)).isEmpty();
    }

    @Test
    void a_library_that_brings_junit4_beside_a_jupiter_locks_vintage_on_its_line(@TempDir Path tempDir)
            throws Exception {
        // guava-testlib beside JUnit Jupiter: its suites are JUnit 3's, and Surefire adds Vintage.
        Dependency old = test("org.testcontainers:testcontainers", "=1.21.3");
        Dependency api = test("org.junit.jupiter:junit-jupiter-api", "=5.12.2");
        Lockfile alone = lock(tempDir, project(old, api));
        assertThat(versions(alone, VINTAGE)).containsExactly("5.12.2");
        assertThat(versions(alone, PLATFORM_ENGINE)).containsExactly("1.12.2");
    }

    /** json-simple brings JUnit 4.10 at compile scope; Vintage refuses it, and the whole run with it. */
    @Test
    void a_junit4_that_vintage_refuses_adds_no_engine_where_no_test_moves_it(@TempDir Path tempDir) throws Exception {
        String simple = "com.googlecode.json-simple";
        upstream.metadata(simple, "json-simple", "1.1.1");
        upstream.pom(simple, "json-simple", "1.1.1", pom(simple, "json-simple", "1.1.1", "junit:junit:4.10"));
        upstream.leaf("junit", "junit", "4.10");
        upstream.leaf("junit", "junit", "4.11");
        Dependency jupiter = test("org.junit.jupiter:junit-jupiter-api", "=6.1.0");
        Dependency json = test(simple + ":json-simple", "=1.1.1");

        Lockfile main = lock(tempDir.resolve("main"), with(Map.of(Scope.MAIN, json, Scope.TEST, jupiter)));
        assertThat(versions(main, VINTAGE)).isEmpty();
        assertThat(versions(main, JUNIT4)).containsExactly("4.10");

        Lockfile managed = lock(
                tempDir.resolve("managed"),
                with(Map.of(Scope.TEST_DEV, json, Scope.TEST, jupiter, Scope.MANAGED, test("junit:junit", "=4.11"))));
        assertThat(versions(managed, VINTAGE)).isEmpty();
        assertThat(versions(managed, JUNIT4)).containsExactly("4.11");

        Lockfile tests = lock(tempDir.resolve("tests"), project(jupiter, json));
        assertThat(versions(tests, VINTAGE))
                .as("a test library's gives way to the one Vintage runs")
                .containsExactly("6.1.0");
        assertThat(versions(tests, JUNIT4)).containsExactly("4.13.2");
    }

    private static final String JUNIT4 = "junit:junit:jar:";

    private static JkBuild with(Map<Scope, Dependency> declared) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        declared.forEach((scope, dependency) -> byScope.put(scope, List.of(dependency)));
        return new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));
    }

    @Test
    void a_member_whose_library_brings_testng_gets_the_engine_its_siblings_do_not(@TempDir Path tempDir)
            throws Exception {
        upstream.metadata("com.foo", "ngrules", "1.0");
        upstream.pom("com.foo", "ngrules", "1.0", pom("com.foo", "ngrules", "1.0", "org.testng:testng:7.12.0"));
        upstream.leaf("org.testng", "testng", "7.12.0");
        upstream.metadata("org.junit.support", "testng-engine", "1.1.0");
        upstream.pom(
                "org.junit.support",
                "testng-engine",
                "1.1.0",
                pom("org.junit.support", "testng-engine", "1.1.0", "org.junit.platform:junit-platform-engine:6.1.0"));
        String engine = "org.junit.support:testng-engine:jar:";
        Dependency old = test("com.foo:ngrules", "=1.0");
        Dependency api = test("org.junit.jupiter:junit-jupiter-api", "=6.1.0");
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMembers(List.of(
                        new LockOrchestrator.Member("old", manifest("old", old)),
                        new LockOrchestrator.Member("new", manifest("new", api))))
                .lock(manifest("root", old, api));

        assertThat(versions(lock.forMember("old"), engine))
                .as("the workspace's one graph holds a Jupiter, and would add none")
                .containsExactly("1.1.0");
        assertThat(versions(lock.forMember("new"), engine)).isEmpty();
        assertThat(versions(lock.forMember("new"), ENGINE)).containsExactly("6.1.0");
    }

    private static final String KOTLIN_TEST = "org.jetbrains.kotlin:kotlin-test";

    private void kotlinTest() {
        String kotlin = "org.jetbrains.kotlin";
        upstream.metadata(kotlin, "kotlin-test", "2.5.0");
        upstream.leaf(kotlin, "kotlin-test", "2.5.0");
        upstream.metadata(kotlin, "kotlin-test-junit", "2.5.0");
        upstream.pom(
                kotlin,
                "kotlin-test-junit",
                "2.5.0",
                pom(kotlin, "kotlin-test-junit", "2.5.0", KOTLIN_TEST + ":2.5.0", "junit:junit:4.13.2"));
        upstream.metadata(kotlin, "kotlin-test-junit5", "2.5.0");
        upstream.pom(
                kotlin,
                "kotlin-test-junit5",
                "2.5.0",
                pom(
                        kotlin,
                        "kotlin-test-junit5",
                        "2.5.0",
                        KOTLIN_TEST + ":2.5.0",
                        "org.junit.jupiter:junit-jupiter-api:5.12.2"));
    }

    @Test
    void the_jupiter_of_a_project_with_no_test_dependencies_stays_when_a_test_library_joins(@TempDir Path tempDir)
            throws Exception {
        List<String> none = rows(lock(tempDir, project()));

        assertThat(rows(lock(tempDir, project(test("com.foo:truth", "=1.0")))))
                .as("the library's row and nothing else")
                .containsExactlyInAnyOrderElementsOf(
                        Stream.concat(none.stream(), Stream.of("com.foo:truth:jar:@1.0 [test]"))
                                .toList());
    }

    @Test
    void the_jupiter_that_stays_beside_a_test_library_is_the_platforms(@TempDir Path tempDir) throws Exception {
        junitBom();
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.PLATFORM,
                List.of(Dependency.of("junit-bom", "org.junit:junit-bom", VersionSelector.parse("=5.12.2"))));
        byScope.put(Scope.TEST, List.of(test("com.foo:truth", "=1.0")));
        JkBuild project = new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(byScope));

        Lockfile lock = lock(tempDir, project);

        assertThat(versions(lock, "org.junit.jupiter:junit-jupiter:jar:")).containsExactly("5.12.2");
        assertThat(versions(lock, ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock, LAUNCHER)).containsExactly("1.12.2");
        assertThat(versions(lock, PLATFORM_ENGINE)).containsExactly("1.12.2");
    }

    @Test
    void a_member_whose_sibling_brings_a_framework_keeps_the_jupiter_jk_adds(@TempDir Path tempDir) throws Exception {
        Dependency junit4 = test("junit:junit", "=4.13.2");
        Dependency truth = test("com.foo:truth", "=1.0");
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMembers(List.of(
                        new LockOrchestrator.Member("old", manifest("old", junit4)),
                        new LockOrchestrator.Member("lib", manifest("lib", truth))))
                .lock(manifest("root", junit4, truth));

        assertThat(versions(lock.forMember("lib"), "org.junit.jupiter:junit-jupiter:jar:"))
                .containsExactly("6.1.0");
        assertThat(versions(lock.forMember("old"), "org.junit.jupiter:junit-jupiter:jar:"))
                .isEmpty();
    }

    /** Each row as {@code key@version scopes}. */
    private static List<String> rows(Lockfile lock) {
        return lock.artifacts().stream()
                .map(a -> a.packageKey() + "@" + a.version() + " "
                        + a.scopes().toString().toLowerCase(Locale.ROOT))
                .toList();
    }

    private void junitBom() {
        upstream.pom(
                "org.junit",
                "junit-bom",
                "5.12.2",
                MavenStub.bom(
                        "org.junit",
                        "junit-bom",
                        "5.12.2",
                        List.of(
                                "org.junit.jupiter:junit-jupiter:5.12.2",
                                "org.junit.jupiter:junit-jupiter-api:5.12.2",
                                "org.junit.jupiter:junit-jupiter-engine:5.12.2",
                                "org.junit.platform:junit-platform-commons:1.12.2",
                                "org.junit.platform:junit-platform-engine:1.12.2",
                                "org.junit.platform:junit-platform-launcher:1.12.2")));
    }

    @Test
    void a_workspace_member_settles_its_own_line_and_its_jupiter_rows_are_test_rows(@TempDir Path tempDir)
            throws Exception {
        Dependency api = test("org.junit.jupiter:junit-jupiter-api", "=5.12.2");
        Dependency truth = test("com.foo:truth", "=1.0");
        JkBuild app = manifest("app", api);
        JkBuild lib = manifest("lib", truth);
        JkBuild merged = manifest("root", api, truth);

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMembers(List.of(new LockOrchestrator.Member("app", app), new LockOrchestrator.Member("lib", lib)))
                .lock(merged);

        assertThat(versions(lock.forMember("app"), ENGINE)).containsExactly("5.12.2");
        assertThat(versions(lock.forMember("app"), LAUNCHER)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
    }

    @Test
    void a_workspace_member_whose_jupiter_api_is_provided_reads_an_engine_on_its_line(@TempDir Path tempDir)
            throws Exception {
        Dependency api = test("org.junit.jupiter:junit-jupiter-api", "=5.12.2");
        Dependency truth = test("com.foo:truth", "=1.0");
        EnumMap<Scope, List<Dependency>> appScopes = new EnumMap<>(Scope.class);
        appScopes.put(Scope.PROVIDED, List.of(api));
        JkBuild app = new JkBuild(new Project("com.example", "app", "1.0", 25), new JkBuild.Dependencies(appScopes));
        JkBuild lib = manifest("lib", truth);
        EnumMap<Scope, List<Dependency>> mergedScopes = new EnumMap<>(Scope.class);
        mergedScopes.put(Scope.PROVIDED, List.of(api));
        mergedScopes.put(Scope.TEST, List.of(truth));
        JkBuild merged =
                new JkBuild(new Project("com.example", "root", "1.0", 25), new JkBuild.Dependencies(mergedScopes));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMembers(List.of(new LockOrchestrator.Member("app", app), new LockOrchestrator.Member("lib", lib)))
                .lock(merged);

        assertThat(versions(lock.forMember("app"), ENGINE))
                .as(
                        "a sibling's test table keeps Jupiter out of the merged seeds; the provided API still gets its engine")
                .containsExactly("5.12.2");
        assertThat(versions(lock.forMember("app"), LAUNCHER)).containsExactly("1.12.2");
        assertThat(row(lock, ENGINE).scopes()).containsExactly(Scope.TEST);
    }

    private Lockfile lock(Path tempDir, JkBuild project) throws Exception {
        return new LockOrchestrator(repoGroup(tempDir)).lock(project);
    }

    private static List<String> versions(Lockfile lock, String key) {
        List<String> out = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) if (a.packageKey().equals(key)) out.add(a.version());
        return out;
    }

    private static Lockfile.Artifact row(Lockfile lock, String key) {
        return lock.artifacts().stream()
                .filter(a -> a.packageKey().equals(key))
                .findFirst()
                .orElseThrow();
    }

    private static Dependency test(String ga, String selector) {
        return new Dependency(ga, VersionSelector.parse(selector));
    }

    private static JkBuild project(Dependency... testDeps) {
        return manifest("app", testDeps);
    }

    private static JkBuild manifest(String name, Dependency... testDeps) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        if (testDeps.length > 0) byScope.put(Scope.TEST, List.of(testDeps));
        return new JkBuild(new Project("com.example", name, "1.0", 25), new JkBuild.Dependencies(byScope));
    }

    /** A POM for {@code group:artifact:version} depending on each {@code g:a:v} of {@code deps}. */
    private static String pom(String group, String artifact, String version, String... deps) {
        StringBuilder body = new StringBuilder("<project><modelVersion>4.0.0</modelVersion>")
                .append("<groupId>")
                .append(group)
                .append("</groupId>")
                .append("<artifactId>")
                .append(artifact)
                .append("</artifactId>")
                .append("<version>")
                .append(version)
                .append("</version><dependencies>");
        for (String dep : deps) {
            String[] gav = dep.split(":");
            body.append("<dependency><groupId>")
                    .append(gav[0])
                    .append("</groupId><artifactId>")
                    .append(gav[1])
                    .append("</artifactId><version>")
                    .append(gav[2])
                    .append("</version></dependency>");
        }
        return body.append("</dependencies></project>").toString();
    }

    private RepoGroup repoGroup(Path tempDir) {
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(tempDir.resolve("cache"))));
    }
}
