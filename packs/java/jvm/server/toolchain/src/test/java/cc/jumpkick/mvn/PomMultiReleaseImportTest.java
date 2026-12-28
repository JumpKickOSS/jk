// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.ReleaseSources;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/**
 * A compiler execution with {@code <multiReleaseOutput>} is a {@code [java.multi-release]} entry: its
 * {@code <compileSourceRoots>} at its {@code <release>}, from a profile the host JDK activates as
 * much as from the build itself. The jar's own {@code Multi-Release} attribute is then implied.
 */
class PomMultiReleaseImportTest {

    private static final String HEAD = """
            <?xml version="1.0" encoding="UTF-8"?>
            <project xmlns="http://maven.apache.org/POM/4.0.0">
              <modelVersion>4.0.0</modelVersion>
              <groupId>com.ex</groupId>
              <artifactId>lib</artifactId>
              <version>1.0.0</version>
              <properties><maven.compiler.release>17</maven.compiler.release></properties>
            """;

    @Test
    void an_overlay_execution_in_a_jdk_activated_profile_is_a_multi_release_entry(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, HEAD + """
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-jar-plugin</artifactId>
                      <configuration><archive><manifestEntries>
                        <Multi-Release>true</Multi-Release>
                        <Automatic-Module-Name>com.ex.lib</Automatic-Module-Name>
                      </manifestEntries></archive></configuration>
                    </plugin>
                  </plugins></build>
                  <profiles>
                    <profile>
                      <id>multi-release</id>
                      <activation><jdk>[11,2000)</jdk></activation>
                      <build><plugins>
                        <plugin>
                          <groupId>org.apache.maven.plugins</groupId>
                          <artifactId>maven-compiler-plugin</artifactId>
                          <executions>
                            <execution>
                              <id>compile-java11-overlay</id>
                              <phase>compile</phase>
                              <goals><goal>compile</goal></goals>
                              <configuration>
                                <release>11</release>
                                <compileSourceRoots>
                                  <compileSourceRoot>${project.basedir}/src/main/java11</compileSourceRoot>
                                </compileSourceRoots>
                                <multiReleaseOutput>true</multiReleaseOutput>
                              </configuration>
                            </execution>
                          </executions>
                        </plugin>
                        <plugin>
                          <groupId>org.apache.maven.plugins</groupId>
                          <artifactId>maven-surefire-plugin</artifactId>
                          <configuration>
                            <additionalClasspathElements>
                              <additionalClasspathElement>${project.build.outputDirectory}/META-INF/versions/11</additionalClasspathElement>
                            </additionalClasspathElements>
                          </configuration>
                        </plugin>
                      </plugins></build>
                    </profile>
                  </profiles>
                </project>
                """);
        JkBuild build = result.jkBuild();

