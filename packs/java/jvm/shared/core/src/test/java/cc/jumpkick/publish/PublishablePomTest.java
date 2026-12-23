// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.publish;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;

class PublishablePomTest {

    @Test
    void minimal_publishable_pom_has_required_fields_only() {
        JkBuild project = new JkBuild(new Project("com.example", "widget", "1.0.0", 21), JkBuild.Dependencies.empty());
        String xml = PublishablePom.render(project, null).xml();

        assertThat(xml).contains("<groupId>com.example</groupId>");
        assertThat(xml).contains("<artifactId>widget</artifactId>");
        assertThat(xml).contains("<version>1.0.0</version>");
        assertThat(xml).contains("<packaging>jar</packaging>");
        // Stripped per PRD §21.2.
        assertThat(xml).doesNotContain("<repositories>");
        assertThat(xml).doesNotContain("<build>");
        assertThat(xml).doesNotContain("<profiles>");
    }

    @Test
    void branch_git_dependency_is_skipped_for_publish() {
        // Even though a branch-tracked git dep is locked in jk-lock.toml, it's still not a stable
        // reference for external consumers of the published artifact.
        GitSource source = GitSource.of(
                "https://github.com/acme/lib", "https://github.com/acme/lib", new GitRefSpec.Branch("main"));
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(Dependency.git("lib", "com.example:lib", source)));
        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null)
                .xml();

        // No broken <version>=git</version>, no phantom dependency.
        assertThat(xml).doesNotContain("=git");
        assertThat(xml).doesNotContain("<artifactId>lib</artifactId>");
    }

    @Test
    void tests_kind_sibling_edge_is_omitted_but_external_test_jar_is_kept() {
        // jk has no test-jar packaging task, so a tests-kind edge to a workspace
        // sibling names an artifact that exists in no repository — omit it. External
        // test-jars exist upstream and stay.
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        Dependency siblingTests = Dependency.of("lib", "com.example:lib", VersionSelector.parse("=1.0.0"))
                .withKind(DependencyKind.TESTS);
        Dependency externalTests = Dependency.of("helpers", "com.acme:helpers", VersionSelector.parse("=1.2.3"))
                .withKind(DependencyKind.TESTS);
        byScope.put(Scope.TEST, List.of(siblingTests, externalTests));
        JkBuild project =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));

        String xml =
                PublishablePom.render(project, null, Set.of("com.example:lib")).xml();

        assertThat(xml).doesNotContain("<artifactId>lib</artifactId>");
        assertThat(xml).contains("<artifactId>helpers</artifactId>");
        assertThat(xml).contains("<type>test-jar</type>");
        assertThat(xml).contains("<classifier>tests</classifier>");
    }

    @Test
    void a_fixtures_edge_onto_a_sibling_never_shadows_its_main_edge() {
        // jk-plugin-sdk 0.70.0/0.70.1 shipped a POM naming jk-host twice, compile then test (its
        // `fixtures = true` test edge): Maven and jk read the last, and a plugin built on the SDK
        // lost jk-host at run time.
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(Dependency.of("host", "com.example:host", VersionSelector.parse("=1.0.0"))));
        byScope.put(
                Scope.TEST,
                List.of(Dependency.of("host", "com.example:host", VersionSelector.parse("=1.0.0"))
                        .withFixtures(true)));
        JkBuild project =
                new JkBuild(new Project("com.example", "sdk", "1.0.0", 17), new JkBuild.Dependencies(byScope));

        String xml =
                PublishablePom.render(project, null, Set.of("com.example:host")).xml();

        assertThat(xml.split("<artifactId>host</artifactId>", -1)).hasSize(2);
        String edge = xml.substring(xml.indexOf("<artifactId>host</artifactId>"));
        assertThat(edge.substring(0, edge.indexOf("</dependency>"))).doesNotContain("<scope>");
    }

    @Test
    void a_coordinate_declared_in_two_scopes_is_written_once_at_the_broader() {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.acme:lib", VersionSelector.parse("=1.0"))));
        byScope.put(Scope.TEST, List.of(new Dependency("com.acme:lib", VersionSelector.parse("=1.0"))));
        JkBuild project =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));

        String xml = PublishablePom.render(project, null, Set.of()).xml();

        assertThat(xml.split("<artifactId>lib</artifactId>", -1)).hasSize(2);
        assertThat(xml).doesNotContain("<scope>test</scope>");
    }

    /**
     * {@code [java.export-dependencies]} are compile dependencies a consumer compiles against: the POM
     * declares them at compile scope, ahead of {@code [java.dependencies]}, as Maven's first
     * declaration of a coordinate wins.
     */
    @Test
    void an_export_dependency_is_declared_at_compile_scope() {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.EXPORT, List.of(new Dependency("org.jspecify:jspecify", VersionSelector.parse("=1.0.1"))));
        byScope.put(
                Scope.MAIN,
                List.of(
                        new Dependency("com.acme:lib", VersionSelector.parse("=1.0")),
                        new Dependency("org.jspecify:jspecify", VersionSelector.parse("=1.0.1"))));
        JkBuild project =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));

        String xml = PublishablePom.render(project, null, Set.of()).xml();

        assertThat(xml)
                .contains("  <dependencies>\n    <dependency>\n      <groupId>org.jspecify</groupId>\n"
                        + "      <artifactId>jspecify</artifactId>\n      <version>1.0.1</version>\n    </dependency>\n"
                        + "    <dependency>\n      <groupId>com.acme</groupId>");
        assertThat(xml.split("<artifactId>jspecify</artifactId>", -1)).hasSize(2);
    }

    @Test
    void tests_kind_sibling_edge_survives_without_sibling_context() {
        // Without workspace context (legacy 2-arg render) behavior is unchanged.
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.TEST,
                List.of(Dependency.of("lib", "com.example:lib", VersionSelector.parse("=1.0.0"))
                        .withKind(DependencyKind.TESTS)));
        JkBuild project =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));

        assertThat(PublishablePom.render(project, null).xml()).contains("<artifactId>lib</artifactId>");
    }

    @Test
    void emits_dependency_management_for_platform_scope() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.PLATFORM,
                List.of(new Dependency(
                        "org.springframework.boot:spring-boot-dependencies", VersionSelector.parse("=3.4.0"))));

        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null)
                .xml();

        assertThat(xml).contains("<dependencyManagement>");
        assertThat(xml).contains("<scope>import</scope>");
        assertThat(xml).contains("<type>pom</type>");
    }

    @Test
    void processor_scope_is_dropped_for_publish() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.PROCESSOR,
                List.of(new Dependency("org.projectlombok:lombok", VersionSelector.parse("=1.18.30"))));
        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null)
                .xml();
        // Compile-time only; not part of the consumer-facing artifact surface.
        assertThat(xml).doesNotContain("lombok");
        // And there's definitely no <build> block.
        assertThat(xml).doesNotContain("<build>");
    }

    @Test
    void metadata_block_renders_license_developer_scm() {
        var meta = new PomMetadata(
                "widget",
                "A widget",
                "https://example.com/widget",
                List.of(new PomMetadata.License("Apache-2.0", "https://www.apache.org/licenses/LICENSE-2.0")),
                List.of(new PomMetadata.Developer("ada", "Ada Lovelace", "ada@example.com")),
                new PomMetadata.Scm("https://github.com/example/widget", null, null),
                null,
                true,
                null,
                false,
                true,
                true,
                false);

        String xml = PublishablePom.render(
                        new JkBuild(new Project("com.example", "widget", "1.0.0", 21), JkBuild.Dependencies.empty()),
                        meta)
                .xml();

        assertThat(xml).contains("<name>widget</name>");
        assertThat(xml).contains("<description>A widget</description>");
        assertThat(xml).contains("<url>https://example.com/widget</url>");
        assertThat(xml).contains("<name>Apache-2.0</name>");
        assertThat(xml).contains("<id>ada</id>");
        assertThat(xml).contains("<email>ada@example.com</email>");
        assertThat(xml).contains("<url>https://github.com/example/widget</url>");
    }

    @Test
    void project_description_is_emitted_when_metadata_omits_it() {
        Project p = Project.builder("com.example", "widget", "1.0.0")
                .jdkMajor(25)
                .java(21)
                .description("A widget from jk.toml.")
                .build();
        String xml = PublishablePom.render(new JkBuild(p, JkBuild.Dependencies.empty()), null)
                .xml();
        assertThat(xml).contains("<description>A widget from jk.toml.</description>");
    }

    @Test
    void metadata_description_overrides_project_description() {
        Project p = Project.builder("com.example", "widget", "1.0.0")
                .jdkMajor(25)
                .java(21)
                .description("from jk.toml")
                .build();
        var meta = new PomMetadata(
                null,
                "from publish call",
                null,
                List.of(),
                List.of(),
                null,
                null,
                true,
                null,
                false,
                true,
                true,
                false);
        String xml = PublishablePom.render(new JkBuild(p, JkBuild.Dependencies.empty()), meta)
                .xml();
        assertThat(xml).contains("<description>from publish call</description>");
        assertThat(xml).doesNotContain("from jk.toml");
    }

    @Test
    void standard_scopes_carry_their_maven_scope_tags() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("g:main", VersionSelector.parse("=1"))));
        byScope.put(Scope.RUNTIME, List.of(new Dependency("g:rt", VersionSelector.parse("=1"))));
        byScope.put(Scope.PROVIDED, List.of(new Dependency("g:prov", VersionSelector.parse("=1"))));
        byScope.put(Scope.TEST, List.of(new Dependency("g:test", VersionSelector.parse("=1"))));

        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null)
                .xml();

        // MAIN → compile (no <scope> tag, Maven default).
        assertThat(xml).contains("""
                    <dependency>
                      <groupId>g</groupId>
                      <artifactId>main</artifactId>
                      <version>1</version>
                    </dependency>
                """);
        assertThat(xml).contains("<scope>runtime</scope>");
        assertThat(xml).contains("<scope>provided</scope>");
        assertThat(xml).contains("<scope>test</scope>");
    }

    @Test
    void lock_pins_win_over_latest_selectors() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.acme:lib", VersionSelector.parse("latest"))));
        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null,
                        Set.of(),
                        Map.of("com.acme:lib", "9.9.9"))
                .xml();
        assertThat(xml).contains("<artifactId>lib</artifactId>");
        assertThat(xml).contains("<version>9.9.9</version>");
        assertThat(xml).doesNotContain("LATEST");
    }

    @Test
    void the_locked_closure_is_managed_beside_the_platform_imports() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.acme:lib", VersionSelector.parse("^1.0"))));
        byScope.put(Scope.PLATFORM, List.of(new Dependency("org.example:bom", VersionSelector.parse("=2.0"))));
        List<Coordinate> closure = List.of(
                Coordinate.of("com.acme", "lib", "1.4"),
                Coordinate.of("com.acme", "leaf", "3.0"),
                new Coordinate("io.netty", "netty-native", "4.2.0", "linux-x86_64", "jar"),
                new Coordinate("androidx.core", "core", "1.17.0", null, "aar"));

        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null,
                        Set.of(),
                        Map.of("com.acme:lib", "1.4"),
                        closure)
                .xml();

        String managed = xml.substring(xml.indexOf("<dependencyManagement>"), xml.indexOf("</dependencyManagement>"));
        assertThat(managed).contains("<artifactId>bom</artifactId>").contains("<scope>import</scope>");
        assertThat(managed)
                .contains("<artifactId>lib</artifactId>\n        <version>1.4</version>")
                .contains("<artifactId>leaf</artifactId>\n        <version>3.0</version>")
                .contains("<artifactId>netty-native</artifactId>\n        <version>4.2.0</version>\n"
                        + "        <classifier>linux-x86_64</classifier>")
                .contains("<artifactId>core</artifactId>\n        <version>1.17.0</version>\n"
                        + "        <type>aar</type>");
        // The declarations themselves are unchanged: the closure manages, it does not declare.
        String declared = xml.substring(xml.indexOf("<dependencies>", xml.indexOf("</dependencyManagement>")));
        assertThat(declared).contains("<artifactId>lib</artifactId>").doesNotContain("<artifactId>leaf</artifactId>");
    }

    @Test
    void an_empty_closure_writes_no_dependency_management_without_platforms() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.acme:lib", VersionSelector.parse("=1.0"))));
        String xml = PublishablePom.render(
                        new JkBuild(
                                new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope)),
                        null,
                        Set.of(),
                        Map.of(),
                        List.of())
                .xml();
        assertThat(xml).doesNotContain("<dependencyManagement>");
    }
}
