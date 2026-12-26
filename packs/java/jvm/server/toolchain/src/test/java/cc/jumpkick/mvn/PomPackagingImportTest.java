// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.ImageTable;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * Where the packaging plugins land: Shade and {@code jar-with-dependencies} in {@code [java.application]
 * assembly}, Boot in {@code [java.spring-boot]}, Quarkus in {@code [java.quarkus]}, native-image in {@code
 * [java.native]}, Jib and the Docker plugins in {@code [image]}, and a war in a Tier-3 row.
 */
class PomPackagingImportTest {

    /**
     * guava-gwt: the jar plugin's {@code <excludes>} are {@code [java.jar] exclude}, so the jar leaves out
     * what Maven's leaves out (its ForceGuavaCompilation sources, copied in as resources).
     */
    @Test
    void the_jar_plugins_excludes_are_jar_exclude(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>gwt</artifactId>
                  <version>1.0.0</version>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-jar-plugin</artifactId>
                        <configuration>
                          <excludes>
                            <exclude>**/ForceGuavaCompilation*</exclude>
                            <exclude>/com/acme/internal/</exclude>
                          </excludes>
                        </configuration>
                        <executions>
                          <execution>
                            <id>tests</id>
                            <goals><goal>test-jar</goal></goals>
                            <configuration><excludes><exclude>**/*IT.class</exclude></excludes></configuration>
                          </execution>
                        </executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        JkBuild build = result.jkBuild();
        assertThat(build.build().jarExclude())
                .as("the main jar's excludes; the test-jar execution's are another jar's")
                .containsExactly("**/ForceGuavaCompilation*", "com/acme/internal/");
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("\n[java.jar]\nexclude = [\"**/ForceGuavaCompilation*\", \"com/acme/internal/\"]\n");
        assertThat(JkBuildParser.parse(rendered).build().jarExclude())
                .isEqualTo(build.build().jarExclude());
    }

    @Test
    void shade_is_the_fat_jar_and_its_rewrites_are_rows(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "shade-pom.xml");
        JkBuild build = result.jkBuild();
        List<String> messages = TestImporters.messages(result);

