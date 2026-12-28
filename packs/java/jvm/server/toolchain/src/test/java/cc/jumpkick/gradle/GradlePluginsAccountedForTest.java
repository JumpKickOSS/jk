// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A Gradle plugin the import passes over in its report is one it carries: listed as known and mapped
 * by nothing, {@code io.quarkus} imported as a plain jar that could not run, with no word of it. For
 * every such entry, a project with the plugin and what Gradle then says of it imports as another
 * {@code jk.toml}, or with another report, than the project without.
 */
class GradlePluginsAccountedForTest {

    /** What stands in a project that applies the plugin: its ids, its other plugins' classes, and the model's fields. */
    private record Applied(String ids, String classes, String fields) {}

    /** The entries that change nothing jk builds, each with why. */
    private static final Map<String, String> NOTHING_TO_CARRY = Map.of(
            "java", "the base project of every import here",
            "java-library", "its api configuration is mapped by name",
            "eclipse", "writes an editor's files",
            "idea", "writes an editor's files");

    private static final Map<String, Applied> APPLIED = applied();

    private static Map<String, Applied> applied() {
        Map<String, Applied> all = new LinkedHashMap<>();
        id(all, "application", "\"mainClass\":\"com.acme.App\"");
        for (String language : List.of("groovy", "scala")) {
            id(
                    all,
                    language,
                    "\"sourceSets\":[{\"name\":\"main\",\"" + language + "\":[\"src/main/" + language + "\"]}]");
        }
        id(all, "war", "\"war\":{\"name\":\"shop.war\"}");
        id(
                all,
                "maven-publish",
                "\"publications\":[{\"name\":\"m\",\"groupId\":\"com.other\",\"artifactId\":\"other\"}],\"archivesName\":\"other\"");
        String kotlin = "\"kotlinVersion\":\"2.4.20\"";
        id(all, "org.jetbrains.kotlin.jvm", kotlin);
        id(all, "org.jetbrains.kotlin.kapt", dependency("kapt"));
        id(all, "com.google.devtools.ksp", dependency("ksp"));
        id(all, "org.jetbrains.kotlin.plugin.spring", options(kotlin, "allopen", "preset=spring"));
        id(all, "org.jetbrains.kotlin.plugin.jpa", options(kotlin, "noarg", "preset=jpa"));
        id(all, GradleKotlin.ALL_OPEN, options(kotlin, "allopen", "annotation=a.B"));
        id(all, GradleKotlin.NO_ARG, options(kotlin, "noarg", "annotation=a.B"));
        id(all, GradleKotlin.SAM_WITH_RECEIVER, options(kotlin, "samWithReceiver", "annotation=a.B"));
        id(all, GradleKotlin.POWER_ASSERT, options(kotlin, "powerassert", "function=kotlin.assert"));
        id(all, GradleKotlin.SERIALIZATION, kotlin);
        for (String shadow : GradleImporter.SHADOW_PLUGINS) id(all, shadow, "\"mainClass\":\"com.acme.App\"");
        id(all, GradleImporter.DOKKA_PLUGIN, dokka());
        id(all, "org.jetbrains.dokka-javadoc", dokka());
        id(all, GradleImporter.GIT_PROPERTIES_PLUGIN, "");
        id(all, GradleQuarkus.PLUGIN, "\"resolved\":[\"io.quarkus.platform:quarkus-bom@4.0.2.1\"]");
        id(all, GradleNodeImport.PLUGIN, "");
        id(all, "java-test-fixtures", "");
        id(all, GradleModelImporter.XJC_PLUGIN, "\"xjc\":{\"xsdDir\":\"src/main/schema\"}");
        id(all, GradleModelImporter.AVRO_PLUGIN, "\"avro\":{\"sources\":[\"src/main/avro\"],\"buildDir\":\"build\"}");
        id(
                all,
                GradleModelImporter.AVRO_BASE_PLUGIN,
                "\"avro\":{\"sources\":[\"src/main/avro\"],\"buildDir\":\"build\"}");
        id(
                all,
                GradleSchemaRegistry.PLUGIN,
                "\"schemaRegistry\":{\"url\":\"http://sr:8081\",\"auth\":false,\"registers\":false,\"subjects\":"
                        + "[{\"subject\":\"s\",\"regex\":false,\"output\":\"src/main/avro\"}]}");
        id(
                all,
                GradleSchemaTables.SCS_MULTIAPI,
                "\"asyncApiSpecs\":[{\"specPath\":\"api.yml\",\"modelPackages\":[\"a.m\"],\"generatesCode\":true}]");
        id(all, "org.springframework.boot", "\"pluginVersions\":{\"org.springframework.boot\":\"4.0.0\"}");
        id(all, "io.spring.dependency-management", "\"importedBoms\":[\"com.acme:bom:1.0\"]");
        id(all, "org.jsonschema2pojo", "\"ruled\":{\"org.jsonschema2pojo\":{\"targetPackage\":\"a.b\"}}");
        id(all, "jsonschema2pojo", "\"ruled\":{\"jsonschema2pojo\":{\"targetPackage\":\"a.b\"}}");
        id(all, HibernateGradle.PLUGIN, "\"ruled\":{\"org.hibernate.orm\":{\"enableLazyInitialization\":true}}");
        id(
                all,
                JavafxGradle.PLUGIN,
                "\"ruled\":{\"org.openjfx.javafxplugin\":{\"version\":\"21\",\"modules\":[\"javafx.controls\"]}}");
        id(all, "org.apache.grails.gradle.grails-web", "");
        // By class: what the plugin's package accounts for, whatever id brought it.
        type(
                all,
                "net.ltgt.gradle.errorprone",
                "ErrorPronePlugin",
                "\"compilerArgs\":{\"compileJava\":[\"-Xplugin:ErrorProne -Xep:DeadException:WARN\"]}");
        type(all, "org.jetbrains.kotlin.gradle", "plugin.KotlinPluginWrapper", kotlin);
        type(
                all,
                "org.jetbrains.kotlin.allopen.gradle",
                "SpringGradleSubplugin",
                options(kotlin, "allopen", "preset=spring"));
        type(all, "org.jetbrains.kotlin.noarg.gradle", "KotlinJpaSubplugin", options(kotlin, "noarg", "preset=jpa"));
        all.put(
                "org.jetbrains.kotlinx.serialization.gradle",
                new Applied(GradleKotlin.SERIALIZATION, "SerializationGradleSubplugin", kotlin));
        same(all, "org.springframework.boot.gradle", "org.springframework.boot");
        same(all, "io.spring.gradle.dependencymanagement", "io.spring.dependency-management");
        same(all, "org.jetbrains.dokka", GradleImporter.DOKKA_PLUGIN);
        same(all, "com.google.devtools.ksp", "com.google.devtools.ksp");
        same(all, "com.gorylenko", GradleImporter.GIT_PROPERTIES_PLUGIN);
        same(all, "com.github.jengelman.gradle.plugins.shadow", "com.gradleup.shadow");
        same(all, "com.github.bjornvester.xjc", GradleModelImporter.XJC_PLUGIN);
        same(all, "com.github.davidmc24.gradle.plugin.avro", GradleModelImporter.AVRO_PLUGIN);
        same(all, "com.github.imflog.schema.registry", GradleSchemaRegistry.PLUGIN);
        same(all, "com.sngular.api.generator", GradleSchemaTables.SCS_MULTIAPI);
        return all;
    }

