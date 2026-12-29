// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/** An imported Gradle build runs the processors of each compile's own path, and none that is on a class path alone. */
class GradleProcessorsTest {

    private static final String LOMBOK =
            "{\"kind\":\"module\",\"group\":\"org.projectlombok\",\"artifact\":\"lombok\",\"version\":\"1.18.42\"}";
    private static final String AUTO =
            "{\"kind\":\"module\",\"group\":\"com.google.auto.service\",\"artifact\":\"auto-service\",\"version\":\"1.1.1\"}";

    private static String compile(String set, String processors, String registers) {
        String task = set.equals("main") ? "compileJava" : "compileTestJava";
        return "{\"name\":\"" + set + "\",\"java\":[\"src/" + set
                + "/java\"],\"resources\":[],\"kotlin\":[],\"compile\":{\"task\":\""
                + task + "\",\"release\":21,\"args\":[],\"processors\":[" + processors + "],\"registers\":[" + registers
                + "]}}";
    }

    private static GradleBuildImport.Result read(Path root, String sets, String configurations) throws Exception {
        for (String set : List.of("main", "test")) {
            Path at = root.resolve("src/" + set + "/java/A.java");
            Files.createDirectories(Objects.requireNonNull(at.getParent()));
            Files.writeString(at, "class A {}\n");
        }
        return GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"p","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"p","dir":"","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],
                  "pluginVersions":{},"java":{"sourceCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
                  "sourceSets":[%s],"configurations":[%s],"tasks":[]}]}
                """.formatted(sets, configurations), root, RefreshVersions.NONE);
    }

    private static String configuration(String name, String dependencies) {
        return "{\"name\":\"" + name + "\",\"dependencies\":[" + dependencies + "],\"constraints\":[]}";
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static List<String> modules(JkBuild build, Scope scope) {
        return build.dependencies().of(scope).stream().map(Dependency::module).toList();
    }

    @Test
    void the_tests_run_their_own_path_and_not_the_main_sources(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(
                root,
                compile("main", LOMBOK, "") + "," + compile("test", AUTO, ""),
                configuration("annotationProcessor", LOMBOK) + "," + configuration("testAnnotationProcessor", AUTO));
        assertThat(modules(r.root(), Scope.PROCESSOR)).containsExactly("org.projectlombok:lombok");
        assertThat(modules(r.root(), Scope.TEST_PROCESSOR)).containsExactly("com.google.auto.service:auto-service");
        assertThat(r.root().dependencies().testProcessorsInherit()).isFalse();
        assertThat(JkBuildParser.parse(JkBuildRenderer.render(r.root())).dependencies())
                .isEqualTo(r.root().dependencies());
    }

    @Test
    void tests_that_run_all_the_main_sources_do_inherit_them(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(
                root,
                compile("main", LOMBOK, "") + "," + compile("test", LOMBOK, ""),
                configuration("annotationProcessor", LOMBOK));
        assertThat(r.root().dependencies().testProcessorsInherit()).isTrue();
        assertThat(modules(r.root(), Scope.TEST_PROCESSOR)).isEmpty();
    }

    @Test
    void a_processor_no_configuration_of_jk_s_names_is_written_from_the_path(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(
                root,
                compile("main", LOMBOK, "") + "," + compile("test", LOMBOK, ""),
                configuration("codegen", LOMBOK));
        assertThat(modules(r.root(), Scope.PROCESSOR)).containsExactly("org.projectlombok:lombok");
        assertThat(rows(r)).noneMatch(m -> m.contains("codegen"));
    }

    @Test
    void one_on_the_class_path_alone_is_left_alone_and_said(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(
                root,
                compile("main", "", "\"log4j-core-2.25.jar\"") + "," + compile("test", "", "\"log4j-core-2.25.jar\""),
                "");
        assertThat(r.root().build().javac().args()).containsExactly("-proc:none");
        assertThat(r.root().build().javac().forTests().args()).containsExactly("-proc:none");
        assertThat(rows(r)).anyMatch(m -> m.contains("log4j-core-2.25.jar") && m.contains("-proc:none"));
    }

    @Test
    void a_class_path_without_one_is_searched_as_ever(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r = read(root, compile("main", "", "") + "," + compile("test", "", ""), "");
        assertThat(r.root().build().javac().args()).isEmpty();
        assertThat(rows(r)).noneMatch(m -> m.contains("processor"));
    }

    @Test
    void what_kapt_runs_is_said(@TempDir Path root) throws Exception {
        GradleBuildImport.Result r =
                read(root, compile("main", AUTO, "") + "," + compile("test", AUTO, ""), configuration("kapt", AUTO));
        assertThat(modules(r.root(), Scope.PROCESSOR)).containsExactly("com.google.auto.service:auto-service");
        assertThat(rows(r)).anyMatch(m -> m.contains("kapt") && m.contains("com.google.auto.service:auto-service"));
    }

    /** zuul-processor: testAnnotationProcessor project(':zuul-processor'), beside Error Prone's. */
    @Test
    void a_module_whose_tests_run_its_own_processor_beside_others_is_said(@TempDir Path root) throws Exception {
        String own = "{\"kind\":\"project\",\"projectPath\":\":\"}";
        String said = "the tests run the module's own annotation processor in Gradle";
        assertThat(rows(read(root, compile("main", AUTO, "") + "," + compile("test", own, ""), "")))
                .anyMatch(m -> m.startsWith(said));
        GradleBuildImport.Result alone = read(root, compile("main", "", "") + "," + compile("test", own, ""), "");
        assertThat(rows(alone)).noneMatch(m -> m.startsWith(said));
        assertThat(alone.root().build().javac().forTests().args()).isEmpty();
    }

    /** project(path: ':a', configuration: 'tests'), a jar that ':a' packs from its test classes. */
    @Test
    void a_configuration_that_holds_a_modules_tests_is_its_tests_jar() {
        GradleBuildImport.Result r = GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"r","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"r","dir":"","group":"g","version":"1","plugins":[],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                 {"path":":a","projectName":"a","dir":"a","group":"g","version":"1","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                 {"path":":b","projectName":"b","dir":"b","group":"g","version":"1","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"configurations":[
                   {"name":"testImplementation","dependencies":[{"kind":"project","projectPath":":a","tests":true}],"constraints":[]}],
                  "tasks":[]}]}
                """, Path.of("/work/r"), RefreshVersions.NONE);
        assertThat(Objects.requireNonNull(r.modules().get("b")).dependencies().of(Scope.TEST))
                .singleElement()
                .satisfies(d -> {
                    assertThat(d.workspaceName()).isEqualTo("a");
                    assertThat(d.kind()).isEqualTo(DependencyKind.TESTS);
                });
    }

    /** eureka: its tests, and the main sources of the module that helps them. */
    @ParameterizedTest
    @CsvSource({"testImplementation, TEST", "implementation, MAIN"})
    void a_junit_below_the_floor_is_raised_as_it_is_from_maven(String configuration, Scope scope, @TempDir Path root)
            throws Exception {
        String junit =
                "{\"kind\":\"module\",\"group\":\"junit\",\"artifact\":\"junit\",\"version\":\"4.11\",\"excludes\":[\"org.hamcrest:hamcrest-core\"]}";
        GradleBuildImport.Result r = read(
                root, compile("main", "", "") + "," + compile("test", "", ""), configuration(configuration, junit));
        assertThat(r.root().dependencies().of(scope))
                .filteredOn(d -> d.module().equals("junit:junit"))
                .singleElement()
                .satisfies(d -> {
                    assertThat(d.version().raw()).isNotEqualTo("4.11");
                    assertThat(d.exclusions()).isNotEmpty();
                });
        assertThat(rows(r)).anyMatch(m -> m.contains("junit:junit") && m.contains("4.11"));
    }

    /** JenkinsPipelineUnit: the all-in-one jar is the Groovy of the build, and none is added beside it. */
    @Test
    void groovy_all_is_the_groovy_the_module_compiles_with(@TempDir Path root) throws Exception {
        String model = """
                {"gradle":"7.6","rootName":"p","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"p","dir":"","group":"x","version":"1.0","plugins":["java","groovy"],"pluginClasses":[],
                  "pluginVersions":{},"java":{"sourceCompatibility":"17"},"bootBuildInfo":false,"repositories":[],
                  "sourceSets":[{"name":"main","java":[],"resources":[],"kotlin":[],"groovy":["src/main/groovy"]}],
                  "configurations":[%s],"tasks":[]}]}
                """.formatted(
                        configuration(
                                "implementation",
                                "{\"kind\":\"module\",\"group\":\"org.codehaus.groovy\",\"artifact\":\"groovy-all\",\"version\":\"2.4.21\"}"));
        Path source = root.resolve("src/main/groovy/A.groovy");
        Files.createDirectories(Objects.requireNonNull(source.getParent()));
        Files.writeString(source, "class A {}\n");
        GradleBuildImport.Result r = GradleModelImporter.importModel(model, root, RefreshVersions.NONE);
        assertThat(rows(r))
                .noneMatch(m -> m.startsWith("groovy: no version found"))
                .anyMatch(m -> m.contains("groovy-all 2.4.21 raised to"));
        assertThat(modules(r.root(), Scope.MAIN)).containsExactly("org.apache.groovy:groovy-all");
    }
}
