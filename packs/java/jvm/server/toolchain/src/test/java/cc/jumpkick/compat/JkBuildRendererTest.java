// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.host.Platform;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.Feature;
import cc.jumpkick.model.Features;
import cc.jumpkick.model.GitRefSpec;
import cc.jumpkick.model.GitSource;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.InstallDestination;
import cc.jumpkick.model.JavacConfig;
import cc.jumpkick.model.JavadocMode;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PomMetadata;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.Profile;
import cc.jumpkick.model.Profiles;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.SourcesMode;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.Workspace;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import java.net.URI;
import java.util.EnumMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;

class JkBuildRendererTest {

    @Test
    void renders_a_minimal_project_block() {
        JkBuild model = new JkBuild(new Project("com.example", "widget", "1.0.0", 25), JkBuild.Dependencies.empty());
        String out = JkBuildRenderer.render(model);
        assertThat(out).isEqualTo("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                jdk      = { version = "25" }
                version  = 25
                """);
    }

    /** Processors run in the order they are declared (Lombok before its MapStruct binding), so they are written in it. */
    @Test
    void processors_keep_the_order_they_are_declared_in() {
        JkBuild model = JkBuildParser.parse("""
                name = "widget"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.processor-dependencies]
                zeta = "org.x:zeta:1.0"
                alpha = "org.x:alpha:1.0"

                [java.dependencies]
                zeta = "org.x:zeta:1.0"
                alpha = "org.x:alpha:1.0"
                """);

        String out = JkBuildRenderer.render(model);

        String processors = out.substring(out.indexOf("[java.processor-dependencies]"));
        assertThat(processors.indexOf("zeta")).isLessThan(processors.indexOf("alpha"));
        String main = out.substring(out.indexOf("[java.dependencies]"));
        assertThat(main.indexOf("alpha")).isLessThan(main.indexOf("zeta"));
    }

    @Test
    void a_required_patch_floor_survives_a_rewrite() {
        JkBuild parsed = JkBuildParser.parse("""
                name = "widget"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                jdk = { vendor = "corretto", version = ">=25.0.5", required = true }
                """);
        String out = JkBuildRenderer.render(parsed);
        assertThat(out).contains("jdk      = { vendor = \"corretto\", version = \">=25.0.5\", required = true }");
        assertThat(JkBuildParser.parse(out).project().jdkSpec())
                .isEqualTo(parsed.project().jdkSpec());
    }

    @Test
    void renders_the_groovy_and_scala_compilers() {
        JkBuild model = JkBuild.of(Project.builder("com.example", "widget", "1.0.0")
                .java(21)
                .groovy(VersionSelector.parse("5.1.4"))
                .scala(VersionSelector.parse("3.10.1"))
                .build());
        Project read = JkBuildParser.parse(JkBuildRenderer.render(model)).project();
        assertThat(read.groovy()).isEqualTo(VersionSelector.parse("5.1.4"));
        assertThat(read.scala()).isEqualTo(VersionSelector.parse("3.10.1"));
    }

    @Test
    void renders_application_and_native_blocks_when_set() {
        JkBuild model = JkBuild.builder(Project.builder("com.example", "widget", "1.0.0")
                        .jdkMajor(25)
                        .kotlin(VersionSelector.parse("2.5.0"))
                        .build())
                .application(new JkBuild.Application(
                        "com.example.App",
                        true,
                        false,
                        false,
                        null,
                        Map.of("com.google.common", "com.ex.shaded.guava")))
                .nativeConfig(new JkBuild.NativeConfig(
                        null,
                        null,
                        List.of(),
                        ToolchainSpec.NONE,
                        JkBuild.NativeMode.SUPPORTED,
                        JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT))
                .build();
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("kotlin   = \"2.5.0\"");
        assertThat(out).contains("[java.application]");
        assertThat(out).contains("main       = \"com.example.App\"");
        assertThat(out).contains("assembly = true");
        assertThat(out).contains("relocate = { \"com.google.common\" = \"com.ex.shaded.guava\" }");
        assertThat(out).contains("[java.native]");
        assertThat(JkBuildParser.parse(out).applicationOpt().orElseThrow().relocate())
                .containsEntry("com.google.common", "com.ex.shaded.guava");
    }

    @Test
    void renders_and_round_trips_a_suite_that_claims_by_tag() {
        DeclaredSuite integration =
                new DeclaredSuite(List.of("*IT"), List.of("integration"), List.of(), List.of("slow"));
        JkBuild model = JkBuild.builder(new Project("com.ex", "widget", "1.0.0", 25))
                .build(BuildBlock.EMPTY.withTestSuites(Map.of("integration", integration)))
                .build();

        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("\n[test.suites.integration]\ntags = [\"integration\"]\nexclude-tags = [\"slow\"]\n")
                .contains("\n[java.test.suites.integration]\nclasses = [\"*IT\"]\n");
        assertThat(JkBuildParser.parse(out).build().testSuites())
                .containsExactly(Map.entry("integration", integration));
    }

    @Test
    void renders_and_round_trips_a_suites_own_settings() {
        DeclaredSuite live = new DeclaredSuite(
                List.of(),
                List.of("live"),
                List.of(),
                List.of(),
                new SuiteSettings(Map.of("KEYCHAIN", "1"), List.of("-Xmx1g"), Map.of("mode", "live"), 90_000L),
                true);
        JkBuild model = JkBuild.builder(new Project("com.ex", "widget", "1.0.0", 25))
                .build(BuildBlock.EMPTY.withTestSuites(Map.of("live", live)))
                .build();

        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("timeout = \"90000ms\"\nexplicit = true\n");
        assertThat(JkBuildParser.parse(out).build().testSuites()).containsExactly(Map.entry("live", live));
    }

    @Test
    void renders_the_image_table_with_only_the_keys_that_are_set() {
        ImageTable image = new ImageTable(
                "eclipse-temurin:{java-major-version}-jre",
                "ex/fastcli",
                null,
                List.of(8080, 9990),
                Map.of("LANG", "C.UTF-8"),
                Map.of(),
                Map.of(),
                "ghcr.io",
                "1.0.0",
                List.of(),
                null,
                null,
                null,
                null,
                null,
                null);
        JkBuild model = JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                .image(image)
                .build();
        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains(
                        "\n[image]\nbase = \"eclipse-temurin:{java-major-version}-jre\"\nname = \"ex/fastcli\"\n"
                                + "registry = \"ghcr.io\"\ntag = \"1.0.0\"\nports = [8080, 9990]\nenv = { LANG = \"C.UTF-8\" }\n")
                .doesNotContain("user =")
                .doesNotContain("labels =");
        assertThat(JkBuildParser.parse(out).image())
                .as("the table reads back as it was written")
                .isEqualTo(image);
        assertThat(JkBuildRenderer.render(JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                        .build()))
                .as("no table for a module that builds no image")
                .doesNotContain("image]");
    }

    @Test
    void the_graal_table_round_trips_and_an_absent_one_stays_absent() {
        ToolchainSpec pin = new ToolchainSpec("", "", "mandrel", ">=25.0.2");
        String rendered = JkBuildRenderer.render(withNative(pin, null));
        assertThat(rendered).contains("graal      = { vendor = \"mandrel\", version = \">=25.0.2\", required = true }");
        assertThat(JkBuildParser.parse(rendered).nativeConfigOpt().orElseThrow().graal())
                .isEqualTo(pin);
        assertThat(JkBuildRenderer.render(withNative(ToolchainSpec.NONE, null))).doesNotContain("graal");
    }

    private static JkBuild withNative(ToolchainSpec graal, @Nullable VersionSelector metadata) {
        return JkBuild.builder(Project.builder("com.example", "widget", "1.0.0")
                        .jdkMajor(25)
                        .build())
                .nativeConfig(new JkBuild.NativeConfig(
                        null,
                        null,
                        List.of(),
                        graal,
                        JkBuild.NativeMode.SUPPORTED,
                        metadata == null ? JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT : metadata))
                .build();
    }

    /**
     * The reachability-metadata pin round-trips: eliding a value that re-parses as something else is how a rendered manifest quietly changes
     * the build. Only the parser's own default is elided.
     */
    @Test
    void metadata_repository_round_trips_and_only_the_default_is_elided() {
        JkBuild pinned = withNative(ToolchainSpec.NONE, VersionSelector.parse("1.1.4"));
        String rendered = JkBuildRenderer.render(pinned);
        assertThat(rendered).contains("metadata-repository = \"1.1.4\"");
        assertThat(JkBuildParser.parse(rendered).nativeConfigOpt().orElseThrow().metadataRepository())
                .isEqualTo(VersionSelector.parse("1.1.4"));

        JkBuild dflt = withNative(ToolchainSpec.NONE, null);
        assertThat(JkBuildRenderer.render(dflt)).doesNotContain("metadata-repository");
    }

    @Test
    void renders_description_when_set() {
        JkBuild model = new JkBuild(
                Project.builder("com.example", "widget", "1.0.0")
                        .jdkMajor(25)
                        .java(25)
                        .description("A tiny widget library.")
                        .build(),
                JkBuild.Dependencies.empty());
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("description = \"A tiny widget library.\"");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.project().description()).isEqualTo("A tiny widget library.");
    }

    @Test
    void fixtures_root_and_fixtures_edge_round_trip() {
        JkBuild model = new JkBuild(
                        Project.builder("com.example", "arch", "1.0.0").build(),
                        new JkBuild.Dependencies(Map.of(
                                Scope.TEST,
                                List.of(
                                        Dependency.workspace("infra").withFixtures(true),
                                        Dependency.workspace("support")))))
                .withBuild(BuildBlock.EMPTY.withFixtures("src/testFixtures/java"));
        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("[java.test]\nfixtures = \"src/testFixtures/java\"")
                .contains("infra = { workspace = true, fixtures = true }")
                .contains("support.workspace = true");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.build().fixtures()).isEqualTo("src/testFixtures/java");
        assertThat(reparsed.dependencies().of(Scope.TEST))
                .extracting(Dependency::library, Dependency::fixtures)
                .containsExactlyInAnyOrder(tuple("infra", true), tuple("support", false));
        assertThat(JkBuildRenderer.render(model.withBuild(BuildBlock.EMPTY.withFixtures(BuildBlock.DEFAULT_FIXTURES))))
                .contains("[java.test]\nfixtures = true");
    }

    @Test
    void m2integration_opt_out_round_trips() {
        JkBuild model = JkBuild.of(Project.builder("com.example", "widget", "1.0.0")
                .jdkMajor(25)
                .java(25)
                .m2integration(false)
                .build());
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("[java.m2]").contains("integration = false");
        assertThat(out).doesNotContain("[java.install]");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.project().m2integration()).isFalse();
        assertThat(reparsed.project().installDestination()).isNull();
    }

    @Test
    void install_destination_round_trips() {
        JkBuild model = JkBuild.of(Project.builder("com.example", "widget", "1.0.0")
                .jdkMajor(25)
                .java(25)
                .installDestination(InstallDestination.JK)
                .build());
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("[java.install]").contains("destination = \"jk\"");
        assertThat(out).doesNotContain("integration = false");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.project().installDestination()).isEqualTo(InstallDestination.JK);
        assertThat(reparsed.project().m2integration()).isTrue();
    }

    @Test
    void application_presence_alone_drives_is_application() {
        JkBuild withApplication = JkBuild.builder(Project.builder("com.example", "app", "1.0.0")
                        .jdkMajor(25)
                        .java(25)
                        .build())
                .application(new JkBuild.Application("com.example.App", false))
                .build();
        assertThat(JkBuildRenderer.render(withApplication)).contains("[java.application]");
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(withApplication)).isApplication())
                .isTrue();

        // No [java.application] at all → isApplication() false, nothing emitted.
        JkBuild lib = JkBuild.of(new Project("com.example", "lib", "1.0.0", 25));
        assertThat(JkBuildRenderer.render(lib)).doesNotContain("[java.application]");
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(lib)).isApplication())
                .isFalse();
    }

    @Test
    void renders_and_round_trips_manifest_table() {
        var manifest = new LinkedHashMap<String, String>();
        manifest.put("Implementation-Title", "jk-test-runner");
        manifest.put("Implementation-Version", "1.0.0");
        JkBuild model =
                JkBuild.of(new Project("com.example", "widget", "1.0.0", 21)).withManifest(manifest);

        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("[java.manifest]");
        assertThat(out).contains("\"Implementation-Title\" = \"jk-test-runner\"");
        assertThat(out).contains("\"Implementation-Version\" = \"1.0.0\"");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.manifest())
                .containsExactly(
                        Map.entry("Implementation-Title", "jk-test-runner"),
                        Map.entry("Implementation-Version", "1.0.0"));
    }

    @Test
    void resolve_policies_render_only_when_they_differ_from_the_defaults() {
        JkBuild plain = JkBuild.builder(
                        Project.builder("com.example", "widget", "1.0.0").build())
                .build();
        assertThat(JkBuildRenderer.render(plain)).doesNotContain("[java.resolve]");

        JkBuild floor = JkBuild.builder(
                        Project.builder("com.example", "widget", "1.0.0").build())
                .build(BuildBlock.EMPTY.withPlatformPolicy(PlatformPolicy.FLOOR))
                .build();
        String out = JkBuildRenderer.render(floor);
        assertThat(out).contains("[java.resolve]\nplatform = \"floor\"").doesNotContain("unmapped =");
        assertThat(JkBuildParser.parse(out).build().platformPolicy()).isEqualTo(PlatformPolicy.FLOOR);

        String ignoring = JkBuildRenderer.render(JkBuildParser.parse("""
                name = "widget"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.resolve]
                pom-repositories = "ignore"
                """));
        assertThat(ignoring)
                .contains("[java.resolve]\npom-repositories = \"ignore\"")
                .doesNotContain("platform =");
        assertThat(JkBuildParser.parse(ignoring).build().pomRepositories()).isEqualTo(PomRepositoriesPolicy.IGNORE);
        assertThat(ignoring).doesNotContain("lock-platforms");

        String narrowed = JkBuildRenderer.render(JkBuildParser.parse("""
                name = "widget"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.resolve]
                lock-platforms = ["linux-amd64", "darwin-arm64"]
                """));
        assertThat(narrowed).contains("[java.resolve]\nlock-platforms = [\"linux-amd64\", \"darwin-arm64\"]");
        assertThat(JkBuildParser.parse(narrowed).build().lockPlatforms())
                .containsExactly(Platform.parse("linux-amd64"), Platform.parse("darwin-arm64"));
    }

    @Test
    void test_jvm_args_and_system_properties_round_trip() {
        JkBuild model = JkBuild.builder(
                        Project.builder("com.example", "widget", "1.0.0").build())
                .build(BuildBlock.EMPTY.withTestJvm(new TestJvm(
                        List.of("-Xmx1g", "--add-opens", "java.base/java.lang=ALL-UNNAMED"),
                        new LinkedHashMap<>(Map.of("spring.profiles.active", "test")))))
                .build();

        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("[java.test]\njvm-args = [\"-Xmx1g\", \"--add-opens\", \"java.base/java.lang=ALL-UNNAMED\"]\n"
                        + "system-properties = { \"spring.profiles.active\" = \"test\" }\n");
        assertThat(JkBuildParser.parse(out).build().testJvm())
                .isEqualTo(model.build().testJvm());
    }

    @Test
    void features_profiles_javac_source_roots_and_sources_round_trip() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(new Dependency("org.postgresql:postgresql", VersionSelector.parse("42.7.4"))
                        .withOptional(true)));
        JkBuild model = JkBuild.builder(Project.builder("com.example", "widget", "1.0.0")
                        .java(21)
                        .sourcesMode(SourcesMode.ALWAYS)
                        .javadocMode(JavadocMode.STRICT)
                        .build())
                .dependencies(new JkBuild.Dependencies(byScope))
                .features(new Features(
                        Map.of("postgres", new Feature("postgres", List.of("postgresql"), List.of())), List.of()))
                .profiles(new Profiles(Map.of(
                        "preview",
                        new Profile(
                                "preview",
                                null,
                                List.of("--enable-preview"),
                                List.of("-Werror"),
                                List.of("--enable-preview"),
                                Map.of()))))
                .build(BuildBlock.EMPTY
                        .withJavac(new JavacConfig(Map.of(), List.of("-parameters")))
                        .withKotlinc(KotlincConfig.of(List.of("-opt-in=a.B"), List.of()))
                        .withExtraSrc(List.of("src/main/generated"))
                        .withTestExtraSrc(List.of("src/it/java")))
                .build();

        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("sources  = \"always\"")
                .contains("javadoc  = \"strict\"")
                .contains("[java.build]\nextra-src = [\"src/main/generated\"]")
                .contains("[java.test]\nextra-src = [\"src/it/java\"]")
                .contains("[java.javac]\nargs = [\"-parameters\"]")
                .contains(
                        "[profiles.preview.java]\njavac = [\"--enable-preview\"]\nkotlinc = [\"-Werror\"]\njvm-args = [\"--enable-preview\"]")
                .contains("[java.kotlinc]\nargs = [\"-opt-in=a.B\"]")
                .contains("[java.kotlinc.test]\nargs = []")
                .contains("[java.features.postgres]\ndeps = [\"postgresql\"]")
                .doesNotContain("[java.features]\n")
                .contains("postgresql = { group = \"org.postgresql\", version = \"42.7.4\", optional = true }")
                .doesNotContain("jdk");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.project().sourcesMode()).isEqualTo(SourcesMode.ALWAYS);
        assertThat(reparsed.project().javadocMode()).isEqualTo(JavadocMode.STRICT);
        assertThat(reparsed.build().kotlinc()).isEqualTo(model.build().kotlinc());
        assertThat(reparsed.profiles()).isEqualTo(model.profiles());
        assertThat(reparsed.build().extraSrc()).containsExactly("src/main/generated");
        assertThat(reparsed.build().testExtraSrc()).containsExactly("src/it/java");
        assertThat(reparsed.build().javac().args()).containsExactly("-parameters");
        assertThat(requireNonNull(reparsed.profiles().byName().get("preview")).javacArgs())
                .containsExactly("--enable-preview");
        assertThat(requireNonNull(reparsed.features().byName().get("postgres")).deps())
                .containsExactly("postgresql");
        assertThat(reparsed.dependencies().of(Scope.MAIN))
                .singleElement()
                .extracting(Dependency::optional)
                .isEqualTo(true);
    }

    @Test
    void renders_deps_grouped_by_scope_sorted_within() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(
                        new Dependency(
                                "org.springframework.boot:spring-boot-starter-web", VersionSelector.parse("3.4.0")),
                        new Dependency(
                                "com.fasterxml.jackson.core:jackson-databind", VersionSelector.parse("2.18.2"))));
        byScope.put(
                Scope.TEST,
                List.of(new Dependency("org.junit.jupiter:junit-jupiter", VersionSelector.parse("5.11.0"))));

        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);

        // Main scope sub-table appears before the test sub-table.
        int mainIdx = out.indexOf("[java.dependencies]");
        int testIdx = out.indexOf("[java.test-dependencies]");
        assertThat(mainIdx).isLessThan(testIdx).isGreaterThan(0);

        // One string per plain coordinate, as `jk add` writes it: the bare version for a catalog
        // name, the group:artifact:version string for any other.
        assertThat(out).contains("jackson-databind = \"com.fasterxml.jackson.core:jackson-databind:2.18.2\"");
        assertThat(out).contains("spring-boot-starter-web = \"3.4.0\"");
        assertThat(out).contains("junit-jupiter = \"5.11.0\"");

        // Within a scope, sort by short name (alphabetical): jackson before spring.
        int jacksonIdx = out.indexOf("jackson-databind");
        int springIdx = out.indexOf("spring-boot-starter-web");
        assertThat(jacksonIdx).isLessThan(springIdx);
    }

    /**
     * A platform-managed dependency the string forms can carry is a string: the word {@code
     * managed} where the handle is the catalog's name for the coordinate, the bare coordinate
     * otherwise; one with more to say stays an inline table without {@code version}. Each reparses
     * to the same edge.
     */
    @Test
    void a_platform_managed_dependency_is_a_string_where_the_string_can_carry_it() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(
                        Dependency.platformManaged(
                                "spring-boot-starter-web", "org.springframework.boot:spring-boot-starter-web"),
                        Dependency.platformManaged("web", "org.springframework.boot:spring-boot-starter-webflux"),
                        Dependency.platformManaged("guava", "com.google.guava:guava")
                                .withOptional(true)));
        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 25), new JkBuild.Dependencies(byScope));

        String out = JkBuildRenderer.render(model);

        assertThat(out)
                .contains("spring-boot-starter-web = \"managed\"\n")
                .contains("web = \"org.springframework.boot:spring-boot-starter-webflux\"\n")
                .contains("guava = { group = \"com.google.guava\", optional = true }\n");
        assertThat(JkBuildParser.parse(out).dependencies().of(Scope.MAIN))
                .extracting(
                        Dependency::library, Dependency::module, Dependency::isPlatformManaged, Dependency::optional)
                .containsExactlyInAnyOrder(
                        tuple(
                                "spring-boot-starter-web",
                                "org.springframework.boot:spring-boot-starter-web",
                                true,
                                false),
                        tuple("web", "org.springframework.boot:spring-boot-starter-webflux", true, false),
                        tuple("guava", "com.google.guava:guava", true, true));
    }

    @Test
    void git_source_renders_without_group_or_name_and_round_trips() {
        // JkBuildParser rejects `group`/`name` alongside `git` — the coordinate is pure
        // discovery from the cloned repo's own jk.toml — so the renderer must never emit them there.
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        GitSource git = GitSource.of(
                "github.com/acme/widgets", "https://github.com/acme/widgets", new GitRefSpec.Tag("v1.0.0"));
        byScope.put(Scope.MAIN, List.of(Dependency.git("widgets", "git:widgets", git)));

        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);

        assertThat(out).contains("widgets = { git = \"https://github.com/acme/widgets\", tag = \"v1.0.0\" }");
        assertThat(out).doesNotContain("group =");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.dependencies().of(Scope.MAIN)).hasSize(1);
    }

    @Test
    void renders_repositories_block_when_present() {
        JkBuild model = new JkBuild(
                new Project("com.example", "widget", "1.0.0", 21),
                JkBuild.Dependencies.empty(),
                List.of(new RepositorySpec(
                        "sonatype", URI.create("https://s01.oss.sonatype.org/content/repositories/snapshots/"))));
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("[java.repositories]");
        assertThat(out).contains("sonatype = \"https://s01.oss.sonatype.org/content/repositories/snapshots/\"");
    }

    @Test
    void renders_workspace_block() {
        JkBuild model = JkBuild.builder(new Project("com.example", "widget-parent", "1.0.0", 21))
                .workspace(new Workspace(List.of("core", "app")))
                .build();
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("[workspace]");
        assertThat(out).contains("members = [\"core\", \"app\"]");

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.isWorkspaceRoot()).isTrue();
        assertThat(requireNonNull(reparsed.workspace()).modules()).containsExactly("core", "app");
    }

    /** A workspace edge whose handle is not the sibling's name carries the sibling as {@code name}, and reparses to the same edge. */
    @Test
    void a_workspace_edge_under_another_handle_renders_the_sibling_as_name() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.TEST,
                List.of(
                        Dependency.workspace("common").withOptional(true),
                        Dependency.workspace("common")
                                .withLibrary("common-tests")
                                .withKind(DependencyKind.TESTS)
                                .withOptional(true),
                        Dependency.workspace("edqs", "org.tb.common")
                                .withLibrary("edqs-tests")
                                .withKind(DependencyKind.TESTS)));
        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("common = { workspace = true, optional = true }")
                .contains("common-tests = { workspace = true, name = \"common\", kind = \"tests\", optional = true }")
                .contains(
                        "edqs-tests = { workspace = true, name = \"edqs\", group = \"org.tb.common\", kind = \"tests\" }");
        assertThat(JkBuildParser.parse(out).dependencies().of(Scope.TEST))
                .extracting(Dependency::library, Dependency::workspaceName, Dependency::isTestsKind)
                .containsExactly(
                        tuple("common", "common", false),
                        tuple("common-tests", "common", true),
                        tuple("edqs-tests", "edqs", true));
    }

    /** A table whose manifest is not installed in this process is still written, every value as carried. */
    @Test
    void a_plugin_table_without_an_installed_manifest_is_rendered_from_its_values() {
        JkBuild model = JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                .pluginConfig(new PluginConfig("nonesuch", Map.of("spec", "api/x.yaml", "options", Map.of("a", "1"))))
                .build();
        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("[java.nonesuch]")
                .contains("spec = \"api/x.yaml\"")
                .contains("options = { a = \"1\" }");
    }

    /**
     * A table whose built-in manifest is not installed yet is rendered against the manifest the
     * engine's fetcher installs for it, so its defaults are elided the way an installed table's are.
     */
    @Test
    void a_plugin_table_installs_its_built_in_manifest_before_rendering() {
        PluginTableRegistry.missingBuiltInFetcher(table -> {
            if ("zz-lazy-render".equals(table)) {
                PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
                                [plugin]
                                id      = "zz-lazy-render"
                                table   = "zz-lazy-render"
                                version = "1.0.0"

                                [schema]
                                spec      = { type = "string", default = "api/*.yaml" }
                                generator = { type = "string", required = true }
                                """, "lazy-render-test"), null);
            }
            return null;
        });
        try {
            JkBuild model = JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                    .pluginConfig(
                            new PluginConfig("zz-lazy-render", Map.of("spec", "api/*.yaml", "generator", "spring")))
                    .build();
            String out = JkBuildRenderer.render(model);
            assertThat(out)
                    .contains("[java.zz-lazy-render]\ngenerator = \"spring\"\n")
                    .doesNotContain("spec =");
        } finally {
            PluginTableRegistry.missingBuiltInFetcher(null);
        }
    }

    /** A table of entries renders one {@code [<table>.<name>]} sub-table per entry and round-trips. */
    @Test
    void a_plugin_tables_entries_render_as_sub_tables() {
        Map<String, Object> wire = new LinkedHashMap<>();
        wire.put("tool", "com.squareup.wire:wire-compiler:5.5.1");
        wire.put("main", "com.squareup.wire.WireCompiler");
        wire.put("unpack", "io.zipkin.proto3:zipkin-proto3:1.0.0");
        wire.put("args", List.of("--proto_path=${unpacked}", "--java_out=${out}"));
        wire.put("contributes", "test-sources");
        JkBuild model = JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                .pluginConfig(new PluginConfig("generator", Map.of(PluginConfig.ENTRIES, Map.of("wire", wire))))
                .build();
        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("\n[java.generate.wire]\n")
                .contains("tool = \"com.squareup.wire:wire-compiler:5.5.1\"")
                .contains("args = [\"--proto_path=${unpacked}\", \"--java_out=${out}\"]")
                .doesNotContain("\n[java.generate]\n")
                .doesNotContain("*");
        assertThat(JkBuildParser.parse(out)
                        .pluginConfig("generator")
                        .orElseThrow()
                        .entries()
                        .get("wire"))
                .containsAllEntriesOf(wire);
    }

    @Test
    void group_qualified_workspace_edge_renders_its_group_and_round_trips() {
        var byScope = new EnumMap<Scope, List<Dependency>>(Scope.class);
        byScope.put(Scope.MAIN, List.of(Dependency.workspace("edqs", "org.tb.common")));
        JkBuild model =
                new JkBuild(new Project("org.tb", "application", "4.4.0", 25), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("edqs = { workspace = true, group = \"org.tb.common\" }");
        Dependency reparsed =
                JkBuildParser.parse(out).dependencies().of(Scope.MAIN).getFirst();
        assertThat(reparsed.workspaceGroup()).isEqualTo("org.tb.common");
        assertThat(reparsed.workspaceName()).isEqualTo("edqs");
    }

    @Test
    void workspace_tests_kind_renders_as_table() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(Dependency.workspace("lib")));
        byScope.put(Scope.TEST, List.of(Dependency.workspace("lib", DependencyKind.TESTS)));
        JkBuild model = new JkBuild(new Project("com.example", "app", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("lib.workspace = true");
        assertThat(out).contains("lib = { workspace = true, kind = \"tests\" }");
    }

    @Test
    void a_classifier_renders_in_the_inline_table_and_round_trips() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(Dependency.of("lwjgl-natives-linux", "org.lwjgl:lwjgl", VersionSelector.parse("3.3.6"))
                        .withClassifier("natives-linux")));
        JkBuild model = JkBuild.builder(new Project("com.example", "widget", "1.0.0", 25))
                .dependencies(new JkBuild.Dependencies(byScope))
                .build();

        String out = JkBuildRenderer.render(model);
        assertThat(out)
                .contains("lwjgl-natives-linux = { group = \"org.lwjgl\", name = \"lwjgl\", version = \"3.3.6\","
                        + " classifier = \"natives-linux\" }");
        assertThat(JkBuildParser.parse(out).dependencies().of(Scope.MAIN))
                .singleElement()
                .satisfies(d -> {
                    assertThat(d.classifier()).isEqualTo("natives-linux");
                    assertThat(d.packageKey()).isEqualTo("org.lwjgl:lwjgl:jar:natives-linux");
                });
    }

    @Test
    void external_tests_kind_renders_kind_key() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.TEST,
                List.of(Dependency.of("helpers", "com.acme:helpers", VersionSelector.parse("=1.2.3"))
                        .withKind(DependencyKind.TESTS)));
        JkBuild model = new JkBuild(new Project("com.example", "app", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);
        assertThat(out).contains("kind = \"tests\"");
        assertThat(out).contains("com.acme");
    }

    @Test
    void pinned_and_floating_deps_render_with_distinct_version_literals() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.MAIN,
                List.of(
                        new Dependency("com.example:pinned", VersionSelector.parse("=1.0.0")),
                        new Dependency("com.example:floating", VersionSelector.parse("^2.0.0"))));

        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 21), new JkBuild.Dependencies(byScope));
        String out = JkBuildRenderer.render(model);

        // An exact pin is the bare version, however it was spelled; a caret keeps its `^`.
        assertThat(out).contains("pinned = \"com.example:pinned:1.0.0\"");
        assertThat(out).contains("floating = \"com.example:floating:^2.0.0\"");

        // Round-trip: re-parsing yields the same selector kinds.
        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.dependencies().of(Scope.MAIN))
                .extracting(Dependency::version)
                .anyMatch(v -> v instanceof VersionSelector.Exact)
                .anyMatch(v -> v instanceof VersionSelector.Caret);
    }

    @Test
    void platform_dependencies_render_in_declaration_order_while_other_tables_sort() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(
                Scope.PLATFORM,
                List.of(
                        Dependency.of(
                                "spring-boot-dependencies",
                                "org.springframework.boot:spring-boot-dependencies",
                                VersionSelector.parse("3.5.15")),
                        Dependency.of(
                                "knife4j-dependencies",
                                "com.github.xiaoymin:knife4j-dependencies",
                                VersionSelector.parse("4.5.0"))));
        byScope.put(
                Scope.MAIN,
                List.of(
                        Dependency.of("zeta", "com.example:zeta", VersionSelector.parse("1.0")),
                        Dependency.of("alpha", "com.example:alpha", VersionSelector.parse("1.0"))));
        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 25), new JkBuild.Dependencies(byScope));

        String out = JkBuildRenderer.render(model);

        assertThat(out.indexOf("spring-boot-dependencies")).isLessThan(out.indexOf("knife4j-dependencies"));
        assertThat(out.indexOf("alpha = ")).isLessThan(out.indexOf("zeta = "));
        assertThat(JkBuildParser.parse(out).dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::library)
                .containsExactly("spring-boot-dependencies", "knife4j-dependencies");
    }

    /** A BOM listed twice (two Gradle configurations import it) renders once, so the manifest parses. */
    @Test
    void a_platform_listed_twice_renders_once() {
        Dependency bom =
                Dependency.of("jackson-bom", "com.fasterxml.jackson:jackson-bom", VersionSelector.parse("2.22.1"));
        Dependency junit = Dependency.of("junit-bom", "org.junit:junit-bom", VersionSelector.parse("6.1.3"));
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.PLATFORM, List.of(bom, junit, bom));
        JkBuild model =
                new JkBuild(new Project("com.example", "widget", "1.0.0", 25), new JkBuild.Dependencies(byScope));

        String out = JkBuildRenderer.render(model);

        assertThat(JkBuildParser.parse(out).dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::library)
                .containsExactly("jackson-bom", "junit-bom");
    }

    @Test
    void a_repository_with_groups_renders_them_and_round_trips() {
        JkBuild model = new JkBuild(
                new Project("com.example", "widget", "1.0.0", 25),
                JkBuild.Dependencies.empty(),
                List.of(new RepositorySpec(
                        "gitlab",
                        URI.create("https://gitlab.example/api/v4/projects/7/packages/maven/"),
                        null,
                        null,
                        List.of("com.acme", "com.acme.*"))));

        String out = JkBuildRenderer.render(model);

        assertThat(out).contains("groups = [\"com.acme\", \"com.acme.*\"]");
        assertThat(JkBuildParser.parse(out).repositories())
                .singleElement()
                .satisfies(r -> assertThat(r.groups()).containsExactly("com.acme", "com.acme.*"));
    }

    @Test
    void the_publish_table_renders_and_round_trips() {
        PomMetadata publish = new PomMetadata(
                "Widget",
                null,
                "https://example.com/widget",
                List.of(new PomMetadata.License("Apache-2.0", "https://www.apache.org/licenses/LICENSE-2.0")),
                List.of(new PomMetadata.Developer("ada", "Ada Lovelace", null)),
                new PomMetadata.Scm("https://github.com/example/widget", null, null),
                "releases",
                false,
                null,
                false,
                false,
                true,
                true);
        JkBuild model = new JkBuild(new Project("com.example", "widget", "1.0.0", 25), JkBuild.Dependencies.empty())
                .withPublish(publish);

        PomMetadata reparsed =
                JkBuildParser.parse(JkBuildRenderer.render(model)).publish();

        assertThat(reparsed).isEqualTo(publish);
    }

    @Test
    void output_round_trips_through_the_parser() {
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.put(Scope.MAIN, List.of(new Dependency("com.example:lib", VersionSelector.parse("1.0.0"))));
        byScope.put(
                Scope.PLATFORM,
                List.of(new Dependency(
                        "org.springframework.boot:spring-boot-dependencies", VersionSelector.parse("3.4.0"))));

        JkBuild model = new JkBuild(
                new Project("com.example", "widget", "1.0.0", 21),
                new JkBuild.Dependencies(byScope),
                List.of(new RepositorySpec(
                        "internal", URI.create("https://nexus.example.com/repository/maven-public/"))));
        String out = JkBuildRenderer.render(model);

        JkBuild reparsed = JkBuildParser.parse(out);
        assertThat(reparsed.project().group()).isEqualTo("com.example");
        assertThat(reparsed.project().name()).isEqualTo("widget");
        assertThat(reparsed.project().version()).isEqualTo("1.0.0");
        assertThat(reparsed.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("com.example:lib");
        // [java.platform-dependencies] is a first-class parser table now (spring-boot plan §3.3) —
        // rendered BOM entries survive the render → reparse round trip.
        assertThat(reparsed.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module)
                .containsExactly("org.springframework.boot:spring-boot-dependencies");
        assertThat(reparsed.repositories()).extracting(RepositorySpec::name).containsExactly("internal");
    }
}
