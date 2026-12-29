// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * What the import reads of a Gradle build is written or named: a build that imports green and ships
 * or tests something else is the import's worst answer.
 */
class GradleNothingDroppedTest {

    private static final String MAIN_AND_TEST = """
            {"name":"main","java":["src/main/java"],"resources":[],"kotlin":[],"groovy":["src/main/groovy"],"scala":["src/main/scala"]},
            {"name":"test","java":["src/test/java"],"resources":[],"kotlin":[],"groovy":["src/test/groovy"],"scala":["src/test/scala"]}""";

    private static GradleBuildImport.Result read(
            Path root, String plugins, String sets, String configurations, String more) {
        return GradleModelImporter.importModel(
                """
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":[%s],"pluginClasses":[],
                  "pluginVersions":{},"java":{"sourceCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
                  "sourceSets":[%s],"configurations":[%s],"tasks":[]%s}]}
                """.formatted(plugins, sets, configurations, more), root, RefreshVersions.NONE);
    }

    private static String declares(String configuration, String... coordinates) {
        StringBuilder out =
                new StringBuilder("{\"name\":\"" + configuration + "\",\"constraints\":[],\"dependencies\":[");
        for (int i = 0; i < coordinates.length; i++) {
            String[] c = coordinates[i].split(":", -1);
            out.append(i == 0 ? "" : ",")
                    .append(
                            "{\"kind\":\"module\",\"group\":\"%s\",\"artifact\":\"%s\",\"version\":\"%s\",\"excludes\":[]}"
                                    .formatted(c[0], c[1], c.length > 2 ? c[2] : ""));
        }
        return out + "]}";
    }

