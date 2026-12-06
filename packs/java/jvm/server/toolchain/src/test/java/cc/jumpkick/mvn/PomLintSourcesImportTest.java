// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.model.PluginConfig;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The source roots each lint tool reads, as its own Maven plugin decides them. */
class PomLintSourcesImportTest {

    /**
     * Each plugin decides alone whether it reads the tests: commons-io's Checkstyle reads them
     * ({@code <includeTestSourceDirectory>}) and its PMD does not (no {@code <includeTests>}), so
     * the table says {@code checkstyle-sources} and PMD keeps the main root. One shared {@code
     * sources} ran PMD over the tests: 213 findings Maven's {@code pmd:check} never makes.
     */
    @Test
    void each_tool_keeps_its_own_source_roots(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>io</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.apache.maven.plugins</groupId>
                        <artifactId>maven-checkstyle-plugin</artifactId>
                        <version>3.6.0</version>
                        <configuration>
                          <configLocation>checkstyle.xml</configLocation>
                          <suppressionsLocation>checkstyle-suppressions.xml</suppressionsLocation>
                          <includeTestSourceDirectory>true</includeTestSourceDirectory>
                        </configuration>
                      </plugin>
                      <plugin>
                        <groupId>org.apache.maven.plugins</groupId>
                        <artifactId>maven-pmd-plugin</artifactId>
                        <version>3.28.0</version>
                        <configuration><rulesets><ruleset>pmd.xml</ruleset></rulesets></configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig lint = result.jkBuild().pluginConfig("lint").orElseThrow();
        assertThat(lint.values())
                .containsEntry("checkstyle-sources", List.of("src/main/java", "src/test/java"))
                .containsEntry("checkstyle-suppressions", "checkstyle-suppressions.xml")
                .doesNotContainKey("sources")
                .doesNotContainKey("pmd-sources");
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(ManifestTranslation.parse(rendered)
                        .pluginConfig("lint")
                        .orElseThrow()
                        .values())
                .containsEntry("checkstyle-sources", List.of("src/main/java", "src/test/java"));
    }
}
