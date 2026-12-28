// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * A workspace member's coordinate is the member's wherever a dependency POM asks for it: the edge
 * is served by the workspace, as Maven's reactor stands in for a published artifact of the same
 * coordinate, so the lock carries no published row for it and every classpath reads the member.
 */
class LockOrchestratorWorkspaceSubstitutionTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void start() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
        // middle depends on the published com.example:lib 1.0 and on leaf; lib 1.0 is published too.
        upstream.leaf("com.foo", "leaf", "1.0");
        upstream.metadata("com.foo", "middle", "1.0");
        upstream.pom("com.foo", "middle", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>middle</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.example</groupId><artifactId>lib</artifactId><version>1.0</version>
                    </dependency>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.0</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "middle", "1.0");
        upstream.metadata("com.example", "lib", "1.0");
        upstream.pom("com.example", "lib", "1.0", """
                <project>
                  <groupId>com.example</groupId><artifactId>lib</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>published-only</artifactId><version>1.0</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.example", "lib", "1.0");
        upstream.leaf("com.foo", "published-only", "1.0");
        // A second publisher asking for the same member coordinate at a different version.
        upstream.metadata("com.foo", "other", "1.0");
        upstream.pom("com.foo", "other", "1.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>other</artifactId><version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.example</groupId><artifactId>lib</artifactId><version>2.0</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "other", "1.0");
    }

    /**
     * {@code app} depends on the sibling {@code lib} and on {@code middle}, whose POM asks for the
     * published {@code com.example:lib}: the workspace serves that edge, so the lock has no row for
     * lib, none for what only the published lib's POM pulled, and a note says which POM asked.
     */
    @Test
    void a_published_edge_onto_a_member_is_served_by_the_member(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of());
        JkBuild app = manifest("app", Map.of(Scope.MAIN, List.of(Dependency.workspace("lib"), middle)));
        List<String> notes = new ArrayList<>();

        Lockfile lock = lockWorkspace(tempDir, List.of(lib, app), notes);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.foo:leaf:jar:")
                .doesNotContain("com.example:lib:jar:", "com.foo:published-only:jar:");
        assertThat(notes)
                .anySatisfy(line -> assertThat(line)
                        .startsWith("com.foo:middle 1.0 depends on com.example:lib, which this workspace builds")
                        .contains("the module is used and not locked"));
    }

    /**
     * {@code app} depends only on published {@code middle}. {@code middle}'s POM asks for the
     * published {@code com.example:lib}, which this workspace builds, so the lock has no published
     * lib row and none of the dependencies only that published POM declared.
     */
    @Test
    void a_transitive_pom_edge_onto_a_member_locks_neither_the_member_nor_its_published_deps(@TempDir Path tempDir)
            throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        Dependency own = new Dependency("com.foo:leaf", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of(Scope.MAIN, List.of(own)));
        JkBuild app = manifest("app", Map.of(Scope.MAIN, List.of(middle)));
        List<String> notes = new ArrayList<>();

        Lockfile lock = lockWorkspace(tempDir, List.of(lib, app), notes);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.foo:leaf:jar:")
                .doesNotContain("com.example:lib:jar:", "com.foo:published-only:jar:");
        assertThat(notes)
                .anySatisfy(line -> assertThat(line)
                        .startsWith("com.foo:middle 1.0 depends on com.example:lib, which this workspace builds"));
        assertThat(lock.artifacts().stream()
                        .filter(a -> a.packageKey().equals("com.foo:middle:jar:"))
                        .flatMap(a -> a.deps().stream())
                        .anyMatch(dep -> dep.startsWith("com.example:lib")))
                .isTrue();
    }

    /** A standalone project serves its own coordinate the same way: a dependency that depends back on it locks no row for it. */
    @Test
    void a_standalone_project_is_its_own_coordinate(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of(Scope.MAIN, List.of(middle)));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(lib);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.foo:leaf:jar:")
                .doesNotContain("com.example:lib:jar:");
    }

    /**
     * The processor path runs the published tool, as Maven resolves {@code annotationProcessorPaths}
     * apart from the reactor: a processor whose POM depends back on the project's own coordinate
     * (Error Prone on Guava, in Guava's build) holds the published artifact and what its POM pulls,
     * rows of that path alone, while main still locks no row for the coordinate.
     */
    @Test
    void a_processor_path_edge_onto_the_projects_own_coordinate_is_the_published_artifact(@TempDir Path tempDir)
            throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of(Scope.MAIN, List.of(middle), Scope.PROCESSOR, List.of(middle)));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(lib);

        assertThat(lock.artifacts())
                .filteredOn(a -> a.packageKey().equals("com.example:lib:jar:"))
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::scopes)
                .containsExactly(tuple("1.0", List.of(Scope.PROCESSOR)));
        assertThat(lock.artifacts())
                .filteredOn(a -> a.packageKey().equals("com.foo:published-only:jar:"))
                .extracting(Lockfile.Artifact::scopes)
                .containsExactly(List.of(Scope.PROCESSOR));
        assertThat(ClasspathResolver.moduleRows(lock, LockView.PROCESSOR, lib, tempDir))
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.example:lib:jar:", "com.foo:published-only:jar:");
        assertThat(ClasspathResolver.moduleRows(lock, Set.of(Scope.MAIN), lib, tempDir))
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:")
                .doesNotContain("com.example:lib:jar:", "com.foo:published-only:jar:");
    }

    /** In a workspace, a member's processor dependency onto a sibling's coordinate is the published one too. */
    @Test
    void a_processor_path_edge_onto_a_member_is_the_published_artifact(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of());
        JkBuild app = manifest(
                "app", Map.of(Scope.MAIN, List.of(Dependency.workspace("lib")), Scope.PROCESSOR, List.of(middle)));

        Lockfile lock = lockWorkspace(tempDir, List.of(lib, app), new ArrayList<>());

        assertThat(lock.artifacts())
                .filteredOn(a -> a.packageKey().equals("com.example:lib:jar:"))
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::scopes)
                .containsExactly(tuple("1.0", List.of(Scope.PROCESSOR)));
    }

    /**
     * A member solved on its own (the pack host solves each member apart, siblings folded into its
     * manifest): {@code app}'s tests reach the sibling {@code lib} through a workspace dependency,
     * and {@code middle} asks for the published {@code com.example:lib}. Told its siblings' coordinates,
     * the solve lets the sibling serve that edge in the test graph as Maven's reactor does: no
     * published lib row on the test classpath behind the sibling's classes (guava-tests: Truth and
     * Caliper asked for Guava 33.4.8 beside the member guava).
     */
    @Test
    void a_lone_member_solve_lets_a_sibling_serve_a_published_edge_onto_it(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild app = manifest("app", Map.of(Scope.TEST, List.of(middle)));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withSiblingModules(Map.of("com.example:lib", "0.1.0"))
                .lock(app);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.foo:leaf:jar:")
                .doesNotContain("com.example:lib:jar:", "com.foo:published-only:jar:");
        assertThat(ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, app, tempDir))
                .extracting(Lockfile.Artifact::packageKey)
                .doesNotContain("com.example:lib:jar:");
    }

    /** The same solve without the siblings' coordinates locks the published artifact: what it did before. */
    @Test
    void a_lone_member_solve_without_siblings_locks_the_published_artifact(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild app = manifest("app", Map.of(Scope.TEST, List.of(middle)));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(app);

        assertThat(ClasspathResolver.moduleRows(lock, ClasspathResolver.TEST, app, tempDir))
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.example:lib:jar:");
    }

    /** A sibling's coordinate on the processor path stays the published tool's dependency, as for the member's own. */
    @Test
    void a_lone_member_solve_keeps_the_published_sibling_coordinate_on_the_processor_path(@TempDir Path tempDir)
            throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        JkBuild app = manifest("app", Map.of(Scope.TEST, List.of(middle), Scope.PROCESSOR, List.of(middle)));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir))
                .withSiblingModules(Map.of("com.example:lib", "0.1.0"))
                .lock(app);

        assertThat(lock.artifacts())
                .filteredOn(a -> a.packageKey().equals("com.example:lib:jar:"))
                .extracting(Lockfile.Artifact::version, Lockfile.Artifact::scopes)
                .containsExactly(tuple("1.0", List.of(Scope.PROCESSOR)));
    }

    private Lockfile lockWorkspace(Path tempDir, List<JkBuild> modules, List<String> notes) throws Exception {
        List<String> names = modules.stream().map(m -> m.project().name()).toList();
        JkBuild root = JkBuild.builder(new Project("com.example", "root", "0.1.0", 25))
                .dependencies(new JkBuild.Dependencies(new EnumMap<>(Scope.class)))
                .workspace(new Workspace(names))
                .build();
        List<LockOrchestrator.Member> members = new ArrayList<>();
        for (JkBuild module : modules) {
            members.add(new LockOrchestrator.Member(
                    module.project().name(), WorkspaceMerge.applyToModule(root, module, modules)));
        }
        ResolveObserver recording = new ResolveObserver() {
            @Override
            public void onTotal(int total) {}

            @Override
            public void onPackage(String module, String version) {}

            @Override
            public void onNote(String line) {
                notes.add(line);
            }
        };
        return new LockOrchestrator(repoGroup(tempDir))
                .withMembers(members)
                .lock(WorkspaceMerge.merge(root, modules), List.of(), true, recording);
    }

    private RepoGroup repoGroup(Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), cas));
    }

    /**
     * Two published POMs asking for the member at different versions. The member answers both, so
     * neither edge constrains it: a coordinate the lock never carries a row for must not surface
     * as a version conflict the user has no way to resolve.
     */
    @Test
    void two_pom_edges_at_different_versions_onto_one_member_do_not_conflict(@TempDir Path tempDir) throws Exception {
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        Dependency other = new Dependency("com.foo:other", VersionSelector.parse("=1.0"));
        JkBuild lib = manifest("lib", Map.of());
        JkBuild app = manifest("app", Map.of(Scope.MAIN, List.of(Dependency.workspace("lib"), middle, other)));
        List<String> notes = new ArrayList<>();

        Lockfile lock = lockWorkspace(tempDir, List.of(lib, app), notes);

        assertThat(lock.artifacts())
                .extracting(Lockfile.Artifact::packageKey)
                .contains("com.foo:middle:jar:", "com.foo:other:jar:")
                .doesNotContain("com.example:lib:jar:");
        assertThat(notes).anySatisfy(line -> assertThat(line).contains("com.example:lib, which this workspace builds"));
    }

    /**
     * A conflict widens every package the solve has met to its full history, the member's
     * coordinate included. The member still answers with its own version only, so the published
     * lib's catalog is never read: {@code picky} 2.0 needs a leaf no repository has, and backing off
     * to 1.0 is that conflict.
     */
    @Test
    void a_conflict_does_not_read_the_catalog_of_a_member(@TempDir Path tempDir) throws Exception {
        upstream.leaf("com.foo", "picky", "1.0");
        upstream.metadata("com.foo", "picky", "1.0", "2.0");
        upstream.pom("com.foo", "picky", "2.0", """
                <project>
                  <groupId>com.foo</groupId><artifactId>picky</artifactId><version>2.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>[2.0,)</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        Dependency middle = new Dependency("com.foo:middle", VersionSelector.parse("=1.0"));
        Dependency picky = new Dependency("com.foo:picky", VersionSelector.parse(">=1.0"));
        JkBuild lib = manifest("lib", Map.of());
        JkBuild app = manifest("app", Map.of(Scope.MAIN, List.of(middle, picky)));

        Lockfile lock = lockWorkspace(tempDir, List.of(lib, app), new ArrayList<>());

        assertThat(lock.artifacts())
                .filteredOn(a -> a.packageKey().equals("com.foo:picky:jar:"))
                .extracting(Lockfile.Artifact::version)
                .containsExactly("1.0");
        assertThat(lock.artifacts()).extracting(Lockfile.Artifact::packageKey).doesNotContain("com.example:lib:jar:");
        assertThat(http.requested()).doesNotContain(MavenStub.metadataPath("com.example", "lib"));
    }

    private static JkBuild manifest(String name, Map<Scope, List<Dependency>> byScope) {
        EnumMap<Scope, List<Dependency>> copy = new EnumMap<>(Scope.class);
        copy.putAll(byScope);
        return new JkBuild(new Project("com.example", name, "0.1.0", 25), new JkBuild.Dependencies(copy));
    }
}
