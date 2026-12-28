// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;

/** What an import says of the Gradle tasks that generate sources and that no import rule maps. */
class GradleGeneratorsImportTest {

    private static final String MODEL = """
            {"gradle":"9.8.0","rootName":"sql","settingsRepositories":[],"projects":[
              {"path":":","projectName":"sql","dir":"","group":"com.acme","version":"1.0","plugins":["java"],
               "pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],
               "tasks":[],"sourceSets":[%s],"producers":{%s}}]}
            """;

    private static String set(String name, String java, String generated) {
        return "{\"name\":\"" + name + "\",\"java\":[\"src/" + name + "/java\"" + java
                + "],\"resources\":[],\"kotlin\":[],\"generated\":[" + generated + "]}";
    }

    private static String writer(String dir, String task, String type, String plugin) {
        return "\"" + dir + "\":[{\"task\":\"" + task + "\",\"type\":\"" + type + "\""
                + (plugin.isEmpty() ? "" : ",\"plugin\":\"" + plugin + "\"") + "}]";
    }

    private static List<ImportReport.Issue> rows(String sets, String producers) {
        return GradleModelImporter.importModel(
                        MODEL.formatted(sets, producers), Path.of("/tmp/sql"), RefreshVersions.NONE)
                .report()
                .issues();
    }

    /** JSqlParser: JavaCC's tasks hand their output to both compiles, and neither is a source root. */
    @Test
    void a_plugin_s_tasks_are_one_error_that_says_what_to_do() {
        String dirs = "\"build/generated/jjtree\",\"build/generated/javacc\"";
        assertThat(rows(
                        set("main", "", dirs) + "," + set("test", "", dirs),
                        writer("build/generated/jjtree", "compileJjtree", "o.J", "org.javacc.javacc") + ","
                                + writer("build/generated/javacc", "compileJavacc", "o.C", "org.javacc.javacc")))
                .containsExactly(new ImportReport.Issue(
                        ImportReport.Severity.ERROR,
                        "Gradle's tasks compileJjtree, compileJavacc (plugin org.javacc.javacc) generate sources that"
                                + " the main classes need to compile, and jk does not import them: jk build fails"
                                + " until you name the generator's command-line tool in a [java.generate.<name>] table"
                                + " (docs/user/java/plugins.md) or keep the generated sources in the tree"));
    }

    @Test
    void a_generator_jk_has_a_table_for_names_it_and_a_script_s_task_has_no_plugin() {
        assertThat(rows(
                        set("main", ",\"build/generated/proto\"", "") + ","
                                + set("test", "", "\"build/generated/fixtures\""),
                        writer(
                                        "build/generated/proto",
                                        "generateProto",
                                        "com.google.protobuf.gradle.GenerateProtoTask",
                                        "com.google.protobuf")
                                + ","
                                + writer("build/generated/fixtures", "fixtures", "org.gradle.api.DefaultTask", "")))
                .extracting(ImportReport.Issue::message)
                .satisfiesExactly(
                        m -> assertThat(m)
                                .startsWith("Gradle's task generateProto (plugin com.google.protobuf) generates")
                                .contains("until you configure [java.protobuf] in jk.toml or keep"),
                        m -> assertThat(m)
                                .startsWith("Gradle's task fixtures generates sources that the tests need")
                                .contains("[java.generate.<name>]"));
    }

    /** jsonschema2pojo has an import rule and Kotlin's stubs are jk's own work: neither is a row. */
    @Test
    void what_jk_generates_itself_is_no_row() {
        assertThat(rows(
                        set("main", ",\"build/generated/pojo\"", "\"build/generated/kapt\""),
                        writer("build/generated/pojo", "generatePojo", "o.P", "org.jsonschema2pojo") + ","
                                + writer("build/generated/kapt", "kaptKotlin", "o.K", "org.jetbrains.kotlin.kapt")))
                .isEmpty();
    }
}
