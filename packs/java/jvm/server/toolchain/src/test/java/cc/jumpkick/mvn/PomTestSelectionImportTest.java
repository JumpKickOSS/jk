// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.BuildBlock.TestScan;
import cc.jumpkick.model.DeclaredSuite;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every way a POM says which classes Surefire and Failsafe run, read as the plugins read it: a list
 * that holds only an empty element is a list, and takes the place of the default.
 */
class PomTestSelectionImportTest {

    private static final String SUREFIRE = "maven-surefire-plugin";
    private static final String FAILSAFE = "maven-failsafe-plugin";

    private static PomImporter.Result plugin(Path dir, String artifact, String properties, String body)
            throws Exception {
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <properties>%s</properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>%s</artifactId>
                    <version>3.5.2</version>
                    %s
                  </plugin></plugins></build>
                </project>
                """.formatted(properties, artifact, body));
    }

    private static PomImporter.Result surefire(Path dir, String config) throws Exception {
        return plugin(dir, SUREFIRE, "", "<configuration>" + config + "</configuration>");
    }

    private static TestScan scan(PomImporter.Result result) {
        return result.jkBuild().build().testScan();
    }

    private static List<String> excluded(PomImporter.Result result) {
        return result.jkBuild().build().testExcludeClasses();
    }

    private static DeclaredSuite integration(PomImporter.Result result) {
        return Objects.requireNonNull(result.jkBuild().build().testSuites().get("integration"));
    }

    /** dnsjava: "Override default config to not exclude inner test classes". */
    @Test
    void an_empty_exclude_takes_the_place_of_the_default_one(@TempDir Path dir) throws Exception {
        PomImporter.Result result = surefire(
                dir,
                "<includes><include>**/*Test*</include></includes><excludes>\n<!-- none -->\n<exclude/>\n</excludes>");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of("*Test*"), true, false));
        assertThat(excluded(result)).isEmpty();
    }

    @Test
    void an_empty_exclude_alone_keeps_the_default_includes(@TempDir Path dir) throws Exception {
        assertThat(scan(surefire(dir, "<excludes><exclude></exclude></excludes>")))
                .isEqualTo(new TestScan(List.of("Test*", "*Test", "*Tests", "*TestCase"), true, false));
    }

    @Test
    void a_list_without_an_element_is_the_default(@TempDir Path dir) throws Exception {
        assertThat(scan(surefire(dir, "<includes/><excludes/>"))).isEqualTo(TestScan.DEFAULT);
    }

    @Test
    void an_empty_include_takes_every_class(@TempDir Path dir) throws Exception {
        PomImporter.Result result =
                surefire(dir, "<includes><include/></includes><excludes><exclude>**/Slow*</exclude></excludes>");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of(), true, false));
        assertThat(excluded(result)).containsExactly("Slow*");
    }

    @Test
    void a_list_written_in_one_line_and_regexes_in_one_element_are_split(@TempDir Path dir) throws Exception {
        PomImporter.Result result = surefire(
                dir,
                "<includes>**/*Spec.java, **/*Check.java</includes>"
                        + "<excludes><exclude>%regex[.*Slow.*], %regex[.*Old\\.class]</exclude></excludes>");
        assertThat(scan(result).includeClasses()).containsExactly("*Spec", "*Check");
        assertThat(excluded(result)).containsExactly("regex:.*Slow.*", "regex:.*Old");
    }

    /** A {@code !} pattern among the includes is an exclude, beside the default one. */
    @Test
    void a_negated_include_is_an_exclude(@TempDir Path dir) throws Exception {
        PomImporter.Result result =
                surefire(dir, "<includes><include>**/*Test.java</include><include>!**/Slow*</include></includes>");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of("*Test"), false, false));
        assertThat(excluded(result)).containsExactly("Slow*");
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("<includes>"));
    }

    @Test
    void the_plugins_properties_select_where_the_configuration_does_not(@TempDir Path dir) throws Exception {
        String properties = "<surefire.includes>**/*Spec.java,**/*Check.java</surefire.includes>"
                + "<surefire.excludes>**/Slow*</surefire.excludes>";
        PomImporter.Result result = plugin(dir, SUREFIRE, properties, "");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of("*Spec", "*Check"), true, false));
        assertThat(excluded(result)).containsExactly("Slow*");

        PomImporter.Result own = plugin(
                dir,
                SUREFIRE,
                properties,
                "<configuration><includes><include>**/*Own.java</include></includes></configuration>");
        assertThat(scan(own).includeClasses()).containsExactly("*Own");
    }

    @Test
    void the_files_lists_are_read_beside_the_elements(@TempDir Path dir) throws Exception {
        Path project = Files.createDirectories(dir.resolve("project"));
        Files.writeString(project.resolve("in.txt"), "# comment\n**/*Spec.java\n\n");
        Files.writeString(project.resolve("out.txt"), "**/Slow*\n%regex[.*Old.*]\n");
        PomImporter.Result result =
                surefire(dir, "<includesFile>in.txt</includesFile><excludesFile>${basedir}/out.txt</excludesFile>");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of("*Spec"), true, false));
        assertThat(excluded(result)).containsExactly("Slow*", "regex:.*Old.*");

        assertThat(TestImporters.messages(surefire(dir, "<includesFile>none.txt</includesFile>")))
                .anyMatch(
                        m -> m.startsWith("maven-surefire-plugin <includesFile> none.txt: ") && m.contains("no such"));
    }

    /** {@code <test>} runs in place of the includes and the excludes, the default one too. */
    @Test
    void a_test_of_the_pom_takes_the_place_of_both_lists(@TempDir Path dir) throws Exception {
        PomImporter.Result result =
                surefire(dir, "<test>FooTest,!SlowTest</test><excludes><exclude>**/Foo*</exclude></excludes>");
        assertThat(scan(result)).isEqualTo(new TestScan(List.of("FooTest"), true, false));
        assertThat(excluded(result)).containsExactly("SlowTest");

        assertThat(TestImporters.messages(surefire(dir, "<test>FooTest#one+two</test>")))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <test> FooTest#one+two: not imported"));
    }

    /** The configuration of {@code default-test} is what the lifecycle's run reads. */
    @Test
    void the_default_runs_own_lists_are_its_own(@TempDir Path dir) throws Exception {
        PomImporter.Result result = plugin(dir, SUREFIRE, "", """
                <executions>
                  <execution><id>default-test</id>
                    <configuration><excludes><exclude>**/Slow*</exclude></excludes></configuration></execution>
                  <execution><id>slow</id><goals><goal>test</goal></goals>
                    <configuration><excludes><exclude>**/Fast*</exclude></excludes></configuration></execution>
                </executions>
                """);
        assertThat(excluded(result)).containsExactly("Slow*");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin execution slow runs all but **/Fast*"));
    }

    /** With the lifecycle's run off, the one execution that is left is the module's. */
    @Test
    void the_only_execution_that_runs_is_the_run(@TempDir Path dir) throws Exception {
        PomImporter.Result result = plugin(dir, SUREFIRE, "", """
                <executions>
                  <execution><id>default-test</id><phase>none</phase></execution>
                  <execution><id>unit</id><goals><goal>test</goal></goals>
                    <configuration><includes><include>**/*Unit.java</include></includes></configuration></execution>
                </executions>
                """);
        assertThat(scan(result).includeClasses()).containsExactly("*Unit");
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("execution unit"));
    }

    @Test
    void a_regex_jk_would_read_otherwise_is_a_row(@TempDir Path dir) throws Exception {
        PomImporter.Result result =
                surefire(dir, "<excludes><exclude>%regex[.*Slow.class|.*Old.class]</exclude></excludes>");
        assertThat(excluded(result)).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith(
                        "maven-surefire-plugin <excludes> %regex[.*Slow.class|.*Old.class]: not imported"));
        assertThat(TestPlugins.regexPattern("%regex[com/[^/]*/.*IT.class]")).isEqualTo("regex:com[.][^.]*[.].*IT");
    }

    @Test
    void failsafes_lists_are_read_as_surefires_are(@TempDir Path dir) throws Exception {
        PomImporter.Result regex = plugin(dir, FAILSAFE, "", """
                <configuration>
                  <includes><include>%regex[.*Flow.*], !**/OldFlow*</include></includes>
                  <excludes><exclude>%regex[.*SlowFlow.class]</exclude></excludes>
                </configuration>
                """);
        assertThat(integration(regex).classes()).containsExactly("regex:.*Flow.*");
        assertThat(integration(regex).excludeClasses()).containsExactlyInAnyOrder("OldFlow*", "regex:.*SlowFlow");
        assertThat(TestImporters.messages(regex)).noneMatch(m -> m.contains("<includes>"));

        PomImporter.Result property = plugin(dir, FAILSAFE, "<failsafe.includes>**/*Flow.java</failsafe.includes>", "");
        assertThat(integration(property).classes()).containsExactly("*Flow");
    }

    /** What one Failsafe run leaves out and another takes runs under Maven. */
    @Test
    void failsafe_executions_that_split_the_classes_lose_none(@TempDir Path dir) throws Exception {
        PomImporter.Result result = plugin(dir, FAILSAFE, "", """
                <executions>
                  <execution><id>fast</id><goals><goal>integration-test</goal></goals>
                    <configuration><excludes><exclude>**/Slow*</exclude></excludes></configuration></execution>
                  <execution><id>slow</id><goals><goal>integration-test</goal></goals>
                    <configuration><includes><include>**/Slow*IT.java</include></includes></configuration></execution>
                </executions>
                """);
        assertThat(integration(result).classes()).contains("IT*", "*IT", "*ITCase");
        assertThat(integration(result).excludeClasses()).isEmpty();
    }

    @Test
    void failsafes_nested_classes_are_a_row_where_the_unit_tests_leave_theirs_out(@TempDir Path dir) throws Exception {
        assertThat(TestImporters.messages(
                        plugin(dir, FAILSAFE, "", "<configuration><excludes><exclude/></excludes></configuration>")))
                .anyMatch(m -> m.startsWith("maven-failsafe-plugin <excludes>") && m.contains("nested-classes = true"));
    }
}
