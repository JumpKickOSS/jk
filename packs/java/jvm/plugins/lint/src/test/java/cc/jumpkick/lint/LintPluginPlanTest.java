// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lint;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.PluginConfig;
import cc.jumpkick.plugin.build.In;
import cc.jumpkick.plugin.build.TaskSpec;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** The {@code [java.lint]} table as the steps it registers: one per enabled tool, after compile, keyed on what it reads. */
class LintPluginPlanTest {

    @Test
    void the_plugin_names_itself_and_its_prefix() {
        var manifest = new LintPlugin().manifest();
        assertThat(manifest.id()).isEqualTo("jk-lint");
        assertThat(manifest.protocolPrefix()).isEqualTo("##JKLINT:");
    }

    @Test
    void an_empty_table_enables_nothing() {
        assertThat(LintPlugin.enabled(new PluginConfig("lint", Map.of()))).isEmpty();
    }

    @Test
    void each_tool_is_enabled_by_its_own_key() {
        PluginConfig config = new PluginConfig(
                "lint",
                Map.of(
                        "checkstyle",
                        "config/checkstyle.xml",
                        "pmd",
                        List.of("category/java/bestpractices.xml"),
                        "spotbugs",
                        true,
                        "detekt",
                        true));
        assertThat(LintPlugin.enabled(config))
                .containsExactly(LintTool.CHECKSTYLE, LintTool.PMD, LintTool.SPOTBUGS, LintTool.DETEKT);
    }

    /** A tool's own roots win over the table's: Checkstyle reads the tests where PMD does not (commons-io). */
    @Test
    void a_tools_own_sources_replace_the_tables() {
        PluginConfig config = new PluginConfig(
                "lint",
                Map.of("checkstyle-sources", List.of("src/main/java", "src/test/java"), "pmd", List.of("r.xml")));
        assertThat(LintPlugin.sourceRoots(LintTool.CHECKSTYLE, config))
                .containsExactly("src/main/java", "src/test/java");
        assertThat(LintPlugin.sourceRoots(LintTool.PMD, config))
                .containsExactly("src/main/java", "src/main/groovy", "src/main/scala");
        assertThat(LintPlugin.sourceRoots(
                        LintTool.PMD,
                        new PluginConfig("lint", Map.of("sources", List.of("a"), "pmd-sources", List.of("b")))))
                .containsExactly("b");
    }

    /** The Checkstyle step: the Java roots, the configuration and the classes dir are its key. */
    @Test
    void the_checkstyle_step_reads_the_sources_the_configuration_and_the_classes() {
        TaskSpec spec = LintPlugin.task(
                LintTool.CHECKSTYLE,
                new PluginConfig(
                        "lint",
                        Map.of(
                                "checkstyle",
                                "config/checkstyle.xml",
                                "checkstyle-suppressions",
                                "config/suppressions.xml",
                                "sources",
                                List.of("src/main/java", "src/test/java"))));

        assertThat(spec.name()).isEqualTo("lint-checkstyle");
        assertThat(spec.declaredInputs())
                .containsExactly(
                        In.projectFiles("src/main/java"),
                        In.projectFiles("src/test/java"),
                        In.projectFiles("config"),
                        In.projectFiles("config/suppressions.xml"),
                        In.classes(),
                        In.config());
        assertThat(spec.declaredOutputs()).containsExactly("lint/checkstyle");
        assertThat(spec.sourcesContributions()).isEmpty();
        assertThat(spec.body()).isNotNull();
    }

    /**
     * A {@code [java.lint.<name>]} entry is a Checkstyle run of its own: its step, output and inputs
     * carry the entry's name and configuration, the table's shared {@code checkstyle-version}
     * included and the table's own run and thresholds left out.
     */
    @Test
    void an_entry_is_a_checkstyle_step_of_its_own_over_its_scoped_configuration() {
        PluginConfig table = new PluginConfig(
                "lint",
                Map.of(
                        "checkstyle",
                        "config/checkstyle.xml",
                        "checkstyle-version",
                        "12.1.2",
                        "fail-on",
                        "warning",
                        PluginConfig.ENTRIES,
                        Map.of(
                                "nohttp",
                                Map.of(
                                        "checkstyle",
                                        "config/nohttp-checkstyle.xml",
                                        "checkstyle-suppressions",
                                        "config/nohttp-suppressions.xml",
                                        "sources",
                                        List.of(".")))));

        assertThat(LintPlugin.checkstyleRuns(table)).containsExactly("nohttp");
        PluginConfig scoped = LintPlugin.scoped(table, "nohttp");
        assertThat(scoped.values())
                .containsEntry("checkstyle", "config/nohttp-checkstyle.xml")
                .containsEntry("checkstyle-version", "12.1.2")
                .doesNotContainKey("fail-on")
                .doesNotContainKey(PluginConfig.ENTRIES);
        PluginConfig own = new PluginConfig(
                "lint",
                Map.of(
                        "checkstyle-version",
                        "12.1.2",
                        PluginConfig.ENTRIES,
                        Map.of("nohttp", Map.of("checkstyle", "n.xml", "checkstyle-version", "13.0.0"))));
        assertThat(LintPlugin.scoped(own, "nohttp").values())
                .as("a run's own Checkstyle release over the table's")
                .containsEntry("checkstyle-version", "13.0.0");
        TaskSpec spec = LintPlugin.task(LintTool.CHECKSTYLE, scoped, "nohttp");
        assertThat(spec.name()).isEqualTo("lint-checkstyle-nohttp");
        assertThat(spec.declaredInputs())
                .containsExactly(
                        In.projectFiles("."),
                        In.projectFiles("config"),
                        In.projectFiles("config/nohttp-suppressions.xml"),
                        In.classes(),
                        In.config());
        assertThat(spec.declaredOutputs()).containsExactly("lint/checkstyle-nohttp");
    }

