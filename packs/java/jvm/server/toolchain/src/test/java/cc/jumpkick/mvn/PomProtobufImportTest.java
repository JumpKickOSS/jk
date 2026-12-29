// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.mvn.TestImporters.messages;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.PluginConfig;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Where {@code protobuf-maven-plugin} lands: the {@code [java.protobuf]} table on a module that owns
 * protos, with protoc's version and the source root, the plugin's output dropped from the root
 * POM's build-helper roots, and {@code compile-custom}'s protoc plugin as a {@code [java.protobuf.<id>]}
 * entry.
 */
class PomProtobufImportTest {

    private static final String ROOT = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <groupId>com.alibaba.nacos</groupId>
              <artifactId>nacos-all</artifactId>
              <version>3.3.0</version>
              <packaging>pom</packaging>
              <properties>
                <grpc-java.version>1.81.0</grpc-java.version>
                <protobuf-java.version>3.25.5</protobuf-java.version>
              </properties>
              <dependencyManagement>
                <dependencies>
                  <dependency>
                    <groupId>com.google.protobuf</groupId>
                    <artifactId>protobuf-java</artifactId>
                    <version>${protobuf-java.version}</version>
                  </dependency>
                </dependencies>
              </dependencyManagement>
              <build>
                <plugins>
                  <plugin>
                    <groupId>org.codehaus.mojo</groupId>
                    <artifactId>build-helper-maven-plugin</artifactId>
                    <version>3.2.0</version>
                    <executions>
                      <execution>
                        <id>add-source</id>
                        <goals><goal>add-source</goal></goals>
                        <configuration>
                          <sources><source>target/generated-sources/protobuf/java</source></sources>
                        </configuration>
                      </execution>
                    </executions>
                  </plugin>
                  %s
                </plugins>
              </build>
            </project>
            """;

    private static final String PLUGIN = """
            <plugin>
              <groupId>org.xolstice.maven.plugins</groupId>
              <artifactId>protobuf-maven-plugin</artifactId>
              <version>0.6.1</version>
              <configuration>
                <protocArtifact>com.google.protobuf:protoc:${protobuf-java.version}:exe:${os.detected.classifier}</protocArtifact>
                <pluginId>grpc-java</pluginId>
                <pluginArtifact>io.grpc:protoc-gen-grpc-java:${grpc-java.version}:exe:${os.detected.classifier}</pluginArtifact>
                %s
              </configuration>
              <executions>
                <execution>
                  <goals>
                    <goal>compile</goal>
                    <goal>compile-custom</goal>
                  </goals>
                </execution>
              </executions>
            </plugin>
            """;

    private static final String MODULE = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <parent>
                <groupId>com.alibaba.nacos</groupId>
                <artifactId>nacos-all</artifactId>
                <version>3.3.0</version>
              </parent>
              <artifactId>nacos-consistency</artifactId>
              <dependencies>
                <dependency>
                  <groupId>com.google.protobuf</groupId>
                  <artifactId>protobuf-java</artifactId>
                </dependency>
              </dependencies>
              <build>
                <plugins>
                  %s
                </plugins>
              </build>
            </project>
            """;

