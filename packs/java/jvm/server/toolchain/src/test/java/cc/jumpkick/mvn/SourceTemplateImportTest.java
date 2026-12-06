// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Maven's source templates become {@code [resources] source-templates} (gson's and jackson-core's shapes). */
class SourceTemplateImportTest {

    @Test
    void templating_filter_sources_is_a_directory_template_with_its_names(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        write(
                project.resolve("src/main/java-templates/com/acme/BuildConfig.java"),
                "package com.acme;\nfinal class BuildConfig {\n  static final String V = \"${project.version}\";\n"
                        + "  static final String C = \"${build.channel}\";\n}\n");
        PomImporter.Result result = importXml(project, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.2.3</version>
                  <properties><build.channel>stable</build.channel></properties>
                  <build><plugins><plugin>
                    <groupId>org.codehaus.mojo</groupId>
                    <artifactId>templating-maven-plugin</artifactId>
                    <version>3.0.0</version>
                    <executions><execution>
                      <id>filtering-java-templates</id>
                      <goals><goal>filter-sources</goal></goals>
                      <configuration>
                        <sourceDirectory>${project.basedir}/src/main/java-templates</sourceDirectory>
                        <outputDirectory>${project.build.directory}/generated-sources/java-templates</outputDirectory>
                      </configuration>
                    </execution></executions>
                  </plugin></plugins></build>
                </project>
                """);
        BuildBlock.Resources resources = result.jkBuild().build().resources();
        assertThat(resources.sourceTemplates())
                .containsExactly(new BuildBlock.SourceTemplate("src/main/java-templates", null, Map.of()));
        assertThat(resources.properties())
                .as("a POM property the templates name; project.version is jk's own")
                .containsExactly(Map.entry("build.channel", "stable"));
        assertThat(messages(result)).noneMatch(m -> m.contains("templating-maven-plugin"));
        assertRoundTrips(result.jkBuild());
    }

    @Test
    void a_replacer_writing_a_java_file_before_the_compile_is_a_file_template(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        write(
                project.resolve("src/main/java/com/acme/json/PackageVersion.java.in"),
                "package @package@;\nfinal class PackageVersion { static final String V = \"@projectversion@\"; }\n");
        PomImporter.Result result = importXml(project, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>core</artifactId>
                  <version>2.20.0</version>
                  <properties>
                    <packageVersion.dir>com/acme/json</packageVersion.dir>
                    <packageVersion.package>com.acme.json</packageVersion.package>
                    <generatedSourcesDir>${project.build.directory}/generated-sources</generatedSourcesDir>
                  </properties>
                  <build><plugins>
                    <plugin>
                      <groupId>com.google.code.maven-replacer-plugin</groupId>
                      <artifactId>replacer</artifactId>
                      <version>1.5.3</version>
                      <executions><execution>
                        <id>process-packageVersion</id>
                        <phase>generate-sources</phase>
                        <goals><goal>replace</goal></goals>
                      </execution></executions>
                      <configuration>
                        <file>${basedir}/src/main/java/${packageVersion.dir}/PackageVersion.java.in</file>
                        <outputFile>${generatedSourcesDir}/${packageVersion.dir}/PackageVersion.java</outputFile>
                        <replacements>
                          <replacement><token>@package@</token><value>${packageVersion.package}</value></replacement>
                          <replacement><token>@projectversion@</token><value>${project.version}</value></replacement>
                        </replacements>
                      </configuration>
                    </plugin>
                    <plugin>
                      <groupId>org.codehaus.mojo</groupId>
                      <artifactId>build-helper-maven-plugin</artifactId>
                      <executions><execution>
                        <id>add-generated-sources</id>
                        <phase>generate-sources</phase>
                        <goals><goal>add-source</goal></goals>
                        <configuration><sources><source>${generatedSourcesDir}</source></sources></configuration>
                      </execution></executions>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        BuildBlock.Resources resources = result.jkBuild().build().resources();
        assertThat(resources.sourceTemplates())
                .containsExactly(new BuildBlock.SourceTemplate(
                        "src/main/java/com/acme/json/PackageVersion.java.in",
                        "com/acme/json/PackageVersion.java",
                        Map.of("@package@", "com.acme.json", "@projectversion@", "${project.version}")));
        assertThat(messages(result)).noneMatch(m -> m.startsWith("replacer"));
        assertRoundTrips(result.jkBuild());
    }

    @Test
    void a_replacer_bound_after_the_compile_is_a_row(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        write(project.resolve("src/main/java/V.java.in"), "class V {}\n");
        PomImporter.Result result = importXml(project, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>core</artifactId>
                  <version>1.0</version>
                  <build><plugins><plugin>
                    <groupId>com.google.code.maven-replacer-plugin</groupId>
                    <artifactId>replacer</artifactId>
                    <version>1.5.3</version>
                    <executions><execution><id>late</id><goals><goal>replace</goal></goals></execution></executions>
                    <configuration>
                      <file>src/main/java/V.java.in</file>
                      <outputFile>target/generated-sources/V.java</outputFile>
                      <token>X</token><value>Y</value>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().resources().sourceTemplates()).isEmpty();
        assertThat(messages(result))
                .contains("replacer execution late runs at its default phase, not before the compile; not imported");
    }

    private static void assertRoundTrips(JkBuild build) {
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("source-templates = [");
        assertThat(ManifestTranslation.parse(rendered).build().resources())
                .isEqualTo(build.build().resources());
    }

    private static void write(Path file, String text) throws Exception {
        Files.createDirectories(file.getParent());
        Files.writeString(file, text, StandardCharsets.UTF_8);
    }

    private static PomImporter.Result importXml(Path project, String xml) throws Exception {
        Path pom = project.resolve("pom.xml");
        Files.writeString(pom, xml, StandardCharsets.UTF_8);
        return TestImporters.offline(project.resolveSibling("home")).importFrom(pom);
    }

    private static List<String> messages(PomImporter.Result result) {
        return result.report().issues().stream()
                .map(ImportReport.Issue::message)
                .toList();
    }
}
