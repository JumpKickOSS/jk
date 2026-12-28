// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The compiler's level and module options, of the main and of the test compile. */
class PomCompilerOptionsImportTest {

    private static PomImporter.Result read(Path dir, String properties, String compiler) throws Exception {
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <properties>%s</properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-compiler-plugin</artifactId>
                    %s
                  </plugin></plugins></build>
                </project>
                """.formatted(properties, compiler));
    }

    private static void write(Path dir, String file, String text) throws Exception {
        Path at = dir.resolve("project").resolve(file);
        Files.createDirectories(at.getParent());
        Files.writeString(at, text);
    }

    private static final String READS = """
            <configuration><release>17</release><compilerArgs>
              <arg>-Werror</arg>
              <arg>--add-reads</arg><arg>com.ex.lib=com.google.gson</arg>
              <arg>--add-reads</arg><arg>com.ex.lib=java.sql</arg>
              <arg>--add-exports=java.base/sun.net=com.ex.lib</arg>
              <arg>--add-modules</arg><arg>com.google.gson,java.sql</arg>
            </compilerArgs></configuration>
            """;

    /** zalando problem-gson: the tests declare no module, so javac knows none by the name, and says so. */
    @Test
    void the_main_modules_options_stay_out_of_a_class_path_test_compile(@TempDir Path dir) throws Exception {
        write(dir, "src/main/java/module-info.java", "/** a. */\nopen module com.ex.lib {}\n");
        PomImporter.Result result = read(dir, "", READS);
        assertThat(result.jkBuild().build().javac().args())
                .containsExactly(
                        "-Werror",
                        "--add-reads",
                        "com.ex.lib=com.google.gson",
                        "--add-reads",
                        "com.ex.lib=java.sql",
                        "--add-exports=java.base/sun.net=com.ex.lib",
                        "--add-modules",
                        "com.google.gson,java.sql");
        assertThat(result.jkBuild().build().javac().forTests().args())
                .containsExactly("-Werror", "--add-exports=java.base/sun.net=ALL-UNNAMED", "--add-modules", "java.sql");
    }

    @Test
    void tests_that_declare_a_module_keep_the_module_options(@TempDir Path dir) throws Exception {
        write(dir, "src/main/java/module-info.java", "module com.ex.lib {}\n");
        write(dir, "src/test/java/module-info.java", "open module com.ex.lib {}\n");
        PomImporter.Result result = read(dir, "", READS);
        assertThat(result.jkBuild().build().javac().forTests().args())
                .isEqualTo(result.jkBuild().build().javac().args());
    }

    /** Maven: a configured value before the property of the same name, and a release before source and target. */
    @Test
    void the_configuration_is_read_before_the_property(@TempDir Path dir) throws Exception {
        assertThat(read(
                                dir,
                                "<maven.compiler.source>8</maven.compiler.source><maven.compiler.target>8</maven.compiler.target>",
                                "<configuration><source>17</source><target>17</target></configuration>")
                        .jkBuild()
                        .project()
                        .java())
                .isEqualTo(17);
        assertThat(read(
                                dir,
                                "<maven.compiler.target>8</maven.compiler.target>",
                                "<configuration><release>17</release></configuration>")
                        .jkBuild()
                        .project()
                        .java())
                .isEqualTo(17);
        assertThat(read(
                                dir,
                                "<maven.compiler.release>17</maven.compiler.release>",
                                "<configuration><source>11</source><target>11</target></configuration>")
                        .jkBuild()
                        .project()
                        .java())
                .isEqualTo(17);
    }

    @Test
    void the_test_executions_own_level_is_the_tests(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", """
                <configuration><release>17</release></configuration>
                <executions><execution><id>default-testCompile</id>
                  <configuration><release>21</release></configuration>
                </execution></executions>
                """);
        assertThat(result.jkBuild().project().java()).isEqualTo(17);
        assertThat(result.jkBuild().build().javac().testRelease(17)).isEqualTo(21);
    }

    @Test
    void a_test_level_below_the_modules_is_a_row(@TempDir Path dir) throws Exception {
        PomImporter.Result result =
                read(dir, "", "<configuration><release>21</release><testRelease>17</testRelease></configuration>");
        assertThat(result.jkBuild().build().javac().testRelease(21)).isEqualTo(21);
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("<testRelease> 17 is below the module's 21: not imported"));
    }

    @Test
    void a_source_and_target_that_differ_are_a_row(@TempDir Path dir) throws Exception {
        assertThat(TestImporters.messages(
                        read(dir, "", "<configuration><source>17</source><target>21</target></configuration>")))
                .anyMatch(m -> m.startsWith("<source> 17 and <target> 21"));
    }

    @Test
    void test_runs_at_levels_of_their_own_are_named(@TempDir Path dir) throws Exception {
        PomImporter.Result result = read(dir, "", """
                <configuration><release>17</release></configuration>
                <executions><execution><id>later</id><goals><goal>testCompile</goal></goals>
                  <configuration><release>21</release><testIncludes><testInclude>later/**</testInclude></testIncludes></configuration>
                </execution></executions>
                """);
        assertThat(result.jkBuild().build().javac().testRelease(17)).isEqualTo(21);
        assertThat(TestImporters.messages(result))
                .anyMatch(m ->
                        m.startsWith("maven-compiler-plugin executions compile parts of the test sources at levels"));
    }

    @Test
    void repeated_options_keep_each_value(@TempDir Path dir) throws Exception {
        assertThat(read(dir, "", """
                        <configuration><release>17</release><compilerArgs>
                          <arg>-Xmaxerrs</arg><arg>10</arg><arg>-Xmaxwarns</arg><arg>10</arg>
                          <arg>-Xlint:all</arg><arg>-Xlint:all</arg>
                        </compilerArgs></configuration>
                        """).jkBuild().build().javac().args())
                .isEqualTo(List.of("-Xmaxerrs", "10", "-Xmaxwarns", "10", "-Xlint:all"));
    }
}
