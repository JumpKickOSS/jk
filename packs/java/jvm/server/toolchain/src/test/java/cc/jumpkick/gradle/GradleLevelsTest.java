// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Each source set's level and arguments, as the module's, the tests' or a row. */
class GradleLevelsTest {

    /** A source set whose compile task has {@code settings}, with a source under its root. */
    private static String set(Path root, String name, String settings) throws Exception {
        String at = "src/" + name + "/java";
        Files.createDirectories(root.resolve(at));
        Files.writeString(root.resolve(at).resolve("A.java"), "class A {}\n");
        String task = name.equals("main")
                ? "compileJava"
                : "compile" + Character.toUpperCase(name.charAt(0)) + name.substring(1) + "Java";
        return "{\"name\":\"%s\",\"java\":[\"%s\"],\"resources\":[],\"kotlin\":[],\"compile\":{\"task\":\"%s\",%s}}"
                .formatted(name, at, task, settings);
    }

    private static String release(int release) {
        return "\"release\":" + release + ",\"sourceCompatibility\":\"25\",\"targetCompatibility\":\"25\",\"args\":[]";
    }

    private static String compatibility(int source, int target, String... args) {
        return "\"release\":0,\"sourceCompatibility\":\"" + source + "\",\"targetCompatibility\":\"" + target
                + "\",\"args\":["
                + String.join(
                        ",", List.of(args).stream().map(a -> '"' + a + '"').toList()) + "]";
    }

