// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;
import org.junit.jupiter.params.provider.ValueSource;

/** A Gradle project that applies {@code io.quarkus} imports with {@code [java.quarkus]}, as a POM's does. */
class GradleQuarkusImportTest {

    private static final String PLATFORM = "\"resolved\":[\"io.quarkus.platform:quarkus-bom@4.0.2.1\"]";

    @TempDir
    Path dir;

    private static String project(String path, String at, String plugins, String fields) {
        return """
                {"path":"%s","projectName":"%s","dir":"%s","group":"org.acme","version":"1.0","plugins":["java"%s],
                 "sourceSets":[{"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[]}],
                 %s}""".formatted(path, at.isEmpty() ? "app" : at, at, plugins, fields);
    }

    private GradleBuildImport.Result imported(String... projects) {
        return GradleModelImporter.importModel(
                "{\"gradle\":\"9.1.0\",\"rootName\":\"app\",\"projects\":[" + String.join(",", projects) + "]}",
                dir,
                RefreshVersions.NONE);
    }

    private GradleBuildImport.Result quarkus(String fields) {
        return imported(project(":", "", ",\"io.quarkus\"", fields));
    }

    private static List<String> messages(GradleBuildImport.Result result) {
        return result.report().issues().stream()
                .map(ImportReport.Issue::message)
                .toList();
    }

    private static Map<String, Object> table(JkBuild build) {
        return build.pluginConfig("quarkus").orElseThrow().values();
    }

    @Test
    void the_table_has_the_platform_version_the_build_resolves() {
        // The plugin's own version is Quarkus's, one behind the platform's here.
        GradleBuildImport.Result result = quarkus(PLATFORM + ",\"pluginVersions\":{\"io.quarkus\":\"4.0.2\"}");

        assertThat(table(result.root())).isEqualTo(Map.of("version", "4.0.2.1"));
        assertThat(messages(result)).noneMatch(m -> m.contains("uarkus"));
    }

    @Test
    void only_the_project_that_applies_the_plugin_has_the_table() {
        GradleBuildImport.Result result = imported(
                "{\"path\":\":\",\"projectName\":\"app\",\"dir\":\"\",\"plugins\":[]}",
                project(":lib", "lib", "", PLATFORM),
                project(":web", "web", ",\"io.quarkus\"", PLATFORM));

        assertThat(table(Objects.requireNonNull(result.modules().get("web")))).containsEntry("version", "4.0.2.1");
        assertThat(Objects.requireNonNull(result.modules().get("lib")).pluginConfig("quarkus"))
                .isEmpty();
    }

    @ParameterizedTest
    @ValueSource(strings = {"3.15.1", "2.16.12.Final"})
    void an_older_quarkus_is_refused_in_the_report(String version) {
        GradleBuildImport.Result result = quarkus("\"resolved\":[\"io.quarkus.platform:quarkus-bom@" + version + "\"]");

        assertThat(result.root().pluginConfig("quarkus")).isEmpty();
        assertThat(messages(result))
                .anyMatch(m -> m.startsWith("io.quarkus at Quarkus " + version)
                        && m.contains("JumpKick supports Quarkus 4 and later"));
    }

    @Test
    void no_version_is_a_row() {
        assertThat(messages(quarkus("\"resolved\":[]")))
                .contains("io.quarkus: no platform version found; add [java.quarkus] version by hand");
    }

    /** The build's own setting comes before the application's, the production profile's before the plain one. */
    @ParameterizedTest
    @CsvSource(textBlock = """
            uber-jar, ,                                                    uber-jar
            '',       quarkus.package.jar.type=uber-jar,                   uber-jar
            '',       quarkus.package.type=uber-jar,                       uber-jar
            '',       %prod.quarkus.package.jar.type=uber-jar,             uber-jar
            fast-jar, quarkus.package.jar.type=uber-jar,                   ''
            '',       quarkus.http.port=8081,                              ''
            """)
    void the_jar_the_build_packages_is_the_tables(String build, String application, String expected)
            throws IOException {
        if (application != null) {
            Files.createDirectories(dir.resolve("src/main/resources"));
            Files.writeString(dir.resolve("src/main/resources/application.properties"), application + "\n");
        }
        String set = build.isEmpty() ? "" : "\"quarkus.package.jar.type\":\"" + build + "\"";
        GradleBuildImport.Result result =
                quarkus(PLATFORM + ",\"ruled\":{\"io.quarkus\":{\"properties\":{" + set + "}}}");

        assertThat(table(result.root()).getOrDefault("package", "")).isEqualTo(expected);
        assertThat(messages(result)).noneMatch(m -> m.contains("uarkus"));
    }

