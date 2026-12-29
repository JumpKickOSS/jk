// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Layout;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A folder a {@code srcDirs} names is read where it lies, or the import says what is left out. */
class GradleSourceFoldersTest {

    private static GradleBuildImport.Result read(Path root, String sets, String more) {
        return GradleModelImporter.importModel("""
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":["java","war"],
                  "pluginClasses":[],"pluginVersions":{},"java":{"sourceCompatibility":"21"},"bootBuildInfo":false,
                  "repositories":[],"configurations":[],"tasks":[],"buildDir":"build","sourceSets":[%s]%s}]}
                """.formatted(sets, more), root, RefreshVersions.NONE);
    }

    private static String set(String name, String java, String resources, String groovy) {
        return "{\"name\":\"%s\",\"java\":[%s],\"resources\":[%s],\"kotlin\":[],\"groovy\":[%s],\"scala\":[]}"
                .formatted(name, java, resources, groovy);
    }

    private static List<ImportReport.Issue> errors(GradleBuildImport.Result r) {
        return r.report().issues().stream()
                .filter(i -> i.severity() == ImportReport.Severity.ERROR)
                .toList();
    }

    private static void write(Path root, String... files) throws Exception {
        for (String file : files) {
            Path at = root.resolve(file);
            Files.createDirectories(at.getParent());
            Files.writeString(at, "x\n");
        }
    }

    @Test
    void java_and_resource_folders_of_the_project_are_named(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("p"));
        write(root, "src/java/A.java", "src/unit/ATest.java", "conf/a.properties", "test-conf/t.properties");
        write(dir, "shared/B.java", "shared-test/BTest.java");
        GradleBuildImport.Result r = read(
                root,
                set("main", "\"src/java\",\"../shared\",\"gone\"", "\"conf\"", "") + ","
                        + set("test", "\"src/unit\",\"../shared-test\"", "\"test-conf\"", ""),
                "");

        JkBuild read = JkBuildParser.parse(JkBuildRenderer.render(r.root()));
        assertThat(read.build().extraSrc()).containsExactly("src/java", "../shared");
        assertThat(read.build().testExtraSrc()).containsExactly("src/unit", "../shared-test");
        assertThat(read.build().resources().dirs()).containsExactly("conf");
        assertThat(read.build().resources().testDirs()).containsExactly("test-conf");
        assertThat(read.project().layout())
                .as("the simple layout's src would compile the tests with the program")
                .isEqualTo(Layout.TRADITIONAL);
        assertThat(errors(r)).isEmpty();
    }

    @Test
    void the_folders_a_layout_reads_by_itself_are_not_named(@TempDir Path root) throws Exception {
        write(root, "src/A.java", "test/ATest.java", "resources/a.properties");
        GradleBuildImport.Result r =
                read(root, set("main", "\"src\"", "\"resources\"", "") + "," + set("test", "\"test\"", "", ""), "");

        assertThat(r.root().build().extraSrc()).isEmpty();
        assertThat(r.root().build().testExtraSrc()).containsExactly("test");
        assertThat(r.root().build().resources().dirs()).isEmpty();
        assertThat(r.root().project().layout()).isEqualTo(Layout.AUTO);
    }

    @Test
    void what_no_key_takes_is_said(@TempDir Path dir, @TempDir Path elsewhere) throws Exception {
        Path root = Files.createDirectories(dir.resolve("a/b/p"));
        write(root, "specs/ASpec.groovy", "src/main/java/A.java", "mixed/M.java", "mixed/m.txt");
        write(dir, "a/b/conf/a.properties", "a/b/web/index.html");
        write(elsewhere, "deep/gen/B.java");
        String away = root.relativize(elsewhere.resolve("deep/gen")).toString().replace('\\', '/');
        GradleBuildImport.Result r = read(
                root,
                set("main", "\"mixed\",\"" + away + "\"", "\"../conf\",\"mixed\"", "") + ","
                        + set("test", "", "", "\"specs\""),
                ",\"war\":{\"webapp\":\"../web\"}");

        assertThat(r.root().build().extraSrc()).containsExactly("mixed");
        assertThat(errors(r))
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.startsWith(
                        "source set main: JumpKick does not compile the Java sources in " + away + "; move them"))
                .anyMatch(m ->
                        m.startsWith("source set test: JumpKick does not compile the Groovy tests in specs; move them"))
                .anyMatch(m -> m.startsWith("source set main: the resources in ../conf are left out of the jar"))
                .anyMatch(m -> m.startsWith("source set main: the resources in mixed are left out of the jar"))
                .anyMatch(m -> m.startsWith("war: its web application ../web is left out"));
        assertThat(Objects.requireNonNull(r.root().build().war()).webapp()).isEqualTo(BuildBlock.War.DEFAULT_WEBAPP);
        assertThat(r.report().issues())
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.startsWith("source set main leaves src/main/java out, and JumpKick compiles it"));
    }

    @Test
    void a_folder_the_build_writes_stays_a_row(@TempDir Path root) throws Exception {
        write(root, "build/gen/G.java");
        GradleBuildImport.Result r =
                read(root, set("main", "\"src/main/java\",\"build/gen\"", "\"build/res\"", ""), "");

        assertThat(r.root().build().extraSrc()).isEmpty();
        assertThat(r.report().issues())
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.startsWith("source set main reads build/gen, build/res, which the build writes"));
    }
}