    private static GradleBuildImport.Result read(Path root, String plugins, String... sets) {
        return GradleModelImporter.importModel(
                """
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":[%s],"pluginClasses":[],
                  "pluginVersions":{},"java":{"toolchain":25,"sourceCompatibility":"25","targetCompatibility":"25","runs":"25"},
                  "bootBuildInfo":false,"repositories":[],"sourceSets":[%s],"configurations":[],"tasks":[]}]}
                """.formatted(plugins, String.join(",", sets)), root, RefreshVersions.NONE);
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    @Test
    void the_tests_level_above_the_module_s_is_the_test_tables_release(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r =
                read(root, "\"java\"", set(root, "main", release(17)), set(root, "test", compatibility(25, 25)));
        assertThat(r.root().project().java()).isEqualTo(17);
        assertThat(r.root().build().javac().testRelease(17)).isEqualTo(25);
        assertThat(r.root().build().javac().sourceTarget()).isFalse();
        assertThat(rows(r)).isEmpty();
    }

    /** hamkrest and json-schema-validator: Java 6 and 7, which no javac jk runs compiles for. */
    @Test
    void a_level_no_javac_has_any_more_is_raised_and_said(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r =
                read(root, "\"java\"", set(root, "main", compatibility(6, 6)), set(root, "test", compatibility(7, 7)));
        assertThat(r.root().project().java()).isEqualTo(8);
        assertThat(r.root().build().javac().testRelease(8)).isEqualTo(8);
        assertThat(rows(r)).anyMatch(m -> m.startsWith("the main sources' level 6 raised to [java] version = 8"));
    }

    /** hamkrest itself: Kotlin alone, whose target is the module's level. */
    @Test
    void a_kotlin_target_no_javac_has_is_raised_too(@TempDir Path root) throws Exception {
        Path source = root.resolve("src/main/kotlin/A.kt");
        Files.createDirectories(source.getParent());
        Files.writeString(source, "class A\n");
        GradleBuildImport.Result r = GradleModelImporter.importModel("""
                {"gradle":"6.6.1","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0",
                  "plugins":["java","org.jetbrains.kotlin.jvm"],"pluginClasses":[],
                  "pluginVersions":{"org.jetbrains.kotlin.jvm":"1.4.10"},"kotlinVersion":"1.4.10","kotlinJvmTarget":"1.6",
                  "java":{"sourceCompatibility":"11","targetCompatibility":"11"},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[],"sourceSets":[
                   {"name":"main","java":[],"resources":[],"kotlin":["src/main/kotlin"],"kotlinJvmTarget":"1.6"}]}]}
                """, root, RefreshVersions.NONE);
        assertThat(r.root().project().java()).isEqualTo(8);
    }

    /** hoplite: Kotlin's main compiles for 17 and its tests for 21, whose inline functions no lower one takes. */
    @Test
    void a_module_of_kotlin_alone_has_the_levels_of_its_kotlin(@TempDir Path root) throws Exception {
        for (String dir : List.of("src/main/kotlin", "src/test/kotlin")) {
            Files.createDirectories(root.resolve(dir));
            Files.writeString(root.resolve(dir).resolve("A.kt"), "class A\n");
        }
        GradleBuildImport.Result r = GradleModelImporter.importModel("""
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0",
                  "plugins":["java","org.jetbrains.kotlin.jvm"],"pluginClasses":[],
                  "pluginVersions":{"org.jetbrains.kotlin.jvm":"2.4.20"},"kotlinVersion":"2.4.20","kotlinJvmTarget":"17",
                  "java":{"toolchain":25,"sourceCompatibility":"17","targetCompatibility":"17","runs":"25"},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[],"sourceSets":[
                   {"name":"main","java":[],"resources":[],"kotlin":["src/main/kotlin"],"kotlinJvmTarget":"17"},
                   {"name":"test","java":[],"resources":[],"kotlin":["src/test/kotlin"],"kotlinJvmTarget":"21"}]}]}
                """, root, RefreshVersions.NONE);
        assertThat(r.root().project().java()).isEqualTo(17);
        assertThat(r.root().build().javac().testRelease(17)).isEqualTo(21);
        assertThat(r.root().build().javac().sourceTarget()).isFalse();
    }

    /** The one test compile of jk is at the higher of the two languages' levels. */
    @Test
    void kotlins_own_target_of_the_tests_is_the_test_tables_release(@TempDir Path root) throws Exception {
        String main = set(root, "main", compatibility(17, 17));
        String test = set(root, "test", compatibility(17, 17));
        GradleBuildImport.Result r = read(
                root,
                "\"java\"",
                main.replace("\"kotlin\":[]", "\"kotlin\":[],\"kotlinJvmTarget\":\"17\""),
                test.replace("\"kotlin\":[]", "\"kotlin\":[],\"kotlinJvmTarget\":\"21\""));
        assertThat(r.root().project().java()).isEqualTo(17);
        assertThat(r.root().build().javac().testRelease(17)).isEqualTo(21);
        assertThat(rows(r))
                .containsExactly("compileTestJava compiles at 17, compileTestKotlin compiles at 21: JumpKick compiles"
                        + " the test source sets at once, at the highest level");
    }

    /** Gradle leaves source and target out where the arguments name a release. */
    @Test
    void a_release_among_the_arguments_is_the_level(@TempDir Path root) throws Exception {
        assertThat(read(root, "\"java\"", set(root, "main", compatibility(25, 25, "--release", "17")))
                        .root()
                        .project()
                        .java())
                .isEqualTo(17);
    }

    @Test
    void a_source_level_without_a_release_compiles_against_the_jdk(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(
                root, "\"java\"", set(root, "main", compatibility(17, 21)), set(root, "test", compatibility(17, 17)));
        assertThat(r.root().project().java()).isEqualTo(17);
        assertThat(r.root().build().javac().sourceTarget()).isTrue();
        assertThat(rows(r))
                .anyMatch(m -> m.startsWith("compileJava's sourceCompatibility 17 and targetCompatibility 21"));
    }

    @Test
    void test_source_sets_at_other_levels_and_arguments_are_rows(@TempDir Path root) throws Exception {
        GradleBuildImport.Result below =
                read(root, "\"java\"", set(root, "main", release(21)), set(root, "test", release(17)));
        assertThat(below.root().build().javac().testRelease(21)).isEqualTo(21);
        assertThat(rows(below))
                .anyMatch(m -> m.startsWith("compileTestJava compiles at 17, below the main sources' 21"));

        GradleBuildImport.Result suites = read(
                root,
                "\"java\"",
                set(root, "main", release(17)),
                set(root, "test", release(17)),
                set(root, "it", compatibility(21, 21, "-Xlint:all")));
        assertThat(suites.root().build().javac().testRelease(17)).isEqualTo(21);
        assertThat(rows(suites))
                .anyMatch(m -> m.startsWith("compileTestJava compiles at 17, compileItJava compiles at 21: "))
                .anyMatch(m -> m.startsWith("compileItJava's javac arguments -Xlint:all: not imported"));
    }

    @Test
    void the_fixtures_own_level_is_a_row(@TempDir Path root) throws Exception {
        assertThat(rows(read(
                        root,
                        "\"java\",\"java-test-fixtures\"",
                        set(root, "main", release(17)),
                        set(root, "testFixtures", release(21)))))
                .anyMatch(m -> m.startsWith("compileTestFixturesJava compiles at 21: not imported"));
    }
}
