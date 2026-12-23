// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** gson's levels: the library at 8 with a module-info.java ModiTect adds, the tests at 11 and up. */
class PomLevelImportTest {

    private static final String POM = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <groupId>com.acme</groupId>
              <artifactId>lib</artifactId>
              <version>1.0</version>
              <properties>
                <maven.compiler.release>8</maven.compiler.release>
                <maven.compiler.testRelease>11</maven.compiler.testRelease>
              </properties>
            </project>
            """;

    @Test
    void a_main_tree_with_a_module_descriptor_below_9_is_written_at_9(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.createDirectories(project.resolve("src/main/java"));
        Files.writeString(project.resolve("src/main/java/module-info.java"), "module com.acme.lib {}\n");
        PomImporter.Result result = importXml(project, POM);
        assertThat(result.jkBuild().project().java()).isEqualTo(9);
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains(
                        "maven.compiler.release 8 written as [java] version = 9: the main sources hold module-info.java,"
                                + " which compiles from --release 9");
    }

    @Test
    void a_test_release_above_the_level_is_the_test_tables_release(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        PomImporter.Result result = importXml(project, POM);
        JkBuild build = result.jkBuild();
        assertThat(build.project().java()).isEqualTo(8);
        assertThat(build.build().javac().testRelease(8)).isEqualTo(11);
        String rendered = JkBuildRenderer.render(build);
        assertThat(JkBuildParser.parse(rendered).build().javac().testRelease(8))
                .as("round-trips through jk.toml:\n%s", rendered)
                .isEqualTo(11);
    }

    @Test
    void a_descriptor_mavens_compile_excluded_keeps_the_module_lints_off(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.createDirectories(project.resolve("src/main/java"));
        Files.writeString(project.resolve("src/main/java/module-info.java"), "module com.acme.lib {}\n");
        PomImporter.Result result = importXml(project, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0</version>
                  <properties><maven.compiler.release>8</maven.compiler.release></properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-compiler-plugin</artifactId>
                    <configuration><compilerArgs><arg>-Xlint:all,-options</arg><arg>-Werror</arg></compilerArgs></configuration>
                    <executions><execution>
                      <id>default-compile</id>
                      <configuration><excludes><exclude>module-info.java</exclude></excludes></configuration>
                    </execution></executions>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().javac().args())
                .containsSequence("-Xlint:all,-options", "-Werror", "-Xlint:-exports");
        assertThat(result.jkBuild().build().sourceGlobs().exclude())
                .as("the descriptor compiles with the classes: the jar stays a module")
                .isEmpty();
    }

    private static PomImporter.Result importXml(Path project, String xml) throws Exception {
        Path pom = project.resolve("pom.xml");
        Files.writeString(pom, xml, StandardCharsets.UTF_8);
        return TestImporters.offline(project.resolveSibling("home")).importFrom(pom);
    }
}
