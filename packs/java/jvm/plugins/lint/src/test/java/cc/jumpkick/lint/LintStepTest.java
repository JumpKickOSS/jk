// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lint;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.plugin.testing.FakeBuildIo;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.jar.Attributes;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import java.util.zip.ZipEntry;
import javax.tools.JavaCompiler;
import javax.tools.ToolProvider;
import org.junit.jupiter.api.Tag;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The step body over the shared engine fake and real forks of Checkstyle and SpotBugs (their
 * closures are this test's classpath): a violation reaches the diagnostics with its file, line and
 * rule id, its severity decides the step's fate under {@code fail-on}, the report lands in the
 * declared output, and a clean source is a step with no finding.
 */
class LintStepTest {

    /**
     * A lint tool's JVM collects with the serial collector and gives freed heap back (Checkstyle,
     * PMD and SpotBugs over commons-io: 288, 247 and 401 MiB against 439, 312 and 422 under G1, at
     * the same walls), and the JIT stays tiered (C1 alone cost commons-lang's Checkstyle 40-60 %).
     */
    @Test
    void aToolJvmCollectsSeriallyAndGivesHeapBack() {
        assertThat(LintStep.TOOL_JVM_FLAGS)
                .contains("-XX:+UseSerialGC", "-XX:MaxHeapFreeRatio=30")
                .noneMatch(f -> f.startsWith("-XX:GCTimeRatio") || f.startsWith("-XX:TieredStopAtLevel"));
    }

    private static final String CONFIG = """
            <?xml version="1.0"?>
            <!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN"
                "https://checkstyle.org/dtds/configuration_1_3.dtd">
            <module name="Checker">
              <property name="severity" value="%s"/>
              <module name="TreeWalker">
                <module name="MagicNumber"/>
              </module>
            </module>
            """;

    private static final String SOURCE = """
            package demo;

            public final class Sample {
                public static int twice(int n) {
                    return n * 42;
                }
            }
            """;

    private static final String REF_COMPARISON = """
            package demo;

            public final class Sample {
                public static boolean same(Integer a, Integer b) {
                    return a == b;
                }
            }
            """;

    private static final String CLEAN = """
            package demo;

            public final class Sample {
                public static boolean same(Integer a, Integer b) {
                    return a.equals(b);
                }
            }
            """;

    @Test
    @Tag("integration") // forks Checkstyle
    void a_violation_is_a_warning_diagnostic_with_the_rule_id_and_the_step_passes(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "warning", SOURCE);

        LintStep.run(io, LintTool.CHECKSTYLE);

        Path source = tmp.resolve("src/main/java/demo/Sample.java");
        assertThat(io.diagnostics())
                .containsExactly("warning: " + source + ":5:20: '42' is a magic number. [MagicNumber]");
        assertThat(tmp.resolve("scratch/lint/checkstyle/checkstyle.xml")).isRegularFile();
        assertThat(io.labels()).containsExactly("checkstyle (1 root)");
    }

    @Test
    @Tag("integration") // forks Checkstyle
    void an_error_severity_violation_fails_the_step_and_is_an_error_diagnostic(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE);

        assertThatThrownBy(() -> LintStep.run(io, LintTool.CHECKSTYLE))
                .hasMessageContaining("checkstyle: 1 finding at or above `fail-on = \"error\"`");
        assertThat(io.diagnostics())
                .singleElement()
                .asString()
                .startsWith("error: ")
                .contains("[MagicNumber]");
    }

    @Test
    @Tag("integration") // forks Checkstyle
    void fail_on_warning_fails_on_a_warning_and_never_fails_on_nothing(@TempDir Path tmp) throws Exception {
        FakeBuildIo strict =
                lintModule(tmp.resolve("strict"), "warning", SOURCE).config("fail-on", "warning");
        assertThatThrownBy(() -> LintStep.run(strict, LintTool.CHECKSTYLE))
                .hasMessageContaining("fail-on = \"warning\"");

        FakeBuildIo lenient =
                lintModule(tmp.resolve("lenient"), "error", SOURCE).config("fail-on", "never");
        LintStep.run(lenient, LintTool.CHECKSTYLE);
        assertThat(lenient.diagnostics()).singleElement().asString().startsWith("error: ");
    }

    /** A tool's own threshold sits beside the table's: Checkstyle at error-only while the table fails on warnings. */
    @Test
    @Tag("integration") // forks Checkstyle
    void a_tools_own_fail_on_overrides_the_tables(@TempDir Path tmp) throws Exception {
        FakeBuildIo own = lintModule(tmp.resolve("own"), "warning", SOURCE)
                .config("fail-on", "warning")
                .config("checkstyle-fail-on", "error");
        LintStep.run(own, LintTool.CHECKSTYLE);
        assertThat(own.diagnostics()).singleElement().asString().startsWith("warning: ");

        FakeBuildIo strict =
                lintModule(tmp.resolve("strict"), "warning", SOURCE).config("checkstyle-fail-on", "warning");
        assertThatThrownBy(() -> LintStep.run(strict, LintTool.CHECKSTYLE))
                .hasMessageContaining("checkstyle: 1 finding at or above `checkstyle-fail-on = \"warning\"`");
    }

    @Test
    @Tag("integration") // forks Checkstyle
    void a_clean_source_has_no_finding(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE.replace("n * 42", "n * 2"));

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).isEmpty();
    }

    @Test
    void a_module_without_the_source_roots_writes_an_empty_report(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config("checkstyle", "checkstyle.xml");

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).isEmpty();
        assertThat(io.labels()).containsExactly("checkstyle (no sources)");
        assertThat(tmp.resolve("scratch/lint/checkstyle/checkstyle.xml")).isEmptyFile();
    }

    /** nacos's maintainer-sdk-test: every source under the roots matches an exclude glob, so there is nothing to lint. */
    @Test
    void a_module_whose_sources_are_all_excluded_is_a_no_op(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE).config("exclude", List.of("**/demo/**"));

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).isEmpty();
        assertThat(io.labels()).containsExactly("checkstyle (no sources)");
        assertThat(tmp.resolve("scratch/lint/checkstyle/checkstyle.xml")).isEmptyFile();
    }

    /** The import names a rule set the module does not hold; the step is a warning row, not a failed build. */
    @Test
    void a_configuration_the_module_does_not_hold_is_a_warning_and_the_step_passes(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE).config("checkstyle", "config/sun_checks.xml");

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics())
                .containsExactly("warning: checkstyle: `config/sun_checks.xml` is not a file in the module;"
                        + " nothing linted\n  copy the rule set there or point [java.lint] checkstyle at it"
                        + "\n  a jar resource works when checkstyle-classpath names the jar");
        assertThat(io.labels()).containsExactly("checkstyle (no configuration)");
        assertThat(tmp.resolve("scratch/lint/checkstyle/checkstyle.xml")).isEmptyFile();
    }

    /** A rule set at a URL reaches the step as the engine-fetched {@code checkstyle-config} extra, not a module file. */
    @Test
    @Tag("integration") // forks Checkstyle
    void a_rule_set_at_a_url_is_read_from_the_fetched_extra(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "warning", SOURCE)
                .config("checkstyle", "https://example.com/build/checks.xml")
                .extra(
                        "checkstyle-config",
                        FakeBuildIo.write(tmp.resolve("fetched/checks.xml"), CONFIG.formatted("warning")));
        Files.delete(tmp.resolve("checkstyle.xml"));

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).singleElement().asString().contains("[MagicNumber]");
        assertThat(io.labels()).containsExactly("checkstyle (1 root)");
    }

    /**
     * {@code checkstyle-suppressions} reaches the rule set as Maven's {@code checkstyle.suppressions.file}
     * property, through Checkstyle's own {@code -p} file, so a {@code SuppressionFilter} over it applies.
     */
    @Test
    @Tag("integration") // forks Checkstyle
    void the_suppressions_file_reaches_the_rule_set_through_checkstyles_property(@TempDir Path tmp) throws Exception {
        String filtered = CONFIG.formatted("warning")
                .replace(
                        "<module name=\"TreeWalker\">",
                        "<module name=\"SuppressionFilter\"><property name=\"file\" value=\"${checkstyle.suppressions.file}\"/></module>"
                                + "<module name=\"TreeWalker\">");
        FakeBuildIo io =
                lintModule(tmp, "warning", SOURCE).config("checkstyle-suppressions", "config/suppressions.xml");
        FakeBuildIo.write(tmp.resolve("checkstyle.xml"), filtered);
        FakeBuildIo.write(tmp.resolve("config/suppressions.xml"), """
                <?xml version="1.0"?>
                <!DOCTYPE suppressions PUBLIC "-//Checkstyle//DTD SuppressionFilter Configuration 1.2//EN"
                    "https://checkstyle.org/dtds/suppressions_1_2.dtd">
                <suppressions>
                  <suppress files="Sample\\.java" checks="MagicNumber"/>
                </suppressions>
                """);

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).isEmpty();
        assertThat(io.labels()).containsExactly("checkstyle (1 root)");
    }

    /**
     * A suppressions file applies though the rule set names no {@code SuppressionFilter}, as under
     * maven-checkstyle-plugin, which adds its {@code <suppressionsLocation>} to the checker itself
     * (commons-text's rule set names none: every one of its suppressions was ignored).
     */
    @Test
    @Tag("integration") // forks Checkstyle
    void the_suppressions_file_applies_where_the_rule_set_names_no_filter(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE).config("checkstyle-suppressions", "config/suppressions.xml");
        FakeBuildIo.write(tmp.resolve("config/suppressions.xml"), """
                <?xml version="1.0"?>
                <!DOCTYPE suppressions PUBLIC "-//Checkstyle//DTD SuppressionFilter Configuration 1.2//EN"
                    "https://checkstyle.org/dtds/suppressions_1_2.dtd">
                <suppressions>
                  <suppress files="Sample.java" checks="MagicNumber"/>
                </suppressions>
                """);

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics()).isEmpty();
    }

    /** The filter goes under the rule set's root module, the rule set itself untouched. */
    @Test
    void a_suppression_filter_joins_a_copy_of_the_rule_set(@TempDir Path tmp) throws Exception {
        Path rules = FakeBuildIo.write(tmp.resolve("checkstyle.xml"), CONFIG.formatted("error"));
        Path report = tmp.resolve("out/lint/checkstyle/checkstyle.xml");

        String copy = LintStep.withSuppressionFilter(rules.toString(), "/m/sup&pressions.xml", report);

        assertThat(Path.of(copy)).isEqualTo(report.resolveSibling("checkstyle-rules.xml"));
        assertThat(Files.readString(Path.of(copy)))
                .contains("<module name=\"Checker\">\n  <module name=\"SuppressionFilter\">\n"
                        + "    <property name=\"file\" value=\"/m/sup&amp;pressions.xml\"/>\n  </module>")
                .contains("<module name=\"MagicNumber\"/>");
        assertThat(Files.readString(rules)).isEqualTo(CONFIG.formatted("error"));
        assertThat(LintStep.withSuppressionFilter("acme/checkstyle.xml", "s.xml", report))
                .as("a classpath resource is handed over as written")
                .isEqualTo("acme/checkstyle.xml");
    }

    /**
     * A rule set inside a jar on {@code checkstyle-classpath} — the shape spring-cloud-build ships
     * in spring-cloud-build-tools — runs as Checkstyle reads a classpath resource, with {@code
     * checkstyle-header} reaching a Header check as {@code checkstyle.header.file} and every {@code
     * checkstyle-properties} entry reaching the rule set through the same {@code -p} file.
     */
    @Test
    @Tag("integration") // forks Checkstyle
    void a_rule_set_inside_a_classpath_jar_runs_with_its_header_and_properties(@TempDir Path tmp) throws Exception {
        String rules = CONFIG.formatted("warning")
                .replace(
                        "<module name=\"TreeWalker\">",
                        "<module name=\"Header\"><property name=\"headerFile\" value=\"${checkstyle.header.file}\"/></module>"
                                + "<module name=\"SuppressionFilter\"><property name=\"file\" value=\"${acme.suppressions}\"/></module>"
                                + "<module name=\"TreeWalker\">");
        Path jar = tmp.resolve("tool/acme-rules.jar");
        Files.createDirectories(jar.getParent());
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(jar))) {
            out.putNextEntry(new ZipEntry("acme/checkstyle.xml"));
            out.write(rules.getBytes(StandardCharsets.UTF_8));
            out.closeEntry();
            out.putNextEntry(new ZipEntry("acme/header.txt"));
            out.write("// Copyright Acme\n".getBytes(StandardCharsets.UTF_8));
            out.closeEntry();
        }
        FakeBuildIo io = lintModule(tmp, "warning", SOURCE)
                .config("checkstyle", "acme/checkstyle.xml")
                .config("checkstyle-classpath", List.of("com.acme:acme-rules:1.0"))
                .config("checkstyle-header", "acme/header.txt")
                .config("checkstyle-properties", Map.of("acme.suppressions", "config/suppressions.xml"))
                .extra("checkstyle-classpath", jar);
        Files.delete(tmp.resolve("checkstyle.xml"));
        FakeBuildIo.write(tmp.resolve("config/suppressions.xml"), """
                <?xml version="1.0"?>
                <!DOCTYPE suppressions PUBLIC "-//Checkstyle//DTD SuppressionFilter Configuration 1.2//EN"
                    "https://checkstyle.org/dtds/suppressions_1_2.dtd">
                <suppressions>
                  <suppress files="Sample\\.java" checks="MagicNumber"/>
                </suppressions>
                """);

        LintStep.run(io, LintTool.CHECKSTYLE);

        assertThat(io.diagnostics())
                .singleElement()
                .asString()
                .contains("[Header]")
                .doesNotContain("MagicNumber");
        assertThat(io.labels()).containsExactly("checkstyle (1 root)");
    }

    /** A {@code [java.lint.<name>]} entry is a Checkstyle run of its own, under its own step, output and extras. */
    @Test
    @Tag("integration") // forks Checkstyle
    void an_entry_is_a_checkstyle_run_of_its_own(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "warning", SOURCE)
                .config("*", Map.of("nohttp", Map.of("checkstyle", "https://example.com/build/nohttp.xml")))
                .extra("checkstyle-nohttp", closureJar(tmp, "checkstyle-nohttp-closure.jar"))
                .extra(
                        "checkstyle-config-nohttp",
                        FakeBuildIo.write(tmp.resolve("fetched/nohttp.xml"), CONFIG.formatted("warning")));

        LintStep.run(io, LintTool.CHECKSTYLE, "nohttp");

        assertThat(io.diagnostics())
                .singleElement()
                .asString()
                .startsWith("warning: ")
                .contains("[MagicNumber]");
        assertThat(io.labels()).containsExactly("checkstyle:nohttp (1 root)");
        assertThat(tmp.resolve("scratch/lint/checkstyle-nohttp/checkstyle.xml")).isRegularFile();
    }

    /** SpotBugs runs over the compiled classes; a high-priority pattern is an error that fails the step. */
    @Test
    @Tag("integration") // forks SpotBugs
    void spotbugs_reports_a_pattern_against_the_classes_and_a_high_priority_one_fails_the_step(@TempDir Path tmp)
            throws Exception {
        FakeBuildIo io = spotbugsModule(tmp, REF_COMPARISON);

        assertThatThrownBy(() -> LintStep.run(io, LintTool.SPOTBUGS))
                .isInstanceOf(IllegalStateException.class)
                .hasMessageStartingWith("spotbugs: 1 finding at or above `fail-on = \"error\"`");
        Path source = tmp.resolve("src/main/java/demo/Sample.java");
        assertThat(io.diagnostics())
                .singleElement()
                .asString()
                .startsWith("error: " + source + ":5: ")
                .endsWith("[RC_REF_COMPARISON]");
        assertThat(tmp.resolve("scratch/lint/spotbugs/spotbugs.xml")).isRegularFile();
        assertThat(io.labels()).containsExactly("spotbugs (1 root)");
    }

    @Test
    @Tag("integration") // forks SpotBugs
    void spotbugs_over_clean_classes_has_no_finding(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = spotbugsModule(tmp, CLEAN);

        LintStep.run(io, LintTool.SPOTBUGS);

        assertThat(io.diagnostics()).isEmpty();
        assertThat(tmp.resolve("scratch/lint/spotbugs/spotbugs.xml")).isRegularFile();
    }

    /** Two source roots: PMD takes one {@code --dir} per root, detekt one comma-separated {@code --input}. */
    @Test
    void two_source_roots_are_spelled_the_way_each_tool_reads_them(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config(Map.of("pmd", List.of("rulesets/java/quickstart.xml")));
        Path main = tmp.resolve("src/main/java");
        Path test = tmp.resolve("src/test/java");
        Path report = tmp.resolve("report.xml");

        List<String> pmd = LintStep.arguments(LintTool.PMD, io, List.of(main, test), report);
        List<String> detekt = LintStep.arguments(LintTool.DETEKT, io, List.of(main, test), report);

        assertThat(pmd).containsSequence("--dir", main.toString(), "--dir", test.toString());
        assertThat(pmd).doesNotContain(main + File.pathSeparator + test);
        assertThat(detekt).containsSequence("--input", main + "," + test);
    }

    /** Maven's default ruleset is not one of PMD's: jk carries it, and hands PMD a file under the step's output. */
    @Test
    void the_maven_pmd_plugins_default_ruleset_is_handed_to_pmd_as_a_file(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint")
                .config(Map.of(
                        "pmd", List.of("rulesets/java/maven-pmd-plugin-default.xml", "category/java/security.xml")));
        Path report = Files.createDirectories(tmp.resolve("scratch/lint/pmd")).resolve("pmd.xml");

        List<String> pmd = LintStep.arguments(LintTool.PMD, io, List.of(tmp.resolve("src/main/java")), report);

        Path bundled = report.resolveSibling("maven-pmd-plugin-default.xml");
        assertThat(pmd).containsSequence("--rulesets", bundled + ",category/java/security.xml");
        assertThat(bundled)
                .content()
                .contains("Default Maven PMD Plugin Ruleset")
                .contains("UselessParentheses");
    }

    /** SpotBugs reports at medium confidence as the Maven plugin does by default; {@code spotbugs-threshold} lowers or raises it. */
    @Test
    void spotbugs_reports_at_the_tables_confidence_medium_by_default(@TempDir Path tmp) throws Exception {
        Path report = tmp.resolve("report.xml");
        FakeBuildIo byDefault = new FakeBuildIo(tmp.resolve("d"), "lint").config(Map.of("spotbugs", true));
        FakeBuildIo low =
                new FakeBuildIo(tmp.resolve("l"), "lint").config(Map.of("spotbugs", true, "spotbugs-threshold", "low"));

        assertThat(LintStep.arguments(LintTool.SPOTBUGS, byDefault, List.of(), report))
                .contains("-medium")
                .doesNotContain("-low");
        assertThat(LintStep.arguments(LintTool.SPOTBUGS, low, List.of(), report))
                .contains("-low");
    }

    /** The detector keys are SpotBugs's own flags, and the plugin jars the engine fetched ride {@code -pluginList}. */
    @Test
    void spotbugs_detector_keys_and_plugin_jars_reach_the_command_line(@TempDir Path tmp) throws Exception {
        Path report = tmp.resolve("report.xml");
        Path plugins = Files.createDirectories(tmp.resolve("plugins"));
        Path jar = Files.writeString(plugins.resolve("findsecbugs-plugin-1.14.0.jar"), "");
        FakeBuildIo io = new FakeBuildIo(tmp.resolve("m"), "lint")
                .config(Map.of(
                        "spotbugs",
                        true,
                        "spotbugs-max-rank",
                        15L,
                        "spotbugs-omit-visitors",
                        List.of("ConstructorThrow", "FindReturnRef"),
                        "spotbugs-visitors",
                        List.of("FindNullDeref")))
                .extra("spotbugs-plugins", plugins);

        List<String> args = LintStep.arguments(LintTool.SPOTBUGS, io, List.of(), report);

        assertThat(args)
                .containsSequence("-maxRank", "15")
                .containsSequence("-omitVisitors", "ConstructorThrow,FindReturnRef")
                .containsSequence("-visitors", "FindNullDeref")
                .containsSequence("-pluginList", jar.toString());
        FakeBuildIo bare = new FakeBuildIo(tmp.resolve("b"), "lint").config(Map.of("spotbugs", true));
        assertThat(LintStep.arguments(LintTool.SPOTBUGS, bare, List.of(), report))
                .doesNotContain("-maxRank", "-omitVisitors", "-visitors", "-pluginList");
    }

    /** Every {@code spotbugs-exclude} filter file is its own {@code -exclude}, so a finding any matches is left out. */
    @Test
    void every_spotbugs_filter_file_is_an_exclude(@TempDir Path tmp) throws Exception {
        Path module = tmp.resolve("m");
        FakeBuildIo io = new FakeBuildIo(module, "lint")
                .config(Map.of(
                        "spotbugs",
                        true,
                        "spotbugs-exclude",
                        List.of("src/main/findbugs/exclude.xml", "../dev-support/findbugs-exclude-global.xml")));

        List<String> args = LintStep.arguments(LintTool.SPOTBUGS, io, List.of(), tmp.resolve("report.xml"));

        assertThat(args)
                .containsSequence(
                        "-exclude",
                        module.resolve("src/main/findbugs/exclude.xml").toString())
                .containsSequence(
                        "-exclude",
                        module.resolve("../dev-support/findbugs-exclude-global.xml")
                                .toString());
    }

    /**
     * Checkstyle reads the Java sources under its roots, as Maven's Checkstyle does, not every file
     * there: commons-lang keeps a {@code doc-files/logo.png} under {@code src/main/java}, which
     * {@code NewlineAtEndOfFile} failed. Listed in an argument file; a Checkstyle 8 gets the files.
     */
    @Test
    void checkstyle_reads_the_java_sources_under_its_roots(@TempDir Path tmp) throws Exception {
        Path main = tmp.resolve("src/main/java");
        Files.createDirectories(main.resolve("org/a/doc-files"));
        Files.writeString(main.resolve("org/a/A.java"), "class A {}\n");
        Files.writeString(main.resolve("org/a/package.html"), "<p>\n");
        Files.write(main.resolve("org/a/doc-files/logo.png"), new byte[] {(byte) 0x89, 'P', 'N', 'G'});
        Path report = tmp.resolve("out/report.xml");
        Files.createDirectories(report.getParent());
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config(Map.of("checkstyle", "checkstyle.xml"));

        List<String> args = LintStep.arguments(LintTool.CHECKSTYLE, io, List.of(main), report);

        Path list = report.resolveSibling("checkstyle-files.txt");
        assertThat(args).endsWith("@" + list).doesNotContain(main.toString());
        String java = main.resolve("org/a/A.java").toAbsolutePath().toString().replace('\\', '/');
        assertThat(Files.readString(list)).isEqualTo("\"" + java + "\"\n");
        assertThat(LintStep.hasFiles(LintTool.CHECKSTYLE, tmp, List.of(main.resolve("org/a/doc-files")), io.config()))
                .isFalse();

        FakeBuildIo eight = new FakeBuildIo(tmp, "lint")
                .config(Map.of("checkstyle", "checkstyle.xml", "checkstyle-version", "8.45.1"));
        assertThat(LintStep.arguments(LintTool.CHECKSTYLE, eight, List.of(main), report))
                .endsWith(java);
    }

    /**
     * {@code checkstyle-includes} picks the files of a root: every one of the module for a rule set
     * over plain text (nohttp), but never version control's or a member's build output.
     */
    @Test
    void checkstyle_includes_picks_the_files_read(@TempDir Path tmp) throws Exception {
        for (String f : List.of(
                "jk.toml",
                "pom.xml",
                "README.md",
                "src/main/java/A.java",
                "src/main/java/target/B.java",
                ".git/config",
                "target/out.xml",
                "sub/jk.toml",
                "sub/target/out.xml")) FakeBuildIo.write(tmp.resolve(f), "x\n");
        Path report = tmp.resolve("../report.xml").normalize();
        FakeBuildIo all = new FakeBuildIo(tmp, "lint")
                .config(Map.of("checkstyle", "c.xml", "checkstyle-includes", List.of("**")));
        FakeBuildIo java = new FakeBuildIo(tmp, "lint").config(Map.of("checkstyle", "c.xml"));

        assertThat(checked(all, tmp, report))
                .containsExactly(
                        "README.md",
                        "jk.toml",
                        "pom.xml",
                        "src/main/java/A.java",
                        "src/main/java/target/B.java",
                        "sub/jk.toml");
        assertThat(checked(java, tmp, report)).containsExactly("src/main/java/A.java", "src/main/java/target/B.java");
        FakeBuildIo.write(tmp.resolve("docs/a.md"), "x\n");
        assertThat(LintStep.hasFiles(LintTool.CHECKSTYLE, tmp, List.of(tmp.resolve("docs")), all.config()))
                .isTrue();
        assertThat(LintStep.hasFiles(LintTool.CHECKSTYLE, tmp, List.of(tmp.resolve("docs")), java.config()))
                .isFalse();
    }

    private static List<String> checked(FakeBuildIo io, Path module, Path report) throws Exception {
        LintStep.checkstyleFiles(io.config(), module, List.of(module), report);
        String prefix = module.toAbsolutePath().toString().replace('\\', '/') + "/";
        return Files.readAllLines(report.resolveSibling("checkstyle-files.txt")).stream()
                .map(l -> l.substring(1 + prefix.length(), l.length() - 1))
                .toList();
    }

    /** PMD's type-resolving rules read what the module compiles against and its own classes. */
    @Test
    void pmd_is_given_the_module_s_classpath(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint")
                .config(Map.of("pmd", List.of("category/java/design.xml")))
                .classesDir(tmp.resolve("classes"));
        Path lib = io.compileOnly("lib.jar", "demo/Lib.class");

        assertThat(LintStep.arguments(LintTool.PMD, io, List.of(tmp), tmp.resolve("pmd.xml")))
                .containsSequence("--aux-classpath", tmp.resolve("classes") + File.pathSeparator + lib);
    }

    /** A threshold jk does not know is no threshold: it never quietly means {@code error}. */
    @Test
    void an_unknown_fail_on_is_refused() {
        Finding warning = new Finding("warning", null, 0, 0, "", "m");
        assertThat(LintStep.fails(warning, "warning")).isTrue();
        assertThat(LintStep.fails(warning, "error")).isFalse();
        assertThatThrownBy(() -> LintStep.fails(warning, "warn")).hasMessageContaining("fail-on = \"warn\"");
    }

    @Test
    void spotbugs_over_no_classes_is_a_no_op(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = spotbugsModule(tmp, CLEAN).classesDir(Files.createDirectories(tmp.resolve("none")));

        LintStep.run(io, LintTool.SPOTBUGS);

        assertThat(io.labels()).containsExactly("spotbugs (no classes)");
        assertThat(tmp.resolve("scratch/lint/spotbugs/spotbugs.xml")).isEmptyFile();
    }

    /** A class file SpotBugs cannot read was not judged: the step fails and says so. */
    @Test
    @Tag("integration") // forks SpotBugs
    void spotbugs_over_a_class_it_cannot_read_fails(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = spotbugsModule(tmp, CLEAN);
        Files.write(tmp.resolve("classes/demo/Broken.class"), new byte[] {(byte) 0xCA, (byte) 0xFE, 1, 2, 3});

        assertThatThrownBy(() -> LintStep.run(io, LintTool.SPOTBUGS))
                .hasMessageContaining("at or above `fail-on = \"error\"`");
        assertThat(io.diagnostics())
                .anySatisfy(d -> assertThat(d).startsWith("error: ").contains("SpotBugs did not analyse every class"));
    }

    /** {@code exclude} globs reach Checkstyle as {@code -x} path patterns and detekt as {@code --excludes}. */
    @Test
    void exclude_globs_are_passed_the_way_each_tool_leaves_paths_out(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint")
                .config(Map.of(
                        "checkstyle",
                        "checkstyle.xml",
                        "detekt",
                        true,
                        "exclude",
                        List.of("**/grpc/auto/**", "**/istio/**")));
        Path main = tmp.resolve("src/main/java");
        Path report = tmp.resolve("report.xml");

        List<String> checkstyle = LintStep.arguments(LintTool.CHECKSTYLE, io, List.of(main), report);
        List<String> detekt = LintStep.arguments(LintTool.DETEKT, io, List.of(main), report);

        assertThat(checkstyle)
                .containsSequence("-x", LintStep.excludeRegex("**/grpc/auto/**"))
                .containsSequence("-x", LintStep.excludeRegex("**/istio/**"));
        assertThat(detekt).containsSequence("--excludes", "**/grpc/auto/**,**/istio/**");
    }

    @Test
    void an_exclude_glob_is_the_regex_checkstyle_finds_in_an_absolute_path() {
        String regex = LintStep.excludeRegex("**/api/grpc/auto/**");
        assertThat("/w/api/src/main/java/com/acme/api/grpc/auto/Stub.java").containsPattern(regex);
        assertThat("/w/api/src/main/java/com/acme/api/grpc/Client.java").doesNotContainPattern(regex);
        assertThat("/w/src/gen/Model.java").containsPattern(LintStep.excludeRegex("src/gen/*.java"));
        assertThat("/w/src/gen/deep/Model.java").doesNotContainPattern(LintStep.excludeRegex("src/gen/*.java"));
        assertThat("/w/src/Model.java.bak").doesNotContainPattern(LintStep.excludeRegex("src/Model.java"));
    }

    @Test
    void a_double_star_inside_an_exclude_glob_spans_no_directory_too() {
        String regex = LintStep.excludeRegex("src/**/gen/*.java");
        assertThat("/w/src/gen/Model.java").containsPattern(regex);
        assertThat("/w/src/main/java/gen/Model.java").containsPattern(regex);
        assertThat("/w/src/main/java/regen/Model.java").doesNotContainPattern(regex);
        assertThat("/w/src/gen/deep/Model.java").doesNotContainPattern(regex);
    }

    @Test
    void a_checkstyle_exit_its_report_does_not_explain_is_a_stop_part_way() {
        Finding error = new Finding(Finding.ERROR, "A.java", 1, 1, "EmptyBlock", "empty block");
        Finding warning = new Finding(Finding.WARNING, "A.java", 1, 1, "EmptyBlock", "empty block");
        assertThat(LintStep.checkstyleFinished(0, List.of(warning))).isTrue();
        assertThat(LintStep.checkstyleFinished(1, List.of(error, warning))).isTrue();
        assertThat(LintStep.checkstyleFinished(254, List.of())).isFalse();
        assertThat(LintStep.checkstyleFinished(255, List.of(error))).isFalse();
        assertThat(LintStep.checkstyleFinished(-2, List.of())).isFalse();
        assertThat(LintStep.checkstyleFinished(254, Collections.nCopies(254, error)))
                .isTrue();
    }

    @Test
    @Tag("integration") // forks Checkstyle
    void checkstyle_stopping_on_a_file_it_cannot_parse_fails_the_step(@TempDir Path tmp) throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", "package demo;\n\nclass A { void f( {\n");

        assertThatThrownBy(() -> LintStep.run(io, LintTool.CHECKSTYLE))
                .hasMessageContaining("part way through its files");
    }

    /**
     * SpotBugs reads the class files of the JDK it runs on, and a release older than that JDK
     * cannot: the step refuses such a pin before fetching anything, naming the floor for the build
     * JDK, so a project keeping an old spotbugs-maven-plugin learns the version to write.
     */
    @Test
    void a_spotbugs_release_below_the_build_jdks_floor_is_refused_with_the_floor_named(@TempDir Path tmp)
            throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config(Map.of("spotbugs", true, "spotbugs-version", "4.0.6"));
        int jdk = Runtime.version().feature();
        String floor = SpotBugsFloor.floorFor(jdk).orElseThrow();

        assertThatThrownBy(() -> LintStep.run(io, LintTool.SPOTBUGS))
                .isInstanceOf(IllegalStateException.class)
                .hasMessage("SpotBugs 4.0.6 cannot read JDK " + jdk
                        + " class files; set [java.lint] spotbugs-version = \"" + floor + "\" or newer");
        assertThat(io.labels()).isEmpty();
    }

    @Test
    @Tag("integration") // forks Checkstyle
    void a_rule_set_checkstyle_cannot_load_fails_the_step_rather_than_passing_on_an_empty_report(@TempDir Path tmp)
            throws Exception {
        FakeBuildIo io = lintModule(tmp, "error", SOURCE);
        FakeBuildIo.write(tmp.resolve("checkstyle.xml"), """
                <?xml version="1.0"?>
                <!DOCTYPE module PUBLIC "-//Checkstyle//DTD Checkstyle Configuration 1.3//EN"
                    "https://checkstyle.org/dtds/configuration_1_3.dtd">
                <module name="Checker">
                  <module name="NoSuchCheckAnywhere"/>
                </module>
                """);

        assertThatThrownBy(() -> LintStep.run(io, LintTool.CHECKSTYLE))
                .hasMessageContaining("checkstyle failed")
                .hasMessageContaining("before writing its report");
    }

    @Test
    void exit_codes_after_a_completed_analysis_are_not_failures() {
        assertThat(LintStep.ran(LintTool.CHECKSTYLE, 3)).isTrue();
        assertThat(LintStep.ran(LintTool.PMD, 4)).isTrue();
        assertThat(LintStep.ran(LintTool.PMD, 1)).isFalse();
        assertThat(LintStep.ran(LintTool.SPOTBUGS, 0)).isTrue();
        assertThat(LintStep.ran(LintTool.SPOTBUGS, 1)).isFalse();
        assertThat(LintStep.ran(LintTool.SPOTBUGS, -1)).isFalse();
        assertThat(LintStep.ran(LintTool.DETEKT, 2)).isTrue();
        assertThat(LintStep.ran(LintTool.DETEKT, 3)).isFalse();
    }

    /** A module with the Checkstyle configuration at {@code severity}, one source, and Checkstyle's closure. */
    private static FakeBuildIo lintModule(Path tmp, String severity, String source) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config(Map.of("checkstyle", "checkstyle.xml"));
        FakeBuildIo.write(tmp.resolve("checkstyle.xml"), CONFIG.formatted(severity));
        FakeBuildIo.write(tmp.resolve("src/main/java/demo/Sample.java"), source);
        return io.extra("checkstyle", closureJar(tmp, "checkstyle-closure.jar"));
    }

    /** A module with {@code spotbugs = true}, one source compiled into its classes dir, and SpotBugs's closure. */
    private static FakeBuildIo spotbugsModule(Path tmp, String source) throws Exception {
        FakeBuildIo io = new FakeBuildIo(tmp, "lint").config(Map.of("spotbugs", true));
        Path file = FakeBuildIo.write(tmp.resolve("src/main/java/demo/Sample.java"), source);
        Path classes = Files.createDirectories(tmp.resolve("classes"));
        JavaCompiler javac = Objects.requireNonNull(ToolProvider.getSystemJavaCompiler(), "a JDK runs this test");
        assertThat(javac.run(null, null, null, "-d", classes.toString(), file.toString()))
                .isZero();
        return io.classesDir(classes).extra("spotbugs", closureJar(tmp, "spotbugs-closure.jar"));
    }

    /**
     * This JVM's classpath as one jar whose manifest names every entry by absolute URL, the way
     * the engine hands a step a single tool jar.
     */
    private static Path closureJar(Path tmp, String name) throws Exception {
        StringBuilder classPath = new StringBuilder();
        for (String entry : System.getProperty("java.class.path").split(File.pathSeparator)) {
            Path path = Path.of(entry).toAbsolutePath();
            String url = path.toUri().toString();
            if (Files.isDirectory(path) && !url.endsWith("/")) url += "/";
            classPath.append(url).append(' ');
        }
        Manifest manifest = new Manifest();
        manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
        manifest.getMainAttributes()
                .put(Attributes.Name.CLASS_PATH, classPath.toString().strip());
        Path tool = Files.createDirectories(tmp.resolve("tool")).resolve(name);
        try (JarOutputStream jar = new JarOutputStream(Files.newOutputStream(tool), manifest)) {
            jar.flush();
        }
        return tool;
    }
}
