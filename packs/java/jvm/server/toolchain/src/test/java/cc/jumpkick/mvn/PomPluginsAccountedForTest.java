// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A Maven plugin the import takes for mapped is mapped by something or named in the report: for each,
 * a POM that configures it imports as another {@code jk.toml}, or with another report, than one
 * without it.
 */
class PomPluginsAccountedForTest {

    /** The plugins that change nothing jk builds, each with why. */
    private static final Map<String, String> NOTHING_TO_CARRY =
            Map.of("os-maven-plugin", "sets properties of the host, which the import resolves itself");

    /** A plugin's {@code <configuration>}, and the goal it is bound to, where it takes one to do anything. */
    private record Configured(String configuration, String goal) {}

    private static final Map<String, Configured> CONFIGURED = new LinkedHashMap<>();

    private static void plugin(String artifact, String configuration, String goal) {
        CONFIGURED.put(artifact, new Configured(configuration, goal));
    }

    static {
        plugin("maven-compiler-plugin", "<release>17</release><compilerArgs><arg>-Xlint:all</arg></compilerArgs>", "");
        plugin(
                SchemaRegistryPlugin.ARTIFACT,
                "<schemaRegistryUrls><param>http://sr:8081</param></schemaRegistryUrls><outputDirectory>src/main/avro</outputDirectory><subjectPatterns><param>^a$</param></subjectPatterns>",
                "download");
        plugin(
                JsonSchemaPlugin.ARTIFACT,
                "<sourceDirectory>src/main/schema</sourceDirectory><targetPackage>a.b</targetPackage>",
                "generate");
        String spec = "<specFiles><specFile><filePath>api.yml</filePath><consumer><modelPackage>a.m</modelPackage>"
                + "</consumer></specFile></specFiles>";
        plugin(AsyncApiPlugins.SCS, spec, "asyncapi-generation");
        plugin(
                AsyncApiPlugins.ZENWAVE,
                "<inputSpec>api.yml</inputSpec><generatorName>jsonschema2pojo</generatorName>",
                "generate");
        plugin(FormatPlugins.SPOTLESS, "<java><googleJavaFormat/></java>", "check");
        plugin(FormatPlugins.FMT, "", "check");
        plugin("frontend-maven-plugin", "<nodeVersion>v22.0.0</nodeVersion>", "install-node-and-npm");
        plugin(
                "maven-toolchains-plugin",
                "<toolchains><jdk><version>21</version><vendor>ibm</vendor></jdk></toolchains>",
                "toolchain");
        plugin(
                "maven-resources-plugin",
                "<delimiters><delimiter>@</delimiter></delimiters><encoding>ISO-8859-1</encoding>",
                "resources");
        plugin("build-helper-maven-plugin", "<sources><source>src/gen/java</source></sources>", "add-source");
        plugin(
                "openapi-generator-maven-plugin",
                "<inputSpec>a.yaml</inputSpec><generatorName>java</generatorName>",
                "generate");
        plugin("protobuf-maven-plugin", "<protocVersion>4.29.0</protocVersion>", "generate");
        plugin("localizer-maven-plugin", "", "generate");
        plugin("antlr4-maven-plugin", "<visitor>true</visitor>", "antlr4");
        plugin("avro-maven-plugin", "<stringType>String</stringType>", "schema");
        plugin("jaxb2-maven-plugin", "<packageName>a.b</packageName>", "xjc");
        plugin("maven-jaxb2-plugin", "<generatePackage>a.b</generatePackage>", "generate");
        plugin("jaxb-maven-plugin", "<generatePackage>a.b</generatePackage>", "generate");
        plugin(
                "jooq-codegen-maven",
                "<generator><target><packageName>a.b</packageName></target></generator>",
                "generate");
        plugin(
                "hibernate-enhance-maven-plugin",
                "<enableLazyInitialization>true</enableLazyInitialization>",
                "enhance");
        plugin("javafx-maven-plugin", "<mainClass>a.Main</mainClass>", "run");
        plugin("maven-checkstyle-plugin", "<configLocation>checkstyle.xml</configLocation>", "check");
        plugin("maven-pmd-plugin", "", "check");
        plugin("spotbugs-maven-plugin", "", "check");
        plugin("flyway-maven-plugin", "<url>jdbc:h2:mem:a</url>", "migrate");
        plugin("liquibase-maven-plugin", "<url>jdbc:h2:mem:a</url>", "update");
        plugin("wire-maven-plugin", "", "generate-sources");
        plugin("graphqlcodegen-maven-plugin", "<packageName>a.b</packageName>", "generate");
        plugin("graphql-codegen-maven-plugin", "<packageName>a.b</packageName>", "generate");
        plugin("maven-jar-plugin", "<archive><manifestEntries><A>b</A></manifestEntries></archive>", "");
        plugin("maven-source-plugin", "<classifier>src</classifier>", "jar-no-fork");
        plugin("maven-javadoc-plugin", "<doclint>none</doclint>", "jar");
        plugin("kotlin-maven-plugin", "<jvmTarget>17</jvmTarget><args><arg>-Xjsr305=strict</arg></args>", "compile");
        plugin(LanguagePlugins.GMAVENPLUS, "", "compile");
        plugin(LanguagePlugins.SCALA, "<scalaVersion>3.3.4</scalaVersion>", "compile");
        plugin(LanguagePlugins.SCALA_OLD, "<scalaVersion>3.3.4</scalaVersion>", "compile");
        plugin("maven-surefire-plugin", "<argLine>-Xmx1g</argLine>", "");
        plugin("maven-failsafe-plugin", "<argLine>-Xmx1g</argLine>", "integration-test");
        plugin("jacoco-maven-plugin", "", "prepare-agent");
        plugin("maven-shade-plugin", "", "shade");
        plugin(
                "maven-assembly-plugin",
                "<descriptorRefs><descriptorRef>jar-with-dependencies</descriptorRef></descriptorRefs>",
                "single");
        plugin("spring-boot-maven-plugin", "<mainClass>a.Main</mainClass>", "repackage");
        plugin("git-commit-id-maven-plugin", "", "revision");
        plugin("git-commit-id-plugin", "", "revision");
        plugin("dokka-maven-plugin", "", "javadocJar");
        plugin(ModuleServicesPlugin.ARTIFACT, "", "services");
        plugin("quarkus-maven-plugin", "", "build");
        plugin("native-maven-plugin", "<mainClass>a.Main</mainClass>", "compile-no-fork");
        plugin("jib-maven-plugin", "<to><image>a/b</image></to>", "build");
        plugin("docker-maven-plugin", "<images><image><name>a/b</name></image></images>", "build");
        plugin("maven-war-plugin", "<warName>shop</warName>", "");
    }