        assertThat(build.applicationOpt()).isPresent();
        assertThat(build.applicationOpt().get().main()).isEqualTo("com.ex.cli.Main");
        assertThat(build.applicationOpt().get().assembly()).isTrue();
        assertThat(build.applicationOpt().get().relocate())
                .as("a whole-package relocation is the assembly's relocate rule, in declaration order")
                .containsExactly(
                        Map.entry("com.google.common", "com.ex.shaded.guava"),
                        Map.entry("com.fasterxml.jackson", "com.ex.shaded.jackson"));
        assertThat(build.manifest()).containsEntry("Multi-Release", "true");
        assertThat(messages)
                .as("a relocation whose exclude nothing else relocates is the one row, naming the exclude")
                .anyMatch(m -> m.startsWith("maven-shade-plugin <relocations> org.apache.commons.io →"
                        + " com.ex.shaded.commons.io (excludes org.apache.commons.io.input.*): partly written"
                        + " (relocate moves whole packages)"));
        assertThat(messages).anyMatch(m -> m.startsWith("maven-shade-plugin <filters> on *:*: skipped"));
        assertThat(messages)
                .as("the manifest and services transformers are jk's default merge; only the appending one is a row")
                .anyMatch(m -> m.startsWith("maven-shade-plugin transformers AppendingTransformer: skipped"));
        assertThat(messages).noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("[java.application]\nmain       = \"com.ex.cli.Main\"\nassembly = true\n"
                        + "relocate = { \"com.google.common\" = \"com.ex.shaded.guava\","
                        + " \"com.fasterxml.jackson\" = \"com.ex.shaded.jackson\" }\n");
        assertThat(JkBuildParser.parse(rendered).applicationOpt().get().assembly())
                .isTrue();
        assertThat(JkBuildParser.parse(rendered).applicationOpt().get().relocate())
                .containsEntry("com.google.common", "com.ex.shaded.guava");
    }

    /**
     * nacos's client: an exclude carved out for a second relocation that lands the package where
     * the first would have, an include naming that package's direct classes, and a path-spelled
     * pattern all agree with the whole-package rules, so no relocation is a row.
     */
    @Test
    void relocations_narrowed_by_includes_and_excludes_import_as_rules_where_the_rules_agree(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.alibaba.nacos</groupId>
                  <artifactId>nacos-client</artifactId>
                  <properties><start-class>com.alibaba.nacos.Main</start-class></properties>
                  <version>3.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-shade-plugin</artifactId>
                    <version>3.6.0</version>
                    <configuration>
                      <relocations>
                        <relocation>
                          <pattern>io.grpc</pattern>
                          <shadedPattern>com.alibaba.nacos.shaded.io.grpc</shadedPattern>
                          <excludes><exclude>io.grpc.netty.shaded.io.grpc.netty.*</exclude></excludes>
                        </relocation>
                        <relocation>
                          <pattern>io.grpc.netty.shaded.io.grpc.netty</pattern>
                          <shadedPattern>com.alibaba.nacos.shaded.io.grpc.netty.shaded.io.grpc.netty</shadedPattern>
                          <includes><include>io.grpc.netty.shaded.io.grpc.netty.*</include></includes>
                        </relocation>
                        <relocation>
                          <pattern>com/google</pattern>
                          <shadedPattern>com/alibaba/nacos/shaded/com/google</shadedPattern>
                        </relocation>
                      </relocations>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);

        JkBuild build = result.jkBuild();
        assertThat(build.relocate())
                .containsExactly(
                        Map.entry("io.grpc", "com.alibaba.nacos.shaded.io.grpc"),
                        Map.entry("com.google", "com.alibaba.nacos.shaded.com.google"));
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("<relocations>"));
    }

    /** What the fat jar carries and what it is named are a row each, never dropped without a word. */
    @Test
    void a_shade_artifact_set_and_classifier_are_rows(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>tool</artifactId>
                  <version>1.0.0</version>
                  <properties><start-class>com.ex.Main</start-class></properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-shade-plugin</artifactId>
                    <version>3.6.0</version>
                    <configuration>
                      <artifactSet>
                        <includes><include>com.google.guava:*</include></includes>
                        <excludes><exclude>org.slf4j:*</exclude></excludes>
                      </artifactSet>
                      <shadedArtifactAttached>true</shadedArtifactAttached>
                      <shadedClassifierName>all</shadedClassifierName>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith(
                        "maven-shade-plugin <artifactSet> include com.google.guava:*, exclude org.slf4j:*: skipped"))
                .anyMatch(m -> m.startsWith("maven-shade-plugin <shadedArtifactAttached>, <shadedClassifierName>:"));
    }

    @Test
    void jar_with_dependencies_is_the_fat_jar_and_other_descriptors_are_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "assembly-pom.xml");
        JkBuild.Application application = result.jkBuild().applicationOpt().orElseThrow();
        assertThat(application.main()).isEqualTo("com.ex.tool.Main");
        assertThat(application.assembly()).isTrue();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-assembly-plugin descriptors src: skipped"))
                .noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));
    }

    @Test
    void shade_relocation_on_a_library_is_reported(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-shade-plugin</artifactId>
                    <version>3.6.0</version>
                    <configuration><relocations><relocation>
                      <pattern>com.google</pattern>
                      <shadedPattern>com.ex.shaded.google</shadedPattern>
                    </relocation></relocations></configuration>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().applicationOpt()).isEmpty();
        assertThat(result.jkBuild().assembly()).isFalse();
        assertThat(TestImporters.messages(result))
                .contains("maven-shade-plugin <relocation> com.google: use [java.application] to relocate");
        assertThat(JkBuildRenderer.render(result.jkBuild())).doesNotContain("relocate", "assembly");
    }

    @Test
    void spring_boot_plugin_is_the_table_at_the_managed_boot_version(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "spring-boot-pom.xml");
        JkBuild build = result.jkBuild();
        List<String> messages = TestImporters.messages(result);

        assertThat(build.pluginConfig("spring-boot")).isPresent();
        assertThat(build.pluginConfig("spring-boot").get().string("version")).isEqualTo("3.5.5");
        assertThat(build.applicationOpt().orElseThrow().main()).isEqualTo("com.ex.api.Application");
        assertThat(build.applicationOpt().orElseThrow().assembly())
                .as("the Boot jar is plugin-owned, not the assembly fat jar")
                .isFalse();
        assertThat(messages)
                .anyMatch(m -> m.startsWith("spring-boot-maven-plugin <excludes> org.projectlombok:lombok: skipped"))
                .noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("[java.spring-boot]\nversion = \"3.5.5\"\n")
                .doesNotContain("platform =");
        assertThat(JkBuildParser.parse(rendered)
                        .pluginConfig("spring-boot")
                        .orElseThrow()
                        .string("version"))
                .isEqualTo("3.5.5");
    }

    @Test
    void quarkus_plugin_is_the_table_at_the_platform_version(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "quarkus-pom.xml");
        JkBuild build = result.jkBuild();

        assertThat(build.pluginConfig("quarkus")).isPresent();
        assertThat(build.pluginConfig("quarkus").get().string("version")).isEqualTo("4.0.2.1");
        assertThat(TestImporters.messages(result))
                .noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("[java.quarkus]\nversion = \"4.0.2.1\"\n");
        assertThat(JkBuildParser.parse(rendered)
                        .pluginConfig("quarkus")
                        .orElseThrow()
                        .string("version"))
                .isEqualTo("4.0.2.1");
    }

    @Test
    void a_quarkus_plugin_without_a_version_anywhere_is_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>io.quarkus.platform</groupId>
                    <artifactId>quarkus-maven-plugin</artifactId>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().pluginConfig("quarkus")).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.equals(
                        "quarkus-maven-plugin: no platform version found; add [java.quarkus] version by hand"));
    }

    /** The table refuses a Quarkus older than 4, so none is written: the version and the line are named. */
    @ParameterizedTest
    @ValueSource(strings = {"1.0.0.Final", "3.40.2.1"})
    void an_older_quarkus_project_writes_no_table_and_says_why(String version, @TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <properties><quarkus.version>%s</quarkus.version></properties>
                  <build><plugins><plugin>
                    <groupId>io.quarkus</groupId>
                    <artifactId>quarkus-maven-plugin</artifactId>
                    <version>${quarkus.version}</version>
                  </plugin></plugins></build>
                </project>
                """.formatted(version));
        assertThat(result.jkBuild().pluginConfig("quarkus")).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("quarkus-maven-plugin at Quarkus " + version)
                        && m.contains("JumpKick supports Quarkus 4 and later"));
    }

    @Test
    void quarkus_major_reads_the_leading_number_of_a_version_or_selector() {
        assertThat(PackagingPlugins.majorOf("1.0.0.Final")).isEqualTo(1);
        assertThat(PackagingPlugins.majorOf("2.0.0.Final")).isEqualTo(2);
        assertThat(PackagingPlugins.majorOf("^3")).isEqualTo(3);
        assertThat(PackagingPlugins.majorOf("latest")).isEqualTo(Integer.MAX_VALUE);
    }

    /**
     * A library that lists the Boot plugin bare — no {@code repackage} execution, no {@code
     * <mainClass>} — runs nothing under Maven (the starter parent is what binds the goal), so no
     * {@code [java.spring-boot]} table asks jk's Boot packager for a main it does not have.
     */
    @Test
    void a_bare_boot_plugin_on_a_module_with_no_main_and_no_repackage_writes_no_table(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>maintainer-client</artifactId>
                  <version>1.0.0</version>
                  <properties><spring-boot.version>3.5.5</spring-boot.version></properties>
                  <build><plugins><plugin>
                    <groupId>org.springframework.boot</groupId>
                    <artifactId>spring-boot-maven-plugin</artifactId>
                    <configuration><attach>false</attach></configuration>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().pluginConfig("spring-boot")).isEmpty();
        assertThat(result.jkBuild().applicationOpt()).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("spring-boot-maven-plugin has no repackage execution or <mainClass>"));
    }

    /** A {@code repackage} execution is the Boot jar even without a declared main: the packager scans for it. */
    @Test
    void a_repackage_execution_without_a_declared_main_is_the_table(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <properties><spring-boot.version>3.5.5</spring-boot.version></properties>
                  <build><plugins><plugin>
                    <groupId>org.springframework.boot</groupId>
                    <artifactId>spring-boot-maven-plugin</artifactId>
                    <executions><execution><goals><goal>repackage</goal></goals></execution></executions>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().pluginConfig("spring-boot")).isPresent();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("binds no `repackage` execution"));
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .as("the POM imports no Boot BOM, so the table imports none either")
                .contains("[java.spring-boot]\nversion = \"3.5.5\"\nplatform = false\n");
    }

    /** {@code <skip>true</skip>} is Maven's way of saying this module is not the Boot jar. */
    @Test
    void a_skipped_boot_plugin_writes_no_table(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <properties><spring-boot.version>3.5.5</spring-boot.version></properties>
                  <build><plugins><plugin>
                    <groupId>org.springframework.boot</groupId>
                    <artifactId>spring-boot-maven-plugin</artifactId>
                    <configuration><skip>true</skip><mainClass>com.ex.Lib</mainClass></configuration>
                    <executions><execution><goals><goal>repackage</goal></goals></execution></executions>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().pluginConfig("spring-boot")).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("spring-boot-maven-plugin is skipped (<skip>true</skip>)"));
    }

    @Test
    void a_boot_plugin_without_a_version_anywhere_is_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>api</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.springframework.boot</groupId>
                    <artifactId>spring-boot-maven-plugin</artifactId>
                    <configuration><mainClass>com.ex.Api</mainClass></configuration>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().pluginConfig("spring-boot")).isEmpty();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.equals(
                        "spring-boot-maven-plugin: no Boot version found; add [java.spring-boot] version by hand"));
    }

    @Test
    void native_plugin_is_the_native_table_and_jib_is_the_image_table(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "native-image-pom.xml");
        JkBuild build = result.jkBuild();
        List<String> messages = TestImporters.messages(result);

        JkBuild.NativeConfig nativeConfig = build.nativeConfigOpt().orElseThrow();
        assertThat(build.applicationOpt().orElseThrow().main()).isEqualTo("com.ex.fastcli.Main");
        assertThat(nativeConfig.mainClass())
                .as("[java.application] main already names the entry point")
                .isNull();
        assertThat(nativeConfig.name()).isEqualTo("fastcli");
        assertThat(nativeConfig.args()).containsExactly("--no-fallback", "-H:+ReportExceptionStackTraces");
        assertThat(nativeConfig.enabled()).isEqualTo(JkBuild.NativeMode.SUPPORTED);
        ImageTable image = build.image();
        assertThat(image.base()).isEqualTo("eclipse-temurin:21-jre");
        assertThat(image.registry()).isEqualTo("ghcr.io");
        assertThat(image.name()).isEqualTo("ex/fastcli");
        assertThat(image.tag()).isEqualTo("1.0.0");
        assertThat(messages)
                .anyMatch(m -> m.startsWith("jib-maven-plugin <from>/<to> became [image]; build with jk image"))
                .noneMatch(m -> m.contains("paste"))
                .noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains(
                        "[java.native]\nname       = \"fastcli\"\nargs       = [\"--no-fallback\", \"-H:+ReportExceptionStackTraces\"]\n")
                .contains(
                        "\n[image]\nbase = \"eclipse-temurin:21-jre\"\nname = \"ex/fastcli\"\nregistry = \"ghcr.io\"\n"
                                + "tag = \"1.0.0\"\n");
        JkBuild reparsed = JkBuildParser.parse(rendered);
        assertThat(reparsed.image()).isEqualTo(image);
        assertThat(reparsed.nativeConfigOpt().orElseThrow().args()).isEqualTo(nativeConfig.args());
    }

    @Test
    void war_packaging_is_the_war_table(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>web</artifactId>
                  <version>1.0.0</version>
                  <packaging>war</packaging>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-war-plugin</artifactId>
                    <version>3.4.0</version>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.report().hasErrors()).isFalse();
        assertThat(result.jkBuild().build().war()).isEqualTo(new BuildBlock.War(null, BuildBlock.War.DEFAULT_WEBAPP));
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains("\n[java.war]\n")
                .doesNotContain("webapp =");
    }

    @Test
    void a_final_name_and_a_war_source_directory_are_the_war_s_name_and_webapp(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>web</artifactId>
                  <version>1.0.0</version>
                  <packaging>war</packaging>
                  <build>
                    <finalName>ROOT</finalName>
                    <plugins><plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-war-plugin</artifactId>
                      <version>3.4.0</version>
                      <configuration>
                        <warSourceDirectory>${basedir}/web</warSourceDirectory>
                        <filteringDeploymentDescriptors>true</filteringDeploymentDescriptors>
                      </configuration>
                    </plugin></plugins>
                  </build>
                </project>
                """);
        BuildBlock.War war = result.jkBuild().build().war();
        assertThat(war).isEqualTo(new BuildBlock.War("ROOT", "web"));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.equals(
                        "maven-war-plugin <filteringDeploymentDescriptors>: not carried into [java.war]; skipped"));
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("\n[java.war]\nname = \"ROOT\"\nwebapp = \"web\"\n");
        assertThat(JkBuildParser.parse(rendered).build().war()).isEqualTo(war);
    }

    @Test
    void a_jar_module_under_a_parent_that_declares_the_war_plugin_has_no_war(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>core</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-war-plugin</artifactId>
                    <version>3.4.0</version>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().war()).isNull();
    }
}
