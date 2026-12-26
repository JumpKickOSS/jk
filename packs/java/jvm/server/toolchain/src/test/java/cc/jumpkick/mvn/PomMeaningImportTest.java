// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.gradle.GradleImporter;
import cc.jumpkick.http.Http;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.Scope;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoGroup;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** What Maven does with a POM that an import is easily silent or wrong about. */
class PomMeaningImportTest {

    private static final String HEAD = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <groupId>org.demo</groupId>
              <artifactId>app</artifactId>
              <version>1.0</version>
            """;

    private static String withPlugins(String plugins) {
        return HEAD + "<build>" + plugins + "</build></project>";
    }

    private static void publish(Path repo, String artifact, String body) throws IOException {
        Path pom = repo.resolve(TestImporters.pomPath("org.demo", artifact, "1").substring(1));
        Files.createDirectories(pom.getParent());
        Files.writeString(pom, """
                <project><modelVersion>4.0.0</modelVersion><groupId>org.demo</groupId>
                <artifactId>%s</artifactId><version>1</version><packaging>pom</packaging>%s</project>
                """.formatted(artifact, body));
    }

    private static Path project(Path tmp, String xml) throws IOException {
        Path dir = Files.createDirectories(tmp.resolve("project"));
        return Files.writeString(dir.resolve("pom.xml"), xml);
    }

    @Test
    void maven_config_switches_profiles_on_and_off(@TempDir Path tmp) throws Exception {
        Path pom = project(tmp, HEAD + """
                  <profiles>
                    <profile><id>on</id><dependencies><dependency>
                      <groupId>org.demo</groupId><artifactId>from-on</artifactId><version>1</version>
                    </dependency></dependencies></profile>
                    <profile><id>off</id><activation><activeByDefault>true</activeByDefault></activation>
                      <properties><maven.compiler.release>21</maven.compiler.release></properties></profile>
                    <profile><id>jdk</id><activation><jdk>[8,)</jdk></activation>
                      <dependencies><dependency>
                      <groupId>org.demo</groupId><artifactId>from-jdk</artifactId><version>1</version>
                    </dependency></dependencies></profile>
                  </profiles>
                </project>
                """);
        Files.createDirectories(pom.resolveSibling(".mvn"));
        Files.writeString(pom.resolveSibling(".mvn/maven.config"), "-Pon\n--activate-profiles\n!jdk\n");

        JkBuild build = TestImporters.offline(tmp).importFrom(pom).jkBuild();

        assertThat(build.dependencies().of(Scope.MAIN))
                .filteredOn(d -> !d.optional())
                .extracting(Dependency::module)
                .containsExactly("org.demo:from-on");
    }

    /** Maven 3.9.15 runs no plugin that only {@code <pluginManagement>} names, unless a lifecycle binds it. */
    @Test
    void failsafe_in_plugin_management_alone_configures_nothing(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, withPlugins("""
                <pluginManagement><plugins><plugin>
                  <groupId>org.apache.maven.plugins</groupId><artifactId>maven-failsafe-plugin</artifactId>
                  <configuration><argLine>-Xmx3g</argLine><testFailureIgnore>true</testFailureIgnore>
                    <includes><include>**/*Slow.java</include></includes></configuration>
                </plugin></plugins></pluginManagement>
                """));

        assertThat(result.jkBuild().build().testJvm().jvmArgs()).isEmpty();
        assertThat(result.jkBuild().build().testSuites()).isEmpty();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("failsafe"));
    }

    @Test
    void paths_in_the_reactor_are_written_from_the_module(@TempDir Path tmp) throws Exception {
        Path root = project(tmp, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>org.demo</groupId><artifactId>root</artifactId><version>1</version>
                  <packaging>pom</packaging>
                  <modules><module>one</module></modules>
                </project>
                """);
        Path one = Files.createDirectories(root.resolveSibling("one"));
        Files.writeString(one.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent><groupId>org.demo</groupId><artifactId>root</artifactId><version>1</version></parent>
                  <artifactId>one</artifactId>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId><artifactId>maven-surefire-plugin</artifactId>
                    <configuration>
                      <argLine>-Dconf=${project.basedir}/../conf/a.properties -Dhome=${user.home}/x -Xmx1g</argLine>
                      <systemPropertyVariables><shared>${project.basedir}/../shared</shared></systemPropertyVariables>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);

        PomImporter.WorkspaceImportResult result = TestImporters.offline(tmp).importWorkspace(root);

        JkBuild module = result.modules().values().iterator().next();
        assertThat(module.build().testJvm().jvmArgs()).containsExactly("-Dconf=../conf/a.properties", "-Xmx1g");
        assertThat(module.build().testJvm().systemProperties()).containsEntry("shared", "../shared");
        assertThat(result.report().issues())
                .anyMatch(i ->
                        i.message().contains("<argLine> -Dhome=") && i.message().contains("not imported"));
    }

    @Test
    void the_tests_of_a_module_surefire_skips_are_a_suite_of_their_own(@TempDir Path tmp) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tmp, withPlugins("""
                <plugins><plugin>
                  <groupId>org.apache.maven.plugins</groupId><artifactId>maven-surefire-plugin</artifactId>
                  <configuration><skipTests>true</skipTests></configuration>
                </plugin></plugins>
                """));

        assertThat(result.jkBuild().build().testSuites())
                .containsOnly(Map.entry("skipped", DeclaredSuite.ofClasses(List.of("*"))));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.contains("<skipTests>") && m.contains("jk test -s skipped"));
    }

    @Test
    void what_the_source_and_resources_plugins_do_that_jk_does_not_is_named(@TempDir Path tmp) throws Exception {
        List<String> messages = TestImporters.messages(TestImporters.importXml(tmp, withPlugins("""
                <plugins>
                  <plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-source-plugin</artifactId>
                    <configuration><excludes><exclude>**/Gwt.java</exclude></excludes></configuration></plugin>
                  <plugin><groupId>org.apache.maven.plugins</groupId><artifactId>maven-resources-plugin</artifactId>
                    <executions><execution><id>templates</id><phase>generate-sources</phase>
                      <goals><goal>resources</goal></goals>
                      <configuration>
                        <outputDirectory>${project.build.directory}/generated-sources/templates</outputDirectory>
                        <resources><resource><directory>src/main/templates</directory>
                          <filtering>true</filtering></resource></resources>
                      </configuration></execution></executions></plugin>
                </plugins>
                """)));

        assertThat(messages)
                .anyMatch(m -> m.startsWith("maven-source-plugin <excludes> **/Gwt.java: not imported"))
                .anyMatch(m -> m.startsWith("maven-resources-plugin execution templates (resources) copies"
                        + " src/main/templates, filtered, to target/generated-sources/templates: not imported"));
    }

    /** Maven 3.9.15 puts an aggregator POM's own dependencies on the dependent's class path. */
    @Test
    void a_pom_dependency_with_libraries_is_a_dependency_and_one_without_a_platform(@TempDir Path tmp)
            throws Exception {
        Path repo = tmp.resolve("repo");
        publish(repo, "bundle", """
                <dependencies><dependency><groupId>org.demo</groupId><artifactId>lib</artifactId>
                <version>1</version></dependency></dependencies>""");
        publish(repo, "bom", """
                <dependencyManagement><dependencies><dependency><groupId>org.demo</groupId>
                <artifactId>lib</artifactId><version>1</version></dependency></dependencies></dependencyManagement>""");
        Path pom = project(tmp, HEAD + """
                  <dependencies>
                    <dependency><groupId>org.demo</groupId><artifactId>bundle</artifactId><version>1</version>
                      <type>pom</type></dependency>
                    <dependency><groupId>org.demo</groupId><artifactId>bom</artifactId><version>1</version>
                      <type>pom</type></dependency>
                  </dependencies>
                </project>
                """);

        JkBuild build = TestImporters.over(tmp, repo.toUri()).importFrom(pom).jkBuild();

        assertThat(build.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactly("org.demo:bundle");
        assertThat(build.dependencies().of(Scope.PLATFORM))
                .extracting(Dependency::module)
                .containsExactly("org.demo:bom");
    }

    /** Both routes name a library as the catalog does: Jackson 2's databind is not {@code jackson-databind}. */
    @Test
    void a_pom_and_a_gradle_script_write_the_same_dependencies(@TempDir Path tmp) throws Exception {
        List<String> libraries = List.of(
                "info.picocli:picocli:4.7.7",
                "com.fasterxml.jackson.core:jackson-databind:2.22.2",
                "org.apache.commons:commons-text:1.15.0",
                "com.google.guava:guava:33.7.1-jre",
                "org.slf4j:slf4j-simple:2.0.19");
        StringBuilder poms = new StringBuilder(HEAD + "<dependencies>");
        StringBuilder script = new StringBuilder("plugins { java }\ndependencies {\n");
        for (String library : libraries) {
            String[] gav = library.split(":");
            poms.append("<dependency><groupId>%s</groupId><artifactId>%s</artifactId><version>%s</version></dependency>"
                    .formatted((Object[]) gav));
            script.append("    implementation(\"").append(library).append("\")\n");
        }

        JkBuild maven =
                TestImporters.importXml(tmp, poms + "</dependencies></project>").jkBuild();
        JkBuild gradle = GradleImporter.importFromString(script + "}\n", "app").jkBuild();

        assertThat(maven.dependencies().of(Scope.MAIN))
                .isEqualTo(gradle.dependencies().of(Scope.MAIN))
                .extracting(Dependency::library)
                .contains("jackson2-databind");
    }

    private static final String WITH_PARENT = """
            <project>
              <modelVersion>4.0.0</modelVersion>
              <parent><groupId>org.demo</groupId><artifactId>parent</artifactId><version>1</version></parent>
              <artifactId>app</artifactId>
              <repositories><repository><id>corp</id><url>https://repo.corp.invalid/maven</url></repository></repositories>
              <dependencies><dependency><groupId>org.demo</groupId><artifactId>lib</artifactId></dependency></dependencies>
            </project>
            """;

    /** The declared repository is asked as the lock's builder makes it, with its login and mirror. */
    @Test
    void a_parent_in_a_declared_repository_is_read_as_the_lock_reads_it(@TempDir Path tmp) throws Exception {
        Path repo = tmp.resolve("repo");
        publish(repo, "parent", """
                <dependencyManagement><dependencies><dependency><groupId>org.demo</groupId>
                <artifactId>lib</artifactId><version>7</version></dependency></dependencies></dependencyManagement>""");
        Path pom = project(tmp, WITH_PARENT);
        Cas cas = new Cas(tmp.resolve("cache"));
        List<RepositorySpec> asked = new ArrayList<>();
        MavenRepo empty = new MavenRepo(
                "empty", Files.createDirectories(tmp.resolve("none")).toUri(), new Http(), cas);
        LockRepositories lock = declared -> {
            asked.addAll(declared);
            if (declared.isEmpty()) return RepoGroup.of(empty);
            return RepoGroup.of(empty).withDeclaredAhead(List.of(new MavenRepo("corp", repo.toUri(), new Http(), cas)));
        };

        PomImporter.Result result = new PomImporter(lock, new Http()).importFrom(pom);

        assertThat(asked)
                .extracting(RepositorySpec::name, r -> r.url().toString(), RepositorySpec::optional)
                .contains(org.assertj.core.groups.Tuple.tuple("corp", "https://repo.corp.invalid/maven/", true));
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("unresolved"));
    }

    /** A server that fails says nothing of the parent: a manifest written without it would be wrong. */
    @Test
    void a_parent_nobody_answered_for_stops_the_import(@TempDir Path tmp) throws Exception {
        Path pom = project(tmp, WITH_PARENT);
        Cas cas = new Cas(tmp.resolve("cache"));
        PomImporter importer = new PomImporter(
                declared -> {
                    MavenRepo down =
                            new MavenRepo("corp", URI.create("https://repo.corp.invalid/maven"), new Http(), cas);
                    down.refusingRequests("HTTP 503");
                    return RepoGroup.of(down);
                },
                new Http());

        assertThatThrownBy(() -> importer.importFrom(pom))
                .isInstanceOf(IOException.class)
                .hasMessageContaining("org.demo:parent:1")
                .hasMessageContaining("503");
    }
}
