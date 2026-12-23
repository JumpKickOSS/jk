// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.http.Http;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import cc.jumpkick.testing.LoopbackHttp;
import cc.jumpkick.testing.MavenStub;
import java.io.IOException;
import java.nio.file.Path;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.junit.jupiter.api.io.TempDir;

/**
 * BOM-driven resolution end-to-end through {@link LockOrchestrator}:
 *
 * <ul>
 *   <li>A platform BOM dep collected from {@code [java.dependencies.platform]} contributes constraints
 *       to the resolver.
 *   <li>Two BOMs with conflicting constraints on the same coord surface a diagnostic listing both
 *       BOM coords.
 *   <li>Coords pinned by a BOM get a {@code pinned-by} field in the resulting {@link
 *       Lockfile.Artifact}.
 * </ul>
 */
class LockOrchestratorBomTest {

    @RegisterExtension
    final LoopbackHttp http = new LoopbackHttp();

    private final MavenStub upstream = new MavenStub(http);

    @BeforeEach
    void start() throws IOException {
        serveJUnitDefaults();
    }

    /**
     * jk injects latest-stable JUnit into every project's TEST scope, so the mock repo must offer a
     * resolvable version of those coords for any lock.
     */
    private void serveJUnitDefaults() {
        upstream.leaf("org.junit.jupiter", "junit-jupiter", "6.1.0");
        upstream.leaf("org.junit.platform", "junit-platform-launcher", "6.1.0");
    }

    @Test
    void a_plugin_implied_bom_no_repository_has_names_the_table(@TempDir Path tempDir) {
        JkBuild project = jkBuildWithPlatformDeps(
                Dependency.of("quarkus-bom", "io.quarkus.platform:quarkus-bom", VersionSelector.parse("=999-SNAPSHOT"))
                        .withImpliedBy("quarkus"));

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        assertThatThrownBy(() -> orchestrator.lock(project, "test"))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("`[java.quarkus] version`")
                .hasMessageContaining("io.quarkus.platform:quarkus-bom:999-SNAPSHOT")
                .hasMessageContaining("no declared repository")
                .hasMessageContaining("POM not found in any declared repo");
    }

