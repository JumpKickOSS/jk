// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Layout;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A folder outside the module that a POM compiles, tests, copies or serves: named as the way there where
 * jk.toml takes one, else a row saying what is left out; never nothing, and no path of this machine.
 */
class PomOutsideFoldersImportTest {

    private static PomImporter.Result read(Path dir, String packaging, String build) throws Exception {
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <packaging>%s</packaging>
                  <properties>
                    <maven.compiler.release>17</maven.compiler.release>
                    <top>${project.basedir}/..</top>
                  </properties>
                  <build>%s</build>
                </project>
                """.formatted(packaging, build));
    }

    private static void write(Path file) throws Exception {
        Files.createDirectories(file.getParent());
        Files.writeString(file, "x\n");
    }

    /** kryo: the POMs lie in main/ and main-versioned/, the one source tree beside them. */
    @Test
    void source_and_test_folders_beside_the_module_are_compiled(@TempDir Path dir) throws Exception {
        write(dir.resolve("src/A.java"));
        write(dir.resolve("test/ATest.java"));
        write(dir.resolve("more/B.java"));
        PomImporter.Result result = read(dir, "jar", """
                <sourceDirectory>${top}/src</sourceDirectory>
                <testSourceDirectory>${top}/test</testSourceDirectory>
                <plugins><plugin>
                  <groupId>org.codehaus.mojo</groupId>
                  <artifactId>build-helper-maven-plugin</artifactId>
                  <executions><execution><id>more</id><goals><goal>add-source</goal></goals>
                    <configuration><sources><source>${top}/more</source></sources></configuration>
                  </execution></executions>
                </plugin></plugins>
                """);

        assertThat(result.jkBuild().build().extraSrc()).containsExactlyInAnyOrder("../src", "../more");
        assertThat(result.jkBuild().build().testExtraSrc()).containsExactly("../test");
        String toml = JkBuildRenderer.render(result.jkBuild());
        assertThat(toml).doesNotContain(dir.toString().replace('\\', '/'));
        assertThat(JkBuildParser.parse(toml).build().testExtraSrc()).containsExactly("../test");
    }

    /** Tests below src that no layout names: the simple layout's src would compile them with the program. */
    @Test
    void folders_of_its_own_below_src_name_the_traditional_layout(@TempDir Path dir) throws Exception {
        write(dir.resolve("project/src/java/A.java"));
        write(dir.resolve("project/src/unit/ATest.java"));
        PomImporter.Result result = read(
                dir,
                "jar",
                "<sourceDirectory>src/java</sourceDirectory><testSourceDirectory>src/unit</testSourceDirectory>");

        assertThat(JkBuildParser.parse(JkBuildRenderer.render(result.jkBuild()))
                        .project()
                        .layout())
                .isEqualTo(Layout.TRADITIONAL);
        assertThat(result.jkBuild().build().extraSrc()).containsExactly("src/java");
        assertThat(result.jkBuild().build().testExtraSrc()).containsExactly("src/unit");
    }

    @Test
    void folders_beyond_the_project_are_said(@TempDir Path dir, @TempDir Path elsewhere) throws Exception {
        write(elsewhere.resolve("deep/src/A.java"));
        write(elsewhere.resolve("deep/test/ATest.java"));
        String deep = elsewhere.resolve("deep").toString().replace('\\', '/');
        PomImporter.Result result = read(
                dir.resolve("a/b"),
                "jar",
                "<sourceDirectory>" + deep + "/src</sourceDirectory><testSourceDirectory>" + deep
                        + "/test</testSourceDirectory>");

        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(result.jkBuild().build().testExtraSrc()).isEmpty();
        assertThat(JkBuildRenderer.render(result.jkBuild())).doesNotContain(deep);
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith(deep + "/src: JumpKick does not compile the sources there"))
                .anyMatch(m -> m.startsWith(deep + "/test: JumpKick does not compile the tests there"));
    }

    /** extra-src takes Java alone: Kotlin tests in a folder of their own were dropped without a word. */
    @Test
    void another_languages_sources_in_a_folder_of_their_own_are_said(@TempDir Path dir) throws Exception {
        write(dir.resolve("project/code/A.kt"));
        write(dir.resolve("test/ATest.groovy"));
        PomImporter.Result result = read(
                dir,
                "jar",
                "<sourceDirectory>code</sourceDirectory><testSourceDirectory>../test</testSourceDirectory>");

        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("code: JumpKick does not compile the sources in Kotlin there")
                        && m.endsWith("src/main/kotlin"))
                .anyMatch(m -> m.startsWith("../test: JumpKick does not compile the tests in Groovy there")
                        && m.endsWith("src/test/groovy"));
    }

    @Test
    void resource_and_webapp_folders_beside_the_module_are_said(@TempDir Path dir) throws Exception {
        write(dir.resolve("conf/app.properties"));
        write(dir.resolve("test-conf/test.properties"));
        write(dir.resolve("web/index.html"));
        Files.createDirectories(dir.resolve("empty"));
        PomImporter.Result result = read(dir, "war", """
                <resources>
                  <resource><directory>src/main/resources</directory></resource>
                  <resource><directory>${top}/conf</directory></resource>
                  <resource><directory>${top}/empty</directory></resource>
                  <resource><directory>${top}/gone</directory></resource>
                </resources>
                <testResources><testResource><directory>../test-conf</directory></testResource></testResources>
                <plugins><plugin>
                  <groupId>org.apache.maven.plugins</groupId>
                  <artifactId>maven-war-plugin</artifactId>
                  <version>3.4.0</version>
                  <configuration><warSourceDirectory>${top}/web</warSourceDirectory></configuration>
                </plugin></plugins>
                """);

        assertThat(result.jkBuild().build().resources().dirs()).isEmpty();
        assertThat(result.jkBuild().build().war()).isEqualTo(new BuildBlock.War(null, BuildBlock.War.DEFAULT_WEBAPP));
        List<String> said = TestImporters.messages(result);
        assertThat(said)
                .anyMatch(m -> m.startsWith("<resources> ../conf: left out, the jar is without them"))
                .anyMatch(m -> m.startsWith("<testResources> ../test-conf: left out, the tests are without them"))
                .anyMatch(m -> m.startsWith("<warSourceDirectory> ../web: left out, the war is without it"))
                .noneMatch(m -> m.contains("../empty") || m.contains("../gone"));
    }
}