    @Test
    void everyMappedPluginIsCarriedOrSaid(@TempDir Path dir) throws IOException {
        Set<String> entries = new TreeSet<>(PluginFacts.MAPPED_PLUGINS);
        entries.removeAll(NOTHING_TO_CARRY.keySet());
        assertThat(CONFIGURED.keySet())
                .as("each entry has a POM that configures it here; one that changes nothing says why")
                .containsExactlyInAnyOrderElementsOf(entries);

        Set<String> lost = new TreeSet<>();
        for (String artifact : entries) {
            Configured c = CONFIGURED.get(artifact);
            if (c == null) continue;
            String packaging = artifact.equals("maven-war-plugin") ? "<packaging>war</packaging>" : "";
            String execution = c.goal().isEmpty()
                    ? ""
                    : "<executions><execution><goals><goal>" + c.goal() + "</goal></goals></execution></executions>";
            String plugin = "<build><plugins><plugin><groupId>org.apache.maven.plugins</groupId><artifactId>"
                    + artifact + "</artifactId><version>4.0.0</version><configuration>" + c.configuration()
                    + "</configuration>" + execution + "</plugin></plugins></build>";
            if (imported(dir.resolve(artifact + "-with"), packaging + plugin)
                    .equals(imported(dir.resolve(artifact), packaging))) lost.add(artifact);
        }
        assertThat(lost)
                .as("known to the import, mapped by nothing and not said")
                .isEmpty();
    }

    private static String imported(Path dir, String xml) throws IOException {
        Path project = dir.resolve("project");
        // What the generators and the languages work on: one with nothing to do has nothing to say.
        for (String file : Set.of(
                "src/main/proto/a.proto",
                "src/main/avro/a.avsc",
                "src/main/antlr4/A.g4",
                "src/main/xsd/a.xsd",
                "src/main/resources/a.xsd",
                "src/main/resources/a/Messages.properties",
                "src/main/graphql/a.graphqls",
                "src/main/resources/schema.graphqls",
                "src/main/groovy/A.groovy",
                "src/main/scala/A.scala",
                "src/main/kotlin/A.kt",
                "src/gen/java/G.java",
                "src/main/java/module-info.java",
                "package.json",
                "checkstyle.xml")) {
            Path at = project.resolve(file);
            Files.createDirectories(Objects.requireNonNull(at.getParent()));
            Files.writeString(at, file.endsWith(".json") ? "{\"scripts\":{\"build\":\"vite\"}}" : "");
        }
        Path pom = project.resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId><artifactId>demo</artifactId><version>1.0.0</version>
                """ + xml + "</project>");
        PomImporter.Result result =
                TestImporters.offline(dir).frontends(new FrontendCollector()).importFrom(pom);
        return JkBuildRenderer.render(result.jkBuild()) + String.join("\n", TestImporters.messages(result));
    }
}
