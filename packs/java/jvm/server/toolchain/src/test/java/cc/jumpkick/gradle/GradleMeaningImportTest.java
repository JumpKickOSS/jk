// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestFailureMode;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What a Gradle build says of its tests, its resources, its jar and its Kotlin compile beyond the
 * layout: written where jk.toml has a key, else a row that names it. An import that is silent about any
 * runs fewer tests or ships other contents than Gradle, and is green.
 */
class GradleMeaningImportTest {

    private static final String SETS = """
            [{"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[]},
             {"name":"test","java":["src/test/java"],"resources":["src/test/resources"],"kotlin":[]}]""";

    private static final String WITH_SUITE = SETS.replaceFirst(
            "]$",
            ",{\"name\":\"integrationTest\",\"java\":[\"src/integrationTest/java\"],\"resources\":[],\"kotlin\":[]}]");

    private static GradleBuildImport.Result read(Path root, String plugins, String more) {
        return read(root, plugins, SETS, more);
    }

    private static GradleBuildImport.Result read(Path root, String plugins, String sets, String more) {
        return GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"g1","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g1","dir":"","group":"x","version":"1.0","plugins":[%s],"pluginClasses":[],
                  "pluginVersions":{},"java":{"sourceCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
                  "sourceSets":%s,"configurations":[],"tasks":[]%s}]}
                """.formatted(plugins, sets, more), root, RefreshVersions.NONE);
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static void write(Path root, String file, String text) throws Exception {
        Path at = root.resolve(file);
        Files.createDirectories(at.getParent());
        Files.writeString(at, text);
    }

    @Test
    void every_module_with_tests_runs_their_nested_classes_as_gradle_does(@TempDir Path root) throws Exception {
        String task = ",\"test\":{\"systemProperties\":{},\"jvmArgs\":[]}";
        assertThat(read(root, "\"java\"", task).root().build().testScan().nestedClasses())
                .as("no tests, no table")
                .isFalse();
        write(root, "src/test/java/ATest.java", "class ATest {}");
        GradleBuildImport.Result r = read(root, "\"java\"", task);
        assertThat(r.root().build().testScan()).isEqualTo(new BuildBlock.TestScan(List.of(), true, false));
        assertThat(JkBuildRenderer.render(r.root())).contains("[java.test]\nnested-classes = true\n");
    }

    @Test
    void the_test_task_s_tags_variables_and_failures_are_carried_or_named(@TempDir Path root) {
        GradleBuildImport.Result r = read(root, "\"java\"", """
                ,"test":{"systemProperties":{},"jvmArgs":[],"includeTags":["fast"],"excludeTags":["slow","a | b"],
                 "selectors":["includeEngines junit-jupiter"],"env":{"MY_ENV":"e","DATA":"%s/data"},
                 "envUnwritten":["API_TOKEN (the value of $CI_TOKEN)"],"ignoreFailures":true},
                "testTasks":[{"name":"slowTest","sourceSet":"test","includeTags":["slow"]},
                             {"name":"twice","sourceSet":"test"}]""".formatted(root));
        String toml = JkBuildRenderer.render(r.root());
        assertThat(toml)
                .contains("[test.suites.slow]\ntags = [\"slow\"]\n")
                .contains("env = [{ DATA = \"data\" }, { MY_ENV = \"e\" }]");
        JkBuild read = JkBuildParser.parse(toml);
        assertThat(read.build().testFailures()).isEqualTo(TestFailureMode.REPORT);
        assertThat(read.build().testEnv()).isEqualTo(r.root().build().testEnv());
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("test excludeTags a | b: not a suite name"))
                .anyMatch(m -> m.startsWith("test includeTags fast: not imported"))
                .anyMatch(m -> m.startsWith("test includeEngines junit-jupiter: not imported"))
                .anyMatch(m -> m.startsWith("the test task's environment API_TOKEN (the value of $CI_TOKEN): not"))
                .anyMatch(m -> m.startsWith("test task slowTest is suite slow: jk test -s slow runs the tests tagged"))
                .anyMatch(m -> m.startsWith("test task twice (source set test): not imported"));
    }

    /** A suite's JVMs get what its own Gradle task has, beside what the test task and it share. */
    @Test
    void a_suite_has_the_settings_of_the_task_that_ran_its_tests(@TempDir Path root) throws Exception {
        write(root, "src/integrationTest/java/a/AIT.java", "package a; class AIT {}");
        GradleBuildImport.Result r = read(root, "\"java\"", WITH_SUITE, """
                ,"test":{"systemProperties":{"tier":"gold","unit":"yes"},"jvmArgs":["-Xmx512m"],"env":{"A":"1"}},
                "testTasks":[{"name":"integrationTest","sourceSet":"integrationTest","excludeTags":["slow"],
                  "systemProperties":{"tier":"gold","base.url":"http://x","data":"%s/data"},
                  "jvmArgs":["-Xmx512m","-Xmx1g"],"env":{"A":"1","PROFILES":"it"},
                  "envUnwritten":["TOKEN (a secret by its name)"],"excludes":["**/*Slow.class"],"forkEvery":1,
                  "filters":["a.*"]}]""".formatted(root));

        String toml = JkBuildRenderer.render(r.root());
        assertThat(toml)
                .contains("[test.suites.integrationTest]\nexclude-tags = [\"slow\"]\nenv = { PROFILES = \"it\" }\n")
                .contains(
                        "[java.test.suites.integrationTest]\nexclude-classes = [\"*Slow\"]\njvm-args = [\"-Xmx1g\"]\n");
        SuiteSettings suite = Objects.requireNonNull(
                        JkBuildParser.parse(toml).build().testSuites().get("integrationTest"))
                .settings();
        assertThat(suite.systemProperties())
                .containsExactlyInAnyOrderEntriesOf(Map.of("base.url", "http://x", "data", "data"));
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("test task integrationTest's environment TOKEN (a secret by its name)"))
                .anyMatch(m -> m.equals("test task integrationTest: filter a.*, forkEvery 1 not imported; jk test -s"
                        + " integrationTest runs its tests without"))
                .anyMatch(m -> m.startsWith("suite integrationTest also gets unit of [test] and [java.test]"));
    }

    /** A task with nothing of its own leaves the folder the suite it is, with no table. */
    @Test
    void a_suite_whose_task_sets_nothing_has_no_table(@TempDir Path root) throws Exception {
        write(root, "src/integrationTest/java/a/AIT.java", "package a; class AIT {}");
        GradleBuildImport.Result r = read(root, "\"java\"", WITH_SUITE, """
                ,"testTasks":[{"name":"integrationTest","sourceSet":"integrationTest"}]""");
        assertThat(r.root().build().testSuites()).isEmpty();
    }

    /** Two suites whose names differ in case alone are refused: such a tag is a row. */
    @Test
    void an_excluded_tag_spelled_like_a_suite_s_folder_is_a_row(@TempDir Path root) throws Exception {
        write(root, "src/integrationTest/java/a/AIT.java", "package a; class AIT {}");
        GradleBuildImport.Result r = read(root, "\"java\"", """
                ,"test":{"systemProperties":{},"jvmArgs":[],"excludeTags":["IntegrationTest","Slow"]}""");
        assertThat(r.root().build().testSuites()).containsOnlyKeys("Slow");
        assertThat(rows(r)).anyMatch(m -> m.startsWith("test excludeTags IntegrationTest: not a suite name"));
    }

    @Test
    void an_expand_is_filtered_resources_where_every_file_comes_out_the_same(@TempDir Path root) throws Exception {
        write(root, "src/main/resources/v.properties", "v=${version}\nn=${ name }\n".replace("${ name }", "${name}"));
        write(root, "src/main/resources/log.xml", "<x>${LOG_DIR} @name@</x>");
        String copies = """
                ,"copies":[{"task":"processResources","sourceSet":"main","expand":{"version":"1.0","name":"g"},
                  "expanded":["src/main/resources/v.properties"],"adds":[],"other":[]}]""";
        GradleBuildImport.Result r = read(root, "\"java\"", copies);
        BuildBlock.Resources resources = r.root().build().resources();
        assertThat(resources.filtered()).containsExactly("src/main/resources");
        assertThat(resources.delimiters()).containsExactly("${*}");
        assertThat(resources.properties())
                .as("the version is the project's, whatever it is next")
                .containsEntry("version", "${project.version}")
                .containsEntry("name", "g");
        assertThat(rows(r)).noneMatch(m -> m.startsWith("processResources"));
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(r.root())).build().resources())
                .isEqualTo(resources);

        // A file Gradle leaves alone that jk's filter would change; then a template of more than names.
        write(root, "src/main/resources/other.txt", "${name}");
        assertThat(rows(read(root, "\"java\"", copies)))
                .anyMatch(m -> m.startsWith("processResources expands src/main/resources/v.properties: not imported"));
        Files.delete(root.resolve("src/main/resources/other.txt"));
        write(root, "src/main/resources/v.properties", "v=$version");
        GradleBuildImport.Result other = read(root, "\"java\"", copies);
        assertThat(other.root().build().resources().filtered()).isEmpty();
        assertThat(rows(other)).anyMatch(m -> m.startsWith("processResources expands"));
    }

    @Test
    void what_the_jar_and_the_resources_take_in_or_change_is_named(@TempDir Path root) {
        assertThat(rows(read(root, "\"java\"", """
                ,"copies":[
                 {"task":"processResources","sourceSet":"main","expand":{},"expanded":[],"adds":[],"other":["filters files"]},
                 {"task":"jar","sourceSet":"main","expand":{},"expanded":[],"adds":["NOTICE.txt","LICENSE as META-INF/"],"other":[]}]""")))
                .anyMatch(m -> m.startsWith("processResources filters files: not imported"))
                .anyMatch(m -> m.startsWith("jar adds NOTICE.txt, LICENSE as META-INF/: not imported"));
    }

    @Test
    void kotlin_s_compiler_plugins_and_arguments_are_written(@TempDir Path root) {
        String kotlin = """
                ,"kotlinVersion":"2.4.10","kotlinArgs":{"main":["-Xjsr305=strict","-java-parameters"]},
                "kotlinPlugins":{"org.jetbrains.kotlin.allopen":["annotation=jakarta.persistence.Entity","preset=spring"]}""";
        GradleBuildImport.Result r = read(
                root,
                "\"java\",\"org.jetbrains.kotlin.jvm\",\"org.jetbrains.kotlin.plugin.allopen\","
                        + "\"org.jetbrains.kotlin.plugin.serialization\"",
                kotlin);
        assertThat(r.root().build().kotlinPlugins())
                .containsExactly(
                        new BuildBlock.KotlinPluginDecl(
                                "org.jetbrains.kotlin.allopen",
                                "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable",
                                List.of("annotation=jakarta.persistence.Entity", "preset=spring")),
                        new BuildBlock.KotlinPluginDecl(
                                "org.jetbrains.kotlinx.serialization",
                                "org.jetbrains.kotlin:kotlin-serialization-compiler-plugin-embeddable",
                                List.of()));
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(r.root())).build().kotlinPlugins())
                .isEqualTo(r.root().build().kotlinPlugins());
        assertThat(r.root().build().kotlinc())
                .isEqualTo(KotlincConfig.of(
                        List.of("-Xjsr305=strict", "-java-parameters"),
                        List.of("-Xjsr305=strict", "-java-parameters")));
        assertThat(rows(r)).noneMatch(m -> m.contains("compiler arguments"));

        // [java.spring-boot] brings Spring's preset and the parameter names itself.
        GradleBuildImport.Result boot = read(
                root,
                "\"java\",\"org.jetbrains.kotlin.jvm\",\"org.springframework.boot\","
                        + "\"org.jetbrains.kotlin.plugin.allopen\"",
                kotlin);
        assertThat(boot.root().build().kotlinPlugins())
                .singleElement()
                .satisfies(p -> assertThat(p.options()).containsExactly("annotation=jakarta.persistence.Entity"));
        assertThat(boot.root().build().kotlinc().args()).containsExactly("-Xjsr305=strict");
    }

    /** moshi's module: each compile has its own, and what jk.toml cannot say is a row that says why. */
    @Test
    void kotlin_s_arguments_go_to_the_compile_they_are_of(@TempDir Path root) throws Exception {
        write(root, "src/test/kotlin/A.kt", "class A");
        GradleBuildImport.Result r =
                read(root, "\"java\",\"org.jetbrains.kotlin.jvm\"", """
                ,"kotlinVersion":"2.4.21","kotlinArgs":{
                 "main":["-Werror","-opt-in=a.B","-opt-in=a.C","-opt-in=a.B","-Xfriend-paths=x","-language-version","1.9","-api-version","2.2"],
                 "test":["-Werror","-opt-in","a.B","-opt-in","a.C","-Xplugin=%s"]}""".formatted(root.resolve("p.jar")));
        KotlincConfig kotlinc = r.root().build().kotlinc();
        assertThat(kotlinc.args()).containsExactly("-Werror", "-opt-in=a.B", "-opt-in=a.C", "-api-version", "2.2");
        assertThat(kotlinc.forTests().args()).containsExactly("-Werror", "-opt-in", "a.B", "-opt-in", "a.C");
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(r.root())).build().kotlinc())
                .isEqualTo(kotlinc);
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("Kotlin compiler arguments -Xfriend-paths=x: not imported; jk sets it"))
                .anyMatch(m -> m.startsWith("Kotlin compiler arguments -language-version 1.9: not imported; Kotlin"))
                .anyMatch(m -> m.contains("-Xplugin") && m.contains("not imported"));
    }

    /** A build whose compiler the import raised held its code to other warnings than jk's compiler has. */
    @Test
    void werror_of_an_older_kotlin_is_a_row(@TempDir Path root) {
        GradleBuildImport.Result r = read(root, "\"java\",\"org.jetbrains.kotlin.jvm\"", """
                ,"kotlinVersion":"1.9.24","kotlinArgs":{"main":["-Werror","-progressive"]}""");
        assertThat(r.root().build().kotlinc())
                .isEqualTo(KotlincConfig.of(List.of("-progressive"), List.of("-progressive")));
        assertThat(rows(r)).anyMatch(m -> m.startsWith("Kotlin compiler arguments -Werror: not imported; jk compiles"));
    }

    /** gradle-project-setup-howto: every module's versions are in a java-platform project beside it. */
    @Test
    void a_java_platform_project_s_versions_are_the_consumer_s(@TempDir Path root) {
        GradleBuildImport.Result r = GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"p","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"p","dir":"","group":"x","version":"1.0","plugins":[],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                 {"path":":versions","projectName":"versions","dir":"versions","group":"x","version":"1.0","plugins":["java-platform"],
                  "pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[
                   {"name":"api","dependencies":[{"kind":"module","group":"org.junit","artifact":"junit-bom","version":"6.1.3","category":"platform","excludes":[]}],
                    "constraints":[{"module":"org.slf4j:slf4j-api","version":"2.0.17"},{"module":"x:app","version":"1.0"}]}],"tasks":[]},
                 {"path":":app","projectName":"app","dir":"app","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "java":{"sourceCompatibility":"21"},"bootBuildInfo":false,"repositories":[],"configurations":[
                   {"name":"internal","dependencies":[{"kind":"project","projectPath":":versions","category":"platform"}],"constraints":[]},
                   {"name":"testImplementation","dependencies":[{"kind":"project","projectPath":":versions","category":"platform"}],"constraints":[]},
                   {"name":"implementation","dependencies":[{"kind":"project","projectPath":":versions","category":"platform"},
                     {"kind":"module","group":"org.slf4j","artifact":"slf4j-api","version":"","excludes":[]}],"constraints":[]}],"tasks":[]}]}
                """, root, RefreshVersions.NONE);
        JkBuild app = Objects.requireNonNull(r.modules().get("app"));
        assertThat(app.dependencies().byScope().getOrDefault(Scope.MANAGED, List.of()))
                .extracting(Dependency::module, d -> d.version().raw())
                .containsExactly(tuple("org.slf4j:slf4j-api", "2.0.17"));
        assertThat(app.dependencies().byScope().getOrDefault(Scope.PLATFORM, List.of()))
                .extracting(Dependency::module)
                .containsExactly("org.junit:junit-bom");
        assertThat(rows(r)).noneMatch(m -> m.contains("is not a workspace module"));
    }
}
