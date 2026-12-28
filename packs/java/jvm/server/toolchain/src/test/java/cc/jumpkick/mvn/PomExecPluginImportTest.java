// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.mvn;

import static cc.jumpkick.mvn.TestImporters.messages;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.ValueSource;

/** {@code exec-maven-plugin} run on the classes after the compile, as {@code [java.transform]} entries. */
class PomExecPluginImportTest {

    @TempDir
    Path dir;

    /** HikariCP writes the bodies of its proxies with a class of its own, forked by the exec goal. */
    @Test
    void the_exec_goal_of_java_over_the_modules_own_class() throws Exception {
        PomImporter.Result result = imported(execution("", "compile", "exec", """
                <executable>java</executable>
                <arguments>
                  <argument>-Xmx64m</argument>
                  <argument>-cp</argument>
                  <argument>${project.build.outputDirectory}${path.separator}${maven.compile.classpath}</argument>
                  <argument>com.zaxxer.hikari.util.JavassistProxyFactory</argument>
                  <argument>${project.basedir}</argument>
                </arguments>
                """));

        assertThat(entries(result))
                .isEqualTo(Map.of(
                        "javassist-proxy-factory",
                        Map.of(
                                "main",
                                "com.zaxxer.hikari.util.JavassistProxyFactory",
                                "classpath",
                                "compile",
                                "jvm-args",
                                List.of("-Xmx64m"),
                                "args",
                                List.of("${module.dir}"))));
        assertThat(messages(result))
                .filteredOn(m -> m.contains("exec-maven-plugin"))
                .singleElement()
                .asString()
                .startsWith("exec-maven-plugin (exec) became [java.transform.javassist-proxy-factory]")
                .contains("in inputs");
        String rendered = JkBuildRenderer.render(result.jkBuild());
        assertThat(rendered).contains("[java.transform.javassist-proxy-factory]");
        assertThat(JkBuildParser.parse(rendered)
                        .pluginConfig("transformer")
                        .orElseThrow()
                        .entries())
                .containsKey("javassist-proxy-factory");
    }

    /** Joda-Time compiles its time zones into the classes, and writes no other argument than names. */
    @Test
    void the_java_goal_with_its_properties_and_the_files_its_arguments_name() throws Exception {
        write("src/main/java/org/joda/time/tz/src/africa");
        write("rules.txt");
        PomImporter.Result result = imported(execution("<id>compile-tzdb</id>", "compile", "java", """
                <mainClass>org.joda.time.tz.ZoneInfoCompiler</mainClass>
                <classpathScope>compile</classpathScope>
                <systemProperties>
                  <systemProperty><key>tz.Provider</key><value>org.joda.time.tz.UTCProvider</value></systemProperty>
                </systemProperties>
                <arguments>
                  <argument>-src</argument>
                  <argument>${project.build.sourceDirectory}/org/joda/time/tz/src</argument>
                  <argument>-dst</argument>
                  <argument>${project.build.outputDirectory}/org/joda/time/tz/data</argument>
                  <argument>--rules=rules.txt</argument>
                  <argument>africa</argument>
                </arguments>
                """));

        assertThat(entries(result))
                .isEqualTo(Map.of(
                        "compile-tzdb",
                        Map.of(
                                "main", "org.joda.time.tz.ZoneInfoCompiler",
                                "classpath", "compile",
                                "jvm-args", List.of("-Dtz.Provider=org.joda.time.tz.UTCProvider"),
                                "args",
                                        List.of(
                                                "-src",
                                                "${module.dir}/src/main/java/org/joda/time/tz/src",
                                                "-dst",
                                                "${classes}/org/joda/time/tz/data",
                                                "--rules=rules.txt",
                                                "africa"),
                                "inputs", List.of("src/main/java/org/joda/time/tz/src/**", "rules.txt"))));
        assertThat(messages(result)).contains("exec-maven-plugin (java) became [java.transform.compile-tzdb]");
        assertThat(result.jkBuild().mainClass())
                .as("the program of a build step is not the module's")
                .isNull();
    }

    @Test
    void executions_keep_mavens_order_and_the_one_left_keeps_its_row() throws Exception {
        PomImporter.Result result = imported(execution(
                        "<id>tests</id>",
                        "process-test-classes",
                        "java",
                        "<mainClass>a.T</mainClass>" + "<classpathScope>test</classpathScope>"
                                + classes("${project.build.testOutputDirectory}"))
                + execution("<id>later</id>", "process-classes", "java", "<mainClass>a.L</mainClass>" + CLASSES)
                + execution("<id>first</id>", "compile", "java", "<mainClass>a.F</mainClass>" + CLASSES)
                + execution("<id>odd</id>", "compile", "java", "<mainClass>a.O</mainClass><async>true</async>"));

        assertThat(entries(result)).containsOnlyKeys("first", "later", "tests");
        assertThat(List.copyOf(entries(result).keySet())).containsExactly("first", "later", "tests");
        assertThat(entries(result).get("later")).isEqualTo(Map.of("main", "a.L", "args", List.of("${classes}")));
        assertThat(entries(result).get("tests"))
                .isEqualTo(Map.of("main", "a.T", "classes", "test", "args", List.of("${classes}")));
        assertThat(messages(result)).anyMatch(m -> m.startsWith("exec-maven-plugin (java) runs after the compile"));
    }

    private static final String CLASSES = classes("${project.build.outputDirectory}");

