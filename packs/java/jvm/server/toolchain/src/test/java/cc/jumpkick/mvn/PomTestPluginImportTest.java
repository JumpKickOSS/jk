// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Where Surefire, Failsafe, JaCoCo and the compiler's test source globs land: excluded groups in
 * suites that claim them, groups in a row, excludes in {@code exclude-classes} / {@code exclude-src}, everything jk has
 * no key for in a row that names the setting and its landing place.
 */
class PomTestPluginImportTest {

    @Test
    void surefire_excluded_groups_become_suites_and_the_rest_is_rows(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importFixture(tempDir, "plugins", "test-plugins-pom.xml");
        JkBuild build = result.jkBuild();
        List<String> messages = TestImporters.messages(result);

        assertThat(messages)
                .as("an include list has no suite to land in")
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <groups> fast, smoke: not imported"));

        assertThat(build.build().testJvm().jvmArgs())
                .as("the argLine minus the ${argLine} placeholder and the JaCoCo agent")
                .containsExactly("-Xmx1g", "-Dfile.encoding=UTF-8");
        assertThat(build.build().testJvm().systemProperties())
                .containsExactly(Map.entry("spring.profiles.active", "test"), Map.entry("java.awt.headless", "true"));
        assertThat(messages).noneMatch(m -> m.startsWith("maven-surefire-plugin <argLine>"));
        assertThat(messages).noneMatch(m -> m.startsWith("maven-surefire-plugin system properties"));
        assertThat(build.build().testExcludeClasses())
                .as("the file pattern becomes the class pattern Maven's runner skips")
                .containsExactly("*Slow*");
        assertThat(messages).noneMatch(m -> m.startsWith("maven-surefire-plugin <excludes>"));
        assertThat(build.build().testScan())
                .as("its own excludes replace Surefire's default **/*$* and keep its default includes;"
                        + " Failsafe's classes stay runnable beside them")
                .isEqualTo(new BuildBlock.TestScan(
                        List.of("Test*", "*Test", "*Tests", "*TestCase", "IT*", "*IT", "*ITCase"), true, false));
        assertThat(build.build().testSuites())
                .as("failsafe's default patterns are the integration suite's classes; an excluded group is a suite")
                .containsExactly(
                        Map.entry("integration", DeclaredSuite.ofClasses(List.of("IT*", "*IT", "*ITCase"))),
                        Map.entry("slow", DeclaredSuite.ofTags(List.of("slow"))));
        assertThat(messages).noneMatch(m -> m.startsWith("maven-failsafe-plugin runs"));
        assertThat(messages).noneMatch(m -> m.contains("src/integration/java"));
        assertThat(messages)
                .as("failsafe's argLine differs from surefire's, and [java.test] jvm-args is one list")
                .anyMatch(m -> m.startsWith("maven-failsafe-plugin <argLine> -Xmx2g:")
                        && m.contains("merge it into [java.test] jvm-args"));
        assertThat(messages).anyMatch(m -> m.startsWith("jacoco-maven-plugin:") && m.contains("jk test -T"));
        assertThat(messages).noneMatch(m -> m.contains("suite skipped"));
        assertThat(messages)
                .as("surefire, failsafe and jacoco each have their own rows, never the generic one")
                .noneMatch(m -> m.matches("[\\w.-]+ not imported(; declared by .*)?"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("[java.test]\nexclude-classes = [\"*Slow*\"]\n"
                        + "include-classes = [\"Test*\", \"*Test\", \"*Tests\", \"*TestCase\", \"IT*\", \"*IT\", \"*ITCase\"]\n"
                        + "nested-classes = true\n"
                        + "jvm-args = [\"-Xmx1g\", \"-Dfile.encoding=UTF-8\"]\n"
                        + "system-properties = { \"spring.profiles.active\" = \"test\", \"java.awt.headless\" = \"true\" }\n"
                        + "\n[java.test.suites.integration]\nclasses = [\"IT*\", \"*IT\", \"*ITCase\"]\n"
                        + "\n[test.suites.slow]\ntags = [\"slow\"]\n");
        JkBuild reparsed = JkBuildParser.parse(rendered);
        assertThat(reparsed.build().testExcludeClasses()).containsExactly("*Slow*");
        assertThat(reparsed.build().testScan()).isEqualTo(build.build().testScan());
        assertThat(reparsed.build().testJvm()).isEqualTo(build.build().testJvm());
        assertThat(reparsed.build().testSuites()).isEqualTo(build.build().testSuites());
    }

    /**
     * The jar lifecycle runs surefire and the jar plugin whether or not {@code <plugins>} lists
     * them, configured from {@code <pluginManagement>}; a parent that configures them there alone
     * still shapes the build.
     */
    @Test
    void plugin_management_alone_configures_the_lifecycle_bound_surefire_and_jar_plugins(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><pluginManagement><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <version>3.5.2</version>
                      <configuration>
                        <argLine>-Xmx1g</argLine>
                        <excludedGroups>slow</excludedGroups>
                      </configuration>
                    </plugin>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-jar-plugin</artifactId>
                      <version>3.4.2</version>
                      <configuration>
                        <archive><manifest><mainClass>com.ex.Main</mainClass></manifest></archive>
                      </configuration>
                    </plugin>
                  </plugins></pluginManagement></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        assertThat(build.build().testJvm().jvmArgs()).containsExactly("-Xmx1g");
        assertThat(build.build().testSuites())
                .containsExactly(Map.entry("slow", DeclaredSuite.ofTags(List.of("slow"))));
        assertThat(requireNonNull(build.application()).main()).isEqualTo("com.ex.Main");
    }

    @Test
    void a_tag_expression_and_a_skip_flag_are_rows(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <properties><skipTests>true</skipTests></properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration><groups>fast &amp; !flaky</groups></configuration>
                  </plugin></plugins></build>
                </project>
                """);
        List<String> messages = TestImporters.messages(result);
        assertThat(messages)
                .anyMatch(
                        m -> m.startsWith("maven-surefire-plugin <groups> fast & !flaky: tag expression not imported"));
        assertThat(messages).anyMatch(m -> m.contains("skipTests") && m.contains("suite skipped"));
        assertThat(JkBuildRenderer.render(result.jkBuild())).doesNotContain("[test]");
    }

    @Test
    void the_argline_property_counts_when_surefire_declares_none(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <properties><argLine>--enable-preview -XX:+UseZGC</argLine></properties>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                  </plugin></plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().testJvm().jvmArgs()).containsExactly("--enable-preview", "-XX:+UseZGC");
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.contains("<argLine>"));
    }

    /** guava-tests: the tests are in {@code test/}, which neither of jk's layouts takes for tests. */
    @Test
    void a_test_source_directory_no_layout_has_is_test_extra_src(@TempDir Path tempDir) throws Exception {
        Files.createDirectories(tempDir.resolve("project/test/com/ex"));
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build>
                    <sourceDirectory>src</sourceDirectory>
                    <testSourceDirectory>test</testSourceDirectory>
                  </build>
                </project>
                """);
        assertThat(result.jkBuild().build().testExtraSrc()).containsExactly("test");
        assertThat(JkBuildRenderer.render(result.jkBuild())).contains("extra-src = [\"test\"]");
    }

    /**
     * commons-io: Surefire forks a fresh JVM per class ({@code reuseForks} false) with an argLine
     * heap sized for one class; {@code [java.test] classes-per-jvm = 1} keeps both. In-process
     * ({@code forkCount} 0) there is no fork to renew.
     */
    @Test
    void reuse_forks_false_is_a_jvm_per_class(@TempDir Path tempDir) throws Exception {
        String pom = """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration>
                      <forkCount>FORKS</forkCount>
                      <reuseForks>false</reuseForks>
                      <argLine>-Xmx25M</argLine>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """;
        PomImporter.Result result = TestImporters.importXml(tempDir.resolve("a"), pom.replace("FORKS", "1"));
        assertThat(result.jkBuild().build().testJvm().classesPerJvm()).isEqualTo(1);
        assertThat(result.jkBuild().build().testJvm().jvmArgs()).containsExactly("-Xmx25M");
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("classes-per-jvm = 1\n");
        assertThat(JkBuildParser.parse(rendered).build().testJvm().classesPerJvm())
                .isEqualTo(1);
        assertThat(TestImporters.importXml(tempDir.resolve("b"), pom.replace("FORKS", "0"))
                        .jkBuild()
                        .build()
                        .testJvm()
                        .classesPerJvm())
                .isZero();
    }

    /**
     * The effective model interpolates {@code ${project.build.outputDirectory}} into this checkout's
     * absolute path; under the module it is written relative, since the test JVM runs in the module
     * directory. A path elsewhere stays as written, with a row.
     */
    @Test
    void a_system_property_path_under_the_module_is_written_relative(@TempDir Path tempDir) throws Exception {
        Path outside = tempDir.resolve("shared/test.conf").toAbsolutePath();
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration>
                      <systemPropertyVariables>
                        <java.util.logging.config.file>${project.build.outputDirectory}/logging.properties</java.util.logging.config.file>
                        <data.dir>${project.basedir}</data.dir>
                        <shared.conf>%s</shared.conf>
                        <mode>test</mode>
                      </systemPropertyVariables>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """.formatted(outside));

        assertThat(result.jkBuild().build().testJvm().systemProperties())
                .containsExactly(
                        Map.entry("java.util.logging.config.file", "target/classes/logging.properties"),
                        Map.entry("data.dir", "."),
                        Map.entry("mode", "test"));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin system property shared.conf names a path on this"
                        + " machine and is not imported"))
                .noneMatch(m -> m.contains(outside.toString()))
                .noneMatch(m -> m.contains("java.util.logging.config.file"))
                .noneMatch(m -> m.contains("data.dir"));
    }

    @Test
    void surefire_environment_variables_become_test_env(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration>
                      <environmentVariables>
                        <JAVA_HOME>${java.home}</JAVA_HOME>
                        <FOO_BAR>mapped-env-value</FOO_BAR>
                        <SPACED>value with a newline
                        </SPACED>
                        <DATA_DIR>${project.basedir}/data</DATA_DIR>
                      </environmentVariables>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().build().testEnv())
                .containsExactly(
                        new EnvDecl.Set("FOO_BAR", "mapped-env-value"),
                        new EnvDecl.Set("SPACED", "value with a newline"),
                        new EnvDecl.Set("DATA_DIR", "data"));
        assertThat(TestImporters.messages(result))
                .anyMatch(
                        m -> m.contains("environment variable JAVA_HOME") && m.contains("the JDK running the import"));
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains(
                        "env = [{ FOO_BAR = \"mapped-env-value\" }, { SPACED = \"value with a newline\" }, { DATA_DIR = \"data\" }]");
    }

    @Test
    void a_surefire_execution_running_its_own_includes_keeps_its_settings_out_of_test(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-surefire-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration>
                      <systemPropertyVariables><mode>test</mode></systemPropertyVariables>
                    </configuration>
                    <executions>
                      <execution>
                        <id>default-test</id>
                        <configuration><excludes><exclude>**/TestGlobalTags.java</exclude></excludes></configuration>
                      </execution>
                      <execution>
                        <id>check-top-level-tags-only</id>
                        <goals><goal>test</goal></goals>
                        <configuration>
                          <systemPropertyVariables><metrics.tags>myTag=myValue</metrics.tags></systemPropertyVariables>
                          <environmentVariables><tags>topLevel=topValue</tags></environmentVariables>
                          <includes><include>**/TestGlobalTags.java</include></includes>
                        </configuration>
                      </execution>
                    </executions>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().build().testJvm().systemProperties()).containsExactly(Map.entry("mode", "test"));
        assertThat(result.jkBuild().build().testEnv()).isEmpty();
        assertThat(result.jkBuild().build().testExcludeClasses()).containsExactly("TestGlobalTags");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.contains("execution check-top-level-tags-only runs **/TestGlobalTags.java"));
    }

    @Test
    void compiler_proc_none_becomes_a_javac_arg(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-compiler-plugin</artifactId>
                    <version>3.13.0</version>
                    <configuration><proc>none</proc></configuration>
                  </plugin></plugins></build>
                </project>
                """);

        assertThat(result.jkBuild().javac().args()).contains("-proc:none");
    }