    @Test
    void an_entry_name_that_is_not_a_plain_name_is_refused() {
        for (String run : List.of("x/../../..", "..", ".", "", "a b", "a\\b")) {
            PluginConfig table =
                    new PluginConfig("lint", Map.of(PluginConfig.ENTRIES, Map.of(run, Map.of("checkstyle", "n.xml"))));
            assertThatThrownBy(() -> LintPlugin.checkstyleRuns(table))
                    .as(run)
                    .isInstanceOf(IllegalArgumentException.class)
                    .hasMessage("[java.lint." + run + "] is not a plain name; use letters, digits, '.', '_' or '-'");
        }
    }

    /** A rule set at a URL is the engine's to fetch and key: no module file is declared for it. */
    @Test
    void a_checkstyle_rule_set_at_a_url_is_not_a_project_input() {
        TaskSpec spec = LintPlugin.task(
                LintTool.CHECKSTYLE,
                new PluginConfig("lint", Map.of("checkstyle", "https://example.com/build/checks.xml")));

        assertThat(spec.declaredInputs())
                .containsExactly(
                        In.projectFiles("src/main/java"),
                        In.projectFiles("src/main/groovy"),
                        In.projectFiles("src/main/scala"),
                        In.classes(),
                        In.config());
    }

    /** PMD's rulesets: a file in the module is an input, a built-in category is not. */
    @Test
    void the_pmd_step_keys_on_ruleset_files_but_not_built_in_categories() {
        TaskSpec spec = LintPlugin.task(
                LintTool.PMD,
                new PluginConfig("lint", Map.of("pmd", List.of("category/java/bestpractices.xml", "config/pmd.xml"))));

        assertThat(spec.name()).isEqualTo("lint-pmd");
        assertThat(spec.declaredInputs())
                .containsExactly(
                        In.projectFiles("src/main/java"),
                        In.projectFiles("src/main/groovy"),
                        In.projectFiles("src/main/scala"),
                        In.projectFiles("config"),
                        In.classes(),
                        In.compileClasspath(),
                        In.config());
    }

    /** A rule set names others beside it: an edit of one runs the tool again. */
    @Test
    void the_files_beside_a_rule_set_are_keyed() {
        assertThat(LintPlugin.configFiles(
                        LintTool.PMD, new PluginConfig("lint", Map.of("pmd", List.of("pmd.xml", "config/a/b.xml")))))
                .containsExactly("pmd.xml", "*.xml", "config/a");
    }

    /** SpotBugs analyses classes against the compile classpath. */
    @Test
    void the_spotbugs_step_reads_the_compile_classpath_too() {
        TaskSpec spec = LintPlugin.task(
                LintTool.SPOTBUGS,
                new PluginConfig(
                        "lint",
                        Map.of(
                                "spotbugs",
                                true,
                                "spotbugs-exclude",
                                List.of("config/spotbugs-exclude.xml", "dev/global.xml"))));

        assertThat(spec.declaredInputs())
                .containsExactly(
                        In.projectFiles("src/main/java"),
                        In.projectFiles("src/main/groovy"),
                        In.projectFiles("src/main/scala"),
                        In.projectFiles("config/spotbugs-exclude.xml"),
                        In.projectFiles("dev/global.xml"),
                        In.classes(),
                        In.compileClasspath(),
                        In.config());
        assertThat(spec.declaredOutputs()).containsExactly("lint/spotbugs");
    }

    /** detekt reads the Kotlin roots. */
    @Test
    void the_detekt_step_reads_the_kotlin_sources() {
        TaskSpec spec = LintPlugin.task(LintTool.DETEKT, new PluginConfig("lint", Map.of("detekt", true)));

        assertThat(spec.name()).isEqualTo("lint-detekt");
        assertThat(spec.declaredInputs())
                .containsExactly(In.projectFiles("src/main/kotlin"), In.classes(), In.config());
    }

    /** A checkstyle property naming a side file the rule set reads is keyed; one naming a directory is not. */
    @Test
    void checkstyle_properties_that_name_files_are_keyed() {
        PluginConfig config = new PluginConfig(
                "lint",
                Map.of(
                        "checkstyle",
                        "config/checkstyle.xml",
                        "checkstyle-properties",
                        Map.of(
                                "import.control", "config/import-control.xml",
                                "checkstyle.build.directory", "target")));

        assertThat(LintPlugin.configFiles(LintTool.CHECKSTYLE, config))
                .containsExactly("config", "config/import-control.xml");
    }
}
