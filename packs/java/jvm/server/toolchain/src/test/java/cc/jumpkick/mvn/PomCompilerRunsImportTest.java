// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.ReleaseSources;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Several maven-compiler-plugin executions over one source tree: jk's one compile takes the sources
 * they take together, and what it cannot keep of each (its level, its arguments) is a row.
 */
class PomCompilerRunsImportTest {

    private static final String NONE = """
            <execution><id>default-compile</id><phase>none</phase></execution>
            <execution><id>default-testCompile</id><phase>none</phase></execution>
            """;

    /** jsoup: the package-info files in one run, everything else in the next. */
    @Test
    void executions_that_split_the_sources_between_them_leave_none_out(@TempDir Path tempDir) throws Exception {
        sources(tempDir, "org/acme/package-info.java", "org/acme/Parser.java");
        PomImporter.Result result =
                compiler(tempDir, "", NONE + run("compile-package-info", """
                                <source>8</source><target>8</target>
                                <includes><include>**/package-info.java</include></includes>
                                """) + run("compile-java8-base", """
                                <release>8</release>
                                <excludes><exclude>**/package-info.java</exclude></excludes>
                                """));
        assertThat(result.jkBuild().build().sourceGlobs()).isEqualTo(BuildBlock.SourceGlobs.DEFAULT);
        assertThat(result.jkBuild().project().java()).isEqualTo(8);
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("compile parts of the"));
    }

    /** The default compile runs beside the declared ones: with no globs of its own it takes everything. */
    @Test
    void the_default_compile_takes_what_a_further_execution_leaves_out(@TempDir Path tempDir) throws Exception {
        sources(tempDir, "org/acme/gen/Gen.java", "org/acme/Parser.java");
        PomImporter.Result result = compiler(
                tempDir, "", run("generator-first", "<includes><include>org/acme/gen/**</include></includes>"));
        assertThat(result.jkBuild().build().sourceGlobs()).isEqualTo(BuildBlock.SourceGlobs.DEFAULT);
    }

    /** What no execution takes stays out, by glob where the glob leaves out nothing compiled, else by file. */
    @Test
    void a_source_no_execution_takes_is_left_out(@TempDir Path tempDir) throws Exception {
        sources(
                tempDir,
                "org/acme/api/Api.java",
                "org/acme/api/Draft.java",
                "org/acme/core/Core.java",
                "org/acme/core/Draft.java",
                "org/acme/old/Old.java");
        PomImporter.Result result = compiler(tempDir, "", NONE + run("api", """
                                <includes><include>org/acme/api/**</include></includes>
                                <excludes><exclude>**/Draft.java</exclude></excludes>
                                """) + run("rest", """
                                <excludes>
                                  <exclude>org/acme/api/**</exclude>
                                  <exclude>org/acme/old/**</exclude>
                                </excludes>
                                """));
        assertThat(result.jkBuild().build().sourceGlobs().include()).isEmpty();
        assertThat(result.jkBuild().build().sourceGlobs().exclude())
                .containsExactly("org/acme/old/**", "org/acme/api/Draft.java");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-compiler-plugin executions api, rest compile parts of the sources:"
                        + " the 1 file none of them takes (org/acme/api/Draft.java)"));
    }

    @Test
    void include_lists_add_up_and_test_executions_too(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = compiler(
                tempDir,
                "",
                NONE
                        + run("a", "<includes><include>a/**</include></includes>")
                        + run("b", "<includes><include>b/**</include></includes>")
                        + testRun("ta", "<testIncludes><testInclude>a/**</testInclude></testIncludes>")
                        + testRun("tb", "<testIncludes><testInclude>b/**</testInclude></testIncludes>"));
        assertThat(result.jkBuild().build().sourceGlobs())
                .isEqualTo(new BuildBlock.SourceGlobs(List.of("a/**", "b/**"), List.of(), List.of("a/**", "b/**")));
    }

    /** An execution bound to {@code none} is how a build switches it off: its settings are nobody's. */
    @Test
    void an_execution_that_never_runs_gives_nothing(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = compiler(tempDir, "", """
                <execution><id>off</id><phase>none</phase><goals><goal>compile</goal></goals><configuration>
                  <release>21</release>
                  <includes><include>org/none/**</include></includes>
                  <compilerArgs><arg>-Xmaxerrs</arg></compilerArgs>
                </configuration></execution>
                """);
        assertThat(result.jkBuild().build().sourceGlobs()).isEqualTo(BuildBlock.SourceGlobs.DEFAULT);
        assertThat(result.jkBuild().build().javac().args()).isEmpty();
        assertThat(result.jkBuild().project().java()).isEqualTo(25);
    }

    /** The processor's own compile runs none; the compile of the classes it processes does. */
    @Test
    void levels_and_arguments_of_their_own_are_named(@TempDir Path tempDir) throws Exception {
        sources(tempDir, "org/acme/proc/Proc.java", "org/acme/Parser.java");
        PomImporter.Result result = compiler(tempDir, "", NONE + run("processor", """
                                <release>17</release><compilerArgs><arg>-proc:none</arg></compilerArgs>
                                <includes><include>org/acme/proc/**</include></includes>
                                """) + run("classes", """
                                <release>21</release>
                                <excludes><exclude>org/acme/proc/**</exclude></excludes>
                                """));
        assertThat(result.jkBuild().build().javac().args()).isEmpty();
        assertThat(result.jkBuild().project().java()).isEqualTo(21);
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.contains("(processor: -proc:none; classes: none)"))
                .anyMatch(m -> m.contains("at levels of their own (processor: 17, classes: 21)"));
    }

    /** Everything at 9 to check the descriptor, then the classes again at 8: the jar holds the second's. */
    @Test
    void the_last_compile_of_a_source_sets_its_level_and_the_descriptor_keeps_its_own(@TempDir Path tempDir)
            throws Exception {
        sources(tempDir, "org/acme/Parser.java");
        Files.writeString(tempDir.resolve("project/src/main/java/module-info.java"), "module org.acme {}\n");
        PomImporter.Result result = compiler(tempDir, "", """
                <execution><id>default-compile</id><configuration><release>9</release></configuration></execution>
                """ + run("base-compile", """
                <release>8</release><excludes><exclude>module-info.java</exclude></excludes>
                """));
        assertThat(result.jkBuild().project().java()).isEqualTo(8);
        assertThat(result.jkBuild().build().sourceGlobs()).isEqualTo(BuildBlock.SourceGlobs.DEFAULT);
        assertThat(result.jkBuild().build().multiRelease())
                .containsExactly(new ReleaseSources(9, List.of("src/main/java"), List.of("module-info.java")));
    }

    private static void sources(Path tempDir, String... files) throws Exception {
        for (String file : files) {
            Path at = tempDir.resolve("project/src/main/java").resolve(file);
            Files.createDirectories(at.getParent());
            String name = at.getFileName().toString().replace(".java", "");
            Files.writeString(at, name.equals("package-info") ? "package org.acme;\n" : "class " + name + " {}\n");
        }
    }

    private static String run(String id, String configuration) {
        return "<execution><id>" + id + "</id><phase>compile</phase><goals><goal>compile</goal></goals><configuration>"
                + configuration + "</configuration></execution>\n";
    }

    private static String testRun(String id, String configuration) {
        return "<execution><id>" + id + "</id><goals><goal>testCompile</goal></goals><configuration>" + configuration
                + "</configuration></execution>\n";
    }

    private static PomImporter.Result compiler(Path tempDir, String configuration, String executions) throws Exception {
        return TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-compiler-plugin</artifactId>
                    <version>3.14.0</version>
                    <configuration>%s</configuration>
                    <executions>%s</executions>
                  </plugin></plugins></build>
                </project>
                """.formatted(configuration, executions));
    }
}
