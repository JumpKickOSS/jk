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
 * Where the schema compilers land: {@code avro-maven-plugin} as the {@code [java.avro]} preset, the two
 * JAXB plugins as {@code [java.jaxb]} and {@code jooq-codegen-maven} as {@code [java.jooq]}, each with its
 * configuration in the table's keys, its output dropped from build-helper's roots, and a row for
 * what the preset has no key for.
 */
class PomSchemaGeneratorImportTest {

    /** spring-ws-samples: {@code <sources>} is the text of one schema, with no element in it. */
    @Test
    void the_one_schema_of_a_jaxb_plugin_is_the_src(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project><modelVersion>4.0.0</modelVersion><groupId>g</groupId><artifactId>a</artifactId><version>1</version>
                <build><plugins><plugin><groupId>org.codehaus.mojo</groupId><artifactId>jaxb2-maven-plugin</artifactId>
                  <version>3.2.0</version><executions><execution><goals><goal>xjc</goal></goals></execution></executions>
                  <configuration><sources>${project.basedir}/src/main/resources/hr.xsd</sources>
                  <packageName>g.hr</packageName></configuration></plugin></plugins></build></project>
                """);
        assertThat(result.jkBuild().pluginConfig("jaxb").orElseThrow().values())
                .containsOnly(Map.entry("src", "src/main/resources/hr.xsd"), Map.entry("package", "g.hr"));
    }

    /**
     * Confluent's schema-registry plugin downloading two subjects into the Avro plugin's source
     * directory: [java.schema-registry] carries them, [java.avro] keeps its own root, and the key and secret
     * the POM reads from the environment become a credential table naming the variables.
     */
    @Test
    void schema_registry_download_becomes_the_schema_registry_table(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.writeString(project.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>orders</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.apache.avro</groupId>
                        <artifactId>avro-maven-plugin</artifactId>
                        <version>1.12.2</version>
                        <configuration><sourceDirectory>${project.basedir}/src/main/avro/registry</sourceDirectory></configuration>
                      </plugin>
                      <plugin>
                        <groupId>io.confluent</groupId>
                        <artifactId>kafka-schema-registry-maven-plugin</artifactId>
                        <version>8.0.0</version>
                        <executions>
                          <execution><goals><goal>download</goal></goals></execution>
                          <execution><id>check</id><goals><goal>test-compatibility</goal></goals></execution>
                        </executions>
                        <configuration>
                          <schemaRegistryUrls><param>https://registry.example.com</param></schemaRegistryUrls>
                          <userInfoConfig>${env.SR_KEY}:${env.SR_SECRET}</userInfoConfig>
                          <outputDirectory>${project.basedir}/src/main/avro/registry</outputDirectory>
                          <subjectPatterns>
                            <param>orders-value</param>
                            <param>money</param>
                            <param>payments-.*</param>
                          </subjectPatterns>
                          <versions><param>3</param></versions>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PomImporter.WorkspaceImportResult result =
                TestImporters.offline(tempDir).importWorkspace(project.resolve("pom.xml"));

        assertThat(result.root().pluginConfig("schema-registry").orElseThrow().values())
                .containsOnly(
                        Map.entry("url", "https://registry.example.com"),
                        Map.entry("subjects", Map.of("orders-value", "3", "money", "latest")),
                        Map.entry("repository", "schema-registry"));
        assertThat(result.root().pluginConfig("avro").orElseThrow().values()).doesNotContainKey("src");
        assertThat(result.machineCredentials())
                .singleElement()
                .satisfies(c -> assertThat(c.credential())
                        .containsEntry("username", "${env:SR_KEY}")
                        .containsEntry("password", "${env:SR_SECRET}"));
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains(
                        "kafka-schema-registry-maven-plugin: pattern payments-.* not imported; list its subjects",
                        "kafka-schema-registry-maven-plugin test-compatibility: not run; JumpKick only downloads")
                .noneMatch(m -> m.contains("kafka-schema-registry-maven-plugin not imported"));
    }

    /** jsonschema2pojo's Maven plugin: its source directory, package and the options that differ. */
    @Test
    void jsonschema2pojo_plugin_becomes_the_json_schema_preset(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>events</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.jsonschema2pojo</groupId>
                        <artifactId>jsonschema2pojo-maven-plugin</artifactId>
                        <version>1.3.3</version>
                        <executions><execution><goals><goal>generate</goal></goals></execution></executions>
                        <configuration>
                          <sourceDirectory>${basedir}/src/main/resources/schema</sourceDirectory>
                          <targetPackage>com.acme.events</targetPackage>
                          <annotationStyle>jackson2</annotationStyle>
                          <generateBuilders>true</generateBuilders>
                          <includeAdditionalProperties>false</includeAdditionalProperties>
                          <dateTimeType>java.time.OffsetDateTime</dateTimeType>
                        </configuration>
                      </plugin>
                      <plugin>
                        <groupId>org.codehaus.mojo</groupId>
                        <artifactId>build-helper-maven-plugin</artifactId>
                        <version>3.6.0</version>
                        <executions>
                          <execution>
                            <goals><goal>add-source</goal></goals>
                            <configuration>
                              <sources><source>${project.build.directory}/generated-sources/jsonschema2pojo</source></sources>
                            </configuration>
                          </execution>
                        </executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        assertThat(result.jkBuild().pluginConfig("json-schema").orElseThrow().values())
                .containsOnly(
                        Map.entry("src", "src/main/resources/schema"),
                        Map.entry("package", "com.acme.events"),
                        Map.entry("builders", true),
                        Map.entry("additional-properties", false),
                        Map.entry("date-time-type", "java.time.OffsetDateTime"),
                        Map.entry("version", "1.3.3"));
        assertThat(messages(result))
                .contains(
                        "jsonschema2pojo-maven-plugin became [java.json-schema]; generates from src/main/resources/schema")
                .contains(
                        "build-helper-maven-plugin adds target/generated-sources/jsonschema2pojo, the [java.json-schema]"
                                + " output; no extra-src needed")
                .noneMatch(m -> m.contains("jsonschema2pojo-maven-plugin not imported"));
    }

    /** The Baeldung Kafka module's shape: the plugin bound to `schema` with the Maven defaults. */
    @Test
    void avro_plugin_becomes_the_avro_preset(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.baeldung</groupId>
                  <artifactId>spring-kafka-avro</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.apache.avro</groupId>
                        <artifactId>avro-maven-plugin</artifactId>
                        <version>1.12.2</version>
                        <executions>
                          <execution>
                            <phase>generate-sources</phase>
                            <goals><goal>schema</goal></goals>
                            <configuration>
                              <sourceDirectory>${project.basedir}/src/main/resources/avro</sourceDirectory>
                              <outputDirectory>${project.basedir}/target/generated-sources/avro</outputDirectory>
                              <stringType>String</stringType>
                              <fieldVisibility>public</fieldVisibility>
                              <createSetters>false</createSetters>
                              <enableDecimalLogicalType>true</enableDecimalLogicalType>
                              <imports><import>${project.basedir}/src/main/resources/avro/Role.avsc</import></imports>
                            </configuration>
                          </execution>
                        </executions>
                      </plugin>
                      <plugin>
                        <groupId>org.codehaus.mojo</groupId>
                        <artifactId>build-helper-maven-plugin</artifactId>
                        <version>3.6.0</version>
                        <executions>
                          <execution>
                            <goals><goal>add-source</goal></goals>
                            <configuration>
                              <sources><source>${project.basedir}/target/generated-sources/avro</source></sources>
                            </configuration>
                          </execution>
                        </executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig avro = result.jkBuild().pluginConfig("avro").orElseThrow();
        assertThat(avro.values())
                .containsEntry("src", "src/main/resources/avro")
                .containsEntry("field-visibility", "PUBLIC")
                .containsEntry("setters", false)
                .containsEntry("decimal-logical-type", true)
                .doesNotContainKey("string-type")
                .containsEntry("version", "1.12.2");
        assertThat(result.jkBuild().build().extraSrc())
                .as("the preset's output is its own contribution")
                .isEmpty();
        assertThat(result.report().issues()).noneMatch(i -> i.severity() == ImportReport.Severity.ERROR);
        assertThat(messages(result))
                .anyMatch(m -> m.contains("became [java.avro]") && m.contains("org.apache.avro:avro"))
                .noneMatch(m -> m.startsWith("avro-maven-plugin not imported"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered)
                .contains("[java.avro]")
                .contains("setters = false")
                .as("the release `[java.avro] version` defaults to renders as nothing")
                .doesNotContain("version = \"1.12.2\"");
        assertThat(JkBuildParser.parse(rendered).pluginConfig("avro")).isPresent();
    }

    /** The Maven plugin's own default string type is CharSequence, which the preset does not share. */
    @Test
    void an_unset_string_type_is_written_as_mavens_default(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>events</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.apache.avro</groupId>
                        <artifactId>avro-maven-plugin</artifactId>
                        <version>1.11.4</version>
                        <configuration>
                          <testSourceDirectory>src/test/avro</testSourceDirectory>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig avro = result.jkBuild().pluginConfig("avro").orElseThrow();
        assertThat(avro.values())
                .containsEntry("string-type", "CharSequence")
                .containsEntry("version", "1.11.4")
                .doesNotContainKey("src");
        assertThat(messages(result))
                .anyMatch(m -> m.contains("<testSourceDirectory>") && m.contains("have no [java.avro] key"));
    }

    /** The Baeldung jaxb module's shape: MojoHaus xjc over one schema directory with a package and bindings. */
    @Test
    void mojohaus_jaxb2_plugin_becomes_the_jaxb_preset(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.baeldung</groupId>
                  <artifactId>jaxb</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.codehaus.mojo</groupId>
                        <artifactId>jaxb2-maven-plugin</artifactId>
                        <version>3.2.0</version>
                        <executions>
                          <execution>
                            <id>xjc</id>
                            <goals><goal>xjc</goal></goals>
                          </execution>
                          <execution>
                            <id>schemagen</id>
                            <goals><goal>schemagen</goal></goals>
                          </execution>
                        </executions>
                        <configuration>
                          <sources><source>src/main/resources/global.xsd</source></sources>
                          <xjbSources><xjbSource>src/main/resources/global.xjb</xjbSource></xjbSources>
                          <outputDirectory>${basedir}/src/main/java</outputDirectory>
                          <packageName>com.baeldung.jaxb.gen</packageName>
                          <clearOutputDir>false</clearOutputDir>
                          <noPackageLevelAnnotations>true</noPackageLevelAnnotations>
                          <arguments><argument>-mark-generated</argument></arguments>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig jaxb = result.jkBuild().pluginConfig("jaxb").orElseThrow();
        assertThat(jaxb.values())
                .containsEntry("src", "src/main/resources/global.xsd")
                .containsEntry("package", "com.baeldung.jaxb.gen")
                .containsEntry("bindings", List.of("src/main/resources/global.xjb"))
                .containsEntry("arguments", List.of("-npa", "-mark-generated"));
        assertThat(messages(result))
                .anyMatch(m -> m.contains("became [java.jaxb]"))
                .anyMatch(m -> m.contains("goal schemagen not imported"))
                .noneMatch(m -> m.startsWith("jaxb2-maven-plugin not imported"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("[java.jaxb]").contains("package = \"com.baeldung.jaxb.gen\"");
        assertThat(JkBuildParser.parse(rendered).pluginConfig("jaxb")).isPresent();
    }

    /** The jvnet plugin's keys have other names and other defaults; they land in the same table. */
    @Test
    void jvnet_maven_jaxb2_plugin_becomes_the_jaxb_preset(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>soap</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.jvnet.jaxb2.maven2</groupId>
                        <artifactId>maven-jaxb2-plugin</artifactId>
                        <version>0.15.3</version>
                        <executions>
                          <execution><goals><goal>generate</goal></goals></execution>
                        </executions>
                        <configuration>
                          <schemaDirectory>${project.basedir}/src/main/resources/wsdl</schemaDirectory>
                          <generatePackage>com.acme.soap</generatePackage>
                          <generateDirectory>${project.build.directory}/generated-sources/xjc</generateDirectory>
                          <extension>true</extension>
                          <args><arg>-Xfluent-api</arg></args>
                          <plugins><plugin><groupId>net.java.dev.jaxb2-commons</groupId><artifactId>jaxb-fluent-api</artifactId></plugin></plugins>
                        </configuration>
                      </plugin>
                      <plugin>
                        <groupId>org.codehaus.mojo</groupId>
                        <artifactId>build-helper-maven-plugin</artifactId>
                        <version>3.6.0</version>
                        <executions>
                          <execution>
                            <goals><goal>add-source</goal></goals>
                            <configuration>
                              <sources><source>${project.build.directory}/generated-sources/xjc</source></sources>
                            </configuration>
                          </execution>
                        </executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig jaxb = result.jkBuild().pluginConfig("jaxb").orElseThrow();
        assertThat(jaxb.values())
                .containsEntry("src", "src/main/resources/wsdl")
                .containsEntry("package", "com.acme.soap")
                .containsEntry("extension", true)
                .containsEntry("arguments", List.of("-Xfluent-api"))
                .doesNotContainKey("bindings");
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(messages(result))
                .anyMatch(m -> m.contains("<plugins>") && m.contains("have no [java.jaxb] key"))
                .noneMatch(m -> m.startsWith("maven-jaxb2-plugin not imported"));
    }

    /** The Baeldung spring-jooq shape: a live database from POM properties, generating into the tree. */
    @Test
    void jooq_codegen_over_a_live_database_becomes_the_jooq_preset_with_jdbc_keys(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.baeldung</groupId>
                  <artifactId>spring-jooq</artifactId>
                  <version>1.0</version>
                  <properties>
                    <db.url>jdbc:h2:~/jooq</db.url>
                    <db.username>sa</db.username>
                  </properties>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.jooq</groupId>
                        <artifactId>jooq-codegen-maven</artifactId>
                        <version>3.19.24</version>
                        <executions>
                          <execution>
                            <phase>generate-sources</phase>
                            <goals><goal>generate</goal></goals>
                            <configuration>
                              <jdbc>
                                <url>${db.url}</url>
                                <user>${db.username}</user>
                                <password>${db.password}</password>
                              </jdbc>
                              <generator>
                                <target>
                                  <packageName>com.baeldung.jooq.introduction.db</packageName>
                                  <directory>src/main/java</directory>
                                </target>
                                <database>
                                  <inputSchema>PUBLIC</inputSchema>
                                  <excludes>flyway_schema_history</excludes>
                                </database>
                                <generate>
                                  <pojos>true</pojos>
                                  <fluentSetters>true</fluentSetters>
                                </generate>
                              </generator>
                            </configuration>
                          </execution>
                        </executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig jooq = result.jkBuild().pluginConfig("jooq").orElseThrow();
        assertThat(jooq.values())
                .containsEntry("package", "com.baeldung.jooq.introduction.db")
                .containsEntry("excludes", "flyway_schema_history")
                .containsEntry("pojos", true)
                .containsEntry("fluent-setters", true)
                .containsEntry("jdbc-url", "jdbc:h2:~/jooq")
                .containsEntry("jdbc-user", "sa")
                .containsEntry("version", "3.19.24")
                .doesNotContainKey("jdbc-password")
                .doesNotContainKey("schema");
        assertThat(messages(result))
                .anyMatch(m -> m.contains("reads a live database") && m.contains("list the schema migrations in sql"))
                .anyMatch(m -> m.contains("source root src/main/java") && m.contains("delete the checked-in copies"))
                .anyMatch(m -> m.contains("<jdbc><password> not imported"))
                .noneMatch(m -> m.startsWith("jooq-codegen-maven not imported"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("[java.jooq]").contains("jdbc-url = \"jdbc:h2:~/jooq\"");
        assertThat(JkBuildParser.parse(rendered).pluginConfig("jooq")).isPresent();
    }

    /** The password is a secret: an {@code ${env.NAME}} one is written as env:NAME, a written-out one is a row. */
    @Test
    void jooq_jdbc_password_is_written_only_as_an_env_reference(@TempDir Path tempDir) throws Exception {
        PluginConfig fromEnv = jooqWithPassword(tempDir.resolve("env"), "${env.SHOP_DB_PASSWORD}")
                .jkBuild()
                .pluginConfig("jooq")
                .orElseThrow();
        assertThat(fromEnv.values()).containsEntry("jdbc-password", "env:SHOP_DB_PASSWORD");

        PomImporter.Result literal = jooqWithPassword(tempDir.resolve("literal"), "s3cret");
        assertThat(literal.jkBuild().pluginConfig("jooq").orElseThrow().values())
                .containsEntry("jdbc-url", "jdbc:postgresql://localhost/shop")
                .doesNotContainKey("jdbc-password");
        assertThat(messages(literal))
                .anyMatch(m -> m.contains("<jdbc><password> not imported")
                        && m.contains(".env")
                        && m.contains("jdbc-password = \"env:DB_PASSWORD\""))
                .noneMatch(m -> m.contains("s3cret"));
        assertThat(JkBuildRenderer.render(literal.jkBuild())).doesNotContain("s3cret");
    }

    private static PomImporter.Result jooqWithPassword(Path dir, String password) throws Exception {
        Files.createDirectories(dir);
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>shop</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.jooq</groupId>
                        <artifactId>jooq-codegen-maven</artifactId>
                        <version>3.21.8</version>
                        <configuration>
                          <jdbc>
                            <url>jdbc:postgresql://localhost/shop</url>
                            <user>shop</user>
                            <password>%s</password>
                          </jdbc>
                          <generator><target><packageName>com.acme.db</packageName></target></generator>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """.formatted(password));
    }

    /** A DDLDatabase configuration: its scripts are the preset's own input. */
    @Test
    void jooq_codegen_over_ddl_scripts_names_them_as_sql(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>shop</artifactId>
                  <version>1.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <groupId>org.jooq</groupId>
                        <artifactId>jooq-codegen-maven</artifactId>
                        <version>3.21.8</version>
                        <configuration>
                          <generator>
                            <database>
                              <name>org.jooq.meta.extensions.ddl.DDLDatabase</name>
                              <properties>
                                <property><key>scripts</key><value>${basedir}/src/main/resources/db/*.sql</value></property>
                                <property><key>sort</key><value>semantic</value></property>
                                <property><key>defaultNameCase</key><value>lower</value></property>
                                <property><key>parseIgnoreComments</key><value>true</value></property>
                              </properties>
                              <inputSchema>shop</inputSchema>
                            </database>
                            <generate><records>false</records><daos>true</daos></generate>
                            <target>
                              <packageName>com.acme.jooq</packageName>
                              <directory>target/generated-sources/jooq</directory>
                            </target>
                          </generator>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        PluginConfig jooq = result.jkBuild().pluginConfig("jooq").orElseThrow();
        assertThat(jooq.values())
                .containsEntry("sql", "src/main/resources/db/*.sql")
                .containsEntry("name-case", "lower")
                .containsEntry("properties", Map.of("parseIgnoreComments", "true"))
                .containsEntry("schema", "shop")
                .containsEntry("records", false)
                .containsEntry("daos", true)
                .containsEntry("package", "com.acme.jooq")
                .containsEntry("version", "3.21.8")
                .doesNotContainKey("jdbc-url");
        assertThat(result.jkBuild().build().extraSrc()).isEmpty();
        assertThat(messages(result)).anyMatch(m -> m.contains("became [java.jooq]") && m.contains("the sql DDL"));
    }
}