        assertThat(build.build().multiRelease()).containsExactly(new ReleaseSources(11, List.of("src/main/java11")));
        assertThat(build.manifest())
                .as("[java.multi-release] sets the attribute itself")
                .doesNotContainKey("Multi-Release")
                .containsEntry("Automatic-Module-Name", "com.ex.lib");
        assertThat(TestImporters.messages(result))
                .noneMatch(m -> m.contains("multi-release with no <release>"))
                .noneMatch(m -> m.contains("sources share the main root"))
                .noneMatch(m -> m.contains(": multi-release Java "));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("\n[java.multi-release]\n11 = \"src/main/java11\"\n");
        assertThat(JkBuildParser.parse(rendered).build().multiRelease())
                .isEqualTo(build.build().multiRelease());
    }

    @Test
    void an_overlay_without_its_own_root_or_release_is_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, HEAD + """
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <executions>
                        <execution>
                          <id>same-root</id>
                          <goals><goal>compile</goal></goals>
                          <configuration><release>21</release><multiReleaseOutput>true</multiReleaseOutput></configuration>
                        </execution>
                        <execution>
                          <id>no-release</id>
                          <goals><goal>compile</goal></goals>
                          <configuration>
                            <compileSourceRoots><compileSourceRoot>src/main/java21</compileSourceRoot></compileSourceRoots>
                            <multiReleaseOutput>true</multiReleaseOutput>
                          </configuration>
                        </execution>
                      </executions>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().multiRelease()).isEmpty();
        List<String> messages = TestImporters.messages(result);
        assertThat(messages)
                .anyMatch(m -> m.equals("maven-compiler-plugin execution same-root: Java 21 sources share the main"
                        + " root; move them to their own [java.multi-release] directory"));
        assertThat(messages)
                .anyMatch(m -> m.equals("maven-compiler-plugin execution no-release: multi-release with no"
                        + " <release>; add a [java.multi-release] entry"));
    }

    /** guava: the main root's module-info.java alone, at Java 9, beside a Java 8 main compile. */
    /**
     * guava: classes at 8 without the descriptor, and a further execution of module-info.java alone at
     * 9 with arguments of its own. None of that execution's settings are the main compile's.
     */
    @ParameterizedTest
    @ValueSource(
            strings = {
                "<compileSourceRoots><compileSourceRoot>${project.basedir}/src/main/java</compileSourceRoot></compileSourceRoots>",
                ""
            })
    void an_execution_of_the_descriptor_alone_is_not_the_main_compile(String roots, @TempDir Path tempDir)
            throws Exception {
        Path sources = Files.createDirectories(tempDir.resolve("src/main/java"));
        Files.writeString(sources.resolve("module-info.java"), "module com.ex.lib {}\n");
        PomImporter.Result result = TestImporters.importXml(
                tempDir,
                HEAD.replace("<maven.compiler.release>17</maven.compiler.release>", "") + """
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <configuration><source>1.8</source><target>1.8</target></configuration>
                      <executions>
                        <execution>
                          <id>default-compile</id>
                          <configuration>
                            <excludes><exclude>module-info.java</exclude></excludes>
                            <compilerArgs><arg>-sourcepath</arg><arg>doesnotexist</arg></compilerArgs>
                          </configuration>
                        </execution>
                        <execution>
                          <id>compile-java9</id>
                          <phase>compile</phase>
                          <goals><goal>compile</goal></goals>
                          <configuration>
                            <release>9</release>
                            %s
                            <includes><include>module-info.java</include></includes>
                            <compilerArgs>
                              <arg>-sourcepath</arg>
                              <arg>${project.basedir}/src</arg>
                              <arg>--add-reads=com.ex.lib=ALL-UNNAMED</arg>
                            </compilerArgs>
                          </configuration>
                        </execution>
                      </executions>
                    </plugin>
                  </plugins></build>
                </project>
                """.formatted(roots));
        JkBuild build = result.jkBuild();

        assertThat(build.project().java()).isEqualTo(8);
        assertThat(build.build().sourceGlobs())
                .isEqualTo(new BuildBlock.SourceGlobs(List.of(), List.of("module-info.java"), List.of()));
        assertThat(JkBuildRenderer.render(build))
                .contains("\"-sourcepath\", \"doesnotexist\"")
                .doesNotContain("--add-reads");
        assertThat(build.build().multiRelease())
                .containsExactly(new ReleaseSources(9, List.of("src/main/java"), List.of("module-info.java")));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.contains("compile-java9: module-info.java compiles at 9 into META-INF/versions/9"));
    }

    @Test
    void an_execution_s_includes_narrow_its_roots(@TempDir Path tempDir) throws Exception {
        Files.createDirectories(tempDir.resolve("project/src"));
        Files.writeString(tempDir.resolve("project/src/module-info.java"), "module com.ex.lib {}\n");
        PomImporter.Result result = TestImporters.importXml(tempDir, HEAD.replace("17</maven", "8</maven") + """
                  <build>
                    <sourceDirectory>src</sourceDirectory>
                    <plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <executions>
                        <execution>
                          <id>compile-java9</id>
                          <phase>compile</phase>
                          <goals><goal>compile</goal></goals>
                          <configuration>
                            <release>9</release>
                            <compileSourceRoots><compileSourceRoot>${project.basedir}/src</compileSourceRoot></compileSourceRoots>
                            <includes><include>module-info.java</include></includes>
                            <compilerArgs combine.self="override">
                              <arg>-sourcepath</arg>
                              <arg>${project.basedir}/src</arg>
                              <arg>--add-reads=com.google.common=ALL-UNNAMED</arg>
                            </compilerArgs>
                            <multiReleaseOutput>true</multiReleaseOutput>
                          </configuration>
                        </execution>
                      </executions>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        assertThat(build.build().multiRelease())
                .containsExactly(new ReleaseSources(9, List.of("src"), List.of("module-info.java")));
        assertThat(build.project().java())
                .as("the descriptor is the Java 9 entry's: the main classes keep the POM's level")
                .isEqualTo(8);
        assertThat(build.javac().args())
                .as("the Java 9 execution's own arguments are its compile's, not the main one's")
                .doesNotContain("-sourcepath", "--add-reads=com.google.common=ALL-UNNAMED");
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("\n9 = { src = \"src\", include = [\"module-info.java\"] }\n");
        assertThat(JkBuildParser.parse(rendered).build().multiRelease())
                .isEqualTo(build.build().multiRelease());
    }
}
