// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.JkBuildParserFixtures.PROJECT;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.host.Platform;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DebugInfo;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class JkBuildParserProjectTest {

    @Test
    void m2_workspace_true_cannot_combine_with_explicit_keys() {
        // : silently returning (true,true) would discard the explicit integration = false.
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """
                        [java.m2]
                        workspace = true
                        integration = false
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("workspace = true");
    }

    @Test
    void m2_must_be_a_table() {
        // : a scalar `m2` must be a clean parse error, not a raw tomlj type exception.
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + "m2 = \"yes\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("must be a table");
    }

    @Test
    void platform_policy_survives_kotlin_plugins_rebuild() {
        // Folding [[java.kotlin-plugins]] into the build block keeps every other field.
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                kotlin = "2.5.0"

                [java.resolve]
                platform = "floor"

                [[java.kotlin-plugins]]
                coordinate = "org.jetbrains.kotlin:kotlin-serialization"
                """);
        assertThat(parsed.build().kotlinPlugins()).hasSize(1);
        assertThat(parsed.build().platformPolicy()).isEqualTo(PlatformPolicy.FLOOR);
    }

    @Test
    void resolve_unmapped_parses_and_survives_kotlin_plugins_rebuild() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """
                kotlin = "2.5.0"

                [java.resolve]
                unmapped = "strict"

                [[java.kotlin-plugins]]
                coordinate = "org.jetbrains.kotlin:kotlin-serialization"
                """);
        assertThat(parsed.build().unmappedPolicy()).isEqualTo(UnmappedPolicy.STRICT);
        // Default is mediate.
        assertThat(JkBuildParser.parse(PROJECT).build().unmappedPolicy()).isEqualTo(UnmappedPolicy.MEDIATE);
    }

    @Test
    void resolve_pom_repositories_parses_use_or_ignore_and_refuses_anything_else() {
        assertThat(JkBuildParser.parse(PROJECT).build().pomRepositories()).isEqualTo(PomRepositoriesPolicy.USE);
        assertThat(JkBuildParser.parse(PROJECT + """

                        [java.resolve]
                        pom-repositories = "ignore"
                        """).build().pomRepositories())
                .isEqualTo(PomRepositoriesPolicy.IGNORE);
        assertThat(JkBuildParser.parse(PROJECT + """

                        [java.resolve]
                        pom-repositories = "use"
                        """).build().pomRepositories()).isEqualTo(PomRepositoriesPolicy.USE);
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.resolve]
                        pom-repositories = "https-only"
                        """))
                .hasMessageContaining("[java.resolve].pom-repositories: unknown pom-repositories policy `https-only`");
    }

    @Test
    void resolve_lock_platforms_defaults_to_every_release_platform_and_narrows() {
        assertThat(JkBuildParser.parse(PROJECT).build().lockPlatforms()).isEqualTo(Platform.ALL);
        assertThat(JkBuildParser.parse(PROJECT + """

                        [java.resolve]
                        lock-platforms = ["darwin-arm64", "linux-amd64"]
                        """).build().lockPlatforms())
                .containsExactly(Platform.parse("darwin-arm64"), Platform.parse("linux-amd64"));
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                "lock-platforms = []|[java.resolve].lock-platforms must be a non-empty array of platforms",
                "lock-platforms = \"linux-amd64\"|[java.resolve].lock-platforms must be a non-empty array of platforms",
                "lock-platforms = [1]|[java.resolve].lock-platforms must hold strings",
                "lock-platforms = [\"macos-arm64\"]|[java.resolve].lock-platforms: unknown platform `macos-arm64` (expected"
                        + " one of linux-amd64,",
                "lock-platforms = [\"linux-amd64\", \"linux-amd64\"]|[java.resolve].lock-platforms names linux-amd64 twice",
            })
    void resolve_lock_platforms_refuses_what_names_no_platform(String line, String message) {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + "\n[java.resolve]\n" + line + "\n"))
                .hasMessageContaining(message);
    }

    @Test
    void resolve_refuses_a_key_it_does_not_know() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.resolve]
                        pins = "nearest"
                        """))
                .hasMessageContaining("[java.resolve] unknown key `pins`")
                .hasMessageContaining("platform, unmapped");
    }

    @Test
    void kotlin_plugins_entries_read_coordinate_id_and_options() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """

                [[java.kotlin-plugins]]
                coordinate = "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable"

                [[java.kotlin-plugins]]
                id         = "org.jetbrains.kotlin.allopen"
                coordinate = "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable:2.4.21"
                options    = ["annotation=com.acme.Open"]
                """);
        assertThat(parsed.build().kotlinPlugins())
                .containsExactly(
                        new BuildBlock.KotlinPluginDecl(
                                "kotlin-serialization-compiler-plugin-embeddable",
                                "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable",
                                List.of()),
                        new BuildBlock.KotlinPluginDecl(
                                "org.jetbrains.kotlin.allopen",
                                "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable:2.4.21",
                                List.of("annotation=com.acme.Open")));
    }

    @Test
    void kotlin_plugins_refuses_a_key_it_does_not_know() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [[java.kotlin-plugins]]
                        coordinate = "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable"
                        option     = ["annotation=com.acme.Open"]
                        """))
                .hasMessageContaining("[[java.kotlin-plugins]] unknown key `option`")
                .hasMessageContaining("coordinate, id, options");
    }

    @Test
    void kotlin_plugins_as_a_single_table_is_refused() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.kotlin-plugins]
                        coordinate = "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable"
                        """))
                .hasMessageContaining("kotlin-plugins must be an array of tables");
    }

    @Test
    void parses_minimal_project_block() {
        JkBuild parsed = JkBuildParser.parse(PROJECT);
        assertThat(parsed.project().group()).isEqualTo("com.example");
        assertThat(parsed.project().name()).isEqualTo("widget");
        assertThat(parsed.project().version()).isEqualTo("1.0.0");
        assertThat(parsed.project().jdk()).isEqualTo("25");
        assertThat(parsed.project().java()).isEqualTo(25);
        assertThat(parsed.project().isKotlin()).isFalse();
        assertThat(parsed.project().isGroovy()).isFalse();
        assertThat(parsed.project().isScala()).isFalse();
        assertThat(parsed.mainClass()).isNull();
        assertThat(parsed.isApplication()).isFalse();
        assertThat(parsed.assembly()).isFalse();
        // [java.native] absent entirely → DISABLED (its presence is the enable switch now)
        assertThat(parsed.nativeMode()).isEqualTo(JkBuild.NativeMode.DISABLED);
        assertThat(parsed.nativeImage()).isFalse();
        assertThat(parsed.project().description()).isNull();
    }

    @Test
    void parses_groovy_version_pin() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                jdk      = { version = "25" }
                groovy   = "=5.0.4"
                """);
        assertThat(parsed.project().isGroovy()).isTrue();
        assertThat(parsed.project().languageName()).isEqualTo("groovy");
        assertThat(parsed.project().groovy())
                .isInstanceOfSatisfying(
                        VersionSelector.Exact.class,
                        exact -> assertThat(exact.version()).isEqualTo("5.0.4"));
    }

    @Test
    void bare_groovy_version_pins_like_a_dependency() {
        JkBuild parsed = JkBuildParser.parse(PROJECT.replace("version  = 25", "groovy   = \"5.0.4\""));
        assertThat(parsed.project().isGroovy()).isTrue();
        assertThat(parsed.project().groovy()).isEqualTo(new VersionSelector.Exact("5.0.4", "5.0.4"));
    }

    /** A compiler older than jk drives is refused at the key with the version to write, never replaced by a newer one. */
    @Test
    void a_compiler_below_jks_floor_is_refused_at_its_line_with_the_version_to_write(@TempDir Path dir)
            throws Exception {
        refused(dir, "kotlin", "2.1.21", "2.4.10", "2.4.10");
        refused(dir, "kotlin", "~2.3", "2.4.10", "2.4.10");
        refused(dir, "groovy", "4.0.24", "5.0", "6.0.2");
        refused(dir, "scala", "2.13.16", "3.1.2", "3.10.1");
        refused(dir, "scala", "3.1.1", "3.1.2", "3.10.1");
        assertThat(JkBuildParser.parse(PROJECT + "kotlin = \"^2.2\"\n")
                        .project()
                        .kotlin())
                .as("a range that reaches the floor resolves to a release jk drives")
                .isNotNull();
    }

    @ParameterizedTest
    @CsvSource(
            delimiter = '|',
            value = {
                "kotlin | abc | is not a version; write one such as kotlin = \"2.5.0\"",
                "groovy | ^x | is not a version; write one such as groovy = \"6.0.2\"",
                "groovy | 5 | names no release; for the newest 5.x write groovy = \"^5\"",
                "scala | 3 | names no release; for the newest 3.x write scala = \"^3\"",
                "kotlin | 2.5 | names no release; for the newest 2.5.x write kotlin = \"~2.5\"",
                "kotlin | 1.9 | is older than 2.4.10, the oldest release jk supports here — set kotlin = \"2.4.10\"",
                "scala | 2 | is older than 3.1.2, the oldest release jk supports here — set scala = \"3.10.1\""
            })
    void a_compiler_version_that_names_no_release_is_refused_with_what_to_write(
            String key, String declared, String said) {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + key + " = \"" + declared + "\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageEndingWith("[java]." + key + " = \"" + declared + "\" " + said);
    }

    private static void refused(Path dir, String key, String declared, String floor, String write) throws Exception {
        Path file = dir.resolve("jk.toml");
        Files.writeString(
                file, "name = \"widget\"\nversion = \"1.0.0\"\n\n[java]\n" + key + " = \"" + declared + "\"\n");
        assertThatThrownBy(() -> JkBuildParser.parse(file))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jk.toml:5")
                .hasMessageEndingWith("[java]." + key + " = \"" + declared + "\" is older than " + floor
                        + ", the oldest release jk supports here — set " + key + " = \"" + write + "\"");
    }

    @Test
    void blank_groovy_version_means_not_a_groovy_project() {
        JkBuild parsed = JkBuildParser.parse(PROJECT.replace("version  = 25", "groovy   = \"\""));
        assertThat(parsed.project().isGroovy()).isFalse();
        assertThat(parsed.project().groovy()).isNull();
        assertThat(parsed.project().languageName()).isEqualTo("java");
    }

    @Test
    void parses_scala_version_pin() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                jdk      = { version = "25" }
                scala    = "=3.8.4"
                """);
        assertThat(parsed.project().isScala()).isTrue();
        assertThat(parsed.project().languageName()).isEqualTo("scala");
        assertThat(parsed.project().scala())
                .isInstanceOfSatisfying(
                        VersionSelector.Exact.class,
                        exact -> assertThat(exact.version()).isEqualTo("3.8.4"));
    }

    @Test
    void caret_scala_version_floats_within_the_line() {
        JkBuild parsed = JkBuildParser.parse(PROJECT.replace("version  = 25", "scala    = \"^3\""));
        assertThat(parsed.project().isScala()).isTrue();
        assertThat(parsed.project().scala()).isInstanceOf(VersionSelector.Caret.class);
        assertThat(parsed.project().languageName()).isEqualTo("scala");
    }

    @Test
    void blank_scala_version_means_not_a_scala_project() {
        JkBuild parsed = JkBuildParser.parse(PROJECT.replace("version  = 25", "scala    = \"\""));
        assertThat(parsed.project().isScala()).isFalse();
        assertThat(parsed.project().scala()).isNull();
        assertThat(parsed.project().languageName()).isEqualTo("java");
    }

    @Test
    void absent_build_block_yields_empty_order_after() {
        JkBuild parsed = JkBuildParser.parse(PROJECT);
        assertThat(parsed.build()).isEqualTo(BuildBlock.EMPTY);
        assertThat(parsed.build().orderAfter()).isEmpty();
    }

    @Test
    void parses_build_order_after() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """

                [java.build]
                order-after = ["kotlin-compiler", "cc.jumpkick:auditor"]
                """);
        assertThat(parsed.build().orderAfter()).containsExactly("kotlin-compiler", "cc.jumpkick:auditor");
    }

    @Test
    void rejects_non_string_order_after_entry() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.build]
                order-after = [123]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build].order-after");
    }

    @Test
    void build_lint_defaults_on_and_can_be_disabled() {
        assertThat(JkBuildParser.parse(PROJECT).build().lint()).isTrue(); // absent → on
        JkBuild off = JkBuildParser.parse(PROJECT + """

                [java.build]
                lint = false
                """);
        assertThat(off.build().lint()).isFalse();
    }

    @Test
    void build_debug_defaults_to_full_and_names_a_level() {
        assertThat(JkBuildParser.parse(PROJECT).build().debug()).isEqualTo(DebugInfo.FULL);
        JkBuild lines = JkBuildParser.parse(PROJECT + """

                [java.build]
                debug = "lines"
                """);
        assertThat(lines.build().debug()).isEqualTo(DebugInfo.LINES);
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.build]
                        debug = "vars"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build].debug")
                .hasMessageContaining("full, lines or none");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.build]
                        debug = true
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build].debug must be a string");
    }

    @Test
    void build_rejects_an_unknown_key() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.build]
                        debbug = "full"
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build] unknown key `debbug`")
                .hasMessageContaining("debug");
    }

    @Test
    void parses_build_test_plugin_jars() {
        JkBuild parsed = JkBuildParser.parse(PROJECT + """

                [java.build]
                test-plugin-jars = ["publisher", "auditor"]
                """);
        assertThat(parsed.build().testPluginJars()).containsExactly("publisher", "auditor");
        assertThat(parsed.build().orderAfter()).isEmpty();
    }

    @Test
    void extra_resources_is_not_a_build_setting() {
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.build]
                extra-resources = [ { from = "jk-plugin.toml", into = "" } ]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build].extra-resources is not a setting")
                .hasMessageContaining("src/main/resources");
    }

    @Test
    void module_services_is_a_boolean_off_by_default() {
        assertThat(JkBuildParser.parse(PROJECT).build().moduleServices()).isFalse();
        assertThat(JkBuildParser.parse(PROJECT + """

                [java.build]
                module-services = true
                """).build().moduleServices()).isTrue();
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.build]
                module-services = "yes"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.build].module-services must be true or false");
    }

    @Test
    void parses_test_workers_pin() {
        assertThat(JkBuildParser.parse(PROJECT).build().testWorkers()).isNull();
        assertThat(JkBuildParser.parse(PROJECT + """

                [test]
                workers = 2
                """).build().testWorkers()).isEqualTo(2);
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                        [java.build]
                        test-workers = 1
                        """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageStartingWith("[java.build] unknown key `test-workers` — expected one of: ");
    }

    /**
     * A pin of 0 is "auto", and auto is the build's share: the request arrives with the share
     * already resolved, and a module spelling the default out loud must not escape it and shard
     * across the whole machine while the ETA prices it on the share.
     */
    @Test
    void a_zero_pin_takes_the_builds_share_and_a_positive_pin_wins() {
        BuildBlock zero = JkBuildParser.parse(PROJECT + """

                [test]
                workers = 0
                """).build();
        assertThat(zero.effectiveTestWorkers(6)).isEqualTo(6);
        assertThat(zero.effectiveTestWorkers(0)).isEqualTo(0);
        BuildBlock pinned = JkBuildParser.parse(PROJECT + """

                [test]
                workers = 3
                """).build();
        assertThat(pinned.effectiveTestWorkers(6)).isEqualTo(3);
        assertThat(JkBuildParser.parse(PROJECT).build().effectiveTestWorkers(6)).isEqualTo(6);
    }

    @Test
    void parses_test_fixtures_true_as_the_default_root() {
        assertThat(JkBuildParser.parse(PROJECT).build().fixtures()).isNull();
        JkBuild parsed = JkBuildParser.parse(PROJECT + """

                [java.test]
                fixtures = true
                """);
        assertThat(parsed.build().fixtures()).isEqualTo(BuildBlock.DEFAULT_FIXTURES);
    }

    @Test
    void parses_test_fixtures_path_and_rejects_blank() {
        assertThat(JkBuildParser.parse(PROJECT + """

                [java.test]
                fixtures = "src/helpers/java"
                """).build().fixtures()).isEqualTo("src/helpers/java");
        assertThat(JkBuildParser.parse(PROJECT + """

                [java.test]
                fixtures = false
                """).build().fixtures()).isEqualTo(BuildBlock.NO_FIXTURES);
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                fixtures = ""
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].fixtures");
    }

    @Test
    void parses_test_serial_tags() {
        assertThat(JkBuildParser.parse(PROJECT).build().testSerialTags()).isEmpty();
        assertThat(JkBuildParser.parse(PROJECT + """

                [test]
                workers = 0
                serial-tags = ["integration", "slow"]
                """).build().testSerialTags()).containsExactly("integration", "slow");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [test]
                serial-tags = [1]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("serial-tags");
    }

    @Test
    void parses_test_exclude_classes_and_exclude_src() {
        assertThat(JkBuildParser.parse(PROJECT).build().testExcludeClasses()).isEmpty();
        var build = JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-classes = ["*PerformanceTest", "com.acme.Slow*"]
                exclude-src = ["**/*Benchmark*"]
                """).build();
        assertThat(build.testExcludeClasses()).containsExactly("*PerformanceTest", "com.acme.Slow*");
        assertThat(build.testExcludeSrc()).containsExactly("**/*Benchmark*");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-classes = "*PerformanceTest"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].exclude-classes must be an array");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-src = [""]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].exclude-src");
    }

    @Test
    void parses_the_declared_test_class_selection_and_jar_excludes() {
        var empty = JkBuildParser.parse(PROJECT).build();
        assertThat(empty.testScan()).isEqualTo(BuildBlock.TestScan.DEFAULT);
        assertThat(empty.jarExclude()).isEmpty();
        var build = JkBuildParser.parse(PROJECT + """

                [java.test]
                include-classes = ["*Test", "regex:.*IT"]
                exclude-classes = ["regex:.*[$]\\\\d+"]
                nested-classes = true
                on-jar = true

                [java.jar]
                exclude = ["org/acme/inject/Dispatcher.class", "org/acme/internal/"]
                """).build();
        assertThat(build.testScan()).isEqualTo(new BuildBlock.TestScan(List.of("*Test", "regex:.*IT"), true, true));
        assertThat(build.testExcludeClasses()).containsExactly("regex:.*[$]\\d+");
        assertThat(build.jarExclude()).containsExactly("org/acme/inject/Dispatcher.class", "org/acme/internal/");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                nested-classes = "yes"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].nested-classes must be true or false");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.jar]
                exclude = "org/acme/**"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.jar] exclude must be an array");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.jar]
                include = ["org/acme/**"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.jar]");
    }

    @Test
    void parses_test_exclude_dependencies_as_group_artifact_coordinates() {
        assertThat(JkBuildParser.parse(PROJECT).build().testExcludeDependencies())
                .isEmpty();
        var build = JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-dependencies = ["org.slf4j:slf4j-simple", "org.slf4j:slf4j-simple", "ch.qos.logback:logback-classic"]
                """).build();
        assertThat(build.testExcludeDependencies())
                .containsExactly("org.slf4j:slf4j-simple", "ch.qos.logback:logback-classic");
        assertThat(build.testExcludesDependency("org.slf4j", "slf4j-simple")).isTrue();
        assertThat(build.testExcludesDependency("org.slf4j", "slf4j-api")).isFalse();
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-dependencies = ["slf4j-simple"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].exclude-dependencies")
                .hasMessageContaining("slf4j-simple");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-dependencies = ["org.slf4j:slf4j-simple:2.0.17"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("group:artifact");
    }

    @Test
    void parses_class_pattern_suites_in_manifest_order() {
        assertThat(JkBuildParser.parse(PROJECT).build().testSuites()).isEmpty();
        var build = JkBuildParser.parse(PROJECT + """

                [java.test]
                exclude-classes = ["*PerformanceTest"]

                [java.test.suites.integration]
                classes = ["IT*", "*IT", "*ITCase", "*IT"]

                exclude-classes = ["*SlowIT", "*SlowIT"]

                [java.test.suites.contract]
                classes = ["com.acme.*ContractTest"]
                """).build();
        assertThat(build.testSuites())
                .containsExactly(
                        Map.entry(
                                "integration",
                                DeclaredSuite.ofClasses(List.of("IT*", "*IT", "*ITCase"), List.of("*SlowIT"))),
                        Map.entry("contract", DeclaredSuite.ofClasses(List.of("com.acme.*ContractTest"))));
        assertThat(build.testExcludeClasses()).containsExactly("*PerformanceTest");
    }

    @Test
    void parses_suites_that_claim_tests_by_tag() {
        var build = JkBuildParser.parse(PROJECT + """

                [test.suites.integration]
                tags = ["integration", "integration"]
                exclude-tags = ["slow"]

                [test.suites.contract]
                tags = ["contract"]

                [java.test.suites.contract]
                classes = ["*ContractTest"]
                """).build();
        assertThat(build.testSuites())
                .containsExactly(
                        Map.entry(
                                "integration",
                                new DeclaredSuite(List.of(), List.of("integration"), List.of(), List.of("slow"))),
                        Map.entry(
                                "contract",
                                new DeclaredSuite(
                                        List.of("*ContractTest"), List.of("contract"), List.of(), List.of())));
    }

    /** An empty list is the build's answer, not an omission: the integration suite gives its tag up. */
    @Test
    void a_suite_with_no_tags_written_claims_none() {
        var build = JkBuildParser.parse(PROJECT + "\n[test.suites.integration]\ntags = []\n")
                .build();
        DeclaredSuite suite = Objects.requireNonNull(build.testSuites().get("integration"));
        assertThat(suite.untagged()).isTrue();
        assertThat(DeclaredSuite.withConvention(build.testSuites())).isEqualTo(build.testSuites());

        var other = JkBuildParser.parse(PROJECT + "\n[test.suites.integration]\ntimeout = \"5m\"\n")
                .build();
        assertThat(Objects.requireNonNull(
                                DeclaredSuite.withConvention(other.testSuites()).get("integration"))
                        .tags())
                .containsExactly("integration");
    }

    @Test
    void parses_a_suites_own_jvm_settings() {
        var suite = JkBuildParser.parse(PROJECT + """

                [test.suites.integration]
                tags = ["integration"]
                env = { JK_HTTP_DENY_HOSTS = "jumpkick.build" }
                timeout = "5m"

                [java.test.suites.integration]
                jvm-args = ["-Xmx1g"]
                system-properties = { "spring.profiles.active" = "it", retries = 2 }

                [test.suites.live]
                tags = ["live"]
                explicit = true

                [test.suites.e2e]
                env = { BROWSER = "headless" }
                """).build().testSuites();
        assertThat(Objects.requireNonNull(suite.get("integration")).settings())
                .isEqualTo(new SuiteSettings(
                        Map.of("JK_HTTP_DENY_HOSTS", "jumpkick.build"),
                        List.of("-Xmx1g"),
                        Map.of("spring.profiles.active", "it", "retries", "2"),
                        300_000L));
        assertThat(Objects.requireNonNull(suite.get("integration")).explicit()).isFalse();
        assertThat(Objects.requireNonNull(suite.get("live")).explicit()).isTrue();
        assertThat(Objects.requireNonNull(suite.get("e2e")).classes())
                .as("a directory suite with settings alone")
                .isEmpty();
    }

    @Test
    void refuses_a_suite_it_cannot_run() {
        for (String bad : List.of(
                "[java.test.suites.test]\nclasses = [\"*IT\"]",
                "[java.test.suites.guard]\nclasses = [\"*IT\"]",
                "[java.test.suites.Fixtures]\nclasses = [\"*IT\"]",
                "[java.test.suites.integration]\nclasses = \"*IT\"",
                "[java.test.suites.integration]\nclasses = [\"FooIT#slow\"]",
                "[test.suites.integration]\ndir = \"src/it/java\"\n[java.test.suites.integration]\n"
                        + "classes = [\"*IT\"]",
                "[java.test.suites.integration]\nclasses = [\"*IT\"]\nexclude-classes = \"*SlowIT\"",
                "[java.test.suites.integration]\nclasses = [\"*IT\"]\nexclude-classes = [\"SlowIT#run\"]",
                "[test.suites.integration]",
                "[test.suites.integration]\nenv = [\"A\"]",
                "[test.suites.integration]\nenv = { A = [1] }",
                "[test.suites.integration]\ntimeout = \"soon\"",
                "[test.suites.integration]\nexplicit = \"yes\"",
                "[java.test.suites.integration]\njvm-args = \"-Xmx1g\"",
                "[test.suites.integration]\ntags = \"integration\"",
                "[test.suites.integration]\ntags = [\"slow | bench\"]",
                "[test.suites.integration]\ntags = [\"integration\"]\nexclude-tags = [\"!slow\"]",
                "[test.suites.\"int test\"]\ntags = [\"a\"]",
                "[test.suites.main]\ntags = [\"a\"]",
                "[test.suites.intTest]\ntags = [\"a\"]\n[test.suites.inttest]\ntags = [\"b\"]",
                "[test]\nsuites = [\"integration\"]")) {
            assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + "\n" + bad + "\n"))
                    .as(bad)
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessageContaining("suites");
        }
    }

    @Test
    void a_suite_may_hold_capitals() {
        assertThat(JkBuildParser.parse(PROJECT + "\n[test.suites.integrationTest]\ntags = [\"slow\"]\n")
                        .build()
                        .testSuites())
                .containsOnlyKeys("integrationTest");
    }

    @Test
    void test_assertions_default_on_and_take_only_a_boolean() {
        assertThat(JkBuildParser.parse(PROJECT).build().testAssertions()).isTrue();
        assertThat(JkBuildParser.parse(PROJECT + """

                [java.test]
                assertions = false
                """).build().testAssertions()).isFalse();
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                assertions = "off"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].assertions must be true or false");
    }

    @Test
    void test_failure_snapshot_is_off_unless_the_module_turns_it_on_and_takes_only_a_boolean() {
        assertThat(JkBuildParser.parse(PROJECT).build().testFailureSnapshot()).isFalse();
        assertThat(JkBuildParser.parse(PROJECT + """

                [java.test]
                failure-snapshot = true
                """).build().testFailureSnapshot())
                .isTrue();
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [java.test]
                failure-snapshot = "on"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[java.test].failure-snapshot must be true or false");
    }

    @Test
    void test_coverage_is_off_unless_the_module_turns_every_run_into_a_coverage_run() {
        assertThat(JkBuildParser.parse(PROJECT).build().testCoverage()).isFalse();
        assertThat(JkBuildParser.parse(PROJECT + """

                [test]
                coverage = true
                """).build().testCoverage()).isTrue();
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [test]
                coverage = "yes"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].coverage must be true or false");
    }

    @Test
    void parses_test_tools_as_names_on_path() {
        assertThat(JkBuildParser.parse(PROJECT).build().testTools()).isEmpty();
        assertThat(JkBuildParser.parse(PROJECT + """

                [test]
                tools = ["node", "git", "node"]
                """).build().testTools()).containsExactly("node", "git");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [test]
                tools = ["/usr/bin/node"]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].tools names an executable on PATH, not a path");
        assertThatThrownBy(() -> JkBuildParser.parse(PROJECT + """

                [test]
                tools = [1]
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[test].tools must be an array of executable names");
    }

    @Test
    void parses_optional_description() {
        JkBuild parsed = JkBuildParser.parse("""
                description = "A widget for widgeting."
                """ + PROJECT);
        assertThat(parsed.project().description()).isEqualTo("A widget for widgeting.");
    }

    @Test
    void blank_description_normalises_to_null() {
        JkBuild parsed = JkBuildParser.parse("""
                description = "   "
                """ + PROJECT);
        assertThat(parsed.project().description()).isNull();
    }

    @Test
    void missing_name_rejected() {
        assertThatThrownBy(() -> JkBuildParser.parse(""))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("name");
    }

    @Test
    void identity_keys_under_a_table_are_refused_as_stranded() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                [project]
                group    = "com.example"
                name     = "widget"
                version  = "1.0.0"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(
                        "missing required key `name`; found it under [project], move it above the first table");
    }

    /**
     * {@code java} is a release the toolchain JDK cross-compiles for, so a level below jk's floor
     * of 17 is a manifest that parses: a module whose sources or dependencies still need an API a
     * later JDK removed keeps the release that carries it. The runtime floor stays on {@code jdk}.
     */
    @Test
    void java_below_the_floor_is_a_release_the_toolchain_cross_compiles() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                version  = 11
                """);
        assertThat(parsed.project().java()).isEqualTo(11);
    }

    @Test
    void rejects_java_below_the_oldest_release_javac_compiles_for() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                version  = 7
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("version = 7")
                .hasMessageContaining("8");
    }

    @Test
    void java_accepts_quoted_string_and_coerces() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                version  = "25"
                """);
        assertThat(parsed.project().java()).isEqualTo(25);
    }

    @Test
    void rejects_non_numeric_java_string() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                version  = "twenty-five"
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("java");
    }

    @Test
    void rejects_project_jdk_below_17() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"
                jdk      = { version = "8" }
                version  = 25
                """))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("jdk = 8");
    }

    @Test
    void parses_format_block() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [format]
                style  = "standard"

                [java.format]
                java   = "palantir"
                kotlin = "kotlinlang"
                """);
        assertThat(parsed.format().style()).isEqualTo("standard");
        assertThat(parsed.format().java()).isEqualTo("palantir");
        assertThat(parsed.format().kotlin()).isEqualTo("kotlinlang");
        assertThat(parsed.format().optimizeImports()).isNull();
        assertThat(parsed.format().importOrder()).isNull();
        assertThat(parsed.format().removeUnusedImports()).isNull();
    }

    @Test
    void parses_format_hygiene_toggles() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [java.format]
                optimize-imports       = false
                import-order           = false
                remove-unused-imports  = true
                """);
        assertThat(parsed.format().optimizeImports()).isFalse();
        assertThat(parsed.format().importOrder()).isFalse();
        assertThat(parsed.format().removeUnusedImports()).isTrue();
    }

    @Test
    void format_block_absent_is_empty() {
        JkBuild parsed = JkBuildParser.parse(PROJECT);
        assertThat(parsed.format()).isEqualTo(JkBuild.FormatConfig.EMPTY);
        assertThat(parsed.format().java()).isNull();
        assertThat(parsed.format().enforce()).isFalse();
        assertThat(parsed.format().ratchetFrom()).isNull();
    }

    @Test
    void parses_format_enforce_and_its_ratchet() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [format]
                enforce      = true
                ratchet-from = "origin/main"
                """);
        assertThat(parsed.format().enforce()).isTrue();
        assertThat(parsed.format().ratchetFrom()).isEqualTo("origin/main");
    }

    @Test
    void parses_format_exclude_globs() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [format]
                exclude = ["vendor/**", "**/legacy/*.java"]
                """);
        assertThat(parsed.format().exclude()).containsExactly("vendor/**", "**/legacy/*.java");
        assertThat(JkBuild.FormatConfig.EMPTY.exclude()).isEmpty();
    }

    @Test
    void a_generated_source_root_compiles_as_an_extra_source_root_and_is_known_as_generated() {
        JkBuild parsed = JkBuildParser.parse("""
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [java.build]
                extra-src     = ["src/extra/java"]
                generated-src = ["src/generated/java"]
                """);
        assertThat(parsed.build().extraSrc()).containsExactly("src/extra/java", "src/generated/java");
        assertThat(parsed.build().generatedSrc()).containsExactly("src/generated/java");
    }

    @Test
    void a_generated_source_root_must_be_a_directory_string() {
        assertThatThrownBy(() -> JkBuildParser.parse("""
                        name     = "widget"
                        version  = "1.0.0"

                        [java]
                        group    = "com.example"

                        [java.build]
                        generated-src = [1]
                        """))
                .hasMessageContaining("[java.build].generated-src must be an array of directory strings");
    }

    @Test
    void format_refuses_an_unknown_key_and_a_mistyped_value() {
        String head = """
                name     = "widget"
                version  = "1.0.0"

                [java]
                group    = "com.example"

                [format]
                """;
        assertThatThrownBy(() -> JkBuildParser.parse(head + "enforced = true\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("[format] unknown key `enforced`");
        assertThatThrownBy(() -> JkBuildParser.parse(head + "style = 3\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("format.style must be a string");
        assertThatThrownBy(() -> JkBuildParser.parse(head + "enforce = \"yes\"\n"))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("format.enforce must be true or false");
    }
}