    @Test
    void the_jar_of_a_yaml_configuration_is_read() throws IOException {
        Files.createDirectories(dir.resolve("src/main/resources"));
        Files.writeString(
                dir.resolve("src/main/resources/application.yaml"),
                "quarkus:\n  package:\n    jar:\n      type: uber-jar\n");

        assertThat(table(quarkus(PLATFORM).root())).containsEntry("package", "uber-jar");
    }

    @Test
    void what_the_table_has_no_key_for_is_named() throws IOException {
        Files.createDirectories(dir.resolve("src/main/proto"));
        Files.writeString(dir.resolve("src/main/proto/a.proto"), "syntax = \"proto3\";\n");
        GradleBuildImport.Result result = quarkus(PLATFORM
                + ",\"ruled\":{\"io.quarkus\":{\"codegen\":[\"avro\",\"proto\"],\"properties\":{"
                + "\"quarkus.package.jar.type\":\"legacy-jar\",\"quarkus.native.enabled\":\"true\","
                + "\"quarkus.banner.enabled\":\"false\"}}}");

        assertThat(table(result.root())).doesNotContainKey("package");
        assertThat(messages(result))
                .anyMatch(m -> m.contains("quarkus.package.jar.type = legacy-jar not imported"))
                .anyMatch(m -> m.contains("quarkus.native.enabled not imported"))
                .anyMatch(m -> m.contains("quarkus.banner.enabled set in the build, not imported"))
                .anyMatch(m -> m.contains("from src/main/proto are not imported"))
                .noneMatch(m -> m.contains("src/main/avro"));
    }

    /**
     * The platform is enforced, so kotlin-stdlib resolves to its 2.4.20 though mutiny-kotlin asks for
     * 2.4.21, and jk's lock refuses the older compiler.
     */
    @Test
    void kotlin_is_the_newest_library_a_dependency_asks_for() {
        String kotlin = "\"kotlinVersion\":\"2.4.20\",\"kotlinArgs\":[\"-java-parameters\"],"
                + "\"resolved\":[\"io.quarkus.platform:quarkus-bom@4.0.2.1\",\"org.jetbrains.kotlin:kotlin-stdlib@2.4.20\"]";
        GradleBuildImport.Result result = imported(project(
                ":",
                "",
                ",\"org.jetbrains.kotlin.jvm\",\"io.quarkus\"",
                kotlin + ",\"kotlinStdlibAsked\":[\"2.4.0\",\"2.4.21\"]"));

        assertThat(Objects.requireNonNull(result.root().project().kotlin()).raw())
                .isEqualTo("2.4.21");
        assertThat(messages(result))
                .as("[java.quarkus] brings -java-parameters")
                .noneMatch(m -> m.contains("-java-parameters"));
    }

    @Test
    void hibernates_enhancement_and_javafxs_modules_are_read_from_the_plugins() {
        GradleBuildImport.Result result = imported(project(
                ":",
                "",
                ",\"org.hibernate.orm\",\"org.openjfx.javafxplugin\"",
                "\"ruled\":{\"org.hibernate.orm\":{\"enableLazyInitialization\":false,\"enableDirtyTracking\":true},"
                        + "\"org.openjfx.javafxplugin\":{\"version\":\"21\",\"modules\":[\"javafx.web\"]}}"));

        assertThat(result.root().pluginConfig("hibernate").orElseThrow().values())
                .isEqualTo(Map.of("enhance", true, "lazy-initialization", false));
        assertThat(result.root().pluginConfig("javafx").orElseThrow().values())
                .isEqualTo(Map.of("modules", List.of("javafx.web")));
        assertThat(result.root().dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("org.openjfx:javafx-web");
    }

    /** Each shares its classes' package with a plugin the import maps. */
    @ParameterizedTest
    @ValueSource(
            strings = {
                "org.springframework.boot.aot",
                "org.jetbrains.kotlin.android",
                "com.diffplug.spotless",
                "jacoco",
                "org.apache.grails.gradle.grails-web"
            })
    void a_plugin_nothing_maps_is_a_row(String id) {
        assertThat(messages(imported(project(":", "", ",\"" + id + "\"", "\"tasks\":[]"))))
                .anyMatch(m -> m.contains(id));
    }
}