    private static List<String> rows(GradleBuildImport.Result r) {
        return r.report().issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static List<String> coordinates(JkBuild build, Scope scope) {
        return build.dependencies().of(scope).stream()
                .map((Dependency d) -> d.module() + ":" + d.version().raw())
                .toList();
    }

    private static void write(Path root, String file) throws Exception {
        Path at = root.resolve(file);
        Files.createDirectories(at.getParent());
        Files.writeString(at, "package a\n");
    }

    @Test
    void groovy_or_scala_of_the_tests_alone_is_no_compiler_of_the_module(@TempDir Path root) throws Exception {
        write(root, "src/main/java/a/A.java");
        write(root, "src/test/groovy/a/ASpec.groovy");
        write(root, "src/test/scala/a/ASuite.scala");
        String deps = declares(
                "testImplementation",
                "org.spockframework:spock-core:2.4-groovy-5.0",
                "org.scala-lang:scala3-library_3:3.7.0");
        String more = ",\"resolved\":[\"org.apache.groovy:groovy@5.0.2\",\"org.scala-lang:scala3-library_3@3.7.0\"]";

        GradleBuildImport.Result r = read(root, "\"java\",\"groovy\",\"scala\"", MAIN_AND_TEST, deps, more);

        assertThat(r.root().project().groovy()).as("its runtime would ship").isNull();
        assertThat(r.root().project().scala()).isNull();
        assertThat(r.root().project().java()).isEqualTo(21);
        assertThat(coordinates(r.root(), Scope.TEST))
                .containsExactly(
                        "org.spockframework:spock-core:2.4-groovy-5.0", "org.scala-lang:scala3-library_3:3.7.0");
        assertThat(r.report().issues()).isEmpty();

        write(root, "src/main/groovy/a/B.groovy");
        assertThat(Objects.requireNonNull(read(root, "\"java\",\"groovy\"", MAIN_AND_TEST, deps, more)
                                .root()
                                .project()
                                .groovy())
                        .raw())
                .isEqualTo("5.0.2");
    }

    /** junit-dataprovider's integration tests hold the Groovy: jk does not compile them, so it asks for none. */
    @Test
    void groovy_in_a_source_set_that_is_not_imported_asks_for_no_groovy(@TempDir Path root) throws Exception {
        write(root, "src/test/java/a/ATest.java");
        write(root, "integration/a/ASpec.groovy");
        String sets = MAIN_AND_TEST
                + ",{\"name\":\"integTest\",\"java\":[],\"resources\":[],\"kotlin\":[],\"groovy\":[\"integration\"],\"scala\":[]}";

        GradleBuildImport.Result r = read(
                root,
                "\"java\",\"groovy\"",
                sets,
                declares("integTestImplementation", "org.codehaus.groovy:groovy:3.0.25"),
                ",\"resolved\":[\"org.codehaus.groovy:groovy@3.0.25\"]");

        assertThat(rows(r)).noneMatch(m -> m.contains("Groovy")).anyMatch(m -> m.contains("integTest"));
    }

    @Test
    void the_spock_and_scalatest_of_an_older_groovy_and_scala_move_with_them(@TempDir Path root) throws Exception {
        write(root, "src/test/groovy/a/ASpec.groovy");
        write(root, "src/test/scala/a/ASuite.scala");
        String deps = declares(
                "testImplementation",
                "org.spockframework:spock-core:2.3-groovy-4.0",
                "org.spockframework:spock-tapestry:2.3-groovy-4.0",
                "org.apache.groovy:groovy-json:4.0.24",
                "org.scala-lang:scala-library:2.13.16",
                "org.scalatest:scalatest_2.13:3.2.19",
                "org.typelevel:cats-core_2.13:2.12.0",
                "org.junit.jupiter:junit-jupiter:5.12.2",
                "org.junit.platform:junit-platform-launcher:1.12.2");

        GradleBuildImport.Result r = read(
                root,
                "\"java\",\"groovy\",\"scala\"",
                MAIN_AND_TEST,
                deps,
                ",\"resolved\":[\"org.apache.groovy:groovy@4.0.24\",\"org.scala-lang:scala-library@2.13.16\"]");

        assertThat(coordinates(r.root(), Scope.TEST))
                .containsExactly(
                        "org.spockframework:spock-core:2.5-groovy-6.0",
                        "org.spockframework:spock-tapestry:2.3-groovy-4.0",
                        "org.apache.groovy:groovy-json:6.0.2",
                        "org.scala-lang:scala-library:3.10.1",
                        "org.scalatest:scalatest_3:3.2.19",
                        "org.typelevel:cats-core_2.13:2.12.0",
                        "org.junit.jupiter:junit-jupiter:5.14.4",
                        "org.junit.platform:junit-platform-launcher:1.14.4");
        assertThat(rows(r))
                .containsExactly(
                        "org.apache.groovy:groovy-json 4.0.24 raised to 6.0.2, the Groovy that compiles the tests",
                        "org.spockframework:spock-core 2.3-groovy-4.0 -> org.spockframework:spock-core 2.5-groovy-6.0:"
                                + " the release for Groovy 6.0.2",
                        "org.spockframework:spock-tapestry (Groovy 4.0): built for an older Groovy than the 6.0.2 written,"
                                + " and kept; replace each with its release for that one",
                        "org.junit.jupiter:junit-jupiter 5.12.2 -> 5.14.4, org.junit.platform:junit-platform-launcher"
                                + " 1.12.2 -> 1.14.4: the Spock written needs it",
                        "org.scala-lang:scala-library 2.13.16 raised to 3.10.1, the Scala that compiles the tests",
                        "org.scalatest:scalatest_2.13 3.2.19 -> org.scalatest:scalatest_3 3.2.19: the release for Scala"
                                + " 3.10.1",
                        "org.typelevel:cats-core_2.13 (Scala 2.13): built for an older Scala than the 3.10.1 written, and"
                                + " kept; replace each with its release for that one");
    }

    @Test
    void what_a_suite_reads_beside_its_own_folder_is_said(@TempDir Path root) throws Exception {
        write(root, "src/it/java/a/AIT.java");
        write(root, "common/a/Common.java");
        String sets = MAIN_AND_TEST
                + ",{\"name\":\"it\",\"java\":[\"src/it/java\",\"common\",\"none\"],\"resources\":[],\"kotlin\":[],\"groovy\":[],\"scala\":[]}";
        assertThat(rows(read(root, "\"java\"", sets, "", "")))
                .contains("source set it: common not imported: the suite is src/it/ alone; move what they hold there");
    }

    /** governator: Spock 1.1 brings groovy-all, which is none of the libraries that name the compiler. */
    @Test
    void a_spock_that_alone_names_the_tests_groovy_moves_to_the_release_for_jks(@TempDir Path root) throws Exception {
        write(root, "src/test/groovy/p/T.groovy");
        GradleBuildImport.Result r = read(
                root,
                "\"java\",\"groovy\"",
                MAIN_AND_TEST,
                declares("testImplementation", "org.spockframework:spock-core:1.1-groovy-2.4"),
                "");
        assertThat(coordinates(r.root(), Scope.TEST)).contains("org.spockframework:spock-core:2.5-groovy-6.0");
    }

    @Test
    void kotlin_test_is_the_library_of_the_framework_gradle_resolved(@TempDir Path root) {
        String kotlin = ",\"kotlinVersion\":\"2.4.10\",\"resolved\":[\"org.jetbrains.kotlin:kotlin-test@2.4.10\"%s]";
        String deps = declares("testImplementation", "org.jetbrains.kotlin:kotlin-test");
        for (String variant : List.of("-junit5", "-junit", "-testng")) {
            String more = kotlin.formatted(",\"org.jetbrains.kotlin:kotlin-test" + variant + "@2.4.10\"");
            GradleBuildImport.Result r = read(root, "\"org.jetbrains.kotlin.jvm\"", MAIN_AND_TEST, deps, more);
            assertThat(coordinates(r.root(), Scope.TEST))
                    .containsExactly("org.jetbrains.kotlin:kotlin-test" + variant + ":2.4.10");
        }
        assertThat(coordinates(
                        read(root, "\"org.jetbrains.kotlin.jvm\"", MAIN_AND_TEST, deps, kotlin.formatted(""))
                                .root(),
                        Scope.TEST))
                .containsExactly("org.jetbrains.kotlin:kotlin-test:2.4.10");
    }

    @Test
    void the_benchmarks_of_the_jmh_plugin_compile_with_the_tests_and_jmh(@TempDir Path root) throws Exception {
        write(root, "src/jmh/java/a/ABench.java");
        String sets = MAIN_AND_TEST + ",{\"name\":\"jmh\",\"java\":[\"src/jmh/java\"],\"resources\":[],\"kotlin\":[]}";
        String deps = declares(
                        "jmh",
                        "org.openjdk.jmh:jmh-core:1.37",
                        "org.openjdk.jmh:jmh-generator-bytecode:1.37",
                        "org.example:bench-data:1.0")
                + "," + declares("jmhAnnotationProcessor", "org.openjdk.jmh:jmh-generator-annprocess:1.37");

        GradleBuildImport.Result r = read(root, "\"java\"", sets, deps, "");

        assertThat(coordinates(r.root(), Scope.TEST))
                .containsExactly("org.openjdk.jmh:jmh-core:1.37", "org.example:bench-data:1.0");
        assertThat(coordinates(r.root(), Scope.TEST_PROCESSOR))
                .containsExactly("org.openjdk.jmh:jmh-generator-annprocess:1.37");
        assertThat(rows(r))
                .containsExactly(
                        "source set jmh: src/jmh is a test suite, compiled with the tests; jk test -s jmh runs it");
    }

    /** Named as the folder is, not as the source set. */
    @Test
    void a_source_set_with_capitals_is_the_suite_its_folder_names(@TempDir Path root) throws Exception {
        write(root, "src/integrationTest/java/a/AIT.java");
        String sets = MAIN_AND_TEST
                + ",{\"name\":\"it\",\"java\":[\"src/integrationTest/java\"],\"resources\":[],\"kotlin\":[]}";

        GradleBuildImport.Result r =
                read(root, "\"java\"", sets, declares("itImplementation", "org.example:it-data:1.0"), "");

        assertThat(coordinates(r.root(), Scope.TEST)).containsExactly("org.example:it-data:1.0");
        assertThat(rows(r))
                .containsExactly("source set it: src/integrationTest is a test suite, compiled with the tests;"
                        + " jk test -s integrationTest runs it");
    }

    @Test
    void a_folder_the_tests_read_too_is_no_suite(@TempDir Path root) throws Exception {
        write(root, "src/integrationTest/java/a/AIT.java");
        String sets = "{\"name\":\"main\",\"java\":[\"src/main/java\"],\"resources\":[],\"kotlin\":[]},"
                + "{\"name\":\"test\",\"java\":[\"src/test/java\",\"src/integrationTest/java\"],\"resources\":[],\"kotlin\":[]},"
                + "{\"name\":\"integrationTest\",\"java\":[\"src/integrationTest/java\"],\"resources\":[],\"kotlin\":[]}";

        GradleBuildImport.Result r = read(root, "\"java\"", sets, "", "");

        assertThat(r.root().build().testExtraSrc()).containsExactly("src/integrationTest/java");
        assertThat(rows(r))
                .contains("source set integrationTest has no jk equivalent; what source set test reads of it is"
                        + " compiled there")
                .noneMatch(m -> m.contains("jk test -s"));
    }

    @Test
    void the_folders_of_fixtures_and_of_tests_on_a_device_are_no_suites(@TempDir Path root) throws Exception {
        write(root, "src/androidTest/java/a/ATest.java");
        write(root, "src/testFixtures/java/a/Fixture.java");
        String sets = MAIN_AND_TEST
                + ",{\"name\":\"androidTest\",\"java\":[\"src/androidTest/java\"],\"resources\":[],\"kotlin\":[]}"
                + ",{\"name\":\"testFixtures\",\"java\":[\"src/testFixtures/java\"],\"resources\":[],\"kotlin\":[]}";

        GradleBuildImport.Result r = read(root, "\"java\"", sets, "", "");

        assertThat(rows(r))
                .contains("source set androidTest has no jk equivalent; sources not imported")
                .noneMatch(m -> m.contains("test suite"));
    }

    @Test
    void an_exclusion_of_the_dependency_management_plugin_holds_whatever_brings_its_library(@TempDir Path root) {
        GradleBuildImport.Result r = read(
                root,
                "\"java\"",
                MAIN_AND_TEST,
                declares("implementation", "org.example:lib:1.0"),
                ",\"managedExclusions\":{\"org.example:brought\":[\"org.example:noise\"]}");

        assertThat(r.root().dependencies().of(Scope.MANAGED))
                .extracting(d -> d.module(), d -> d.isPlatformManaged(), d -> d.exclusions())
                .containsExactly(tuple("org.example:brought", true, List.of("org.example:noise")));
        assertThat(JkBuildRenderer.render(r.root()))
                .contains("brought = { group = \"org.example\", exclude = [\"org.example:noise\"] }");
    }

    @Test
    void a_lint_turned_off_stays_off_where_warnings_are_errors(@TempDir Path root) {
        GradleBuildImport.Result r = read(
                root,
                "\"java\"",
                MAIN_AND_TEST,
                "",
                ",\"compilerArgs\":{\"compileJava\":[\"-Xlint:all\",\"-Xlint:-options\",\"-Werror\"],"
                        + "\"compileTestJava\":[\"-Xlint:all\",\"-Xlint:-options\",\"-Werror\"]}");
        assertThat(r.root().build().javac().args()).contains("-Xlint:all", "-Xlint:-options", "-Werror");
    }

    @Test
    void a_wars_name_web_application_and_added_files_are_written_or_said(@TempDir Path root) {
        GradleBuildImport.Result r = read(root, "\"java\",\"war\"", MAIN_AND_TEST, "", """
                ,"war":{"name":"site.war","webapp":"web"},
                 "copies":[{"task":"war","sourceSet":"main","expand":{},"expanded":[],"adds":["extra as extra/"],"other":[]}]""");
        assertThat(r.root().build().war()).isEqualTo(new BuildBlock.War("site", "web"));
        assertThat(rows(r))
                .containsExactly(
                        "war adds extra as extra/: not imported, so the war is without it; put what it must hold"
                                + " under the web application's directory");

        GradleBuildImport.Result plain = read(
                root,
                "\"java\",\"war\"",
                MAIN_AND_TEST,
                "",
                ",\"war\":{\"name\":\"g-1.0.war\",\"webapp\":\"src/main/webapp\"}");
        assertThat(plain.root().build().war()).isEqualTo(new BuildBlock.War(null, "src/main/webapp"));
        assertThat(rows(plain)).isEmpty();
    }

    /** bnd reads these to compute the headers and entries of the jar: written as they are, they say something false. */
    @Test
    void what_bnd_is_told_in_the_manifest_is_said_and_not_written(@TempDir Path root) {
        String manifest = ",\"manifest\":{\"Export-Package\":\"a.*\",\"-removeheaders\":\"Tool\",\"Built-By\":\"me\"}";
        GradleBuildImport.Result r = read(root, "\"java\",\"biz.aQute.bnd.builder\"", MAIN_AND_TEST, "", manifest);
        assertThat(r.root().manifest()).containsExactly(Map.entry("Built-By", "me"));
        assertThat(rows(r))
                .contains("bnd instructions Export-Package, -removeheaders: not imported; the jar is without the OSGi"
                        + " headers and the classes and files bnd adds to it");

        GradleBuildImport.Result plain = read(root, "\"java\"", MAIN_AND_TEST, "", manifest);
        assertThat(plain.root().manifest()).containsKeys("Export-Package", "-removeheaders", "Built-By");
    }

    @Test
    void an_empty_root_is_not_said_to_have_sources(@TempDir Path root) throws Exception {
        String model = """
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"sourceSets":[%s],"configurations":[],"tasks":[]},
                 {"path":":a","projectName":"a","dir":"a","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"sourceSets":[],"configurations":[],"tasks":[]}]}
                """.formatted(MAIN_AND_TEST);
        assertThat(rows(GradleModelImporter.importModel(model, root, RefreshVersions.NONE)))
                .noneMatch(m -> m.contains("root project"));
        write(root, "src/main/java/a/A.java");
        assertThat(rows(GradleModelImporter.importModel(model, root, RefreshVersions.NONE)))
                .contains("root project g has its own sources: not imported; move them into a module");
    }

    /** governator: {@code project(':a').sourceSets.test.output}, by the directories Gradle hands over. */
    @Test
    void the_output_of_another_projects_source_set_is_that_project(@TempDir Path root) {
        String model = """
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":[],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"sourceSets":[],"configurations":[],"tasks":[]},
                 {"path":":a","projectName":"a","dir":"a","buildDir":"build","group":"x","version":"1.0","plugins":["java"],
                  "pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"sourceSets":[],
                  "configurations":[],"tasks":[]},
                 {"path":":b","projectName":"b","dir":"b","buildDir":"build","group":"x","version":"1.0","plugins":["java"],
                  "pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"sourceSets":[],
                  "configurations":[{"name":"testImplementation","constraints":[],"dependencies":[
                    {"kind":"files","files":["a/build/classes/java/test","a/build/resources/test"]},
                    {"kind":"files","files":["a/build/classes/java/main"]},
                    {"kind":"files","files":["a/build/classes/java/jmh"]}]}],"tasks":[]}]}
                """;
        GradleBuildImport.Result r = GradleModelImporter.importModel(model, root, RefreshVersions.NONE);

        JkBuild b = Objects.requireNonNull(r.modules().get("b"));
        assertThat(b.dependencies().of(Scope.TEST))
                .allMatch(d -> d.isWorkspace() && Objects.equals(d.workspaceName(), "a"))
                .extracting(Dependency::isTestsKind)
                .containsExactly(true, false);
        assertThat(rows(r)).filteredOn(m -> m.contains("file dependency")).hasSize(1);
    }

    @Test
    void what_the_script_could_not_read_or_place_is_a_row(@TempDir Path root) {
        GradleBuildImport.Result r = read(root, "\"java\",\"ear\"", MAIN_AND_TEST, "", """
                ,"unread":[{"what":"the war task's settings","why":"NoSuchFieldException: War.x"}],
                 "notCarried":["the test task's enableAssertions = false"]""");
        assertThat(rows(r))
                .containsExactly(
                        "could not read the war task's settings (NoSuchFieldException: War.x), so it is not imported;"
                                + " compare it by hand",
                        "the test task's enableAssertions = false: not imported",
                        "Gradle plugin ear: not imported");
        GradleBuildImport.Result settings = GradleModelImporter.importModel("""
                {"gradle":"9.6.0","rootName":"g","settingsRepositories":[],"unread":[{"what":"the included builds","why":"X"}],"projects":[
                 {"path":":","projectName":"g","dir":"","group":"x","version":"1.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                  "bootBuildInfo":false,"repositories":[],"sourceSets":[],"configurations":[],"tasks":[]}]}
                """, root, RefreshVersions.NONE);
        assertThat(rows(settings))
                .containsExactly("could not read the included builds (X), so it is not imported; compare it by hand");
    }

    /** Every failure in the init script goes through its one catch, whose callers record it. */
    @Test
    void the_init_script_has_one_catch() throws Exception {
        String script;
        try (InputStream in = GradleModel.class.getResourceAsStream("jk-import-model.init.gradle")) {
            script = new String(Objects.requireNonNull(in).readAllBytes(), StandardCharsets.UTF_8);
        }
        assertThat(Pattern.compile("\\bcatch\\s*\\(").matcher(script).results()).hasSize(1);
        assertThat(script).doesNotContain("ignored");
        assertThat(script)
                .as("its maps are built by their first reader, and the projects of a parallel build read them at once")
                .doesNotContain("new JsonSlurper()");
    }
}