    /** nacos-consistency: the module declares the plugin, the root adds the output as a source root. */
    @Test
    void a_module_owning_protos_gets_the_protobuf_table_and_no_extra_src(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("Data.proto"), "syntax = \"proto3\";\nmessage Data { string key = 1; }\n");
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(PLUGIN.formatted("")));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("version")).isEqualTo("3.25.5");
        assertThat(protobuf.string("src"))
                .as("the preset's own default is `proto`")
                .isEqualTo("src/main/proto");
        assertThat(result.jkBuild().build().extraSrc())
                .as("the output is the preset's contribution")
                .isEmpty();
        assertThat(result.report().hasErrors()).as(messages(result).toString()).isFalse();
        assertThat(messages(result))
                .anySatisfy(m -> assertThat(m)
                        .contains(
                                "build-helper-maven-plugin adds target/generated-sources/protobuf/java, the [java.protobuf]"
                                        + " output; no extra-src needed"));
        assertThat(protobuf.entries())
                .as("compile-custom's grpc-java plugin is the [java.protobuf.grpc-java] entry")
                .containsOnlyKeys("grpc-java");
        assertThat(protobuf.entries().get("grpc-java"))
                .containsEntry("plugin", "io.grpc:protoc-gen-grpc-java:1.81.0")
                .doesNotContainKey("options");
        assertThat(messages(result)).noneMatch(m -> m.contains("protoc plugin"));
        assertThat(messages(result)).noneMatch(m -> m.startsWith("protobuf-maven-plugin not imported"));

        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered)
                .contains("[java.protobuf]")
                .contains("version = \"3.25.5\"")
                .contains("src = \"src/main/proto\"")
                .contains("\n[java.protobuf.grpc-java]\nplugin = \"io.grpc:protoc-gen-grpc-java:1.81.0\"\n");
        PluginConfig reparsed =
                JkBuildParser.parse(rendered).pluginConfig("protobuf").orElseThrow();
        assertThat(reparsed.string("version")).isEqualTo("3.25.5");
        assertThat(reparsed.entries().get("grpc-java")).containsEntry("plugin", "io.grpc:protoc-gen-grpc-java:1.81.0");
    }

    /** istio's shape: the protos under a resource directory, and options the preset has no key for. */
    @Test
    void the_proto_source_root_is_src_and_uncovered_options_are_one_row(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/resources/proto"));
        Files.writeString(protoDir.resolve("mesh.proto"), "syntax = \"proto3\";\nmessage Mesh {}\n");
        String options = "<writeDescriptorSet>true</writeDescriptorSet><checkStaleness>true</checkStaleness>"
                + "<protoSourceRoot>${project.basedir}/src/main/resources/proto</protoSourceRoot>";
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(PLUGIN.formatted(options)));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("src")).isEqualTo("src/main/resources/proto");
        assertThat(messages(result))
                .anySatisfy(m -> assertThat(m).contains("<writeDescriptorSet>").contains(": not imported"));
    }

    /** {@code <pluginParameter>} is the plugin's parameter string: its comma-separated items are the entry's {@code options}. */
    @Test
    void the_plugin_parameter_is_the_entrys_options(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto/api"));
        Files.writeString(
                protoDir.resolve("service.proto"),
                "syntax = \"proto3\";\nmessage Ping {}\nservice Request {\n  rpc request (Ping) returns (Ping);\n}\n");
        String options = "<pluginParameter>@generated=omit,jakarta_omit</pluginParameter>";
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(PLUGIN.formatted(options)));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.entries().get("grpc-java"))
                .containsEntry("plugin", "io.grpc:protoc-gen-grpc-java:1.81.0")
                .containsEntry("options", List.of("@generated=omit", "jakarta_omit"));
        assertThat(result.report().hasErrors()).as(messages(result).toString()).isFalse();
        assertThat(messages(result)).noneMatch(m -> m.contains("<pluginParameter>"));
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains("[java.protobuf.grpc-java]\nplugin = \"io.grpc:protoc-gen-grpc-java:1.81.0\"\n"
                        + "options = [\"@generated=omit\", \"jakarta_omit\"]\n");
    }

    /**
     * hadoop-yarn-csi's shape: ascopes' plugin names protoc by {@code <protocVersion>} and runs
     * grpc-java as a {@code <binaryMavenPlugin>} under its {@code generate} goal — the {@code
     * [java.protobuf.grpc-java]} entry, so the service stubs are generated beside the messages.
     */
    @Test
    void an_ascopes_binary_maven_plugin_is_a_protoc_plugin_entry(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(
                protoDir.resolve("csi.proto"),
                "syntax = \"proto3\";\nmessage Ping {}\nservice Identity {\n  rpc probe (Ping) returns (Ping);\n}\n");
        String plugin = """
                <plugin>
                  <groupId>io.github.ascopes</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>4.1.3</version>
                  <configuration>
                    <protocVersion>3.25.5</protocVersion>
                    <sourceDirectories><sourceDirectory>src/main/proto</sourceDirectory></sourceDirectories>
                    <binaryMavenPlugins>
                      <binaryMavenPlugin>
                        <groupId>io.grpc</groupId>
                        <artifactId>protoc-gen-grpc-java</artifactId>
                        <version>${genrpc.version}</version>
                        <options>@generated=omit</options>
                      </binaryMavenPlugin>
                      <binaryMavenPlugin>
                        <groupId>com.salesforce.servicelibs</groupId>
                        <artifactId>reactor-grpc</artifactId>
                        <version>1.2.4</version>
                        <skip>true</skip>
                      </binaryMavenPlugin>
                    </binaryMavenPlugins>
                  </configuration>
                  <executions><execution><goals><goal>generate</goal></goals></execution></executions>
                </plugin>
                """;
        String module = MODULE.replace(
                "<artifactId>nacos-consistency</artifactId>",
                "<artifactId>hadoop-yarn-csi</artifactId><properties><genrpc.version>1.53.0</genrpc.version></properties>");
        PomImporter.Result result = TestImporters.importXml(tempDir, module.formatted(plugin));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("version")).isEqualTo("3.25.5");
        assertThat(protobuf.entries()).containsOnlyKeys("grpc-java");
        assertThat(protobuf.entries().get("grpc-java"))
                .containsEntry("plugin", "io.grpc:protoc-gen-grpc-java:1.53.0")
                .containsEntry("options", List.of("@generated=omit"));
        assertThat(result.report().hasErrors()).as(messages(result).toString()).isFalse();
        assertThat(messages(result))
                .noneMatch(m -> m.startsWith("protobuf-maven-plugin goals"))
                .noneMatch(m -> m.contains(": not imported; the import does not read"));
    }

    private static final String ASCOPES = """
            <plugin>
              <groupId>io.github.ascopes</groupId>
              <artifactId>protobuf-maven-plugin</artifactId>
              <version>3.10.2</version>
              <configuration><protocVersion>4.32.0</protocVersion></configuration>
              <executions><execution><goals><goal>generate</goal><goal>generate-test</goal></goals></execution></executions>
            </plugin>
            """;

    /** ascopes' default roots are {@code src/main/protobuf} and {@code src/test/protobuf}. */
    @Test
    void ascopes_default_roots_are_its_own(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        for (String set : List.of("main", "test")) {
            Path dir = Files.createDirectories(tempDir.resolve("project/src/" + set + "/protobuf"));
            Files.writeString(dir.resolve("a.proto"), "syntax = \"proto3\";\nmessage A {}\n");
        }
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(ASCOPES));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("version")).isEqualTo("4.32.0");
        assertThat(protobuf.string("src")).isEqualTo("src/main/protobuf");
        assertThat(protobuf.string("test-src")).isEqualTo("src/test/protobuf");
    }

    @Test
    void protos_where_the_plugin_does_not_read_are_named(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path dir = Files.createDirectories(tempDir.resolve("project/src/main/api"));
        Files.writeString(dir.resolve("a.proto"), "syntax = \"proto3\";\nmessage A {}\n");
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(ASCOPES));

        assertThat(result.jkBuild().pluginConfig("protobuf")).isEmpty();
        assertThat(messages(result))
                .anyMatch(m -> m.startsWith("protobuf-maven-plugin: no .proto file under src/main/protobuf, and"
                        + " src/main/api/a.proto is elsewhere"));
    }

    /** tutorials' shape: ascopes' {@code <sourceDirectories>} are the table's {@code src}. */
    @Test
    void ascopes_source_directories_are_the_tables_src(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/resources"));
        Files.writeString(protoDir.resolve("user.proto"), "syntax = \"proto3\";\nmessage User {}\n");
        Files.createDirectories(tempDir.resolve("project/src/main/shared"));
        String plugin = """
                <plugin>
                  <groupId>io.github.ascopes</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>4.1.3</version>
                  <configuration>
                    <protocVersion>4.33.1</protocVersion>
                    <sourceDirectories>
                      <sourceDirectory>src/main/resources</sourceDirectory>
                      <sourceDirectory>src/main/shared</sourceDirectory>
                    </sourceDirectories>
                  </configuration>
                  <executions><execution><goals><goal>generate</goal></goals></execution></executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("version")).isEqualTo("4.33.1");
        assertThat(protobuf.stringList("src")).containsExactly("src/main/resources", "src/main/shared");
        assertThat(protobuf.entries()).isEmpty();
        assertThat(result.report().hasErrors()).as(messages(result).toString()).isFalse();
    }

    /** {@code compile-custom} with a plugin artifact the import cannot resolve is a row: the entry has to be written by hand. */
    @Test
    void an_unresolvable_plugin_artifact_is_a_row(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("Data.proto"), "syntax = \"proto3\";\nmessage Data {}\n");
        String plugin = PLUGIN.replace("${grpc-java.version}", "${undefined.grpc.version}");
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin.formatted("")));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.entries()).isEmpty();
        assertThat(result.report().issues())
                .filteredOn(i -> i.message().contains("protoc plugin"))
                .singleElement()
                .satisfies(issue -> {
                    assertThat(issue.severity()).isEqualTo(ImportReport.Severity.ERROR);
                    assertThat(issue.message())
                            .contains("compile-custom: protoc plugin grpc-java has no resolvable <pluginArtifact>")
                            .contains("[java.protobuf.grpc-java]");
                });
    }

    /** The root configures the plugin for every module; one without protos gets neither table nor root. */
    @Test
    void a_module_without_protos_gets_no_table_and_no_root_nothing_fills(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(PLUGIN.formatted("")));
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(""));

        assertThat(result.jkBuild().pluginConfig("protobuf")).isEmpty();
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(result.report().hasErrors()).as(messages(result).toString()).isFalse();
        assertThat(messages(result))
                .anySatisfy(m -> assertThat(m)
                        .contains(
                                "build-helper-maven-plugin adds target/generated-sources/protobuf/java, the [java.protobuf]"
                                        + " output, but the module has no .proto files; no extra-src"));
        assertThat(messages(result)).noneMatch(m -> m.contains("protoc plugin"));
    }

    /** No {@code <protocArtifact>}: protoc's release is the protobuf-java dependency's. */
    @Test
    void the_protoc_version_falls_back_to_the_protobuf_java_dependency(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("Data.proto"), "syntax = \"proto3\";\nmessage Data {}\n");
        String plugin = """
                <plugin>
                  <groupId>org.xolstice.maven.plugins</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>0.6.1</version>
                  <executions><execution><goals><goal>compile</goal></goals></execution></executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin));

        assertThat(result.jkBuild().pluginConfig("protobuf").orElseThrow().string("version"))
                .isEqualTo("3.25.5");
        assertThat(messages(result)).noneMatch(m -> m.contains("protoc plugin"));
    }

    /**
     * hadoop-common's shape: the {@code compile} execution excludes a proto another generation
     * covers, and the {@code test-compile} execution's excludes are the test protos' ({@code
     * test-exclude}).
     */
    @Test
    void the_compile_executions_excludes_are_the_tables_exclude_list(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("ProtobufRpcEngine.proto"), "syntax = \"proto3\";\nmessage Rpc {}\n");
        Files.writeString(protoDir.resolve("ProtobufRpcEngine2.proto"), "syntax = \"proto3\";\nmessage Rpc {}\n");
        Path testDir = Files.createDirectories(tempDir.resolve("project/src/test/proto"));
        Files.writeString(testDir.resolve("test.proto"), "syntax = \"proto3\";\nmessage T {}\n");
        Files.writeString(testDir.resolve("test_legacy.proto"), "syntax = \"proto3\";\nmessage T {}\n");
        String plugin = """
                <plugin>
                  <groupId>org.xolstice.maven.plugins</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>0.6.1</version>
                  <executions>
                    <execution>
                      <id>src-compile-protoc</id>
                      <goals><goal>compile</goal></goals>
                      <configuration>
                        <excludes><exclude>ProtobufRpcEngine.proto</exclude></excludes>
                      </configuration>
                    </execution>
                    <execution>
                      <id>src-test-compile-protoc</id>
                      <goals><goal>test-compile</goal></goals>
                      <configuration>
                        <excludes><exclude>*legacy.proto</exclude></excludes>
                      </configuration>
                    </execution>
                  </executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.stringList("exclude"))
                .as("the compile execution's excludes, not the test-compile execution's")
                .containsExactly("ProtobufRpcEngine.proto");
        assertThat(protobuf.stringList("test-exclude")).containsExactly("*legacy.proto");
        assertThat(messages(result)).noneMatch(m -> m.contains("<excludes>"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("exclude = [\"ProtobufRpcEngine.proto\"]");
        assertThat(JkBuildParser.parse(rendered)
                        .pluginConfig("protobuf")
                        .orElseThrow()
                        .stringList("exclude"))
                .containsExactly("ProtobufRpcEngine.proto");
    }

    /**
     * Hadoop's shape: the root manages a {@code replacer} whose executions are skipped, and a module
     * turns the one over {@code target/generated-sources} back on, so protoc's output is rewritten to
     * the shaded protobuf package before it compiles. That execution is {@code [java.protobuf] replace};
     * the one over the module's own sources is a row, and the plugin is not the generic row.
     */
    @Test
    void a_replacer_over_the_generated_sources_is_the_tables_replace(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT_WITH_REPLACER);
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("Data.proto"), "syntax = \"proto3\";\nmessage Data { string key = 1; }\n");
        String replacer = """
                <plugin>
                  <groupId>com.google.code.maven-replacer-plugin</groupId>
                  <artifactId>replacer</artifactId>
                  <executions>
                    <execution>
                      <id>replace-generated-sources</id>
                      <configuration>
                        <skip>false</skip>
                        <excludes><exclude>**/ProtobufRpcEngineProtos.java</exclude></excludes>
                      </configuration>
                    </execution>
                    <execution>
                      <id>replace-generated-test-sources</id>
                      <configuration><skip>false</skip></configuration>
                    </execution>
                    <execution>
                      <id>replace-sources</id>
                      <configuration><skip>false</skip></configuration>
                    </execution>
                  </executions>
                </plugin>
                """;
        String testProtos = """
                <plugin>
                  <groupId>org.xolstice.maven.plugins</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>0.6.1</version>
                  <configuration>
                    <protocArtifact>com.google.protobuf:protoc:${protobuf-java.version}:exe:${os.detected.classifier}</protocArtifact>
                  </configuration>
                  <executions>
                    <execution>
                      <goals><goal>compile</goal></goals>
                    </execution>
                    <execution>
                      <id>test-protos</id>
                      <goals><goal>test-compile</goal></goals>
                      <configuration>
                        <outputDirectory>${project.build.directory}/generated-test-sources/java</outputDirectory>
                      </configuration>
                    </execution>
                  </executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(testProtos + replacer));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.stringMap("replace"))
                .containsExactly(Map.entry("([^\\.])com.google.protobuf", "$1org.apache.hadoop.thirdparty.protobuf"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(JkBuildParser.parse(rendered)
                        .pluginConfig("protobuf")
                        .orElseThrow()
                        .stringMap("replace"))
                .as("the rule round-trips through jk.toml, its quoted key with the dots inside it")
                .isEqualTo(protobuf.stringMap("replace"));
        assertThat(messages(result))
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("replacer execution replace-sources edits src/main/java outside the protobuf output;"
                                + " not imported"));
        assertThat(messages(result))
                .anySatisfy(m ->
                        assertThat(m).startsWith("replacer execution replace-generated-sources <excludes> ignored"));
        assertThat(messages(result)).noneMatch(m -> m.startsWith("replacer not imported"));
        assertThat(messages(result))
                .as("the test protos' output is not the table's, so the execution over it is a row, not a rule")
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("replacer execution replace-generated-test-sources edits"
                                + " target/generated-test-sources outside the protobuf output; not imported"));
    }

    private static final String ROOT_WITH_REPLACER = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <groupId>com.alibaba.nacos</groupId>
              <artifactId>nacos-all</artifactId>
              <version>3.3.0</version>
              <packaging>pom</packaging>
              <properties>
                <protobuf-java.version>3.25.5</protobuf-java.version>
                <shaded-protobuf-prefix>org.apache.hadoop.thirdparty.protobuf</shaded-protobuf-prefix>
              </properties>
              <dependencyManagement>
                <dependencies>
                  <dependency>
                    <groupId>com.google.protobuf</groupId>
                    <artifactId>protobuf-java</artifactId>
                    <version>${protobuf-java.version}</version>
                  </dependency>
                </dependencies>
              </dependencyManagement>
              <build>
                <pluginManagement>
                  <plugins>
                    <plugin>
                      <groupId>com.google.code.maven-replacer-plugin</groupId>
                      <artifactId>replacer</artifactId>
                      <version>1.5.3</version>
                      <executions>
                        <execution>
                          <id>replace-generated-sources</id>
                          <phase>generate-sources</phase>
                          <goals><goal>replace</goal></goals>
                          <configuration>
                            <skip>true</skip>
                            <basedir>${project.build.directory}/generated-sources</basedir>
                            <includes><include>**/*.java</include></includes>
                            <replacements>
                              <replacement>
                                <token>([^\\.])com.google.protobuf</token>
                                <value>$1${shaded-protobuf-prefix}</value>
                              </replacement>
                            </replacements>
                          </configuration>
                        </execution>
                        <execution>
                          <id>replace-generated-test-sources</id>
                          <phase>generate-test-resources</phase>
                          <goals><goal>replace</goal></goals>
                          <configuration>
                            <skip>true</skip>
                            <basedir>${project.build.directory}/generated-test-sources</basedir>
                            <replacements>
                              <replacement>
                                <token>([^\\.])com.google.protobuf</token>
                                <value>$1${shaded-protobuf-prefix}</value>
                              </replacement>
                            </replacements>
                          </configuration>
                        </execution>
                        <execution>
                          <id>replace-sources</id>
                          <phase>generate-sources</phase>
                          <goals><goal>replace</goal></goals>
                          <configuration>
                            <skip>true</skip>
                            <basedir>${basedir}/src/main/java</basedir>
                            <replacements>
                              <replacement>
                                <token>([^\\.])com.google.protobuf</token>
                                <value>$1${shaded-protobuf-prefix}</value>
                              </replacement>
                            </replacements>
                          </configuration>
                        </execution>
                      </executions>
                    </plugin>
                  </plugins>
                </pluginManagement>
              </build>
            </project>
            """;

    /**
     * gson's proto module: a {@code test-compile} execution over {@code src/test/proto} and no main
     * protos is the table with {@code src = []} and {@code test-src} (its test compile
     * failed on the generated package), and the goal is no "not imported" row.
     */
    @Test
    void test_protos_alone_are_the_tables_test_src(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/test/proto"));
        Files.writeString(protoDir.resolve("Bag.proto"), "syntax = \"proto3\";\nmessage Bag {}\n");
        String plugin = """
                <plugin>
                  <groupId>org.xolstice.maven.plugins</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>0.6.1</version>
                  <configuration>
                    <protocArtifact>com.google.protobuf:protoc:4.31.1:exe:${os.detected.classifier}</protocArtifact>
                  </configuration>
                  <executions><execution><goals><goal>test-compile</goal></goals></execution></executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin));

        PluginConfig protobuf = result.jkBuild().pluginConfig("protobuf").orElseThrow();
        assertThat(protobuf.string("version")).isEqualTo("4.31.1");
        assertThat(protobuf.values().get("src")).isEqualTo(List.of());
        assertThat(protobuf.string("test-src")).isEqualTo("src/test/proto");
        assertThat(messages(result)).noneMatch(m -> m.contains("test-compile"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        PluginConfig parsed =
                JkBuildParser.parse(rendered).pluginConfig("protobuf").orElseThrow();
        assertThat(parsed.values().get("src")).as(rendered).isEqualTo(List.of());
        assertThat(parsed.stringList("test-src")).as(rendered).containsExactly("src/test/proto");
    }

    /** Every proto excluded leaves the module with none to compile: no table, and the output root row says so. */
    @Test
    void a_module_whose_every_proto_is_excluded_gets_no_table(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), ROOT.formatted(""));
        Path protoDir = Files.createDirectories(tempDir.resolve("project/src/main/proto"));
        Files.writeString(protoDir.resolve("Legacy.proto"), "syntax = \"proto3\";\nmessage Rpc {}\n");
        String plugin = """
                <plugin>
                  <groupId>org.xolstice.maven.plugins</groupId>
                  <artifactId>protobuf-maven-plugin</artifactId>
                  <version>0.6.1</version>
                  <configuration><excludes><exclude>**/*.proto</exclude></excludes></configuration>
                  <executions><execution><goals><goal>compile</goal></goals></execution></executions>
                </plugin>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir, MODULE.formatted(plugin));

        assertThat(result.jkBuild().pluginConfig("protobuf")).isEmpty();
        assertThat(messages(result)).anySatisfy(m -> assertThat(m).contains("the module has no .proto files"));
    }

    /** brave's shape: the gRPC stubs are the tests' alone, by {@code test-compile-custom}. */
    @Test
    void test_compile_custom_s_protoc_plugin_is_written(@TempDir Path tempDir) throws Exception {
        String plugin = PLUGIN.formatted("")
                .replace("<goal>compile</goal>", "<goal>test-compile</goal>")
                .replace("<goal>compile-custom</goal>", "<goal>test-compile-custom</goal>");
        String pom = MODULE.formatted(plugin)
                .replaceAll(
                        "(?s)<parent>.*?</parent>",
                        "<groupId>g</groupId><version>1</version><properties>"
                                + "<grpc-java.version>1.81.0</grpc-java.version>"
                                + "<protobuf-java.version>3.25.5</protobuf-java.version></properties>")
                .replace(
                        "<artifactId>protobuf-java</artifactId>",
                        "<artifactId>protobuf-java</artifactId><version>3.25.5</version>");
        for (boolean main : List.of(false, true)) {
            Path project = tempDir.resolve("p" + main);
            Files.createDirectories(project.resolve("src/test/proto"));
            Files.writeString(project.resolve("src/test/proto/t.proto"), "syntax = \"proto3\";");
            if (main) {
                Files.createDirectories(project.resolve("src/main/proto"));
                Files.writeString(project.resolve("src/main/proto/m.proto"), "syntax = \"proto3\";");
            }
            Path file = Files.writeString(project.resolve("pom.xml"), pom);
            PomImporter.Result result =
                    TestImporters.offline(tempDir.resolve("i" + main)).importFrom(file);

            PluginConfig table = result.jkBuild().pluginConfig("protobuf").orElseThrow();
            assertThat(table.values().get(PluginConfig.ENTRIES))
                    .isEqualTo(Map.of("grpc-java", Map.of("plugin", "io.grpc:protoc-gen-grpc-java:1.81.0")));
            assertThat(messages(result).stream().filter(m -> m.contains("test-compile-custom")))
                    .hasSize(main ? 1 : 0)
                    .allMatch(m -> m.contains("runs it on the test ones alone"));
        }
    }
}
