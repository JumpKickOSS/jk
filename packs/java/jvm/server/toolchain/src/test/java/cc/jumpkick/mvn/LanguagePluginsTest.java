// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LanguagePluginsTest {

    private static final String GMAVENPLUS = """
            <plugin><groupId>org.codehaus.gmavenplus</groupId><artifactId>gmavenplus-plugin</artifactId>
              <version>4.2.1</version>
              <executions><execution><goals>%s</goals></execution></executions></plugin>
            """;

    private static final String SCALA = """
            <plugin><groupId>net.alchim31.maven</groupId><artifactId>scala-maven-plugin</artifactId>
              <version>4.9.5</version>%s</plugin>
            """;

    private static String library(String group, String artifact, String version) {
        return "<dependency><groupId>" + group + "</groupId><artifactId>" + artifact + "</artifactId><version>"
                + version + "</version></dependency>";
    }

    private static PomImporter.Result imported(Path dir, String plugin, String dependencies) throws Exception {
        // A POM's plugin compiles what is there: an inherited one makes no Groovy module of a Java one.
        for (String file : List.of("project/src/main/scala/A.scala", "project/src/main/groovy/B.groovy")) {
            Files.createDirectories(dir.resolve(file).getParent());
            Files.writeString(dir.resolve(file), "class C {}\n");
        }
        return TestImporters.importXml(
                dir,
                """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId><artifactId>demo</artifactId><version>1.0.0</version>
                  <properties><maven.compiler.release>17</maven.compiler.release></properties>
                """ + "<dependencies>" + dependencies + "</dependencies><build><plugins>" + plugin
                        + "</plugins></build></project>");
    }

    private static @Nullable VersionSelector v(String version) {
        return VersionSelector.parse(version);
    }

    @Test
    void the_compilers_versions_are_the_libraries_the_module_depends_on(@TempDir Path dir) throws Exception {
        JkBuild groovy = imported(
                        dir.resolve("g"),
                        GMAVENPLUS.formatted("<goal>addSources</goal><goal>compile</goal>"),
                        library("org.apache.groovy", "groovy", "5.1.4"))
                .jkBuild();
        assertThat(groovy.project().groovy()).isEqualTo(v("5.1.4"));
        JkBuild scala = imported(
                        dir.resolve("s"), SCALA.formatted(""), library("org.scala-lang", "scala3-library_3", "3.3.6"))
                .jkBuild();
        assertThat(scala.project().scala()).isEqualTo(v("3.3.6"));
        JkBuild configured = imported(
                        dir.resolve("c"),
                        SCALA.formatted("<configuration><scalaVersion>3.8.4</scalaVersion></configuration>"),
                        "")
                .jkBuild();
        assertThat(configured.project().scala()).isEqualTo(v("3.8.4"));
    }

    /** What jk would refuse is written as what it takes, in a manifest that reads back, and each change has a row. */
    @Test
    void compilers_below_jks_floor_are_written_as_versions_it_takes(@TempDir Path dir) throws Exception {
        PomImporter.Result groovy = imported(
                dir.resolve("g"),
                GMAVENPLUS.formatted("<goal>compileTests</goal>"),
                library("org.apache.groovy", "groovy", "4.0.24"));
        JkBuild read = JkBuildParser.parse(JkBuildRenderer.render(groovy.jkBuild()));
        assertThat(read.project().groovy()).isEqualTo(v("6.0.2"));
        assertThat(read.dependencies().of(Scope.MAIN))
                .extracting(d -> d.version().raw())
                .containsExactly("6.0.2");
        assertThat(TestImporters.messages(groovy))
                .anyMatch(m -> m.startsWith("Groovy 4.0.24 is below JumpKick's minimum 5.0; wrote groovy = \"6.0.2\""))
                .anyMatch(m -> m.startsWith("org.apache.groovy:groovy 4.0.24 raised to 6.0.2"))
                .noneMatch(m -> m.contains("not imported"));

        PomImporter.Result scala =
                imported(dir.resolve("s"), SCALA.formatted(""), library("org.scala-lang", "scala-library", "2.13.16"));
        read = JkBuildParser.parse(JkBuildRenderer.render(scala.jkBuild()));
        assertThat(read.project().scala()).isEqualTo(v("3.10.1"));
        assertThat(TestImporters.messages(scala))
                .anyMatch(
                        m -> m.startsWith("Scala 2.13.16 is below JumpKick's minimum 3.1.2; wrote scala = \"3.10.1\""))
                .noneMatch(m -> m.contains("not imported"));
    }

    @Test
    void a_plugin_without_sources_of_its_language_names_no_compiler(@TempDir Path dir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(
                dir,
                """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId><artifactId>demo</artifactId><version>1.0.0</version>
                """ + "<build><plugins>" + GMAVENPLUS.formatted("<goal>compile</goal>") + SCALA.formatted("")
                        + "</plugins></build></project>");
        assertThat(result.jkBuild().project().groovy()).isNull();
        assertThat(result.jkBuild().project().scala()).isNull();
    }

    /** gmavenplus also runs scripts: a module it compiles nothing in is no Groovy module. */
    @Test
    void a_plugin_that_runs_scripts_alone_makes_no_groovy_module(@TempDir Path dir) throws Exception {
        PomImporter.Result result = imported(dir, GMAVENPLUS.formatted("<goal>execute</goal>"), "");
        assertThat(result.jkBuild().project().groovy()).isNull();
        assertThat(TestImporters.messages(result)).contains("gmavenplus-plugin goals execute: not imported");
    }

    /** Spock's module: a compiler in the manifest would put Groovy beside the classes the module ships. */
    @Test
    void a_language_of_the_tests_alone_names_no_compiler_and_its_library_is_raised(@TempDir Path dir) throws Exception {
        Files.createDirectories(dir.resolve("project/src/test/groovy"));
        Files.writeString(dir.resolve("project/src/test/groovy/ASpec.groovy"), "class ASpec {}\n");
        PomImporter.Result result = TestImporters.importXml(
                dir,
                """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>net.demo</groupId><artifactId>demo</artifactId><version>1.0.0</version>
                """ + "<dependencies>"
                        + library("org.spockframework", "spock-core", "2.4-groovy-4.0")
                                .replace("</dependency>", "<scope>test</scope></dependency>")
                        + "</dependencies><build><plugins>" + GMAVENPLUS.formatted("<goal>compileTests</goal>")
                        + "</plugins></build></project>");
        assertThat(result.jkBuild().project().groovy()).isNull();
        assertThat(result.jkBuild().project().java()).isPositive();
        assertThat(result.jkBuild().dependencies().of(Scope.TEST))
                .extracting(d -> d.version().raw())
                .containsExactly("2.5-groovy-6.0");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.contains("org.spockframework:spock-core 2.4-groovy-4.0 -> "));
    }
}