    /** What is not understood to the last word is said as before, and no table is written. */
    @ParameterizedTest
    @ValueSource(
            strings = {
                "<mainClass>a.B</mainClass>",
                "<mainClass>${nowhere}</mainClass><arguments><argument>${project.build.outputDirectory}</argument></arguments>",
                "<mainClass>a.B</mainClass><killAfter>5</killAfter><arguments><argument>${project.basedir}</argument></arguments>",
                "<mainClass>a.B</mainClass><skip>true</skip><arguments><argument>${project.basedir}</argument></arguments>",
                "<mainClass>a.B</mainClass><arguments><argument>${project.basedir}</argument><argument>${project.build.directory}/docs</argument></arguments>",
                "<mainClass>a.B</mainClass><arguments><argument>${project.basedir}</argument><argument>${project.basedir}/none</argument></arguments>",
                "<mainClass>a.B</mainClass><arguments><argument>${project.basedir}</argument><argument>out/dir</argument></arguments>",
                "<mainClass>a.B</mainClass><arguments><argument>${project.build.testOutputDirectory}</argument></arguments>",
                "<mainClass>a.B</mainClass><classpathScope>test</classpathScope><arguments><argument>${project.basedir}</argument></arguments>",
            })
    void an_execution_not_understood_keeps_its_row(String config) throws Exception {
        PomImporter.Result result = imported(execution("", "compile", "java", config));

        assertThat(result.jkBuild().pluginConfig("transformer")).isEmpty();
        assertThat(messages(result))
                .filteredOn(m -> m.startsWith("exec-maven-plugin"))
                .singleElement()
                .asString()
                .contains("runs after the compile")
                .contains("[java.transform.<name>]");
    }

    @ParameterizedTest
    @ValueSource(
            strings = {
                "<executable>ant</executable>",
                "<executable>java</executable>",
                "<executable>java</executable><arguments><argument>-jar</argument><argument>x.jar</argument><argument>${project.basedir}</argument></arguments>",
                "<executable>java</executable><arguments><argument>-cp</argument><argument>/opt/x.jar</argument><argument>a.B</argument><argument>${project.basedir}</argument></arguments>",
                "<executable>java</executable><workingDirectory>${project.build.directory}</workingDirectory><arguments><argument>-cp</argument><classpath/><argument>a.B</argument><argument>${project.basedir}</argument></arguments>",
            })
    void a_program_not_understood_keeps_its_row(String config) throws Exception {
        PomImporter.Result result = imported(execution("", "process-classes", "exec", config));

        assertThat(result.jkBuild().pluginConfig("transformer")).isEmpty();
        assertThat(messages(result)).anyMatch(m -> m.startsWith("exec-maven-plugin (exec) runs after the compile"));
    }

    @Test
    void the_plugins_own_class_path_element_is_the_runtime_path() throws Exception {
        PomImporter.Result result = imported(execution("", "process-classes", "exec", """
                <executable>${java.home}/bin/java</executable>
                <workingDirectory>${project.basedir}</workingDirectory>
                <environmentVariables><MODE>fast</MODE></environmentVariables>
                <arguments><argument>-classpath</argument><classpath/><argument>a.b.TZWriter</argument>
                <argument>${project.basedir}/target/classes</argument></arguments>
                """));
        assertThat(entries(result))
                .isEqualTo(Map.of(
                        "tzwriter",
                        Map.of(
                                "main", "a.b.TZWriter",
                                "args", List.of("${classes}"),
                                "env", Map.of("MODE", "fast"))));
    }

    /** Joda-Time writes the whole configuration on the plugin; it is the execution's all the same. */
    @Test
    void a_configuration_on_the_plugin_is_its_executions_and_no_application() throws Exception {
        PomImporter.Result result = imported(
                "<execution><id>data</id><phase>compile</phase><goals><goal>java</goal></goals></execution>",
                "<configuration><mainClass>a.B</mainClass>" + CLASSES + "</configuration>");

        assertThat(entries(result)).containsOnlyKeys("data");
        assertThat(result.jkBuild().mainClass()).isNull();
    }

    private static Map<String, Map<String, Object>> entries(PomImporter.Result result) {
        return result.jkBuild().pluginConfig("transformer").orElseThrow().entries();
    }

    private static String classes(String dir) {
        return "<arguments><argument>" + dir + "</argument></arguments>";
    }

    private static String execution(String id, String phase, String goal, String config) {
        return "<execution>" + id + "<phase>" + phase + "</phase><goals><goal>" + goal
                + "</goal></goals><configuration>" + config + "</configuration></execution>";
    }

    private void write(String rel) throws Exception {
        Path file = dir.resolve("project").resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, "x");
    }

    private PomImporter.Result imported(String executions) throws Exception {
        return imported(executions, "");
    }

    private PomImporter.Result imported(String executions, String shared) throws Exception {
        return TestImporters.importXml(dir, """
                <project>
                  <modelVersion>4.0.0</modelVersion>
                  <groupId>com.acme</groupId>
                  <artifactId>app</artifactId>
                  <version>1.0</version>
                  <build><plugins><plugin>
                    <groupId>org.codehaus.mojo</groupId>
                    <artifactId>exec-maven-plugin</artifactId>
                    <version>3.1.1</version>
                    <executions>%s</executions>%s
                  </plugin></plugins></build>
                </project>
                """.formatted(executions, shared));
    }
}
