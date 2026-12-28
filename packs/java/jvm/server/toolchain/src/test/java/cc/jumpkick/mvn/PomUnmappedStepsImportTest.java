// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** What an import says of a plugin that generates sources or changes classes and that jk has no table for. */
class PomUnmappedStepsImportTest {

    private static final String EXECUTION =
            "<executions><execution>%s<goals><goal>%s</goal></goals></execution></executions>";

    /**
     * JSqlParser's import once said "javacc-maven-plugin not imported", and its compile failed on missing
     * classes; HikariCP's exec-maven-plugin writes the bodies of its proxies after the compile.
     */
    @ParameterizedTest
    @CsvSource(
            nullValues = "-",
            value = {
                "javacc-maven-plugin, -, javacc, ERROR, the main classes need to compile",
                "jflex-maven-plugin, -, generate, ERROR, the main classes need to compile",
                "xmlbeans-maven-plugin, generate-test-sources, compile, ERROR, the tests need to compile",
                "jaxws-maven-plugin, -, wsimport-test, ERROR, the tests need to compile",
                "exec-maven-plugin, generate-sources, java, WARNING, if the main classes compile with what it writes",
                "maven-antrun-plugin, generate-test-sources, run, WARNING, if the tests compile with what it writes",
                "exec-maven-plugin, compile, exec, WARNING, the tests and the jar get the classes as the compiler wrote",
                "maven-antrun-plugin, process-test-classes, run, WARNING, the tests get the classes as the compiler",
                "aspectj-maven-plugin, -, compile, WARNING, the tests and the jar get the classes as the compiler",
                "exec-maven-plugin, verify, java, WARNING, -",
                "javacc-maven-plugin, none, javacc, WARNING, -",
            })
    void a_step_the_build_needs_is_said_with_what_to_do(
            String plugin, String phase, String goal, ImportReport.Severity severity, String says, @TempDir Path dir)
            throws Exception {
        Path pom = Files.writeString(dir.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>parser</artifactId>
                  <version>1.0</version>
                  <build><plugins><plugin>
                    <groupId>com.example</groupId>
                    <artifactId>%s</artifactId>
                    <version>1.0</version>
                    %s
                  </plugin></plugins></build>
                </project>
                """.formatted(
                        plugin, EXECUTION.formatted(phase == null ? "" : "<phase>" + phase + "</phase>", goal)));

        List<ImportReport.Issue> rows = TestImporters.offline(dir).importWorkspace(pom).report().issues().stream()
                .filter(i -> i.message().startsWith(plugin))
                .toList();

        assertThat(rows).singleElement().satisfies(row -> {
            assertThat(row.severity()).isEqualTo(severity);
            if (says == null) assertThat(row.message()).isEqualTo(plugin + " not imported");
            else
                assertThat(row.message())
                        .startsWith(plugin + " (" + goal + ") ")
                        .contains(says)
                        .contains("(docs/user/java/plugins.md)");
        });
    }
}
