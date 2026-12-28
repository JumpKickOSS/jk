// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;
import static org.assertj.core.api.Assertions.entry;
import static org.assertj.core.groups.Tuple.tuple;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Project;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.tomlj.Toml;

/** The declarative-contribution layer (build-plugins P2), driven through the real spring-boot manifest. */
class PluginContributionsTest {

    private static JkBuild boot(String extra) {
        return JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.spring-boot]
                version = "4.0.0"
                """ + extra);
    }

    // ---- [[contribute.platform-dependency]] — the BOM acceptance ------------------------------

    @Test
    void bom_injects_with_interpolated_config_version() {
        JkBuild build = boot("");
        assertThat(build.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module, d -> d.version().raw())
                .containsExactly(tuple("org.springframework.boot:spring-boot-dependencies", "4.0.0"));
        // The contribution lands as written: `version = "4.0.0"` is that BOM release.
        assertThat(build.dependencies().of(Scope.PLATFORM).getFirst().version())
                .isInstanceOf(VersionSelector.Exact.class);
    }

    @Test
    void a_caret_config_version_floats_the_bom_within_the_line() {
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.spring-boot]
                version = "^4"
                """);
        assertThat(build.dependencies().of(Scope.PLATFORM).getFirst().version())
                .isEqualTo(new VersionSelector.Caret("^4", "4"));
    }

    @Test
    void user_declared_bom_wins_over_the_contribution() {
        JkBuild build = boot("""
                [java.platform-dependencies]
                boot-bom = { group = "org.springframework.boot", name = "spring-boot-dependencies", version = "3.9.9" }
                """);
        assertThat(build.dependencies().of(Scope.PLATFORM)).hasSize(1);
        assertThat(build.dependencies().of(Scope.PLATFORM).getFirst().version().raw())
                .contains("3.9.9");
    }

    /** {@code platform = false}: no Boot BOM, and the loader is the version the table names. */
    @Test
    void platform_false_imports_no_bom_and_the_loader_is_the_written_version() {
        JkBuild build = boot("platform = false\n");
        assertThat(build.dependencies().of(Scope.PLATFORM)).isEmpty();
        assertThat(PluginContributions.packagerDependencies(build, Path.of("."), BOOT_LOCKED_AT_4_1_1))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("4.0.0");
    }

    // ---- [[contribute.compiler-args]] ----------------------------------------------------------

    @Test
    void boot_contributes_parameters_for_both_compilers() {
        JkBuild build = boot("");
        assertThat(PluginContributions.javacArgs(build, null, Set.of())).containsExactly("-parameters");
        assertThat(PluginContributions.kotlinArgs(build, null, Set.of())).containsExactly("-java-parameters");
    }

    @Test
    void non_boot_project_contributes_nothing() {
        JkBuild build = JkBuildParser.parse("""
                name = "plain"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                """);
        assertThat(PluginContributions.javacArgs(build, null, Set.of())).isEmpty();
        assertThat(PluginContributions.kotlinPlugins(build, null, "2.3.0", Set.of()))
                .isEmpty();
        assertThat(build.dependencies().of(Scope.PLATFORM)).isEmpty();
    }

    // ---- [[contribute.kotlin-plugin]] — the noarg classpath-has acceptance --------------------

    @Test
    void allopen_always_contributes_and_noarg_keys_on_jpa_classpath() {
        JkBuild build = boot("");

        var withoutJpa = PluginContributions.kotlinPlugins(build, null, "2.3.0", Set.of());
        assertThat(withoutJpa)
                .extracting(PluginContributions.KotlinPluginUse::id)
                .containsExactly("org.jetbrains.kotlin.allopen");

        var withJpa = PluginContributions.kotlinPlugins(
                build, null, "2.3.0", Set.of("jakarta.persistence:jakarta.persistence-api"));
        assertThat(withJpa)
                .extracting(PluginContributions.KotlinPluginUse::id)
                .containsExactly("org.jetbrains.kotlin.allopen", "org.jetbrains.kotlin.noarg");

        var noarg = withJpa.get(1);
        assertThat(noarg.group()).isEqualTo("org.jetbrains.kotlin");
        assertThat(noarg.artifact()).isEqualTo("kotlin-noarg-compiler-plugin-embeddable");
        assertThat(noarg.version()).isEqualTo("2.3.0"); // ${kotlin.version} interpolated
        assertThat(noarg.options()).containsExactly("preset=jpa");
    }

    // ---- the grails manifest: groovy compiler lane + source roots -----------------------------

    private static JkBuild grails(String extra) {
        return JkBuildParser.parse("""
                name = "gapp"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                groovy = "5.0.7"

                [java.grails]
                version = "8.0.0"
                """ + extra);
    }

    @Test
    void grails_injects_the_apache_bom_and_parameter_args() {
        JkBuild build = grails("");
        assertThat(build.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module, d -> d.version().raw())
                .containsExactly(tuple("org.apache.grails:grails-bom", "8.0.0"));
        assertThat(PluginContributions.javacArgs(build, null, Set.of())).containsExactly("-parameters");
        assertThat(PluginContributions.groovyArgs(build, null, Set.of())).containsExactly("--parameters");
        assertThat(PluginContributions.kotlinArgs(build, null, Set.of())).isEmpty();
    }

    @Test
    void grails_contributes_the_grails_app_roots() {
        assertThat(PluginContributions.sourceRoots(grails(""), null))
                .containsExactly(
                        new PluginContributions.SourceRoot("grails-app/domain", false, false),
                        new PluginContributions.SourceRoot("grails-app/controllers", false, false),
                        new PluginContributions.SourceRoot("grails-app/services", false, false),
                        new PluginContributions.SourceRoot("grails-app/taglib", false, false),
                        new PluginContributions.SourceRoot("grails-app/init", false, false),
                        new PluginContributions.SourceRoot("grails-app/jobs", false, false),
                        new PluginContributions.SourceRoot("grails-app/conf", true, false),
                        new PluginContributions.SourceRoot("grails-app/i18n", true, false),
                        new PluginContributions.SourceRoot("grails-app/views", true, false));
        assertThat(PluginContributions.sourceRoots(boot(""), null)).isEmpty();
    }

    // ---- [[contribute.source-roots]] parse validation ------------------------------------------

    @Test
    void source_roots_reject_absolute_escaping_or_untyped_dirs() {
        String base = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.source-roots]]
                %s
                """;
        assertThatThrownBy(() ->
                        PluginDescriptors.parse(base.formatted("dir = \"/abs/path\"\nkind = \"source\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must be module-relative");
        assertThatThrownBy(() ->
                        PluginDescriptors.parse(base.formatted("dir = \"../outside\"\nkind = \"source\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must not escape the module");
        assertThatThrownBy(() ->
                        PluginDescriptors.parse(base.formatted("dir = \"a/../../b\"\nkind = \"source\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must not escape the module");
        assertThatThrownBy(() -> PluginDescriptors.parse(base.formatted("dir = \"grails-app/domain\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("kind must be \"source\" or \"resource\"");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("dir = \"x\"\nkind = \"source\"\nwhen = { classpath-has = \"a:b\" }"), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("classpath-has cannot gate a source-root");
    }

    @Test
    void source_roots_parse_dir_kind_and_condition() {
        var parsed = PluginDescriptors.parse("""
                [plugin]
                id = "p"
                table = "p"

                [[contribute.source-roots]]
                dir = "extra/src"
                kind = "source"

                [[contribute.source-roots]]
                dir = "extra/res"
                kind = "resource"
                when = { native-declared = true }
                """, "p.toml");
        assertThat(parsed.contributions().sourceRoots())
                .containsExactly(
                        new PluginDescriptor.SourceRoot("extra/src", false, false, null),
                        new PluginDescriptor.SourceRoot(
                                "extra/res", true, false, new PluginDescriptor.Condition.NativeDeclared()));
    }

    @Test
    void a_source_root_a_plugin_generates_is_marked_generated() {
        var parsed = PluginDescriptors.parse("""
                [plugin]
                id = "p"
                table = "p"

                [[contribute.source-roots]]
                dir = "src/generated/java"
                kind = "source"
                generated = true
                """, "p.toml");
        assertThat(parsed.contributions().sourceRoots())
                .containsExactly(new PluginDescriptor.SourceRoot("src/generated/java", false, true, null));
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [[contribute.source-roots]]
                        dir = "g"
                        kind = "source"
                        generated = "yes"
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("generated must be true or false");
    }

    // ---- [[contribute.command-dependency]] — the command-only tool lane ------------------------

    @Test
    void command_dependencies_parse_into_their_own_lane() {
        var parsed = PluginDescriptors.parse("""
                [plugin]
                id = "p"
                table = "p"

                [[contribute.step-dependency]]
                artifact = "aapt2"
                coordinate = "com.acme:aapt2:1.0.0"

                [[contribute.command-dependency]]
                artifact = "adb"
                sdk-component = "platform-tools"
                sdk-path = "platform-tools/adb"

                [[contribute.command-dependency]]
                artifact = "helper"
                coordinate = "com.acme:helper:1.0.0"
                """, "p.toml");
        assertThat(parsed.contributions().stepDependencies())
                .extracting(PluginDescriptor.StepDependency::artifact)
                .containsExactly("aapt2");
        assertThat(parsed.contributions().commandDependencies())
                .extracting(PluginDescriptor.StepDependency::artifact)
                .containsExactly("adb", "helper");
    }

    @Test
    void command_dependency_shares_the_step_lane_entry_rules() {
        String base = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.command-dependency]]
                %s
                """;
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("artifact = \"x\"\ncoordinate = \"a:b:1\"\nsdk-component = \"tools\""),
                        "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("needs exactly one of");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted(
                                "artifact = \"x\"\ncoordinate = \"a:b:1\"\n" + "when = { classpath-has = \"g:a\" }"),
                        "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("classpath-has cannot gate a command-dependency");
    }

    @Test
    void an_artifact_cannot_sit_in_both_tool_lanes() {
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [[contribute.step-dependency]]
                        artifact = "bundletool"
                        coordinate = "com.acme:bundletool:1.0.0"

                        [[contribute.command-dependency]]
                        artifact = "bundletool"
                        coordinate = "com.acme:bundletool:1.0.0"
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("already a [[contribute.step-dependency]]")
                .hasMessageContaining("declare it once");
    }

    @Test
    void provided_classpath_refuses_a_command_only_tool() {
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [[contribute.command-dependency]]
                        artifact = "adb"
                        sdk-component = "platform-tools"

                        [[contribute.provided-classpath]]
                        dependency = "adb"
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("use [[contribute.step-dependency]] for a step");
    }

    @Test
    void command_dependencies_evaluate_apart_from_the_step_lane() {
        PluginDescriptor manifest = PluginDescriptors.parse("""
                [plugin]
                id = "cmdlane-fixture"
                table = "cmdlane-fixture"

                [[contribute.step-dependency]]
                artifact = "aapt2"
                coordinate = "com.acme:aapt2:1.0.0"

                [[contribute.command-dependency]]
                artifact = "adb"
                sdk-component = "platform-tools"
                sdk-path = "platform-tools/adb"
                """, "cmdlane-fixture.toml");
        PluginTableRegistry.putBuiltIn(manifest, null);
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.cmdlane-fixture]
                """);

        assertThat(PluginContributions.stepDependencies(build, null, Map.of()))
                .extracting(PluginContributions.StepDep::artifact)
                .containsExactly("aapt2");
        var commandDeps = PluginContributions.commandDependencies(build, null, Map.of());
        assertThat(commandDeps)
                .extracting(PluginContributions.StepDep::artifact)
                .containsExactly("adb");
        assertThat(commandDeps.getFirst().sdkComponent()).isEqualTo("platform-tools");
        assertThat(commandDeps.getFirst().sdkPath()).isEqualTo("platform-tools/adb");
    }

    /** A tool at a URL is declared for an http(s) value alone: a module file, or a key left unset, names no tool. */
    @Test
    void a_url_step_dependency_is_declared_for_an_http_value_alone() {
        PluginDescriptor manifest = PluginDescriptors.parse("""
                [plugin]
                id = "urltool-fixture"
                table = "urltool-fixture"

                [schema]
                rules = { type = "string" }

                [[contribute.step-dependency]]
                artifact = "rules-file"
                url = "${config.rules}"
                for-step = "lint"
                """, "urltool-fixture.toml");
        PluginTableRegistry.putBuiltIn(manifest, null);
        String base = """
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                [java.urltool-fixture]
                """;

        var remote = PluginContributions.stepDependencies(
                JkBuildParser.parse(base + "rules = \"https://example.com/build/rules.xml\"\n"), null, Map.of());
        assertThat(remote).singleElement().satisfies(dep -> {
            assertThat(dep.artifact()).isEqualTo("rules-file");
            assertThat(dep.url()).isEqualTo("https://example.com/build/rules.xml");
            assertThat(dep.coordinateSpec()).isNull();
            assertThat(dep.forSteps()).containsExactly("lint");
        });
        assertThat(PluginContributions.stepDependencies(
                        JkBuildParser.parse(base + "rules = \"config/rules.xml\"\n"), null, Map.of()))
                .as("a module file is the step's own input, not a fetched tool")
                .isEmpty();
        assertThat(PluginContributions.stepDependencies(JkBuildParser.parse(base), null, Map.of()))
                .as("a key left unset declares no tool instead of failing the interpolation")
                .isEmpty();
    }

    @Test
    void a_url_entry_excludes_the_coordinate_fields() {
        String base = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.step-dependency]]
                artifact = "x"
                %s
                """;
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("url = \"https://example.com/x\"\ncoordinate = \"a:b:1\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("needs exactly one of");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("url = \"https://example.com/x\"\ntransitive = true"), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("transitive only applies to a coordinate entry");
        assertThatThrownBy(() -> PluginDescriptors.parse(base.formatted("url = \"${config.nope}\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("declares no `nope`");
    }

    // ---- manifest-load validation --------------------------------------------------------------

    @Test
    void unknown_interpolation_variable_fails_at_manifest_load() {
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [schema]
                        version = { type = "string", required = true }

                        [[contribute.platform-dependency]]
                        coordinate = "a:b:${config.versoin}"
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("${config.versoin}")
                .hasMessageContaining("declares no `versoin`");
    }

    @Test
    void classpath_has_cannot_gate_a_platform_dependency() {
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [[contribute.platform-dependency]]
                        coordinate = "a:b:1"
                        when = { classpath-has = "x:y" }
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("classpath-has cannot gate a platform-dependency");
    }

    @Test
    void when_predicates_parse_and_reject_unknown_or_stacked() {
        String base = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.compiler-args]]
                javac = ["-x"]
                when = { %s }
                """;
        assertThat(PluginDescriptors.parse(base.formatted("native-declared = true"), "p.toml")
                        .contributions()
                        .compilerArgs()
                        .getFirst()
                        .when())
                .isInstanceOf(PluginDescriptor.Condition.NativeDeclared.class);
        assertThat(PluginDescriptors.parse(base.formatted("kotlin-project = true"), "p.toml")
                        .contributions()
                        .compilerArgs()
                        .getFirst()
                        .when())
                .isInstanceOf(PluginDescriptor.Condition.KotlinProject.class);
        assertThat(PluginDescriptors.parse(base.formatted("config = \"aot\", equals = \"true\""), "p.toml")
                        .contributions()
                        .compilerArgs()
                        .getFirst()
                        .when())
                .isEqualTo(new PluginDescriptor.Condition.ConfigEquals("aot", "true"));
        assertThatThrownBy(() -> PluginDescriptors.parse(base.formatted("frobnicates = true"), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("no known predicate");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("native-declared = true, kotlin-project = true"), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("has more than one condition");
        String all = base.replace("{ %s }", "[%s]");
        assertThat(PluginDescriptors.parse(
                                all.formatted("{ native-declared = true }, { config = \"aot\", set = true }"), "p.toml")
                        .contributions()
                        .compilerArgs()
                        .getFirst()
                        .when())
                .isEqualTo(new PluginDescriptor.Condition.All(List.of(
                        new PluginDescriptor.Condition.NativeDeclared(),
                        new PluginDescriptor.Condition.ConfigSet("aot", true))));
        assertThatThrownBy(() -> PluginDescriptors.parse(all.formatted("\"native\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("array of such tables");
    }

    @Test
    void kotlin_project_condition_gates_platform_deps_on_the_resolved_project() {
        // The condition must be evaluated against the RESOLVED project — a thin workspace
        // member inherits kotlin from its root, so the pre-inheritance fold sees kotlin
        // absent and would drop this contribution (WorkspaceResolve re-folds post-inherit).
        PluginDescriptor manifest = PluginDescriptors.parse("""
                [plugin]
                id = "ktextra"
                table = "ktextra"

                [[contribute.platform-dependency]]
                coordinate = "com.acme:kt-bom:1.0.0"
                when = { kotlin-project = true }
                """, "p.toml");
        var configs = Map.of("ktextra", PluginTableRegistry.validate(manifest, Toml.parse("")));

        Project thin = Project.builder("g", "m", "1.0").jdkMajor(25).java(21).build();
        assertThat(PluginContributions.platformDependencies(thin, false, configs, List.of(manifest)))
                .as("no kotlin → condition false")
                .isEmpty();

        Project resolved = Project.builder("g", "m", "1.0")
                .jdkMajor(25)
                .java(21)
                .kotlin(VersionSelector.parse("=2.4.10"))
                .build();
        assertThat(PluginContributions.platformDependencies(resolved, false, configs, List.of(manifest)))
                .containsExactly(new PluginContributions.ImpliedPlatform("com.acme:kt-bom", "1.0.0", "ktextra"));
    }

    // ---- for-step — a step tool scoped to the steps or packagers that read it ------------------

    @Test
    void for_step_parses_as_one_name_or_a_list_and_is_empty_when_absent() {
        var parsed = PluginDescriptors.parse("""
                [plugin]
                id = "p"
                table = "p"

                [[contribute.step-dependency]]
                artifact = "aapt2"
                coordinate = "com.acme:aapt2:1.0.0"
                for-step = "res"

                [[contribute.step-dependency]]
                artifact = "r8"
                coordinate = "com.acme:r8:1.0.0"
                for-step = ["dex", "shrink"]

                [[contribute.step-dependency]]
                artifact = "everywhere"
                coordinate = "com.acme:everywhere:1.0.0"
                """, "p.toml");
        assertThat(parsed.contributions().stepDependencies())
                .extracting(PluginDescriptor.StepDependency::forSteps)
                .containsExactly(List.of("res"), List.of("dex", "shrink"), List.of());
    }

    @Test
    void for_step_is_refused_on_a_command_dependency() {
        assertThatThrownBy(() -> PluginDescriptors.parse("""
                        [plugin]
                        id = "p"
                        table = "p"

                        [[contribute.command-dependency]]
                        artifact = "adb"
                        sdk-component = "platform-tools"
                        sdk-path = "adb"
                        for-step = "deploy"
                        """, "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(
                        "for-step applies only to [[contribute.step-dependency]] or [[contribute.lock-closure]]");
    }

    @Test
    void for_step_refuses_blank_duplicate_and_empty_names() {
        String base = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.step-dependency]]
                artifact = "t"
                coordinate = "com.acme:t:1.0.0"
                """;
        assertThatThrownBy(() -> PluginDescriptors.parse(base + "for-step = \"\"\n", "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("blank");
        assertThatThrownBy(() -> PluginDescriptors.parse(base + "for-step = [\"a\", \"a\"]\n", "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("`a` twice");
        assertThatThrownBy(() -> PluginDescriptors.parse(base + "for-step = []\n", "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("at least one");
        assertThatThrownBy(() -> PluginDescriptors.parse(base + "for-step = 3\n", "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("a step name or an array of step names");
    }

    @Test
    void for_step_rides_the_resolved_step_lane() {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
                        [plugin]
                        id = "forstep-fixture"
                        table = "forstep-fixture"

                        [[contribute.step-dependency]]
                        artifact = "aapt2"
                        coordinate = "com.acme:aapt2:1.0.0"
                        for-step = "res"

                        [[contribute.step-dependency]]
                        artifact = "android-jar"
                        sdk-component = "platforms;android-36"
                        sdk-path = "android.jar"
                        for-step = ["res", "dex"]

                        [[contribute.step-dependency]]
                        artifact = "everywhere"
                        coordinate = "com.acme:everywhere:1.0.0"
                        """, "forstep-fixture.toml"), null);
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.forstep-fixture]
                """);

        List<PluginContributions.StepDep> lane = PluginContributions.stepDependencies(build, null, Map.of());
        assertThat(lane)
                .extracting(PluginContributions.StepDep::forSteps)
                .containsExactly(List.of("res"), List.of("res", "dex"), List.of());
        assertThat(lane.stream().filter(d -> d.reaches("dex")).map(PluginContributions.StepDep::artifact))
                .containsExactly("android-jar", "everywhere");
        assertThat(lane.stream().filter(d -> d.reaches("manifest")).map(PluginContributions.StepDep::artifact))
                .containsExactly("everywhere");
    }

    // ---- tool coordinates read the locked platform version ------------------------------------

    private static JkBuild bootAt(String selector) {
        return JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.spring-boot]
                version = "%s"
                """.formatted(selector));
    }

    /** Boot's jarmode tools are one artifact from 3.3 on, another from 2.3 to 3.2, and none before. */
    @Test
    void the_boot_packager_gets_the_jarmode_tools_its_release_has() {
        Map<String, List<String>> tools = new LinkedHashMap<>();
        for (String boot : List.of("2.2.13.RELEASE", "2.3.0.RELEASE", "2.7.18", "3.0.13", "3.2.12", "3.3.0", "4.1.1")) {
            Map<String, String> locked = Map.of("org.springframework.boot:spring-boot-dependencies", boot);
            tools.put(
                    boot,
                    PluginContributions.packagerDependencies(bootAt("=" + boot), Path.of("."), locked).stream()
                            .map(PluginContributions.PackagerDep::artifact)
                            .toList());
        }
        List<String> layers = List.of("spring-boot-loader", "spring-boot-jarmode-layertools");
        List<String> now = List.of("spring-boot-loader", "spring-boot-jarmode-tools");
        assertThat(tools)
                .containsExactly(
                        entry("2.2.13.RELEASE", List.of("spring-boot-loader")),
                        entry("2.3.0.RELEASE", layers),
                        entry("2.7.18", layers),
                        entry("3.0.13", layers),
                        entry("3.2.12", layers),
                        entry("3.3.0", now),
                        entry("4.1.1", now));
    }

    private static final Map<String, String> BOOT_LOCKED_AT_4_1_1 =
            Map.of("org.springframework.boot:spring-boot-dependencies", "4.1.1");

    @Test
    void an_exact_pin_on_the_platform_reaches_the_packager_as_the_locked_version() {
        assertThat(PluginContributions.packagerDependencies(bootAt("=4.1.1"), Path.of("."), BOOT_LOCKED_AT_4_1_1))
                .extracting(PluginContributions.PackagerDep::module, PluginContributions.PackagerDep::version)
                .containsExactly(
                        tuple("org.springframework.boot:spring-boot-loader", "4.1.1"),
                        tuple("org.springframework.boot:spring-boot-jarmode-tools", "4.1.1"));
    }

    @Test
    void a_caret_floor_on_the_platform_reaches_the_packager_as_the_locked_version() {
        assertThat(PluginContributions.packagerDependencies(bootAt("^4.1"), Path.of("."), BOOT_LOCKED_AT_4_1_1))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("4.1.1");
        assertThat(PluginContributions.packagerDependencies(bootAt("latest"), Path.of("."), BOOT_LOCKED_AT_4_1_1))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("4.1.1");
    }

    @Test
    void without_a_lock_pin_the_selectors_anchor_stands_in() {
        assertThat(PluginContributions.packagerDependencies(bootAt("=4.1.1"), Path.of("."), Map.of()))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("4.1.1");
        assertThat(PluginContributions.packagerDependencies(bootAt("^4.1"), Path.of("."), Map.of()))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("4.1");
        assertThat(PluginContributions.packagerDependencies(bootAt("latest"), Path.of("."), Map.of()))
                .extracting(PluginContributions.PackagerDep::version)
                .containsOnly("latest");
    }

    /**
     * Quarkus's bootstrap, its BOM and the platform's properties are the locked platform's own
     * release: one that floated above it augmented an application with a later Quarkus.
     */
    @Test
    void quarkus_is_augmented_by_the_release_the_lock_pinned() {
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.quarkus]
                version = "^4.0.0"
                """);
        Map<String, String> pins = Map.of("io.quarkus.platform:quarkus-bom", "4.0.2");

        List<String> tools = new ArrayList<>();
        for (PluginContributions.StepDep d : PluginContributions.stepDependencies(build, null, pins)) {
            tools.add(d.coordinateSpec());
            tools.addAll(d.with());
            if (d.managedBy() != null) tools.add(d.managedBy());
        }
        assertThat(tools)
                .containsExactlyInAnyOrder(
                        "io.quarkus:quarkus-bootstrap-core:4.0.2",
                        "io.quarkus:quarkus-bootstrap-maven-resolver:4.0.2",
                        "io.quarkus:quarkus-bootstrap-bom:4.0.2",
                        "io.quarkus.platform:quarkus-bom-quarkus-platform-properties:4.0.2!properties");
    }

    /** A key that does not select the platform line is interpolated as written. */
    @Test
    void a_non_platform_key_is_interpolated_as_written() {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
                        [plugin]
                        id = "toolver-fixture"
                        table = "toolver-fixture"

                        [schema]
                        version = { type = "string", required = true }
                        tool = { type = "string", required = true }

                        [[contribute.platform-dependency]]
                        coordinate = "com.acme:acme-bom:${config.version}"

                        [[contribute.step-dependency]]
                        artifact = "tool"
                        coordinate = "com.acme:tool:${config.tool}"

                        [[contribute.step-dependency]]
                        artifact = "platform-jar"
                        coordinate = "com.acme:platform-jar:${config.version}"
                        """, "toolver-fixture.toml"), null);
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.toolver-fixture]
                version = "^2"
                tool = "^7.1"
                """);

        assertThat(PluginContributions.stepDependencies(build, null, Map.of("com.acme:acme-bom", "2.5.0")))
                .extracting(PluginContributions.StepDep::coordinateSpec)
                .containsExactly("com.acme:tool:^7.1", "com.acme:platform-jar:2.5.0");
    }

    /** An unpacked archive's jars join by glob, a list key's glob once per element; scope test keeps a jar off main. */
    @Test
    void an_unpacked_tool_joins_the_classpaths_by_glob_and_a_test_scoped_tool_joins_tests_alone() {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
                        [plugin]
                        id = "unpack-fixture"
                        table = "unpack-fixture"

                        [schema]
                        version = { type = "string", required = true }
                        bundled = { type = "string-list", default = [] }

                        [[contribute.step-dependency]]
                        artifact = "ide"
                        coordinate = "com.acme:ide:${config.version}!zip"
                        unpack = true
                        unpack-include = ["lib/**", "plugins/${config.bundled}/**"]

                        [[contribute.step-dependency]]
                        artifact = "test-kit"
                        coordinate = "com.acme:test-kit:${config.version}"

                        [[contribute.provided-classpath]]
                        dependency = "ide"
                        jars = ["lib/*.jar", "plugins/${config.bundled}/lib/*.jar"]

                        [[contribute.provided-classpath]]
                        dependency = "test-kit"
                        scope = "test"
                        """, "unpack-fixture.toml"), null);
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.unpack-fixture]
                version = "2.0"
                bundled = ["java", "kotlin"]
                """);

        assertThat(PluginContributions.stepDependencies(build, null, Map.of()))
                .extracting(PluginContributions.StepDep::artifact, PluginContributions.StepDep::unpack)
                .containsExactly(tuple("ide", true), tuple("test-kit", false));
        assertThat(PluginContributions.stepDependencies(build, null, Map.of())
                        .getFirst()
                        .unpackInclude())
                .containsExactly("lib/**", "plugins/java/**", "plugins/kotlin/**");
        assertThat(PluginContributions.providedClasspath(build, null))
                .containsExactly(
                        new PluginContributions.Provided(
                                "ide",
                                List.of("lib/*.jar", "plugins/java/lib/*.jar", "plugins/kotlin/lib/*.jar"),
                                false),
                        new PluginContributions.Provided("test-kit", List.of(), true));
    }

    /** compile-only is compiled against and never run with; test-runtime is the other half; a list key may sit inside a coordinate. */
    @Test
    void
            compile_only_and_test_runtime_scopes_split_the_compile_and_run_sides_and_a_list_key_expands_inside_a_coordinate() {
        PluginTableRegistry.putBuiltIn(PluginDescriptors.parse("""
                        [plugin]
                        id = "split-fixture"
                        table = "split-fixture"

                        [schema]
                        version = { type = "string", required = true }
                        libraries = { type = "string-list", default = [] }

                        [[contribute.step-dependency]]
                        artifact = "libs"
                        coordinate = "com.acme.${config.libraries}:${config.version}"
                        transitive = true

                        [[contribute.provided-classpath]]
                        dependency = "libs"
                        jars = ["*.jar"]
                        scope = "compile-only"

                        [[contribute.provided-classpath]]
                        dependency = "libs"
                        scope = "test-runtime"
                        """, "split-fixture.toml"), null);
        JkBuild build = JkBuildParser.parse("""
                name = "demo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.split-fixture]
                version = "2.0"
                libraries = ["platform:ide", "java:impl"]
                """);

        assertThat(PluginContributions.stepDependencies(build, null, Map.of()))
                .singleElement()
                .satisfies(dep -> {
                    assertThat(dep.coordinateSpec()).isEqualTo("com.acme.platform:ide:2.0");
                    assertThat(dep.with()).containsExactly("com.acme.java:impl:2.0");
                });
        assertThat(PluginContributions.providedClasspath(build, null))
                .containsExactly(
                        new PluginContributions.Provided("libs", List.of("*.jar"), false, true, false),
                        new PluginContributions.Provided("libs", List.of(), false, false, true));
    }

    @Test
    void unpack_jars_and_scope_are_refused_where_they_cannot_apply() {
        String plugin = """
                [plugin]
                id = "p"
                table = "p"

                [[contribute.step-dependency]]
                artifact = "tool"
                %s

                [[contribute.provided-classpath]]
                dependency = "tool"
                %s
                """;
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        plugin.formatted("coordinate = \"g:a:1\"\ntransitive = true\nunpack = true", ""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unpack applies to one archive");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        plugin.formatted("coordinate = \"g:a:1\"\nunpack-include = [\"lib/**\"]", ""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("unpack-include only applies with unpack = true");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        plugin.formatted("coordinate = \"g:a:1\"", "jars = [\"lib/*.jar\"]"), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jars globs a directory");
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        plugin.formatted("coordinate = \"g:a:1\"", "scope = \"runtime\""), "p.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("scope must be `compile`, `compile-only`, `test` or `test-runtime`");
    }

    // ---- [contribute.jvm-modules] ------------------------------------------------------------

    @Test
    void jvm_modules_parse_and_validate_the_template() {
        String base = """
                [plugin]
                id = "fx"
                table = "fx"

                [schema]
                modules = { type = "string-list", default = ["javafx.controls"] }

                [contribute.jvm-modules]
                %s
                """;
        var parsed = PluginDescriptors.parse(
                base.formatted("module-prefix = \"javafx.\"\nadd-modules = \"${config.modules}\""), "fx.toml");
        assertThat(parsed.contributions().jvmModules())
                .isEqualTo(new PluginDescriptor.JvmModules("javafx.", "${config.modules}"));
        assertThatThrownBy(() -> PluginDescriptors.parse(
                        base.formatted("module-prefix = \"javafx.\"\nadd-modules = \"${config.nope}\""), "fx.toml"))
                .isInstanceOf(JkBuildParseException.class);
        assertThatThrownBy(() -> PluginDescriptors.parse(base.formatted("add-modules = \"x\""), "fx.toml"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("module-prefix");
    }

    @Test
    void the_javafx_battery_adds_its_default_modules_or_the_tables() {
        String head = """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.javafx]
                """;
        assertThat(PluginContributions.jvmModules(JkBuildParser.parse(head), null))
                .containsExactly(
                        new PluginContributions.JvmModuleUse("javafx.", List.of("javafx.controls", "javafx.fxml")));
        assertThat(PluginContributions.jvmModules(
                        JkBuildParser.parse(head + "modules = [\"javafx.controls\", \"javafx.web\"]\n"), null))
                .containsExactly(
                        new PluginContributions.JvmModuleUse("javafx.", List.of("javafx.controls", "javafx.web")));
        assertThat(PluginContributions.jvmModules(boot(""), null)).isEmpty();
    }

    // ---- contribute.test-ports ---------------------------------------------------------------

    @Test
    void test_ports_parse_and_are_ports() {
        String base = """
                [plugin]
                id = "fw"
                table = "fw"

                [contribute]
                test-ports = %s
                """;
        assertThat(PluginDescriptors.parse(base.formatted("[8081, 9001]"), "fw.toml")
                        .contributions()
                        .testPorts())
                .containsExactly(8081, 9001);
        for (String bad : List.of("8081", "[0]", "[65536]", "[\"8081\"]")) {
            assertThatThrownBy(() -> PluginDescriptors.parse(base.formatted(bad), "fw.toml"))
                    .as(bad)
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("test-ports");
        }
    }

    @Test
    void of_the_frameworks_quarkus_alone_binds_a_fixed_port_in_tests() {
        assertThat(PluginContributions.testPorts(JkBuildParser.parse("""
                                name = "app"
                                version = "1.0.0"

                                [java]
                                group = "com.example"
                                version = 25

                                [java.quarkus]
                                version = "4.0.2.1"
                                """), null))
                .containsExactly(8081);
        assertThat(PluginContributions.testPorts(boot(""), null)).isEmpty();
    }
}