    @Test
    void failsafe_includes_and_excludes_are_the_integration_suites_classes(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>svc</artifactId>
                  <version>1.0.0</version>
                  <build><plugins><plugin>
                    <groupId>org.apache.maven.plugins</groupId>
                    <artifactId>maven-failsafe-plugin</artifactId>
                    <version>3.5.2</version>
                    <configuration>
                      <includes>
                        <include>**/*IntegrationTest.java</include>
                        <include>com/ex/smoke/**/*.java, %regex[.*Flow.*]</include>
                      </includes>
                      <excludes><exclude>**/*SlowIntegrationTest.java</exclude></excludes>
                    </configuration>
                  </plugin></plugins></build>
                </project>
                """);
        List<String> messages = TestImporters.messages(result);

        assertThat(result.jkBuild().build().testSuites())
                .containsExactly(Map.entry(
                        "integration",
                        DeclaredSuite.ofClasses(
                                List.of("*IntegrationTest", "com.ex.smoke.*", "regex:.*Flow.*"),
                                List.of("*SlowIntegrationTest"))));
        assertThat(messages)
                .noneMatch(m -> m.startsWith("maven-failsafe-plugin <includes>"))
                .anyMatch(m -> m.startsWith("maven-failsafe-plugin <excludes> take the place of the default exclude"));
        assertThat(result.jkBuild().build().testExcludeClasses())
                .as("Failsafe's excludes narrow its own pass; they do not leave a class out of every suite")
                .isEmpty();
        assertThat(JkBuildRenderer.render(result.jkBuild()))
                .contains(
                        "\n[java.test.suites.integration]\nclasses = [\"*IntegrationTest\", \"com.ex.smoke.*\", \"regex:.*Flow.*\"]\n"
                                + "exclude-classes = [\"*SlowIntegrationTest\"]\n")
                .doesNotContain("\n[test]\n");
    }

    /**
     * guava's Surefire selection: an include of every class file and three regex
     * excludes, which replace Surefire's default exclude of nested classes. jk writes no include
     * (every class), the regexes as {@code regex:} patterns over the class name, and {@code
     * nested-classes}, so jk runs the classes Maven runs.
     */
    @Test
    void guavas_regex_excludes_and_include_everything_import_as_maven_runs_them(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.google.guava</groupId>
                  <artifactId>guava-tests</artifactId>
                  <version>33.5.0</version>
                  <properties><test.include>%regex[.*.class]</test.include></properties>
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <version>3.3.1</version>
                      <configuration>
                        <includes><include>${test.include}</include></includes>
                        <excludes>
                          <exclude>%regex[.*PackageSanityTests.*.class]</exclude>
                          <exclude>%regex[.*Tester.class]</exclude>
                          <exclude>%regex[.*[$]\\d+.class]</exclude>
                        </excludes>
                      </configuration>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        assertThat(build.build().testExcludeClasses())
                .containsExactly("regex:.*PackageSanityTests.*", "regex:.*Tester", "regex:.*[$]\\d+");
        assertThat(build.build().testScan()).isEqualTo(new BuildBlock.TestScan(List.of(), true, false));
        assertThat(TestImporters.messages(result))
                .noneMatch(m -> m.startsWith("maven-surefire-plugin <excludes>"))
                .noneMatch(m -> m.startsWith("maven-surefire-plugin <includes>"));
        JkBuild reparsed = JkBuildParser.parse(JkBuildRenderer.render(build));
        assertThat(reparsed.build().testExcludeClasses())
                .isEqualTo(build.build().testExcludeClasses());
        assertThat(reparsed.build().testScan()).isEqualTo(build.build().testScan());
    }

    @Test
    void surefire_includes_alone_keep_nested_classes_out(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>codec</artifactId>
                  <version>1.0.0</version>
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <version>3.5.2</version>
                      <configuration><includes><include>**/*Spec.java</include></includes></configuration>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        assertThat(result.jkBuild().build().testScan())
                .as("Surefire's default exclude of nested classes holds without excludes of the POM's own")
                .isEqualTo(new BuildBlock.TestScan(List.of("*Spec"), false, false));
        assertThat(result.jkBuild().build().testExcludeClasses()).isEmpty();
    }

    @Test
    void a_pom_without_includes_or_excludes_keeps_jks_defaults(@TempDir Path tempDir) throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>codec</artifactId>
                  <version>1.0.0</version>
                </project>
                """);
        assertThat(result.jkBuild().build().testScan()).isEqualTo(BuildBlock.TestScan.DEFAULT);
    }

    @Test
    void surefire_regexes_map_to_class_name_regexes() {
        assertThat(TestPlugins.regexPattern("%regex[.*Tester.class]")).isEqualTo("regex:.*Tester");
        assertThat(TestPlugins.regexPattern("%regex[.*[Cat|Dog].*Test.*]")).isEqualTo("regex:.*[Cat|Dog].*Test.*");
        assertThat(TestPlugins.regexPattern("%regex[com/acme/.*IT\\.class]")).isEqualTo("regex:com[.]acme[.].*IT");
        assertThat(TestPlugins.regexPattern("%regex[.*.class]")).isEqualTo("regex:.*");
        assertThat(TestPlugins.regexPattern("%regex[.*Slow]"))
                .as("Surefire matches a class file's path: without a suffix or a trailing .* it matches none")
                .isNull();
        assertThat(TestPlugins.regexPattern("%regex[(.class]")).isNull();
        assertThat(TestPlugins.everyClass("regex:.*")).isTrue();
        assertThat(TestPlugins.everyClass("*")).isTrue();
        assertThat(TestPlugins.everyClass("*Test")).isFalse();
    }

    @Test
    void surefire_file_patterns_map_to_class_patterns() {
        assertThat(TestPlugins.classPattern("**/*PerformanceTest.java")).isEqualTo("*PerformanceTest");
        assertThat(TestPlugins.classPattern("org/acme/**/*IT.class")).isEqualTo("org.acme.*IT");
        assertThat(TestPlugins.classPattern("%ant[**/Legacy*.java]")).isEqualTo("Legacy*");
        assertThat(TestPlugins.classPattern("%regex[.*Slow.*]")).isNull();
        assertThat(TestPlugins.classPattern("**/Test?.java")).isNull();
    }

    /** A path jk's own grammar would anchor or widen is a regex over the binary name. */
    @Test
    void a_surefire_pattern_with_directories_keeps_what_it_selects() {
        assertThat(TestPlugins.classPattern("**/perf/SlowTest.java")).isEqualTo("regex:(.*[.])?perf[.]SlowTest");
        assertThat(TestPlugins.classPattern("**/perf/**")).isEqualTo("regex:(.*[.])?perf[.].*");
        assertThat(TestPlugins.classPattern("org/acme/*IT.java")).isEqualTo("regex:org[.]acme[.][^.]*IT");
        assertThat(TestPlugins.classPattern("org/acme/FooIT.java")).isEqualTo("org.acme.FooIT");
        assertThat(TestPlugins.classPattern("org/acme/")).isEqualTo("org.acme.*");
        assertThat(TestPlugins.classPattern("**/*")).isEqualTo("*");
    }

    @Test
    void surefire_excludes_and_compiler_test_excludes_leave_classes_and_sources_out(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>codec</artifactId>
                  <version>1.0.0</version>
                  <build><plugins>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <version>3.14.0</version>
                      <configuration>
                        <testExcludes><testExclude>**/*Benchmark*</testExclude></testExcludes>
                        <excludes><exclude>**/package-info.java</exclude></excludes>
                      </configuration>
                    </plugin>
                    <plugin>
                      <groupId>org.apache.maven.plugins</groupId>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <version>3.5.2</version>
                      <configuration>
                        <includes><include>**/*Test.java</include></includes>
                        <excludes>
                          <exclude>**/*PerformanceTest.java</exclude>
                          <exclude>%regex[.*Flaky.*]</exclude>
                        </excludes>
                      </configuration>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        List<String> messages = TestImporters.messages(result);
        assertThat(build.build().testExcludeClasses()).containsExactly("*PerformanceTest", "regex:.*Flaky.*");
        assertThat(build.build().testScan()).isEqualTo(new BuildBlock.TestScan(List.of("*Test"), true, false));
        assertThat(build.build().testExcludeSrc()).containsExactly("**/*Benchmark*");
        assertThat(messages)
                .noneMatch(m -> m.startsWith("maven-surefire-plugin <excludes>"))
                .noneMatch(m -> m.startsWith("maven-surefire-plugin <includes>"))
                .noneMatch(m -> m.startsWith("maven-compiler-plugin <excludes>"))
                .noneMatch(m -> m.startsWith("maven-compiler-plugin <testExcludes>"));
        assertThat(build.build().sourceGlobs().exclude()).containsExactly("**/package-info.java");

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("[java.test]\nexclude-src = [\"**/*Benchmark*\"]\n"
                        + "exclude-classes = [\"*PerformanceTest\", \"regex:.*Flaky.*\"]\n"
                        + "include-classes = [\"*Test\"]\nnested-classes = true\n");
        JkBuild reparsed = JkBuildParser.parse(rendered);
        assertThat(reparsed.build().testExcludeClasses()).containsExactly("*PerformanceTest", "regex:.*Flaky.*");
        assertThat(reparsed.build().testScan()).isEqualTo(build.build().testScan());
        assertThat(reparsed.build().testExcludeSrc()).containsExactly("**/*Benchmark*");
        assertThat(rendered).contains("[java.build]\nexclude-src = [\"**/package-info.java\"]\n");
        assertThat(reparsed.build().sourceGlobs()).isEqualTo(build.build().sourceGlobs());
    }

    @Test
    void compiler_includes_and_excludes_become_source_globs(@TempDir Path tempDir) throws Exception {
        // guava-gwt's shape: the default-compile execution leaves a GWT entry point out of the
        // compile (it needs gwt-user, a test dependency), and the tests compile what testIncludes take.
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>gwt</artifactId>
                  <version>1.0.0</version>
                  <build><plugins>
                    <plugin>
                      <artifactId>maven-compiler-plugin</artifactId>
                      <configuration>
                        <includes><include>com/ex/**</include></includes>
                        <testIncludes><testInclude>**/*Test.java</testInclude></testIncludes>
                      </configuration>
                      <executions><execution>
                        <id>default-compile</id>
                        <configuration><excludes>
                          <exclude>**/ForceGuavaCompilation*</exclude>
                          <exclude>**/DummyJavadocClass*</exclude>
                        </excludes></configuration>
                      </execution></executions>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.startsWith("maven-compiler-plugin <"));
        assertThat(build.build().sourceGlobs())
                .isEqualTo(new BuildBlock.SourceGlobs(
                        List.of("com/ex/**"),
                        List.of("**/ForceGuavaCompilation*", "**/DummyJavadocClass*"),
                        List.of("**/*Test.java")));
        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains("[java.build]\ninclude-src = [\"com/ex/**\"]\n"
                        + "exclude-src = [\"**/ForceGuavaCompilation*\", \"**/DummyJavadocClass*\"]\n")
                .contains("[java.test]\ninclude-src = [\"**/*Test.java\"]\n");
        assertThat(JkBuildParser.parse(rendered).build().sourceGlobs())
                .isEqualTo(build.build().sourceGlobs());
    }