    private static void id(Map<String, Applied> all, String id, String fields) {
        all.put(id, new Applied(id, "", fields));
    }

    private static void type(Map<String, Applied> all, String prefix, String name, String fields) {
        all.put(prefix, new Applied("", prefix + "." + name, fields));
    }

    /** The package {@code prefix} is that of the plugin {@code id}. */
    private static void same(Map<String, Applied> all, String prefix, String id) {
        Applied of = all.get(id);
        if (of != null) all.put(prefix, of);
    }

    private static String dependency(String configuration) {
        return "\"kotlinVersion\":\"2.4.20\",\"configurations\":[{\"name\":\"" + configuration
                + "\",\"dependencies\":[{\"kind\":\"module\",\"group\":\"com.acme\",\"artifact\":\"processor\","
                + "\"version\":\"1.0\",\"excludes\":[]}],\"constraints\":[]}]";
    }

    private static String options(String kotlin, String plugin, String option) {
        return kotlin + ",\"kotlinPlugins\":{\"org.jetbrains.kotlin." + plugin + "\":[\"" + option + "\"]}";
    }

    private static String dokka() {
        return "\"configurations\":[{\"name\":\"dokkaJavadocPlugin\",\"dependencies\":[{\"kind\":\"module\","
                + "\"group\":\"org.jetbrains.dokka\",\"artifact\":\"javadoc-plugin\",\"version\":\"2.0.0\","
                + "\"excludes\":[]}],\"constraints\":[]}]";
    }