    @Test
    void a_declared_bom_no_repository_has_stays_a_missing_pom(@TempDir Path tempDir) {
        JkBuild project =
                jkBuildWithPlatformDeps(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("=1.0")));

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        assertThatThrownBy(() -> orchestrator.lock(project, "test"))
                .isInstanceOf(MavenRepo.ArtifactNotFoundException.class)
                .hasMessageContaining("POM not found in any declared repo: org.example:the-bom:1.0");
    }

    @Test
    void platform_bom_pins_lockfile_package(@TempDir Path tempDir) throws Exception {
        upstream.pom("org.example", "the-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        // widget metadata advertises higher versions, but BOM pins 1.0.
        upstream.metadata("com.foo", "widget", "1.0", "2.0");
        upstream.pom("com.foo", "widget", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                </project>
                """);
        upstream.jar("com.foo", "widget", "1.0");

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM, List.of(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("=1.0"))),
                Scope.MAIN,
                        List.of(
                                // A floor on the main dep — let the BOM pin it.
                                new Dependency("com.foo:widget", VersionSelector.parse("^1.0")))));

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        Lockfile lock = orchestrator.lock(project, "test");

        Lockfile.Artifact widget = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:widget:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(widget.version()).isEqualTo("1.0");
        assertThat(widget.pinnedBy()).isEqualTo("org.example:the-bom:1.0");
    }

    @Test
    void platform_bom_enforces_managed_pin_on_transitive_edges(@TempDir Path tempDir) throws Exception {
        // GAs in the platform map use the BOM pin on POM edges (enforced), not a lift to the
        // highest metadata release. Unmapped bare edges are also exact under a platform.
        upstream.pom("org.example", "the-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>leaf</artifactId>
                        <version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.metadata("com.foo", "middle", "1.0");
        upstream.metadata("com.foo", "leaf", "1.0", "1.5", "2.0");
        upstream.pom("com.foo", "middle", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>middle</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.5</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "middle", "1.0");
        upstream.pom("com.foo", "leaf", "1.0", leafVersioned("leaf", "1.0"));
        upstream.jar("com.foo", "leaf", "1.0");
        upstream.pom("com.foo", "leaf", "1.5", leafVersioned("leaf", "1.5"));
        upstream.jar("com.foo", "leaf", "1.5");
        upstream.pom("com.foo", "leaf", "2.0", leafVersioned("leaf", "2.0"));
        upstream.jar("com.foo", "leaf", "2.0");

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM, List.of(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("=1.0"))),
                Scope.MAIN, List.of(new Dependency("com.foo:middle", VersionSelector.parse("=1.0")))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact leafArt = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:leaf:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(leafArt.version()).isEqualTo("1.0");
    }

    /** A conflict on a version the BOM pins names the BOM, in the text and in the typed conflict. */
    @Test
    void a_conflict_on_a_bom_pinned_edge_names_the_bom(@TempDir Path tempDir) {
        upstream.pom("org.example", "the-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>leaf</artifactId>
                        <version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.metadata("com.foo", "middle", "1.0");
        upstream.metadata("com.foo", "leaf", "1.0", "1.5");
        upstream.pom("com.foo", "middle", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>middle</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.5</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "middle", "1.0");
        upstream.pom("com.foo", "leaf", "1.0", leafVersioned("leaf", "1.0"));
        upstream.jar("com.foo", "leaf", "1.0");
        upstream.pom("com.foo", "leaf", "1.5", leafVersioned("leaf", "1.5"));
        upstream.jar("com.foo", "leaf", "1.5");

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM,
                List.of(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("=1.0"))),
                Scope.MAIN,
                List.of(
                        new Dependency("com.foo:middle", VersionSelector.parse("=1.0")),
                        new Dependency("com.foo:leaf", VersionSelector.parse("^1.5")))));

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        assertThatThrownBy(() -> orchestrator.lock(project, "test"))
                .isInstanceOfSatisfying(UnsatisfiableException.class, e -> {
                    assertThat(e.getMessage())
                            .contains(
                                    "com.foo:middle 1.0 depends on com.foo:leaf 1.0 (pinned by org.example:the-bom:1.0)");
                    assertThat(e.conflict().facts())
                            .filteredOn(f -> "com.foo:middle".equals(f.from()))
                            .extracting(f -> f.pinnedBy())
                            .containsExactly("org.example:the-bom:1.0");
                });
    }

    @Test
    void platform_bom_own_entry_beats_the_bom_it_imports_on_transitive_edges(@TempDir Path tempDir) throws Exception {
        // The platform declares leaf 2.22 itself and imports a BOM that manages leaf 2.21. Maven
        // gives the platform's own entry precedence, so 2.22 is the managed version that lands on
        // middle's edge, over the 2.21 import and over the 2.23 the repository also advertises.
        upstream.pom("org.example", "inner-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>inner-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>2.21</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.pom("org.example", "platform", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>platform</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>2.22</version>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>inner-bom</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.metadata("com.foo", "middle", "1.0");
        upstream.metadata("com.foo", "leaf", "2.21", "2.22", "2.23");
        upstream.pom("com.foo", "middle", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>middle</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>2.22</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "middle", "1.0");
        for (String v : List.of("2.21", "2.22", "2.23")) {
            upstream.pom("com.foo", "leaf", v, leafVersioned("leaf", v));
            upstream.jar("com.foo", "leaf", v);
        }

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM,
                        List.of(Dependency.of("platform", "org.example:platform", VersionSelector.parse("=1.0"))),
                Scope.MAIN, List.of(new Dependency("com.foo:middle", VersionSelector.parse("=1.0")))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact leafArt = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:leaf:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(leafArt.version()).isEqualTo("2.22");
        assertThat(leafArt.pinnedBy()).isEqualTo("org.example:platform:1.0");
    }

    @Test
    void a_boms_classified_variants_do_not_contradict_its_own_plain_entry(@TempDir Path tempDir) throws Exception {
        // The platform manages leaf 2.0 itself; the BOM it imports manages leaf's linux-x86_64
        // classifier at 1.5. Maven keeps both (they are different keys); the platform map is per
        // module, so the plain entry is leaf's version and no conflict is raised.
        upstream.pom("org.example", "inner-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>inner-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.5</version>
                        <classifier>linux-x86_64</classifier>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.pom("org.example", "platform", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>platform</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>2.0</version>
                      </dependency>
                      <dependency>
                        <groupId>org.example</groupId><artifactId>inner-bom</artifactId><version>1.0</version>
                        <type>pom</type><scope>import</scope>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.metadata("com.foo", "middle", "1.0");
        upstream.metadata("com.foo", "leaf", "1.5", "2.0");
        upstream.pom("com.foo", "middle", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>middle</artifactId>
                  <version>1.0</version>
                  <dependencies>
                    <dependency>
                      <groupId>com.foo</groupId><artifactId>leaf</artifactId><version>1.5</version>
                    </dependency>
                  </dependencies>
                </project>
                """);
        upstream.jar("com.foo", "middle", "1.0");
        for (String v : List.of("1.5", "2.0")) {
            upstream.pom("com.foo", "leaf", v, leafVersioned("leaf", v));
            upstream.jar("com.foo", "leaf", v);
        }

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM,
                        List.of(Dependency.of("platform", "org.example:platform", VersionSelector.parse("=1.0"))),
                Scope.MAIN, List.of(new Dependency("com.foo:middle", VersionSelector.parse("=1.0")))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact leafArt = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:leaf:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(leafArt.version()).isEqualTo("2.0");
        assertThat(leafArt.pinnedBy()).isEqualTo("org.example:platform:1.0");
    }

    @Test
    void platform_managed_versionless_root_resolves_through_the_bom(@TempDir Path tempDir) throws Exception {
        // The Spring Boot flow: import spring-boot-dependencies, declare starters with
        // NO version at all (spring-boot plan §3.1) — the BOM supplies the pin.
        upstream.pom("org.example", "the-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.pom("com.foo", "widget", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>widget</artifactId>
                  <version>1.0</version>
                </project>
                """);
        upstream.jar("com.foo", "widget", "1.0");

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM, List.of(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("=1.0"))),
                Scope.MAIN, List.of(Dependency.platformManaged("widget", "com.foo:widget"))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact widget = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:widget:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(widget.version()).isEqualTo("1.0");
    }

    @Test
    void platform_managed_dep_with_no_bom_covering_it_errors_with_the_fix(@TempDir Path tempDir) {
        JkBuild project =
                jkBuildWithDeps(Map.of(Scope.MAIN, List.of(Dependency.platformManaged("widget", "com.foo:widget"))));
        org.assertj.core.api.Assertions.assertThatThrownBy(
                        () -> new LockOrchestrator(repoGroup(tempDir)).lock(project, "test"))
                .hasMessageContaining("has no version and no platform BOM manages it");
    }

    @Test
    void processor_scope_dependency_is_resolved_and_tagged_processor(@TempDir Path tempDir) throws Exception {
        upstream.metadata("com.foo", "proc", "1.0");
        upstream.pom("com.foo", "proc", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>proc</artifactId>
                  <version>1.0</version>
                </project>
                """);
        upstream.jar("com.foo", "proc", "1.0");

        JkBuild project = jkBuildWithDeps(
                Map.of(Scope.PROCESSOR, List.of(new Dependency("com.foo:proc", VersionSelector.parse("1.0")))));

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        Lockfile lock = orchestrator.lock(project, "test");

        Lockfile.Artifact proc = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:proc:jar:"))
                .findFirst()
                .orElseThrow(); // would be absent if PROCESSOR were dropped in resolution
        assertThat(proc.scopes()).contains(Scope.PROCESSOR);
    }

    @Test
    void optional_dep_is_withheld_until_a_feature_activates_it(@TempDir Path tempDir) throws Exception {
        upstream.metadata("com.foo", "core", "1.0");
        upstream.pom("com.foo", "core", "1.0", leaf("core"));
        upstream.jar("com.foo", "core", "1.0");
        upstream.metadata("com.foo", "extra", "1.0");
        upstream.pom("com.foo", "extra", "1.0", leaf("extra"));
        upstream.jar("com.foo", "extra", "1.0");

        // `extra` is optional; the `with-extra` feature (a default) names it.
        Dependency core = new Dependency("com.foo:core", VersionSelector.parse("1.0"));
        Dependency extra =
                new Dependency("com.foo:extra", VersionSelector.parse("1.0")).withOptional(true); // library = "extra"
        Features features = new Features(
                Map.of("with-extra", new Feature("with-extra", List.of("extra"), List.of())), List.of("with-extra"));
        JkBuild project = jkBuildWithFeatures(
                new JkBuild.Dependencies(new EnumMap<>(Map.of(Scope.MAIN, List.of(core, extra)))), features);

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));

        // No features, no defaults → the optional dep stays out of the lock.
        Lockfile withoutFeature = orchestrator.lock(project, "test", List.of(), false);
        assertThat(modules(withoutFeature)).contains("com.foo:core:jar:").doesNotContain("com.foo:extra:jar:");

        // Defaults on → the feature pulls the optional dep in.
        Lockfile withFeature = orchestrator.lock(project, "test");
        assertThat(modules(withFeature)).contains("com.foo:core:jar:", "com.foo:extra:jar:");
    }

    @Test
    void feature_naming_a_non_optional_dep_is_an_error(@TempDir Path tempDir) {
        // `core` is a normal (non-optional) dep; a feature referencing it is a
        // config error — most likely a forgotten `optional = true`.
        Dependency core = new Dependency("com.foo:core", VersionSelector.parse("1.0"));
        Features features = new Features(Map.of("x", new Feature("x", List.of("core"), List.of())), List.of("x"));
        JkBuild project = jkBuildWithFeatures(
                new JkBuild.Dependencies(new EnumMap<>(Map.of(Scope.MAIN, List.of(core)))), features);

        LockOrchestrator orchestrator = new LockOrchestrator(repoGroup(tempDir));
        assertThatThrownBy(() -> orchestrator.lock(project, "test"))
                .isInstanceOf(IllegalArgumentException.class)
                .hasMessageContaining("is not optional; add `optional = true`");
    }

    private static JkBuild jkBuildWithFeatures(JkBuild.Dependencies deps, Features features) {
        return JkBuild.builder(new Project("com.example", "test", "0.1.0", 25))
                .dependencies(deps)
                .features(features)
                .build();
    }

    private static List<String> modules(Lockfile lock) {
        return lock.artifacts().stream().map(Lockfile.Artifact::packageKey).toList();
    }

    @Test
    void declared_dep_with_pom_but_no_jar_fails_lock(@TempDir Path tempDir) {
        // POM resolves, jar 404s → lock must fail (not write a checksum-less row).
        // servePath only (not servePom) so no auto-jar is registered.
        upstream.metadata("com.foo", "ghost", "1.0");
        upstream.text("/com/foo/ghost/1.0/ghost-1.0.pom", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>ghost</artifactId>
                  <version>1.0</version>
                </project>
                """);

        JkBuild project = jkBuildWithDeps(
                Map.of(Scope.MAIN, List.of(new Dependency("com.foo:ghost", VersionSelector.parse("=1.0")))));

        assertThatThrownBy(() -> new LockOrchestrator(repoGroup(tempDir)).lock(project, "test"))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageContaining("artifact com.foo:ghost:1.0 not found")
                .hasMessageContaining("com.foo:ghost:1.0")
                .hasMessageContaining("ghost-1.0.jar")
                .hasMessageContaining("tried:");
    }

    @Test
    void packaging_pom_declared_dep_locks_without_artifact(@TempDir Path tempDir) throws Exception {
        // packaging=pom aggregators / BOM-shaped modules legitimately have no jar.
        upstream.metadata("com.foo", "aggregator", "1.0");
        upstream.pom("com.foo", "aggregator", "1.0", """
                <project>
                  <groupId>com.foo</groupId>
                  <artifactId>aggregator</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                </project>
                """);

        JkBuild project = jkBuildWithDeps(
                Map.of(Scope.MAIN, List.of(new Dependency("com.foo:aggregator", VersionSelector.parse("=1.0")))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact row = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("com.foo:aggregator:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(row.checksum()).isNull();
    }

    @Test
    void caret_platform_bom_loads_management_from_highest_matching_release(@TempDir Path tempDir) throws Exception {
        // version = "1.0" (caret) must use 1.5's dependencyManagement, not the 1.0 anchor.
        upstream.metadata("org.example", "the-bom", "1.0", "1.5");
        upstream.pom("org.example", "the-bom", "1.0", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.0</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.0</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.pom("org.example", "the-bom", "1.5", """
                <project>
                  <groupId>org.example</groupId>
                  <artifactId>the-bom</artifactId>
                  <version>1.5</version>
                  <packaging>pom</packaging>
                  <dependencyManagement>
                    <dependencies>
                      <dependency>
                        <groupId>com.foo</groupId>
                        <artifactId>widget</artifactId>
                        <version>1.5</version>
                      </dependency>
                    </dependencies>
                  </dependencyManagement>
                </project>
                """);
        upstream.metadata("com.foo", "widget", "1.0", "1.5");
        upstream.pom("com.foo", "widget", "1.0", leafVersioned("widget", "1.0"));
        upstream.pom("com.foo", "widget", "1.5", leafVersioned("widget", "1.5"));

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.PLATFORM,
                List.of(Dependency.of("the-bom", "org.example:the-bom", VersionSelector.parse("^1.0"))),
                Scope.MAIN,
                List.of(new Dependency("com.foo:widget", VersionSelector.parse("^1.0")))));

        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");
        Lockfile.Artifact widget = lock.artifacts().stream()
                .filter(a -> a.packageKey().equals("com.foo:widget:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(widget.version()).isEqualTo("1.5");
        assertThat(widget.pinnedBy()).contains("1.5");
    }

    @Test
    void empty_test_scope_defaults_to_latest_stable_junit(@TempDir Path tempDir) throws Exception {
        // No dependencies at all — jk still defaults the test framework.
        JkBuild project = jkBuildWithDeps(Map.of());
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");

        Lockfile.Artifact jupiter = lock.artifacts().stream()
                .filter(p -> p.packageKey().equals("org.junit.jupiter:junit-jupiter:jar:"))
                .findFirst()
                .orElseThrow();
        assertThat(jupiter.version()).isEqualTo("6.1.0"); // latest stable the repo offers
        assertThat(jupiter.scopes()).contains(Scope.TEST);
        assertThat(lock.artifacts())
                .anyMatch(p -> p.packageKey().equals("org.junit.platform:junit-platform-launcher:jar:"));
    }

    @Test
    void user_declared_junit_version_wins_over_default(@TempDir Path tempDir) throws Exception {
        // The user pins an older JUnit; the default must not override it.
        upstream.metadata("org.junit.jupiter", "junit-jupiter", "5.10.0", "6.1.0");
        upstream.pom(
                "org.junit.jupiter",
                "junit-jupiter",
                "5.10.0",
                "<project><groupId>org.junit.jupiter</groupId>"
                        + "<artifactId>junit-jupiter</artifactId><version>5.10.0</version></project>");
        upstream.jar("org.junit.jupiter", "junit-jupiter", "5.10.0");
        // Jupiter 5.10.0 ships with Platform 1.10.0; the launcher follows the declared line.
        upstream.metadata("org.junit.platform", "junit-platform-launcher", "1.10.0", "6.1.0");
        upstream.pom(
                "org.junit.platform",
                "junit-platform-launcher",
                "1.10.0",
                "<project><groupId>org.junit.platform</groupId>"
                        + "<artifactId>junit-platform-launcher</artifactId><version>1.10.0</version></project>");
        upstream.jar("org.junit.platform", "junit-platform-launcher", "1.10.0");

        JkBuild project = jkBuildWithDeps(Map.of(
                Scope.TEST,
                List.of(new Dependency("org.junit.jupiter:junit-jupiter", VersionSelector.parse("=5.10.0")))));
        Lockfile lock = new LockOrchestrator(repoGroup(tempDir)).lock(project, "test");

        assertThat(version(lock, "org.junit.jupiter:junit-jupiter:jar:")).isEqualTo("5.10.0");
        assertThat(version(lock, "org.junit.platform:junit-platform-launcher:jar:"))
                .as("the injected launcher rides the declared Jupiter's Platform line")
                .isEqualTo("1.10.0");
    }

    private static String version(Lockfile lock, String packageKey) {
        return lock.artifacts().stream()
                .filter(p -> p.packageKey().equals(packageKey))
                .findFirst()
                .orElseThrow()
                .version();
    }

    private static String leaf(String artifact) {
        return leafVersioned(artifact, "1.0");
    }

    private static String leafVersioned(String artifact, String version) {
        return "<project><groupId>com.foo</groupId><artifactId>"
                + artifact
                + "</artifactId><version>"
                + version
                + "</version></project>";
    }

    private RepoGroup repoGroup(Path tempDir) {
        Cas cas = new Cas(tempDir.resolve("cache"));
        return RepoGroup.of(new MavenRepo("local", http.base(), new Http(), cas));
    }

    private static JkBuild jkBuildWithPlatformDeps(Dependency... platformDeps) {
        return jkBuildWithDeps(Map.of(Scope.PLATFORM, List.of(platformDeps)));
    }

    private static JkBuild jkBuildWithDeps(Map<Scope, List<Dependency>> byScope) {
        EnumMap<Scope, List<Dependency>> copy = new EnumMap<>(Scope.class);
        copy.putAll(byScope);
        JkBuild.Dependencies deps = new JkBuild.Dependencies(copy);
        return new JkBuild(new Project("com.example", "test", "0.1.0", 25), deps);
    }
}
