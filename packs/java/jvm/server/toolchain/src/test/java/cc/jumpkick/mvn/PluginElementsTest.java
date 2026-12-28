// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.model.BuildBlock;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** Whatever a mapped plugin's configuration holds is read, known to change nothing, or a row. */
class PluginElementsTest {

    /** Plugins of which nothing is imported, which their own row says. */
    private static final Set<String> SAID_WHOLE = Set.of(
            "os-maven-plugin",
            "flyway-maven-plugin",
            "liquibase-maven-plugin",
            "graphqlcodegen-maven-plugin",
            "graphql-codegen-maven-plugin",
            "jacoco-maven-plugin");

    private static PomImporter.Result imported(Path dir, String head, String build) throws Exception {
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId><artifactId>demo</artifactId><version>1.0.0</version>
                """ + head + "<build>" + build + "</build></project>");
    }

    private static String plugin(String group, String artifact, String configuration) {
        return "<plugins><plugin><groupId>" + group + "</groupId><artifactId>" + artifact
                + "</artifactId><version>1.0</version><configuration>" + configuration
                + "</configuration></plugin></plugins>";
    }

    @Test
    void every_mapped_plugin_has_its_line_and_no_other_has_one() {
        assertThat(PluginElements.plugins()).containsExactlyInAnyOrderElementsOf(PluginFacts.MAPPED_PLUGINS);
    }

    @Test
    void an_element_no_mapping_knows_is_a_row_for_every_plugin(@TempDir Path dir) throws Exception {
        Set<String> silent = new TreeSet<>();
        for (String artifact : PluginFacts.MAPPED_PLUGINS) {
            Path project = dir.resolve(artifact);
            // What the generators work on: a plugin with nothing to do has nothing to say.
            Files.createDirectories(project.resolve("project/src/main/proto"));
            Files.writeString(project.resolve("project/src/main/proto/a.proto"), "syntax = \"proto3\";\n");
            String head = artifact.equals("maven-war-plugin") ? "<packaging>war</packaging>" : "";
            String build = plugin(
                            "org.apache.maven.plugins",
                            artifact,
                            "<inputSpec>a.yaml</inputSpec><generatorName>java</generatorName><unheardOf><of>x</of></unheardOf>")
                    .replace(
                            "</configuration>",
                            "</configuration><executions><execution><goals><goal>generate</goal>"
                                    + "</goals></execution></executions>");
            boolean said = TestImporters.messages(imported(project, head, build)).stream()
                    .anyMatch(m -> m.startsWith(artifact + " ") && m.contains("<unheardOf>"));
            if (!said) silent.add(artifact);
        }
        assertThat(silent).containsExactlyInAnyOrderElementsOf(SAID_WHOLE);
    }

    @ParameterizedTest
    @CsvSource(delimiter = '|', textBlock = """
            maven-jar-plugin      | <archive><manifest><addDefaultImplementationEntries>true</addDefaultImplementationEntries></manifest></archive> | <archive><manifest><addDefaultImplementationEntries>
            kotlin-maven-plugin   | <sourceDirs><sourceDir>gen</sourceDir></sourceDirs>   | <sourceDirs><sourceDir>
            maven-jar-plugin      | <classifier>api</classifier>                          | <classifier>
            maven-compiler-plugin | <encoding>ISO-8859-1</encoding>                       | <encoding>
            maven-surefire-plugin | <parallel>classes</parallel>                          | <parallel>
            maven-surefire-plugin | <dependenciesToScan><d>a:b</d></dependenciesToScan>   | <dependenciesToScan>
            maven-failsafe-plugin | <environmentVariables><A>b</A></environmentVariables> | <environmentVariables>
            """)
    void what_changes_the_build_is_named(String artifact, String configuration, String named, @TempDir Path dir)
            throws Exception {
        PomImporter.Result result = imported(dir, "", plugin("org.apache.maven.plugins", artifact, configuration));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith(artifact + " " + named + ": not imported"));
    }

    @ParameterizedTest
    @CsvSource(delimiter = '|', textBlock = """
            maven-jar-plugin      | <skipIfEmpty>true</skipIfEmpty><skip>false</skip><archive><addMavenDescriptor>false</addMavenDescriptor></archive>
            maven-compiler-plugin | <encoding>utf-8</encoding><release>17</release><fork>true</fork>
            kotlin-maven-plugin   | <sourceDirs><sourceDir>${project.basedir}/src/main/kotlin</sourceDir><source>src/main/java</source></sourceDirs>
            gmavenplus-plugin     | <sources><source><directory>${project.basedir}/src/main/groovy</directory><includes><include>**/*.groovy</include></includes></source></sources>
            maven-surefire-plugin | <trimStackTrace>false</trimStackTrace><parallel>none</parallel><includes/>
            """)
    void what_changes_nothing_is_no_row(String artifact, String configuration, @TempDir Path dir) throws Exception {
        PomImporter.Result result = imported(dir, "", plugin("org.apache.maven.plugins", artifact, configuration));
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.startsWith(artifact + " <"));
    }

    @Test
    void a_value_no_pom_gives_is_named_and_not_shown_as_read(@TempDir Path dir) throws Exception {
        PomImporter.Result result = imported(
                dir,
                "",
                plugin(
                        "org.apache.maven.plugins",
                        "maven-jar-plugin",
                        "<archive><manifestEntries><Build>${buildNumber}</Build></manifestEntries></archive>"));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-jar-plugin <archive><manifestEntries><Build>: holds a Maven"));
    }

    @Test
    void a_wars_elements_with_children_and_a_managed_wars_name_are_read(@TempDir Path dir) throws Exception {
        String web = "<webResources><resource><directory>web</directory></resource></webResources>"
                + "<overlays><overlay><groupId>a</groupId></overlay></overlays>";
        PomImporter.Result result = imported(
                dir.resolve("a"),
                "<packaging>war</packaging>",
                plugin("org.apache.maven.plugins", "maven-war-plugin", web));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-war-plugin <webResources>, <overlays>: not imported"));

        PomImporter.Result managed = imported(
                dir.resolve("b"),
                "<packaging>war</packaging>",
                "<pluginManagement>"
                        + plugin("org.apache.maven.plugins", "maven-war-plugin", "<warName>shop</warName>")
                        + "</pluginManagement>");
        assertThat(managed.jkBuild().build().war()).isEqualTo(new BuildBlock.War("shop", "src/main/webapp"));
    }

    @Test
    void a_jars_final_name_and_a_source_encoding_are_rows(@TempDir Path dir) throws Exception {
        PomImporter.Result result = imported(
                dir,
                "<properties><project.build.sourceEncoding>ISO-8859-1</project.build.sourceEncoding></properties>",
                "<finalName>app</finalName>");
        assertThat(TestImporters.messages(result))
                .contains(
                        "<build><finalName> app: not imported; JumpKick names the jar after the module and its version")
                .anyMatch(m -> m.startsWith("project.build.sourceEncoding ISO-8859-1: not imported"));
        assertThat(TestImporters.messages(imported(dir.resolve("plain"), "", "")))
                .noneMatch(m -> m.contains("<finalName>"));
    }
}
