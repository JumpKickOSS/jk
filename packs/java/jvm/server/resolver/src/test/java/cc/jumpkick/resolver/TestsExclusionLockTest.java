// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.LockView;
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
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.stream.Collectors;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a main dependency excludes, on the tests' class path: main's and what the tests add. The
 * shape is Spring Boot's with Log4j2: {@code web} brings {@code starter}, which brings {@code
 * logback}; main declares {@code web} without {@code logback}, and {@code starter-test} brings
 * {@code starter} again.
 */
class TestsExclusionLockTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void publish() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        library("logback-core");
        library("logback", "logback-core");
        library("starter", "logback");
        library("web", "starter");
        library("starter-test", "starter");
        library("reports", "logback");
    }

    private void library(String artifact, String... dependsOn) {
        upstream.metadata("com.foo", artifact, "1.0");
        upstream.pom("com.foo", artifact, "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>%s</artifactId><version>1.0</version>
                  <dependencies>%s</dependencies>
                </project>
                """.formatted(
                        artifact,
                        Stream.of(dependsOn)
                                .map(to -> "<dependency><groupId>com.foo</groupId><artifactId>" + to
                                        + "</artifactId><version>1.0</version></dependency>")
                                .collect(Collectors.joining())));
        upstream.jar("com.foo", artifact, "1.0");
    }

    @Test
    void a_test_dependency_that_brings_mains_package_again_does_not_bring_what_main_excludes(@TempDir Path tempDir)
            throws Exception {
        Lockfile lock = lock(tempDir, tables(List.of(without("web", "logback")), List.of(dep("starter-test"))));

        assertThat(modules(lock)).contains("web", "starter", "starter-test").doesNotContain("logback", "logback-core");
    }

    @Test
    void what_a_test_dependency_asks_for_itself_is_the_tests(@TempDir Path tempDir) throws Exception {
        JkBuild project = tables(List.of(without("web", "logback")), List.of(dep("reports")));
        Lockfile lock = lock(tempDir, project);

        assertThat(path(lock, "", project, true)).contains("logback", "logback-core");
        assertThat(path(lock, "", project, false)).containsExactlyInAnyOrder("web", "starter");
    }

    @Test
    void a_package_the_tests_declare_themselves_brings_what_main_excludes_under_it(@TempDir Path tempDir)
            throws Exception {
        JkBuild project = tables(List.of(without("web", "logback")), List.of(dep("starter")));
        Lockfile lock = lock(tempDir, project);

        assertThat(path(lock, "", project, true)).contains("logback", "logback-core");
        assertThat(path(lock, "", project, false)).containsExactlyInAnyOrder("web", "starter");
    }

    /** Main's provided table brings it, and the tests declare it: still no path of the program's. */
    @Test
    void what_is_provided_and_the_tests_declare_does_not_ship_under_a_package_that_excludes_it(@TempDir Path tempDir)
            throws Exception {
        JkBuild project = new JkBuild(
                new Project("com.example", "test", "0.1.0", 25),
                new JkBuild.Dependencies(Map.of(
                        Scope.MAIN, List.of(without("starter", "logback")),
                        Scope.PROVIDED, List.of(dep("reports")),
                        Scope.TEST, List.of(dep("starter"), dep("logback")))));
        Lockfile lock = lock(tempDir, project);

        assertThat(path(lock, "", project, true)).contains("logback", "logback-core");
        assertThat(lock.artifacts())
                .filteredOn(row -> row.scopes().contains(Scope.MAIN))
                .extracting(Lockfile.Artifact::moduleArtifact)
                .containsExactly("starter");
    }

    @Test
    void a_member_whose_main_excludes_nothing_keeps_what_another_members_main_excludes(@TempDir Path tempDir)
            throws Exception {
        JkBuild excludes = tables(List.of(without("web", "logback")), List.of(dep("starter-test")));
        JkBuild testsOnly = tables(List.of(), List.of(dep("starter-test")));
        Lockfile lock = lock(
                tempDir,
                tables(List.of(without("web", "logback")), List.of(dep("starter-test"))),
                new LockOrchestrator.Member("excludes", excludes),
                new LockOrchestrator.Member("testsonly", testsOnly));

        assertThat(path(lock, "excludes", excludes, true)).doesNotContain("logback", "logback-core");
        assertThat(path(lock, "testsonly", testsOnly, true)).contains("logback", "logback-core");
    }

    @Test
    void a_package_one_members_tests_declare_does_not_bring_it_to_the_tests_of_another(@TempDir Path tempDir)
            throws Exception {
        JkBuild excludes = tables(List.of(without("web", "logback")), List.of(dep("starter-test")));
        JkBuild declares = tables(List.of(), List.of(dep("starter")));
        Lockfile lock = lock(
                tempDir,
                tables(List.of(without("web", "logback")), List.of(dep("starter-test"), dep("starter"))),
                new LockOrchestrator.Member("excludes", excludes),
                new LockOrchestrator.Member("declares", declares));

        assertThat(path(lock, "excludes", excludes, true)).doesNotContain("logback", "logback-core");
        assertThat(path(lock, "declares", declares, true)).contains("logback", "logback-core");
    }

    /** Guava without failureaccess in main, and an annotation processor that runs on the whole of it. */
    @Test
    void what_main_excludes_is_on_the_processors_path_which_brings_it(@TempDir Path tempDir) throws Exception {
        for (boolean provided : List.of(false, true)) {
            JkBuild project = new JkBuild(
                    new Project("com.example", "test", "0.1.0", 25),
                    new JkBuild.Dependencies(Map.of(
                            Scope.MAIN, List.of(without("starter", "logback")),
                            Scope.PROVIDED, provided ? List.of(dep("reports")) : List.of(),
                            Scope.PROCESSOR, List.of(dep("web")))));
            Lockfile lock = lock(tempDir.resolve("provided-" + provided), project);

            assertThat(names(lock.on(LockView.PROCESSOR)
                            .reachable(List.of(dep("web").packageKey()))))
                    .as("provided %s", provided)
                    .containsExactlyInAnyOrder("web", "starter", "logback", "logback-core");
            assertThat(names(lock.on(LockView.MAIN)
                            .reachable(List.of(dep("starter").packageKey()))))
                    .containsExactly("starter");
            assertThat(lock.artifacts())
                    .filteredOn(row -> row.moduleArtifact().equals("starter"))
                    .extracting(Lockfile.Artifact::scopes)
                    .containsExactlyInAnyOrder(List.of(Scope.MAIN), List.of(Scope.PROCESSOR));
        }
    }

    private static List<String> names(List<Lockfile.Artifact> rows) {
        return rows.stream().map(Lockfile.Artifact::moduleArtifact).toList();
    }

    /** The artifacts of {@code member}'s main or tests' class path, walked from its tables over its rows. */
    private static Set<String> path(Lockfile lock, String member, JkBuild project, boolean tests) {
        List<String> roots = new ArrayList<>();
        for (Dependency d : project.dependencies().of(Scope.MAIN)) roots.add(d.packageKey());
        if (tests) for (Dependency d : project.dependencies().of(Scope.TEST)) roots.add(d.packageKey());
        Set<Scope> scopes = tests ? LockView.TEST : LockView.MAIN;
        return lock.forMember(member).on(scopes).reachable(roots).stream()
                .map(Lockfile.Artifact::moduleArtifact)
                .collect(Collectors.toCollection(LinkedHashSet::new));
    }

    private static Dependency dep(String artifact) {
        return Dependency.of(artifact, "com.foo:" + artifact, VersionSelector.parse("=1.0"));
    }

    private static Dependency without(String artifact, String excluded) {
        return dep(artifact).withExclusions(List.of("com.foo:" + excluded));
    }

    private static JkBuild tables(List<Dependency> main, List<Dependency> tests) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, main);
        byScope.put(Scope.TEST, tests);
        return new JkBuild(
                new Project("com.example", "test", "0.1.0", 25), new JkBuild.Dependencies(Map.copyOf(byScope)));
    }

    private static List<String> modules(Lockfile lock) {
        return lock.artifacts().stream().map(Lockfile.Artifact::moduleArtifact).toList();
    }

    private Lockfile lock(Path dir, JkBuild project, LockOrchestrator.Member... members) throws Exception {
        LockOrchestrator orchestrator = new LockOrchestrator(
                RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(dir.resolve("cache")))));
        return (members.length == 0 ? orchestrator : orchestrator.withMembers(List.of(members))).lock(project);
    }
}
