// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * A POM with {@code kotlin-maven-plugin} beside Java main sources is a mixed module: {@code java =}
 * for javac's level and {@code kotlin =} for kotlinc, so the Kotlin test tree compiles against the
 * Java classes. A module whose main tree is Kotlin alone keeps {@code kotlin =} on its own.
 */
class PomKotlinMixedImportTest {

    private static final String KOTLIN_PLUGIN = """
            <plugin>
              <groupId>org.jetbrains.kotlin</groupId>
              <artifactId>kotlin-maven-plugin</artifactId>
              <version>2.4.20</version>
              <executions>
                <execution>
                  <id>test-compile</id>
                  <goals><goal>test-compile</goal></goals>
                  <configuration>
                    <sourceDirs>
                      <source>src/test/java</source>
                      <source>src/test/kotlin</source>
                    </sourceDirs>
                  </configuration>
                </execution>
              </executions>
            </plugin>
            """;

    private static String pom(String plugins) {
        return """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId>
                  <artifactId>faker</artifactId>
                  <version>1.0.0</version>
                  <properties>
                    <maven.compiler.release>17</maven.compiler.release>
                  </properties>
                  <build>
                    <plugins>
                """ + plugins + """
                    </plugins>
                  </build>
                </project>
                """;
    }

    @Test
    void java_main_sources_beside_kotlin_tests_import_as_a_mixed_module(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.createDirectories(project.resolve("src/main/java/net/demo"));
        Files.writeString(project.resolve("src/main/java/net/demo/Faker.java"), "package net.demo; class Faker {}");
        Files.createDirectories(project.resolve("src/test/kotlin/net/demo"));
        Files.writeString(
                project.resolve("src/test/kotlin/net/demo/FakerTest.kt"), "package net.demo\nclass FakerTest");

        PomImporter.Result result = TestImporters.importXml(tempDir, pom(KOTLIN_PLUGIN));
        JkBuild build = result.jkBuild();

        assertThat(build.project().java()).as("javac's level for src/main/java").isEqualTo(17);
        assertThat(build.project().kotlin())
                .as("kotlinc's version for the Kotlin sources")
                .isNotNull()
                .extracting(VersionSelector::raw)
                .isEqualTo("2.4.20");
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered).contains("\nkotlin   = \"2.4.20\"\n").contains("version  = 17\n");
        JkBuild reparsed = JkBuildParser.parse(rendered);
        assertThat(reparsed.project().java()).isEqualTo(17);
        assertThat(reparsed.project().isKotlin()).isTrue();
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("kotlin-maven-plugin beside Java sources in src/main/java: mixed module"))
                .noneMatch(m -> m.contains("not imported"));
    }

    @Test
    void a_kotlin_only_main_tree_keeps_kotlin_alone(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.createDirectories(project.resolve("src/main/kotlin/net/demo"));
        Files.writeString(project.resolve("src/main/kotlin/net/demo/Faker.kt"), "package net.demo\nclass Faker");

        PomImporter.Result result =
                TestImporters.importXml(tempDir, pom(KOTLIN_PLUGIN.replace("test-compile", "compile")));

        assertThat(result.jkBuild().project().java()).isEqualTo(0);
        assertThat(result.jkBuild().project().kotlin()).isNotNull();
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains("\nkotlin   = \"2.4.20\"\n")
                .doesNotContain("java     = ");
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("mixed"));
    }

    /**
     * jk locks kotlin-stdlib at the compiler's version, so a compiler older than the one a BOM manages
     * could not be locked beside its libraries: Quarkus 4.0's need a Kotlin newer than its BOM names.
     */
    @ParameterizedTest
    @CsvSource({"2.3.0,2.4.20,true", "2.4.10,2.4.20,true", "2.4.20,2.4.20,false", "2.5.0,2.4.20,false"})
    void a_kotlin_older_than_the_managed_library_is_written_as_the_newest_jk_knows(
            String plugin, String managed, boolean raised, @TempDir Path tempDir) throws Exception {
        String pom = pom(KOTLIN_PLUGIN.replace("2.4.20", plugin)).replace("  <build>", """
                  <dependencyManagement><dependencies><dependency>
                    <groupId>org.jetbrains.kotlin</groupId><artifactId>kotlin-stdlib</artifactId><version>MANAGED</version>
                  </dependency></dependencies></dependencyManagement>
                  <build>""".replace("MANAGED", managed));

        PomImporter.Result result = TestImporters.importXml(tempDir, pom);

        String wrote = raised ? LanguageCompiler.KOTLIN.standard() : plugin;
        assertThat(result.jkBuild().project().kotlin())
                .extracting(VersionSelector::raw)
                .isEqualTo(wrote);
        assertThat(TestImporters.messages(result).stream()
                        .filter(m -> m.startsWith("Kotlin " + plugin + " is older than the kotlin-stdlib " + managed)))
                .hasSize(raised ? 1 : 0);
    }

    /** A POM on a Kotlin below jk's floor imports at the floor, the compiler jk drives for it, with a row saying so. */
    @Test
    void a_kotlin_below_jks_floor_imports_at_the_floor_with_a_row(@TempDir Path tempDir) throws Exception {
        Path project = Files.createDirectories(tempDir.resolve("project"));
        Files.createDirectories(project.resolve("src/main/kotlin/net/demo"));
        Files.writeString(project.resolve("src/main/kotlin/net/demo/Faker.kt"), "package net.demo\nclass Faker");

        PomImporter.Result result = TestImporters.importXml(
                tempDir, pom(KOTLIN_PLUGIN.replace("test-compile", "compile").replace("2.4.20", "2.2.21")));

        assertThat(Objects.requireNonNull(result.jkBuild().project().kotlin()).raw())
                .isEqualTo(LanguageCompiler.KOTLIN.floor());
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains("\nkotlin   = \"" + LanguageCompiler.KOTLIN.floor() + "\"\n");
        assertThat(TestImporters.messages(result))
                .anySatisfy(m -> assertThat(m).contains("Kotlin 2.2.21 is below JumpKick's minimum"));
    }

    /** An archive's POM has no tree behind it: a Kotlin plugin that never binds {@code compile} leaves main to javac. */
    @Test
    void without_a_tree_a_test_compile_only_plugin_means_java_main(@TempDir Path tempDir) throws Exception {
        PomImporter importer = TestImporters.offline(tempDir);
        PomImporter.Result result = importer.importFromBytes(pom(KOTLIN_PLUGIN).getBytes());
        assertThat(result.jkBuild().project().java()).isEqualTo(17);
        assertThat(result.jkBuild().project().kotlin()).isNotNull();
    }
}