    @Test
    void everyPluginTheReportPassesOverIsCarriedOrSaid(@TempDir Path dir) throws IOException {
        // What the avro, node and proto mappings look for beside the build.
        Files.createDirectories(dir.resolve("src/main/avro"));
        Files.writeString(dir.resolve("src/main/avro/a.avsc"), "{}");
        // A language's plugin carries its compiler where the module has sources of it.
        for (String file : List.of("groovy/A.groovy", "scala/A.scala")) {
            Path at = dir.resolve("src/main/" + file);
            Files.createDirectories(Objects.requireNonNull(at.getParent()));
            Files.writeString(at, "class A {}\n");
        }
        Files.writeString(dir.resolve("package.json"), "{\"name\":\"web\",\"scripts\":{\"build\":\"vite build\"}}");

        Set<String> entries = new TreeSet<>(GradleModelImporter.SILENT_PLUGINS);
        entries.addAll(GradleModelImporter.MAPPED_PLUGIN_CLASSES);
        entries.addAll(PluginRules.installed().keySet());
        entries.removeAll(NOTHING_TO_CARRY.keySet());
        assertThat(APPLIED.keySet())
                .as("each entry has a project that applies it here; one that changes nothing says why")
                .containsAll(entries);

        // The ids Gradle is asked about besides are said by name, whatever the project makes of them.
        entries.addAll(GradleModelImporter.KNOWN_PLUGINS);
        entries.removeAll(NOTHING_TO_CARRY.keySet());

        String without = imported(dir, new Applied("", "", ""));
        Set<String> lost = new TreeSet<>();
        for (String entry : entries) {
            Applied applied = APPLIED.getOrDefault(entry, new Applied(entry, "", ""));
            if (imported(dir, applied).equals(without)) lost.add(entry);
        }
        assertThat(lost)
                .as("known to the import, mapped by nothing and not said")
                .isEmpty();
    }

    /** The {@code jk.toml} and the report of a project that applies {@code a}. */
    private static String imported(Path dir, Applied a) {
        String json = """
                {"gradle":"9.1.0","rootName":"shop","projects":[{"path":":","projectName":"shop","dir":"",
                 "group":"com.acme","version":"1.0","plugins":["java"%s],"pluginClasses":[%s]%s}]}
                """.formatted(
                        a.ids().isEmpty() ? "" : ",\"" + a.ids() + "\"",
                        a.classes().isEmpty() ? "" : "\"" + a.classes() + "\"",
                        a.fields().isEmpty() ? "" : "," + a.fields());
        GradleBuildImport.Result result = GradleModelImporter.importModel(json, dir, RefreshVersions.NONE);
        return JkBuildRenderer.render(result.root())
                + String.join(
                        "\n",
                        result.report().issues().stream()
                                .map(ImportReport.Issue::message)
                                .toList());
    }
}
