// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock.KotlinPluginDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.KotlincConfig;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** What a POM says of its tests and its Kotlin, Groovy and Scala compiles is carried or named, never dropped in silence. */
class PomNamedDropsImportTest {

    /** swagger-parser's JMockit agent out of the local repository, and the path dependency:properties sets. */
    @ParameterizedTest
    @ValueSource(
            strings = {
                "-javaagent:\"${settings.localRepository}\"/org/jmockit/jmockit/${jmockit}/jmockit-${jmockit}.jar",
                "-javaagent:${settings.localRepository}/org/jmockit/jmockit/${jmockit}/jmockit-${jmockit}.jar",
                "-javaagent:${org.jmockit:jmockit:jar}",
                "@{late}"
            })
    void an_agent_of_a_test_dependency_is_named_by_its_module(String agent, @TempDir Path tempDir) throws Exception {
        PomImporter.Result result = surefire(tempDir, "<argLine>" + agent + " -Xss2m ${argLine} @{argLine}</argLine>");
        assertThat(result.jkBuild().build().testJvm().jvmArgs())
                .containsExactly("-javaagent:${jar:org.jmockit:jmockit}", "-Xss2m");
        assertThat(TestImporters.messages(result))
                .filteredOn(m -> m.contains("<argLine>"))
                .singleElement()
                .asString()
                .contains("[java.test] classes-per-jvm = 1");
        assertThat(result.jkBuild().build().testJvm().classesPerJvm()).isEqualTo(1);
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(result.jkBuild()))
                        .build()
                        .testJvm()
                        .jvmArgs())
                .containsExactly("-javaagent:${jar:org.jmockit:jmockit}", "-Xss2m");
    }

    @Test
    void an_argument_with_a_placeholder_nothing_fills_is_a_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result =
                surefire(tempDir, "<argLine>-javaagent:${org.acme:agent:jar} -Dport=${free.port} -Xss2m</argLine>");
        assertThat(result.jkBuild().build().testJvm().jvmArgs()).containsExactly("-Xss2m");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <argLine> -javaagent:${org.acme:agent:jar}"
                        + " -Dport=${free.port}: Maven placeholder; not imported"));
    }

    @Test
    void testng_suites_and_classpath_elements_are_rows(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = surefire(tempDir, """
                <suiteXmlFiles><suiteXmlFile>src/test/resources/testng.xml</suiteXmlFile></suiteXmlFiles>
                <additionalClasspathElements><additionalClasspathElement>conf</additionalClasspathElement></additionalClasspathElements>
                """);
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith(
                        "maven-surefire-plugin <suiteXmlFiles> src/test/resources/testng.xml: not" + " imported"))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <additionalClasspathElements> conf: not imported"));
    }

    /** jsoup: the versioned classes on the tests' classpath are the jar's. */
    @Test
    void versioned_classes_on_the_tests_classpath_run_them_on_the_jar(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = surefire(tempDir, """
                <additionalClasspathElements>
                  <additionalClasspathElement>${project.build.outputDirectory}/META-INF/versions/11</additionalClasspathElement>
                </additionalClasspathElements>
                """);
        assertThat(result.jkBuild().build().testScan().onJar()).isTrue();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("<additionalClasspathElements>"));
    }

    @Test
    void kotlin_compiler_plugins_and_arguments_are_carried(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = plugin(tempDir, """
                <plugin>
                  <groupId>org.jetbrains.kotlin</groupId>
                  <artifactId>kotlin-maven-plugin</artifactId>
                  <version>2.4.10</version>
                  <configuration>
                    <args><arg>-Xjsr305=strict</arg></args>
                    <apiVersion>2.2</apiVersion>
                    <compilerPlugins>
                      <plugin>spring</plugin><plugin>jpa</plugin><plugin>all-open</plugin><plugin>lombok</plugin>
                    </compilerPlugins>
                    <pluginOptions>
                      <option>all-open:annotation=jakarta.persistence.Entity</option>
                      <option>lombok:config=lombok.config</option>
                    </pluginOptions>
                  </configuration>
                </plugin>
                """, "");
        List<KotlinPluginDecl> wanted = List.of(
                new KotlinPluginDecl(
                        "org.jetbrains.kotlin.allopen",
                        "org.jetbrains.kotlin:kotlin-allopen-compiler-plugin-embeddable",
                        List.of("preset=spring", "annotation=jakarta.persistence.Entity")),
                new KotlinPluginDecl(
                        "org.jetbrains.kotlin.noarg",
                        "org.jetbrains.kotlin:kotlin-noarg-compiler-plugin-embeddable",
                        List.of("preset=jpa")));
        assertThat(result.jkBuild().build().kotlinPlugins()).isEqualTo(wanted);
        assertThat(result.jkBuild().build().kotlinc())
                .isEqualTo(KotlincConfig.of(
                        List.of("-Xjsr305=strict", "-api-version", "2.2"),
                        List.of("-Xjsr305=strict", "-api-version", "2.2")));
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(result.jkBuild()))
                        .build()
                        .kotlinPlugins())
                .isEqualTo(wanted);
        assertThat(TestImporters.messages(result))
                .noneMatch(m -> m.contains("compiler arguments"))
                .anyMatch(m -> m.startsWith("kotlin-maven-plugin <compilerPlugins> lombok: not imported"));
    }

    @Test
    void each_kotlin_execution_s_arguments_are_its_compile_s(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = plugin(tempDir, """
                <plugin>
                  <groupId>org.jetbrains.kotlin</groupId>
                  <artifactId>kotlin-maven-plugin</artifactId>
                  <version>2.4.21</version>
                  <configuration><javaParameters>true</javaParameters></configuration>
                  <executions>
                    <execution>
                      <id>compile</id><goals><goal>compile</goal></goals>
                      <configuration><args><arg>-Werror</arg></args><moduleName>odd</moduleName></configuration>
                    </execution>
                    <execution>
                      <id>test-compile</id><goals><goal>test-compile</goal></goals>
                      <configuration><args><arg>-opt-in=a.B</arg></args><languageVersion>1.8</languageVersion></configuration>
                    </execution>
                  </executions>
                </plugin>
                """, "");
        KotlincConfig kotlinc = result.jkBuild().build().kotlinc();
        assertThat(kotlinc.args()).containsExactly("-Werror", "-java-parameters");
        assertThat(kotlinc.forTests().args()).containsExactly("-opt-in=a.B", "-java-parameters");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("kotlin-maven-plugin compiler arguments -module-name odd: not imported"))
                .anyMatch(m -> m.startsWith("kotlin-maven-plugin compiler arguments -language-version 1.8: not"));
    }

    /** awaitility's Groovy and Scala modules: the version its library pins, below what jk compiles with. */
    @Test
    void groovy_and_scala_below_the_minimum_are_raised_and_named(@TempDir Path tempDir) throws Exception {
        Path project = tempDir.resolve("project");
        Files.createDirectories(project.resolve("src/main/scala"));
        Files.writeString(project.resolve("src/main/scala/A.scala"), "class A\n");
        Files.createDirectories(project.resolve("src/main/groovy"));
        Files.writeString(project.resolve("src/main/groovy/B.groovy"), "class B {}\n");
        PomImporter.Result result = plugin(
                tempDir,
                "",
                dependency("org.scala-lang", "scala-library", "2.13.13", "")
                        + dependency("org.apache.groovy", "groovy", "4.0.19", ""));
        JkBuild reparsed = JkBuildParser.parse(JkBuildRenderer.render(result.jkBuild()));
        assertThat(reparsed.project().groovy())
                .isEqualTo(result.jkBuild().project().groovy());
        assertThat(JkBuildRenderer.render(result.jkBuild())).contains("groovy   = \"6.0.2\"", "scala    = \"3.10.1\"");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("Groovy 4.0.19 is below JumpKick's minimum"))
                .anyMatch(m -> m.startsWith("Scala 2.13.13 is below JumpKick's minimum"));
    }

    @Test
    void a_module_only_an_inactive_profile_lists_is_a_row(@TempDir Path tempDir) throws Exception {
        for (String module : List.of("core", "osgi")) {
            Files.createDirectories(tempDir.resolve(module));
            Files.writeString(tempDir.resolve(module + "/pom.xml"), """
                    <project><modelVersion>4.0.0</modelVersion>
                      <parent><groupId>com.ex</groupId><artifactId>root</artifactId><version>1</version></parent>
                      <artifactId>%s</artifactId>
                      <build><plugins><plugin><artifactId>maven-surefire-plugin</artifactId><configuration>
                        <systemPropertyVariables><app.jar>${project.build.directory}/app.jar</app.jar></systemPropertyVariables>
                      </configuration></plugin></plugins></build>
                    </project>
                    """.formatted(module));
        }
        Files.writeString(tempDir.resolve("pom.xml"), """
                <project><modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId><artifactId>root</artifactId><version>1</version><packaging>pom</packaging>
                  <modules><module>core</module></modules>
                  <profiles><profile><id>osgi-tests</id><modules><module>osgi</module></modules></profile></profiles>
                </project>
                """);
        List<String> rows =
                TestImporters.offline(tempDir).importWorkspace(tempDir.resolve("pom.xml")).report().issues().stream()
                        .map(ImportReport.Issue::message)
                        .toList();
        assertThat(rows)
                .noneMatch(m -> m.contains("nothing to convert"))
                .contains("osgi: not a member of the workspace, listed only by inactive profile osgi-tests of root"
                        + " pom.xml (re-import with -P osgi-tests)")
                .anyMatch(m -> m.startsWith("core: maven-surefire-plugin system property app.jar is target/app.jar, a"
                        + " path of Maven's build directory"));
    }

    /** The quotes of an argLine hold one argument, as Surefire reads them. */
    @Test
    void a_quoted_argument_stays_one(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = surefire(tempDir, "<argLine>\"-Dname=a b\" -Dother='c d' -Xss2m</argLine>");
        assertThat(result.jkBuild().build().testJvm().jvmArgs()).containsExactly("-Dname=a b", "-Dother=c d", "-Xss2m");
    }

    @Test
    void where_the_tests_start_and_what_their_framework_is_told_is_carried_or_named(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = surefire(tempDir, """
                <workingDirectory>${project.basedir}/data</workingDirectory>
                <environmentVariables><DATA>${project.basedir}/h</DATA></environmentVariables>
                <properties>
                  <configurationParameters>
                    junit.jupiter.testinstance.lifecycle.default = per_class
                    junit.jupiter.execution.parallel.enabled = true
                  </configurationParameters>
                  <listener>a.Listener</listener>
                </properties>
                """);
        assertThat(result.jkBuild().build().testJvm().systemProperties())
                .containsEntry("junit.jupiter.testinstance.lifecycle.default", "per_class")
                .containsEntry("junit.jupiter.execution.parallel.enabled", "true");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <workingDirectory> data: not imported"))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <properties> listener: not imported"))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin environment variable DATA is written as h"));
    }

    /** gson runs JavaTimeTest a second time with a package open: the other tests keep it closed. */
    @Test
    void a_second_run_of_one_test_gives_the_others_nothing(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = plugin(tempDir, """
                <plugin>
                  <groupId>org.apache.maven.plugins</groupId>
                  <artifactId>maven-surefire-plugin</artifactId>
                  <version>3.5.2</version>
                  <configuration><argLine>-Xss2m</argLine></configuration>
                  <executions><execution>
                    <id>java-time-test</id><goals><goal>test</goal></goals>
                    <configuration><argLine>-Xmx1g</argLine><test>JavaTimeTest</test></configuration>
                  </execution></executions>
                </plugin>
                """, "");
        assertThat(result.jkBuild().build().testJvm().jvmArgs()).containsExactly("-Xss2m");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin execution java-time-test runs JavaTimeTest with"));
    }

    @Test
    void the_modules_own_directory_as_working_directory_is_no_row(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = surefire(tempDir, "<workingDirectory>${project.basedir}</workingDirectory>");
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("<workingDirectory>"));
    }

    private static PomImporter.Result surefire(Path tempDir, String configuration) throws Exception {
        return plugin(
                tempDir,
                """
                <plugin>
                  <groupId>org.apache.maven.plugins</groupId>
                  <artifactId>maven-surefire-plugin</artifactId>
                  <version>3.5.2</version>
                  <configuration>%s</configuration>
                </plugin>
                """.formatted(configuration),
                dependency("org.jmockit", "jmockit", "1.49", "<scope>test</scope>"));
    }

    private static void source(Path dir, String path, String text) throws Exception {
        Path file = dir.resolve("project").resolve(path);
        Files.createDirectories(file.getParent());
        Files.writeString(file, text);
    }

    private static String dependency(String group, String artifact, String version, String more) {
        return "<dependency><groupId>" + group + "</groupId><artifactId>" + artifact + "</artifactId><version>"
                + version + "</version>" + more + "</dependency>";
    }

    private static PomImporter.Result plugin(Path tempDir, String plugin, String dependencies) throws Exception {
        return TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>lib</artifactId>
                  <version>1.0.0</version>
                  <properties>
                    <jmockit>1.49</jmockit>
                    <late>-javaagent:${org.jmockit:jmockit:jar}</late>
                  </properties>
                  <dependencies>%s</dependencies>
                  <build><plugins>%s</plugins></build>
                </project>
                """.formatted(dependencies, plugin));
    }
}