    @Test
    void surefire_classpath_dependency_excludes_become_test_exclude_dependencies(@TempDir Path tempDir)
            throws Exception {
        PomImporter.Result result = TestImporters.importXml(tempDir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>collector</artifactId>
                  <version>1.0.0</version>
                  <build><plugins>
                    <plugin>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <configuration>
                        <classpathDependencyExcludes>
                          <classpathDependencyExcludes>org.slf4j:slf4j-simple</classpathDependencyExcludes>
                          <classpathDependencyExclude>ch.qos.logback:logback-classic, log4j</classpathDependencyExclude>
                        </classpathDependencyExcludes>
                      </configuration>
                    </plugin>
                  </plugins></build>
                </project>
                """);
        JkBuild build = result.jkBuild();
        assertThat(build.build().testExcludeDependencies())
                .containsExactly("org.slf4j:slf4j-simple", "ch.qos.logback:logback-classic");
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("maven-surefire-plugin <classpathDependencyExcludes> log4j: not imported"));

        String rendered = JkBuildRenderer.render(build);
        assertThat(rendered)
                .contains(
                        "[java.test]\nexclude-dependencies = [\"org.slf4j:slf4j-simple\", \"ch.qos.logback:logback-classic\"]\n");
        assertThat(JkBuildParser.parse(rendered).build().testExcludeDependencies())
                .containsExactly("org.slf4j:slf4j-simple", "ch.qos.logback:logback-classic");
    }

    @Test
    void classpath_dependency_excludes_managed_in_a_parent_reach_the_module(@TempDir Path tempDir) throws Exception {
        Files.writeString(tempDir.resolve("pom.xml"), """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.ex</groupId>
                  <artifactId>parent</artifactId>
                  <version>1.0.0</version>
                  <packaging>pom</packaging>
                  <build><pluginManagement><plugins>
                    <plugin>
                      <artifactId>maven-surefire-plugin</artifactId>
                      <configuration>
                        <classpathDependencyExcludes>org.slf4j:slf4j-simple</classpathDependencyExcludes>
                      </configuration>
                    </plugin>
                  </plugins></pluginManagement></build>
                </project>
                """);
        Path pom = Files.createDirectories(tempDir.resolve("core")).resolve("pom.xml");
        Files.writeString(pom, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <parent>
                    <groupId>com.ex</groupId>
                    <artifactId>parent</artifactId>
                    <version>1.0.0</version>
                    <relativePath>../pom.xml</relativePath>
                  </parent>
                  <artifactId>core</artifactId>
                  <build><plugins>
                    <plugin><artifactId>maven-surefire-plugin</artifactId></plugin>
                  </plugins></build>
                </project>
                """);
        PomImporter.Result result = TestImporters.offline(tempDir).importFrom(pom);
        assertThat(result.jkBuild().build().testExcludeDependencies()).containsExactly("org.slf4j:slf4j-simple");
    }

