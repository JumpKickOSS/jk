// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The JDK an import reads a Maven build as running on ({@link ImportJdk}): the runtime the project
 * names, else the oldest LTS at or above every level its modules declare — never the JDK the import
 * runs on. {@code <jdk>} activations and {@code ${java.version}} see that JDK, so a module only a
 * {@code (,24)} profile lists is a member of a build written for 21 (assertj), and a property a
 * {@code [17,20]} profile sets is the one a build on 17 uses (commons-parent's Checkstyle).
 */
class PomImportJdkTest {

    private static final String PARENT = """
            <parent>
              <groupId>org.demo</groupId>
              <artifactId>parent</artifactId>
              <version>1.0.0</version>
            </parent>
            """;

    @Test
    void lts_lines_come_every_fourth_release_from_17() {
        assertThat(ImportJdk.ltsAtOrAbove(8)).isEqualTo(17);
        assertThat(ImportJdk.ltsAtOrAbove(17)).isEqualTo(17);
        assertThat(ImportJdk.ltsAtOrAbove(18)).isEqualTo(21);
        assertThat(ImportJdk.ltsAtOrAbove(21)).isEqualTo(21);
        assertThat(ImportJdk.ltsAtOrAbove(24)).isEqualTo(25);
        assertThat(ImportJdk.ltsAtOrAbove(26)).isEqualTo(29);
    }

    @Test
    void version_spellings_name_their_feature_release() {
        assertThat(ImportJdk.feature("21.0.5-tem")).isEqualTo(21);
        assertThat(ImportJdk.feature("temurin-17.0.9+9")).isEqualTo(17);
        assertThat(ImportJdk.feature("1.8.0_402")).isEqualTo(8);
        assertThat(ImportJdk.feature("25")).isEqualTo(25);
        assertThat(ImportJdk.feature("latest")).isZero();
    }

    @Test
    void a_module_only_a_jdk_range_profile_lists_is_a_member_on_the_line_the_build_declares(@TempDir Path root)
            throws Exception {
        write(root, "pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <properties><maven.compiler.release>8</maven.compiler.release></properties>
                  <modules>
                    <module>core</module>
                    <module>tests</module>
                  </modules>
                  <profiles>
                    <profile>
                      <id>java-ea-incompatible</id>
                      <activation><jdk>(,24)</jdk></activation>
                      <modules><module>kotlin</module></modules>
                    </profile>
                    <profile>
                      <id>new-jdks</id>
                      <activation><jdk>[24,)</jdk></activation>
                      <modules><module>ea</module></modules>
                    </profile>
                  </profiles>
                </project>
                """);
        write(root, "core/pom.xml", leaf("core", ""));
        write(
                root,
                "tests/pom.xml",
                leaf("tests", "<properties><maven.compiler.release>21</maven.compiler.release></properties>"));
        write(root, "kotlin/pom.xml", leaf("kotlin", ""));
        write(root, "ea/pom.xml", leaf("ea", ""));

        PomImporter.WorkspaceImportResult result = TestImporters.offline(
                        root.resolveSibling(root.getFileName() + "-cache"))
                .importWorkspace(root.resolve("pom.xml"));

        assertThat(requireNonNull(result.root().workspace()).modules())
                .as("read as on 21 (tests' release 21), whatever JDK runs the import")
                .containsExactly("core", "tests", "kotlin");
        assertThat(result.report().issues().getFirst().message())
                .startsWith(
                        "evaluated as JDK 21 (the oldest LTS at or above the highest declared level, tests: maven.compiler.release 21)")
                .contains("java-ea-incompatible (jdk (,24)) of org.demo:parent:1.0.0");
    }

    @Test
    void a_property_a_jdk_profile_sets_is_the_one_a_build_on_the_oldest_lts_uses(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties>
                    <maven.compiler.release>8</maven.compiler.release>
                    <picked>none</picked>
                  </properties>
                  <profiles>
                    <profile>
                      <id>java-17-20</id>
                      <activation><jdk>[17,20]</jdk></activation>
                      <properties><picked>seventeen</picked></properties>
                    </profile>
                    <profile>
                      <id>java-21-up</id>
                      <activation><jdk>[21,)</jdk></activation>
                      <properties><picked>twenty-one</picked></properties>
                    </profile>
                  </profiles>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-surefire-plugin</artifactId>
                        <configuration>
                          <systemPropertyVariables>
                            <picked>${picked}</picked>
                            <spec>${java.specification.version}</spec>
                          </systemPropertyVariables>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        assertThat(result.jkBuild().build().testJvm().systemProperties())
                .containsEntry("picked", "seventeen")
                .containsEntry("spec", "17");
        assertThat(TestImporters.messages(result).getFirst())
                .startsWith(
                        "evaluated as JDK 17 (the oldest LTS at or above jk's floor 17; the highest declared level is pom.xml: maven.compiler.release 8)")
                .contains("pom.xml: java-17-20 (jdk [17,20])");
    }

    /** A profile a parent activates by JDK (commons-parent's Checkstyle lines) is listed with the parent that declares it. */
    @Test
    void a_parents_jdk_profile_is_listed_with_the_parent(@TempDir Path root) throws Exception {
        write(root, "parent/pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <properties><checkstyle>10</checkstyle></properties>
                  <profiles>
                    <profile>
                      <id>java-17-20</id>
                      <activation><jdk>[17,20]</jdk></activation>
                      <properties><checkstyle>12.3.1</checkstyle></properties>
                    </profile>
                    <profile>
                      <id>java-21-up</id>
                      <activation><jdk>[21,)</jdk></activation>
                      <properties><checkstyle>13.4.0</checkstyle></properties>
                    </profile>
                  </profiles>
                </project>
                """);
        write(root, "app/pom.xml", """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>org.demo</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                    <relativePath>../parent/pom.xml</relativePath>
                  </parent>
                  <artifactId>app</artifactId>
                  <build><plugins><plugin>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <configuration><systemPropertyVariables><cs>${checkstyle}</cs></systemPropertyVariables></configuration>
                  </plugin></plugins></build>
                </project>
                """);

        PomImporter.Result result = TestImporters.offline(root.resolveSibling(root.getFileName() + "-cache"))
                .importFrom(root.resolve("app/pom.xml"));

        assertThat(result.jkBuild().build().testJvm().systemProperties()).containsEntry("cs", "12.3.1");
        assertThat(TestImporters.messages(result).getFirst())
                .startsWith("evaluated as JDK 17 ")
                .contains("java-17-20 (jdk [17,20]) of org.demo:parent:1.0.0")
                .doesNotContain("java-21-up");
    }

    @Test
    void the_enforcers_lower_bound_raises_the_line(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>11</maven.compiler.release></properties>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-enforcer-plugin</artifactId>
                        <executions><execution><goals><goal>enforce</goal></goals>
                          <configuration><rules>
                            <requireJavaVersion><version>[22,)</version></requireJavaVersion>
                          </rules></configuration>
                        </execution></executions>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        assertThat(TestImporters.messages(result).getFirst())
                .startsWith("evaluated as JDK 25 (the oldest LTS at or above pom.xml: requireJavaVersion [22,))");
    }

    @Test
    void a_version_file_at_the_root_names_the_runtime(@TempDir Path tmp) throws Exception {
        Path project = Files.createDirectories(tmp.resolve("project"));
        Files.writeString(project.resolve(".sdkmanrc"), "# the build's JDK\njava=21.0.5-tem\n");
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>17</maven.compiler.release></properties>
                </project>
                """);

        assertThat(TestImporters.messages(result).getFirst())
                .startsWith("evaluated as JDK 21 (.sdkmanrc names Java 21)");
    }

    @Test
    void a_module_a_toolchain_compiles_does_not_raise_the_line(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>24</maven.compiler.release></properties>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-toolchains-plugin</artifactId>
                        <configuration><toolchains><jdk><version>24</version></jdk></toolchains></configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        JkBuild build = result.jkBuild();
        assertThat(TestImporters.messages(result).getFirst()).startsWith("evaluated as JDK 17 ");
        assertThat(build.project().jdk()).isEqualTo("24");
    }

    /**
     * guava: the toolchains plugin's 24 is the compile's JDK, Surefire's {@code jdkToolchain} (the
     * JDK Maven runs on, {@code ${java.specification.version}}) the tests': {@code [test] jdk}, read
     * as the JDK the import evaluated the build on, beside the {@code jdk} table.
     */
    @Test
    void surefires_jdk_toolchain_is_the_tests_jdk_apart_from_the_compiles(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties>
                    <maven.compiler.source>1.8</maven.compiler.source>
                    <surefire.toolchain.version>${java.specification.version}</surefire.toolchain.version>
                  </properties>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-toolchains-plugin</artifactId>
                        <configuration><toolchains><jdk><version>24</version></jdk></toolchains></configuration>
                      </plugin>
                      <plugin>
                        <artifactId>maven-surefire-plugin</artifactId>
                        <configuration>
                          <jdkToolchain><version>${surefire.toolchain.version}</version></jdkToolchain>
                        </configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        JkBuild build = result.jkBuild();
        assertThat(build.project().jdk()).isEqualTo("24");
        assertThat(build.build().testJdk()).isEqualTo("17");
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("[java.test]\njdk = 17\n");
        assertThat(ManifestTranslation.parse(rendered).build().testJdk()).isEqualTo("17");
    }

    /** Without a toolchain, a jdkToolchain no newer than the tests' own line says nothing new and is not written. */
    @Test
    void a_jdk_toolchain_at_the_tests_own_line_is_not_written(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0.0</version>
                  <properties><maven.compiler.release>17</maven.compiler.release></properties>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-surefire-plugin</artifactId>
                        <configuration><jdkToolchain><version>17</version></jdkToolchain></configuration>
                      </plugin>
                    </plugins>
                  </build>
                </project>
                """);

        assertThat(result.jkBuild().build().testJdk()).isEmpty();
    }

    private static String leaf(String artifactId, String body) {
        return """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  %s
                  <artifactId>%s</artifactId>
                  %s
                </project>
                """.formatted(PARENT, artifactId, body);
    }

    private static void write(Path root, String path, String xml) throws Exception {
        Path file = root.resolve(path);
        Files.createDirectories(requireNonNull(file.getParent()));
        Files.writeString(file, xml);
    }
}
