// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.ReleaseSources;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** A source directory is written once, in the table of the compile that takes it. */
class PomSourceRootsImportTest {

    private static final String JAVA11 = """
            <execution><id>compile-java11</id><goals><goal>compile</goal></goals><configuration>
              <release>11</release><multiReleaseOutput>true</multiReleaseOutput>
              <compileSourceRoots><compileSourceRoot>${project.basedir}/src/main/java11</compileSourceRoot></compileSourceRoots>
            </configuration></execution>
            """;
    private static final String MAIN_ALONE = """
            <execution><id>default-compile</id><configuration><compileSourceRoots>
              <compileSourceRoot>${project.basedir}/src/main/java</compileSourceRoot>
            </compileSourceRoots></configuration></execution>
            """;

    private static PomImporter.Result read(Path dir, String build, String executions, String helper) throws Exception {
        for (String root : List.of("src/main/java", "src/main/java11", "src/extra/java", "src/test/java", "tests")) {
            Path at = Files.createDirectories(dir.resolve("project").resolve(root));
            Files.writeString(at.resolve("A.java"), "class A {}\n");
        }
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>8</maven.compiler.release></properties>
                  <build>%s<plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <executions>%s</executions>
                    </plugin>
                    <plugin>
                      <groupId>org.codehaus.mojo</groupId>
                      <artifactId>build-helper-maven-plugin</artifactId>
                      <executions>%s</executions>
                    </plugin>
                  </plugins></build>
                </project>
                """.formatted(build, executions, helper));
    }

    private static String adds(String goal, String... roots) {
        StringBuilder out = new StringBuilder("<execution><id>" + goal + roots[0] + "</id><goals><goal>" + goal
                + "</goal></goals><configuration><sources>");
        for (String root : roots) out.append("<source>").append(root).append("</source>");
        return out + "</sources></configuration></execution>";
    }

    /** dnsjava adds src/main/java11 for the sources jar alone: the classes' compile names its one root. */
    @Test
    void a_multi_release_root_is_no_extra_root_too(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", MAIN_ALONE + JAVA11, adds("add-source", "src/main/java11"));
        assertThat(result.jkBuild().build().multiRelease())
                .containsExactly(new ReleaseSources(11, List.of("src/main/java11")));
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("src/main/java11"));
    }

    @Test
    void a_multi_release_root_the_classes_compile_takes_too_is_a_row(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", JAVA11, adds("add-source", "src/main/java11"));
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("build-helper-maven-plugin adds src/main/java11 to the main compile"));
    }

    @Test
    void a_root_the_layout_has_or_another_execution_adds_is_written_once(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(
                dir,
                "<testSourceDirectory>tests</testSourceDirectory>",
                "",
                adds("add-source", "src/main/java", "src/extra/java", "${basedir}/src/extra/java/")
                        + adds("add-source", "src/extra/java")
                        + adds("add-test-source", "tests", "src/test/java", "./tests"));
        assertThat(result.jkBuild().build().extraSrc()).containsExactly("src/extra/java");
        assertThat(result.jkBuild().build().testExtraSrc()).containsExactly("tests");
    }

    /** Roots a further execution compiles into the classes are the module's, with no build-helper to add them. */
    @Test
    void the_roots_an_execution_names_are_compiled(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", """
                <execution><id>extra</id><goals><goal>compile</goal></goals><configuration><compileSourceRoots>
                  <compileSourceRoot>src/extra/java</compileSourceRoot>
                </compileSourceRoots></configuration></execution>
                """, "");
        assertThat(result.jkBuild().build().extraSrc()).containsExactly("src/extra/java");
    }

    @Test
    void an_added_root_no_compile_takes_is_a_row(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", MAIN_ALONE, adds("add-source", "src/extra/java"));
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("build-helper-maven-plugin adds src/extra/java, which no compile takes"));
    }

    /** Maven reads the declared directory alone; jk the layout's as well. */
    @Test
    void a_source_directory_of_the_poms_own_is_compiled(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(
                dir,
                "<sourceDirectory>src/extra/java</sourceDirectory><testSourceDirectory>tests</testSourceDirectory>",
                "",
                "");
        assertThat(result.jkBuild().build().extraSrc()).containsExactly("src/extra/java");
        assertThat(result.jkBuild().build().testExtraSrc()).containsExactly("tests");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("<sourceDirectory> src/extra/java: Maven leaves src/main/java out"))
                .anyMatch(m -> m.startsWith("<testSourceDirectory> tests: Maven leaves src/test/java out"));
    }
}
