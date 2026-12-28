// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;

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
import java.util.EnumMap;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.stream.Stream;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A BOM's {@code dependencyManagement} exclusions govern the roots it manages the way they do
 * under Maven: a declared dependency the BOM manages and that declares no {@code exclude} of its
 * own prunes what the BOM excluded, whether its version comes from the BOM or is written; a root
 * with its own list keeps that list alone. On a dependency's dependency the BOM's exclusions join
 * the ones its POM writes.
 */
class PlatformManagedExclusionsLockTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    /** parent → child → leaf → deep; the BOM manages parent 1.0 and excludes leaf under it. */
    @BeforeEach
    void publish() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        chain("parent", "child");
        chain("child", "leaf");
        chain("leaf", "deep");
        upstream.metadata("com.foo", "deep", "1.0");
        upstream.pom("com.foo", "deep", "1.0", MavenStub.emptyPom("com.foo", "deep", "1.0"));
        upstream.jar("com.foo", "deep", "1.0");
        bom(
                "the-bom",
                "<exclusions><exclusion><groupId>com.foo</groupId><artifactId>leaf</artifactId></exclusion></exclusions>");
    }

    private void bom(String artifact, String exclusions) {
        upstream.pom("org.example", artifact, "1.0", """
                <project>
                  <groupId>org.example</groupId><artifactId>%s</artifactId><version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement><dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>parent</artifactId><version>1.0</version>
                      %s
                    </dependency>
                  </dependencies></dependencyManagement>
                </project>
                """.formatted(artifact, exclusions));
    }

    private void chain(String artifact, String dependsOn) {
        upstream.metadata("com.foo", artifact, "1.0");
        upstream.pom("com.foo", artifact, "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>%s</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency><groupId>com.foo</groupId><artifactId>%s</artifactId><version>1.0</version></dependency>
                  </dependencies>
                </project>
                """.formatted(artifact, dependsOn));
        upstream.jar("com.foo", artifact, "1.0");
    }

    @Test
    void a_versionless_root_the_bom_manages_prunes_what_the_bom_excludes(@TempDir Path tempDir) throws Exception {
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .lock(project(Dependency.platformManaged("parent", "com.foo:parent")));

        assertThat(keys(lock)).contains("com.foo:parent:jar:", "com.foo:child:jar:");
        assertThat(keys(lock)).doesNotContain("com.foo:leaf:jar:", "com.foo:deep:jar:");
    }

    @Test
    void a_root_with_a_written_version_the_bom_manages_prunes_what_the_bom_excludes(@TempDir Path tempDir)
            throws Exception {
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .lock(project(Dependency.of("parent", "com.foo:parent", VersionSelector.parse("=1.0"))));

        assertThat(keys(lock)).contains("com.foo:parent:jar:", "com.foo:child:jar:");
        assertThat(keys(lock)).doesNotContain("com.foo:leaf:jar:", "com.foo:deep:jar:");
    }

    @Test
    void a_roots_own_exclude_list_replaces_the_boms(@TempDir Path tempDir) throws Exception {
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .lock(project(Dependency.platformManaged("parent", "com.foo:parent")
                        .withExclusions(List.of("com.foo:deep"))));

        assertThat(keys(lock)).contains("com.foo:parent:jar:", "com.foo:child:jar:", "com.foo:leaf:jar:");
        assertThat(keys(lock)).doesNotContain("com.foo:deep:jar:");
    }

    /**
     * spring-cloud-starter-netflix-eureka-client's shape: its POM's edge onto eureka-client excludes
     * some, and the BOM that manages eureka-client excludes others. Maven leaves out both.
     */
    @Test
    void a_transitive_with_exclusions_of_its_own_prunes_what_the_bom_excludes_too(@TempDir Path tempDir)
            throws Exception {
        starter();

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project(starterRoot(), "the-bom"));

        assertThat(keys(lock)).contains("com.foo:starter:jar:", "com.foo:parent:jar:", "com.foo:child:jar:");
        assertThat(keys(lock)).doesNotContain("com.foo:leaf:jar:", "com.foo:deep:jar:", "com.foo:own:jar:");
        assertThat(lock.artifacts().stream()
                        .filter(a -> a.packageKey().equals("com.foo:child:jar:"))
                        .flatMap(a -> a.excludedBy().stream()))
                .containsExactly("com.foo:leaf <- org.example:the-bom:1.0", "com.foo:own <- com.foo:starter@1.0");
    }

    /** The BOM's say reaches a module every path to it: a declared root's and a POM's edge exclude alike. */
    @Test
    void a_root_the_bom_prunes_stays_pruned_where_a_pom_reaches_it_too(@TempDir Path tempDir) throws Exception {
        starter();

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .lock(project(
                        List.of(starterRoot(), Dependency.platformManaged("parent", "com.foo:parent")), "the-bom"));

        assertThat(keys(lock)).doesNotContain("com.foo:leaf:jar:", "com.foo:deep:jar:");
    }

    /** Maven takes one entry per module, whole: a BOM read after it adds no exclusions to it. */
    @Test
    void only_the_bom_that_manages_the_module_excludes_under_it(@TempDir Path tempDir) throws Exception {
        starter();
        bom("plain-bom", "");

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project(starterRoot(), "plain-bom", "the-bom"));

        assertThat(keys(lock)).contains("com.foo:leaf:jar:", "com.foo:deep:jar:");
        assertThat(keys(lock)).doesNotContain("com.foo:own:jar:");
    }

    /** A member that alone holds the BOM reads rows of its own, without what the BOM excludes. */
    @Test
    void a_members_bom_prunes_a_transitive_in_the_members_rows_alone(@TempDir Path tempDir) throws Exception {
        starter();
        JkBuild with = project(starterRoot(), "the-bom");
        JkBuild without = project(List.of(starterRoot()));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withMembers(List.of(
                        new LockOrchestrator.Member("with", with), new LockOrchestrator.Member("without", without)))
                .lock(with);

        assertThat(lock.artifacts().stream()
                        .filter(a -> a.packageKey().equals("com.foo:child:jar:") && a.isPartition())
                        .toList())
                .singleElement()
                .satisfies(row -> {
                    assertThat(row.members()).containsExactly("with");
                    assertThat(row.deps()).isEmpty();
                });
    }

    /** starter → parent, own; its edge onto parent excludes own, which child needs as well. */
    private void starter() {
        upstream.leaf("com.foo", "own", "1.0");
        upstream.metadata("com.foo", "starter", "1.0");
        upstream.pom("com.foo", "starter", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>starter</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency><groupId>com.foo</groupId><artifactId>parent</artifactId><version>1.0</version>
                      <exclusions><exclusion><groupId>com.foo</groupId><artifactId>own</artifactId></exclusion></exclusions>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "starter", "1.0");
        upstream.pom("com.foo", "child", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>child</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency><groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.0</version></dependency>
                    <dependency><groupId>com.foo</groupId><artifactId>own</artifactId><version>1.0</version></dependency>
                  </dependencies>
                </project>
                """);
    }

    private static Dependency starterRoot() {
        return Dependency.of("starter", "com.foo:starter", VersionSelector.parse("=1.0"));
    }

    /**
     * What a main dependency excludes and the tests reach on a path of their own is the tests': the
     * row the two share leads to it, or their class path would stop there, and main's has no row of it.
     */
    @Test
    void what_main_excludes_the_tests_still_reach_on_their_own_path(@TempDir Path tempDir) throws Exception {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(Dependency.of("parent", "com.foo:parent", VersionSelector.parse("=1.0"))
                        .withExclusions(List.of("com.foo:leaf"))));
        byScope.put(Scope.TEST, List.of(Dependency.of("child", "com.foo:child", VersionSelector.parse("=1.0"))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .lock(new JkBuild(new Project("com.example", "test", "0.1.0", 25), new JkBuild.Dependencies(byScope)));

        Map<String, Lockfile.Artifact> rows = new HashMap<>();
        for (Lockfile.Artifact a : lock.artifacts()) rows.put(a.moduleArtifact(), a);
        assertThat(rows.get("child")).isNotNull().satisfies(row -> {
            assertThat(row.scopes()).containsExactlyInAnyOrder(Scope.MAIN, Scope.TEST);
            assertThat(row.deps()).containsExactly("com.foo:leaf:jar:@1.0");
        });
        for (String test : List.of("leaf", "deep")) {
            assertThat(rows.get(test))
                    .isNotNull()
                    .satisfies(row -> assertThat(row.scopes()).containsExactly(Scope.TEST));
        }
    }

    private static List<String> keys(Lockfile lock) {
        return lock.artifacts().stream().map(Lockfile.Artifact::packageKey).toList();
    }

    private static JkBuild project(Dependency parent) {
        return project(parent, "the-bom");
    }

    private static JkBuild project(Dependency root, String... boms) {
        return project(List.of(root), boms);
    }

    private static JkBuild project(List<Dependency> roots, String... boms) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, roots);
        byScope.put(
                Scope.PLATFORM,
                Stream.of(boms)
                        .map(bom -> Dependency.of(bom, "org.example:" + bom, VersionSelector.parse("=1.0")))
                        .toList());
        return new JkBuild(
                new Project("com.example", "test", "0.1.0", 25), new JkBuild.Dependencies(Map.copyOf(byScope)));
    }

    private RepoGroup repoGroup(Path dir) {
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), new Cas(dir.resolve("cache"))));
    }
}
