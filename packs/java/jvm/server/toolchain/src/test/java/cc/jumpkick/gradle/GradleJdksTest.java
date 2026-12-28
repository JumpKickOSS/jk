// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The JDK a toolchain, a vendor and a test task's launcher ask for, and a manifest without a pin that changes nothing. */
class GradleJdksTest {

    /** A project compiled for {@code release} whose toolchain is {@code toolchain}'s keys, with {@code test}'s settings. */
    private static GradleBuildImport.Result read(Path root, String toolchain, int release, String test, boolean tests)
            throws Exception {
        for (String name : tests ? List.of("main", "test") : List.of("main")) {
            Path source = root.resolve("src/" + name + "/java/A.java");
            Files.createDirectories(source.getParent());
            Files.writeString(source, "class A {}\n");
        }
        return GradleModelImporter.importModel(
                """
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],
                  "pluginVersions":{},"java":{%s"sourceCompatibility":"%d","targetCompatibility":"%d","runs":"25"},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[],"test":{%s},"sourceSets":[
                   {"name":"main","java":["src/main/java"],"resources":[],"kotlin":[]},
                   {"name":"test","java":["src/test/java"],"resources":[],"kotlin":[]}]}]}
                """.formatted(toolchain, release, release, test), root, RefreshVersions.NONE);
    }

    private static String testJdk(GradleBuildImport.Result r) {
        return r.root().build().testJdk();
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    /** moshi: compiled for 8 on 21, and its tests read what 21 prints. */
    @Test
    void the_tests_run_on_the_toolchain_the_level_is_below(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(root, "\"toolchain\":21,", 8, "", true);
        assertThat(r.root().project().java()).isEqualTo(8);
        assertThat(r.root().project().jdk()).isNull();
        assertThat(testJdk(r)).isEqualTo("21");
    }

    @Test
    void a_toolchain_jk_would_take_itself_is_no_pin(@TempDir Path root) throws Exception {
        assertThat(testJdk(read(root, "\"toolchain\":21,", 21, "", true))).isEmpty();
        assertThat(testJdk(read(root, "\"toolchain\":17,", 8, "", true)))
                .as("jk runs no tests below 17")
                .isEmpty();
        assertThat(testJdk(read(root, "", 8, "", true)))
                .as("without a toolchain Gradle runs them on whatever JDK it was started with")
                .isEmpty();
    }

    @Test
    void a_module_without_tests_names_no_jdk_for_them(@TempDir Path root) throws Exception {
        assertThat(testJdk(read(root, "\"toolchain\":21,", 8, "", false))).isEmpty();
    }

    @Test
    void the_test_tasks_own_launcher_is_before_the_toolchain(@TempDir Path root) throws Exception {
        assertThat(testJdk(read(root, "\"toolchain\":17,", 17, "\"jdk\":21", true)))
                .isEqualTo("21");
        assertThat(testJdk(read(root, "\"toolchain\":21,", 17, "\"jdk\":17", true)))
                .isEmpty();
        assertThat(testJdk(read(root, "", 17, "\"jdk\":21", true))).isEqualTo("21");
    }

    @Test
    void a_vendor_is_the_modules_jdk_which_the_tests_run_on_too(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(root, "\"toolchain\":21,\"vendor\":\"ADOPTIUM\",", 8, "", true);
        assertThat(r.root().project().jdk()).isEqualTo("temurin-21");
        assertThat(testJdk(r)).isEmpty();
        assertThat(testJdk(read(root, "\"toolchain\":21,\"vendor\":\"ADOPTIUM\",", 8, "\"jdk\":17", true)))
                .isEqualTo("17");

        GradleBuildImport.Result other =
                read(root, "\"toolchain\":21,\"vendor\":\"vendor matching('acme')\",", 8, "", true);
        assertThat(other.root().project().jdk()).isEqualTo("21");
        assertThat(rows(other))
                .anyMatch(m -> m.startsWith("java toolchain vendor vendor matching('acme'): not imported"));
    }

    @Test
    void a_jdk_older_than_jk_runs_tests_on_is_a_row(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(root, "\"toolchain\":11,", 8, "", true);
        assertThat(testJdk(r)).isEmpty();
        assertThat(rows(r)).anyMatch(m -> m.startsWith("Gradle runs the tests on JDK 11; jk runs them on JDK 17"));
    }
}