    /**
     * The Quarkus quickstart shape: its {@code *IT} class extends the unit test and runs only under
     * a profile's Failsafe, so {@code mvn test} never runs it — and neither does {@code jk test}.
     */
    @Test
    void an_it_class_no_default_failsafe_runs_is_the_integration_suite(@TempDir Path tempDir) throws Exception {
        Path tests = Files.createDirectories(tempDir.resolve("project/src/test/java/org/acme"));
        Files.writeString(
                tests.resolve("GreetingResourceTest.java"), "package org.acme; class GreetingResourceTest {}\n");
        Files.writeString(tests.resolve("GreetingResourceIT.java"), "package org.acme; class GreetingResourceIT {}\n");
        PomImporter.Result result = TestImporters.importXml(tempDir, PROFILE_ONLY_FAILSAFE);
        assertThat(result.jkBuild().build().testSuites())
                .containsExactly(Map.entry("integration", DeclaredSuite.ofClasses(List.of("IT*", "*IT", "*ITCase"))));
        assertThat(TestImporters.messages(result))
                .anyMatch(m -> m.startsWith("IT*, *IT and *ITCase classes:") && m.contains("jk test -s integration"));
    }

    @Test
    void test_sources_without_an_it_class_get_no_integration_suite(@TempDir Path tempDir) throws Exception {
        Path tests = Files.createDirectories(tempDir.resolve("project/src/test/java/org/acme"));
        Files.writeString(
                tests.resolve("GreetingResourceTest.java"), "package org.acme; class GreetingResourceTest {}\n");
        PomImporter.Result result = TestImporters.importXml(tempDir, PROFILE_ONLY_FAILSAFE);
        assertThat(result.jkBuild().build().testSuites()).isEmpty();
        assertThat(TestImporters.messages(result)).noneMatch(m -> m.startsWith("IT*, *IT and *ITCase classes:"));
    }

    @Test
    void failsafes_default_includes_name_the_integration_classes() {
        assertThat(TestPlugins.integrationName("GreetingResourceIT.java")).isTrue();
        assertThat(TestPlugins.integrationName("ITGreeting.java")).isTrue();
        assertThat(TestPlugins.integrationName("GreetingITCase.kt")).isTrue();
        assertThat(TestPlugins.integrationName("GreetingResourceTest.java")).isFalse();
        assertThat(TestPlugins.integrationName("GreetingIT.properties")).isFalse();
    }

    private static final String PROFILE_ONLY_FAILSAFE = """
            <project xmlns="http://maven.apache.org/POM/4.0.0">
              <modelVersion>4.0.0</modelVersion>
              <groupId>org.acme</groupId>
              <artifactId>getting-started</artifactId>
              <version>1.0.0-SNAPSHOT</version>
              <profiles>
                <profile>
                  <id>native</id>
                  <build>
                    <plugins>
                      <plugin>
                        <artifactId>maven-failsafe-plugin</artifactId>
                        <version>3.5.4</version>
                      </plugin>
                    </plugins>
                  </build>
                </profile>
              </profiles>
            </project>
            """;
}
