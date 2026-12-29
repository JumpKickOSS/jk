// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.tuple;

import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.compat.JkBuildRenderer;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.NullnessConfig;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.LanguageCompiler;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

/**
 * The project model Gradle evaluates — every project, its configurations' declared dependencies,
 * its plugins and tasks — imports as a jk workspace: one manifest per module, sibling dependencies
 * as workspace edges, and what has no jk shape as a row naming it.
 */
class GradleModelImporterTest {

    /** A three-module build whose dependencies came through a version catalog, as Gradle reports them. */
    private static final String THREE_MODULES = """
            {"gradle":"9.5.1","rootName":"shop","settingsRepositories":[{"url":"https://repo.maven.apache.org/maven2/","name":"MavenRepo"}],
             "projects":[
              {"path":":","projectName":"shop","dir":"","group":"com.acme","version":"1.2.0","plugins":[],"pluginClasses":[],
               "pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],
               "tasks":[{"name":"release","type":"org.gradle.api.DefaultTask","group":"publishing"}]},
              {"path":":api","projectName":"api","dir":"api","group":"com.acme","version":"1.2.0",
               "plugins":["java","java-library"],"pluginClasses":[],"pluginVersions":{},
               "java":{"toolchain":21,"sourceCompatibility":"21","targetCompatibility":"21"},"bootBuildInfo":false,
               "repositories":[{"url":"https://repo.maven.apache.org/maven2/","name":"MavenRepo"},{"url":"https://maven.acme.example/releases/","name":"maven"},{"url":"file:/home/dev/.m2/repository/","name":"MavenLocal"}],
               "sourceSets":[{"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[],"compile":{"task":"compileJava","release":17,"args":[]}}],
               "configurations":[
                 {"name":"api","dependencies":[{"kind":"module","group":"com.google.guava","artifact":"guava","version":"33.4.8-jre","excludes":["com.google.code.findbugs:jsr305"]}],"constraints":[]},
                 {"name":"compileOnly","dependencies":[{"kind":"module","group":"org.projectlombok","artifact":"lombok","version":"1.18.42","excludes":[]}],"constraints":[]},
                 {"name":"annotationProcessor","dependencies":[{"kind":"module","group":"org.projectlombok","artifact":"lombok","version":"1.18.42","excludes":[]}],"constraints":[]},
                 {"name":"implementation","dependencies":[],"constraints":[{"module":"org.slf4j:slf4j-api","version":"2.0.17"}]},
                 {"name":"intTestImplementation","dependencies":[{"kind":"module","group":"org.testcontainers","artifact":"postgresql","version":"1.21.0","excludes":[]}],"constraints":[]}
               ],"tasks":[]},
              {"path":":core","projectName":"core","dir":"core","group":"com.acme","version":"1.2.0",
               "plugins":["java","org.jetbrains.kotlin.jvm"],"pluginClasses":["org.jetbrains.kotlin.gradle.plugin.KotlinPluginWrapper"],
               "pluginVersions":{"org.jetbrains.kotlin.jvm":"2.4.10"},"kotlinVersion":"2.4.10",
               "java":{"sourceCompatibility":"21","targetCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
               "configurations":[
                 {"name":"implementation","dependencies":[{"kind":"project","projectPath":":api"},{"kind":"module","group":"org.junit","artifact":"junit-bom","version":"6.1.3","category":"platform","excludes":[]}],"constraints":[]},
                 {"name":"testImplementation","dependencies":[{"kind":"module","group":"org.junit.jupiter","artifact":"junit-jupiter","version":"","excludes":[]}],"constraints":[]},
                 {"name":"testRuntimeOnly","dependencies":[{"kind":"module","group":"org.junit.platform","artifact":"junit-platform-launcher","version":"","excludes":[]}],"constraints":[]}
               ],"tasks":[{"name":"generateVersionFile","type":"org.gradle.api.tasks.Copy","group":""}]},
              {"path":":app","projectName":"app","dir":"app","group":"com.acme","version":"1.2.0",
               "plugins":["java","application"],"pluginClasses":[],"pluginVersions":{},"java":{"sourceCompatibility":"21","targetCompatibility":"21"},
               "mainClass":"com.acme.App","bootBuildInfo":false,"repositories":[],
               "configurations":[
                 {"name":"implementation","dependencies":[{"kind":"project","projectPath":":core"},{"kind":"module","group":"info.picocli","artifact":"picocli","version":"4.7.7","excludes":[]}],"constraints":[]},
                 {"name":"runtimeOnly","dependencies":[{"kind":"module","group":"ch.qos.logback","artifact":"logback-classic","version":"1.5.18","excludes":[]}],"constraints":[]}
               ],"tasks":[]}
             ]}
            """;

    @Test
    void every_project_is_a_workspace_module_and_the_root_names_them_in_path_order() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        JkBuild root = result.root();
        assertThat(root.project().name()).isEqualTo("shop");
        assertThat(root.project().group()).isEqualTo("com.acme");
        assertThat(root.project().version()).isEqualTo("1.2.0");
        assertThat(Objects.requireNonNull(root.workspace()).modules()).containsExactly("api", "app", "core");
        assertThat(result.modules().keySet()).containsExactly("api", "app", "core");
        assertThat(result.report().hasErrors())
                .as(messages(result.report()).toString())
                .isFalse();
    }

    @Test
    void configurations_land_in_the_table_that_means_the_same_thing() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        Dependency guava = only(api, Scope.MAIN);
        assertThat(guava.module()).isEqualTo("com.google.guava:guava");
        assertThat(guava.version().raw()).isEqualTo("33.4.8-jre");
        assertThat(guava.exclusions()).containsExactly("com.google.code.findbugs:jsr305");
        assertThat(only(api, Scope.PROVIDED).module()).isEqualTo("org.projectlombok:lombok");
        assertThat(only(api, Scope.PROCESSOR).module()).isEqualTo("org.projectlombok:lombok");
        Dependency managed = only(api, Scope.MANAGED);
        assertThat(managed.module()).isEqualTo("org.slf4j:slf4j-api");
        assertThat(managed.version().raw()).isEqualTo("2.0.17");

        JkBuild app = module(result, "app");
        assertThat(only(app, Scope.RUNTIME).module()).isEqualTo("ch.qos.logback:logback-classic");
        assertThat(Objects.requireNonNull(app.application()).main()).isEqualTo("com.acme.App");
    }

    @Test
    void a_project_dependency_is_a_workspace_edge_on_the_sibling() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        List<Dependency> coreMain = module(result, "core").dependencies().of(Scope.MAIN);
        assertThat(coreMain).hasSize(1);
        assertThat(coreMain.getFirst().isWorkspace()).isTrue();
        assertThat(coreMain.getFirst().library()).isEqualTo("api");
        assertThat(only(module(result, "core"), Scope.PLATFORM).module()).isEqualTo("org.junit:junit-bom");
        assertThat(module(result, "core").dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .containsExactly("org.junit.jupiter:junit-jupiter", "org.junit.platform:junit-platform-launcher");
        assertThat(module(result, "core").dependencies().of(Scope.TEST)).allMatch(Dependency::isPlatformManaged);

        List<Dependency> appMain = module(result, "app").dependencies().of(Scope.MAIN);
        assertThat(appMain).extracting(Dependency::library).containsExactly("core", "picocli");
        assertThat(appMain.getFirst().isWorkspace()).isTrue();
    }

    @Test
    void toolchain_release_and_kotlin_version_come_from_the_model() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        JkBuild api = module(result, "api");
        // A toolchain the host JDK compiles to with --release is a language level, not a JDK pin.
        assertThat(api.project().jdkMajor()).isZero();
        assertThat(result.root().project().jdkMajor()).isZero();
        assertThat(api.project().java()).isEqualTo(17);
        JkBuild core = module(result, "core");
        assertThat(Objects.requireNonNull(core.project().kotlin()).raw()).isEqualTo("2.4.10");
        assertThat(core.project().java()).isZero();
    }

    @Test
    void custom_tasks_and_configurations_are_rows_naming_them_not_errors() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);
        List<String> rows = messages(result.report());

        assertThat(rows)
                .anySatisfy(m -> assertThat(m).contains("task release (").contains("not translated"));
        assertThat(rows).anySatisfy(m -> assertThat(m).contains("core").contains("task generateVersionFile ("));
        assertThat(rows)
                .anySatisfy(m -> assertThat(m)
                        .contains("api")
                        .contains("configuration intTestImplementation has no jk table")
                        .contains("org.testcontainers:postgresql"));
        assertThat(result.report().hasErrors()).isFalse();
    }

    /** Central stays ahead of a repository the build asks after it, so that one is not asked for Central's. */
    @Test
    void a_repository_other_than_central_is_hoisted_onto_the_root_behind_central() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(result.root().repositories())
                .extracting(r -> r.url().toString())
                .containsExactly("https://repo.maven.apache.org/maven2/", "https://maven.acme.example/releases/");
        assertThat(result.root().repositories().get(1).name()).isEqualTo("repo1");
        assertThat(module(result, "api").repositories()).isEmpty();
        assertThat(messages(result.report())).anySatisfy(m -> assertThat(m).contains("mavenLocal()"));
        assertThat(result.machineCredentials()).isEmpty();
    }

    /**
     * A named repository keeps its name, its {@code content { includeGroup }} filter is its
     * {@code groups}, and a credential the build reads from an environment variable is a
     * {@code ~/.jk/config.toml} table naming the variable.
     */
    @Test
    void a_named_repository_keeps_its_name_groups_and_the_variable_its_credential_reads() {
        String model = THREE_MODULES.replace(
                "{\"url\":\"https://maven.acme.example/releases/\",\"name\":\"maven\"}",
                "{\"url\":\"https://gitlab.example/api/v4/projects/7/packages/maven\",\"name\":\"GitLab\","
                        + "\"groups\":[\"com.acme.internal\"],\"unmappedContent\":[\"com.other:lib\"],"
                        + "\"credential\":{\"kind\":\"header\",\"secretEnv\":\"ACME_PULL_TOKEN\"}}");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(result.root().repositories()).hasSize(2).last().satisfies(r -> {
            assertThat(r.name()).isEqualTo("gitlab");
            assertThat(r.url()).hasToString("https://gitlab.example/api/v4/projects/7/packages/maven/");
            assertThat(r.groups()).containsExactly("com.acme.internal");
            assertThat(r.credentialOpt()).isEmpty();
        });
        assertThat(result.machineCredentials()).singleElement().satisfies(t -> {
            assertThat(t.name()).isEqualTo("gitlab");
            assertThat(t.url()).hasToString("https://gitlab.example/api/v4/projects/7/packages/maven/");
            assertThat(t.credential()).containsExactly(Map.entry("token", "${env:ACME_PULL_TOKEN}"));
        });
        assertThat(messages(result.report()))
                .contains("gitlab: credential added to ~/.jk/config.toml", "on CI, set JK_REPO_<ID>_* for gitlab")
                .anySatisfy(m -> assertThat(m).contains("com.other:lib"));
    }

    /** {@code mavenContent { releasesOnly() }} is {@code snapshots = false}. */
    @Test
    void a_releases_only_repository_is_asked_for_no_snapshots() {
        String model = THREE_MODULES.replace(
                "{\"url\":\"https://maven.acme.example/releases/\",\"name\":\"maven\"}",
                "{\"url\":\"https://maven.acme.example/releases/\",\"name\":\"acme\",\"snapshots\":false,"
                        + "\"credential\":{\"kind\":\"header\",\"secretEnv\":\"ACME_TOKEN\"}}");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(result.root().repositories()).hasSize(2).last().satisfies(r -> {
            assertThat(r.releases()).isTrue();
            assertThat(r.snapshots()).isFalse();
        });
        assertThat(messages(result.report())).contains("on CI, set JK_REPO_<ID>_* for acme");
    }

    /** A credential no environment variable holds is a row asking for a login, and nothing is written for it. */
    @Test
    void a_credential_no_variable_holds_is_a_row_not_a_table() {
        String model = THREE_MODULES.replace(
                "{\"url\":\"https://maven.acme.example/releases/\",\"name\":\"maven\"}",
                "{\"url\":\"https://maven.acme.example/releases/\",\"name\":\"acme\","
                        + "\"credential\":{\"kind\":\"password\",\"username\":\"ci\"}}");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(result.machineCredentials()).isEmpty();
        assertThat(messages(result.report())).anySatisfy(m -> assertThat(m).contains("jk repo login acme"));
    }

    /** A BOM two configurations import is one platform row: jk's platform table serves every scope. */
    @Test
    void a_platform_two_configurations_import_is_one_row() {
        String model = THREE_MODULES.replace(
                "{\"name\":\"testImplementation\",\"dependencies\":[",
                "{\"name\":\"testImplementation\",\"dependencies\":[{\"kind\":\"module\",\"group\":\"org.junit\","
                        + "\"artifact\":\"junit-bom\",\"version\":\"6.1.3\",\"category\":\"platform\",\"excludes\":[]},");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(only(module(result, "core"), Scope.PLATFORM).module()).isEqualTo("org.junit:junit-bom");
    }

    /** A toolchain above the host JDK, or one naming a vendor, is a JDK the build needs: a `jdk` pin. */
    @Test
    void a_toolchain_the_host_cannot_stand_in_for_is_a_jdk_pin() {
        int above = Runtime.version().feature() + 1;
        String model = THREE_MODULES.replace("\"toolchain\":21,", "\"toolchain\":" + above + ",");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);
        assertThat(result.root().project().jdkMajor()).isEqualTo(above);
        assertThat(module(result, "api").project().jdkMajor())
                .as("inherited from the root")
                .isZero();

        String vendor = THREE_MODULES.replace("\"toolchain\":21,", "\"toolchain\":21,\"vendor\":\"GRAAL_VM\",");
        GradleBuildImport.Result graal =
                GradleModelImporter.importModel(vendor, Path.of("/tmp/shop"), RefreshVersions.NONE);
        assertThat(graal.root().project().jdkMajor()).isEqualTo(21);
    }

    /** A member does not repeat the `java` its workspace root declares. */
    @Test
    void a_member_inherits_the_roots_java_level() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        assertThat(result.root().project().java()).isEqualTo(21);
        assertThat(module(result, "app").project().java()).isZero();
        assertThat(module(result, "api").project().java()).isEqualTo(17);
    }

    /** The errorprone plugin's NullAway wiring, as Gradle hands it to javac. */
    private static final String NULLAWAY_ARGS = """
            "compilerArgs":{"compileJava":["-parameters","-Xplugin:ErrorProne -XepDisableAllChecks -Xep:NullAway:ERROR -XepOpt:NullAway:OnlyNullMarked=true -XepOpt:NullAway:JSpecifyMode=true","-XDcompilePolicy=simple","--should-stop=ifError=FLOW","-XDaddTypeAnnotationsToSymbol=true","--release","17"],
                            "compileTestJava":["-parameters"]},
            """;

    private static final String ERRORPRONE_CONFIGURATION = """
            {"name":"errorprone","dependencies":[{"kind":"module","group":"com.google.errorprone","artifact":"error_prone_core","version":"2.50.0","excludes":[]},{"kind":"module","group":"com.uber.nullaway","artifact":"nullaway","version":"0.14.2","excludes":[]}],"constraints":[]},
            """;

    /** javac arguments land in [java.javac] args, and NullAway run alone through Error Prone becomes [java.nullness]. */
    @Test
    void compiler_args_are_javac_args_and_nullaway_through_error_prone_is_nullness() {
        String model = THREE_MODULES
                .replace(
                        "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                        NULLAWAY_ARGS.strip() + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org")
                .replace("{\"name\":\"api\",", ERRORPRONE_CONFIGURATION.strip() + "{\"name\":\"api\",");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        assertThat(api.build().javac().args()).containsExactly("-parameters");
        assertThat(api.build().javac().test())
                .as("compile-test runs the same args once the wiring is gone")
                .isNull();
        NullnessConfig nullness = Objects.requireNonNull(api.build().nullness());
        assertThat(nullness.include()).isEmpty();
        assertThat(nullness.severity()).isEqualTo(NullnessConfig.Severity.ERROR);
        assertThat(nullness.tests()).isFalse();
        assertThat(api.dependencies().of(Scope.PROCESSOR))
                .extracting(Dependency::module)
                .containsExactly("org.projectlombok:lombok");
    }

    /** Error Prone running a check beside NullAway keeps its plugin argument and its jars; no [java.nullness]. */
    @Test
    void error_prone_running_other_checks_keeps_its_wiring() {
        String model = THREE_MODULES
                .replace(
                        "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                        NULLAWAY_ARGS
                                        .strip()
                                        .replace(
                                                "-Xep:NullAway:ERROR", "-Xep:NullAway:ERROR -Xep:MissingOverride:ERROR")
                                + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org")
                .replace("{\"name\":\"api\",", ERRORPRONE_CONFIGURATION.strip() + "{\"name\":\"api\",");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().nullness()).isNull();
        assertThat(api.build().javac().args())
                .anySatisfy(a -> assertThat(a).startsWith("-Xplugin:ErrorProne").contains("-Xep:MissingOverride:ERROR"))
                .contains("-parameters", "-XDcompilePolicy=simple")
                .doesNotContain("--release", "17");
        assertThat(api.dependencies().of(Scope.PROCESSOR))
                .extracting(Dependency::module)
                .contains("com.google.errorprone:error_prone_core", "com.uber.nullaway:nullaway");
    }

    /** JSpecify and an @NullMarked package with no checker is a row suggesting [java.nullness]. */
    @Test
    void jspecify_and_null_marked_packages_without_a_checker_suggest_nullness(@TempDir Path root) throws Exception {
        Path info = root.resolve("api/src/main/java/com/acme/api/package-info.java");
        Files.createDirectories(info.getParent());
        Files.writeString(info, "@NullMarked\npackage com.acme.api;\n\nimport org.jspecify.annotations.NullMarked;\n");
        String model = THREE_MODULES.replace(
                "{\"name\":\"api\",\"dependencies\":[",
                "{\"name\":\"api\",\"dependencies\":[{\"kind\":\"module\",\"group\":\"org.jspecify\","
                        + "\"artifact\":\"jspecify\",\"version\":\"1.0.1\",\"excludes\":[]},");

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, root, RefreshVersions.NONE);

        assertThat(messages(result.report()))
                .anySatisfy(
                        m -> assertThat(m)
                                .isEqualTo(
                                        "api: @NullMarked code but no null checker; add [java.nullness] include = [] to check it"));
        assertThat(messages(GradleModelImporter.importModel(THREE_MODULES, root, RefreshVersions.NONE)
                        .report()))
                .as("no JSpecify, no row")
                .noneSatisfy(m -> assertThat(m).contains("[java.nullness]"));
    }

    /** Without the errorprone plugin the arguments are only [java.javac] args, and the tool jars stay out. */
    @Test
    void compiler_args_without_error_prone_are_only_javac_args() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"compilerArgs\":{\"compileJava\":[\"-parameters\",\"-Xlint:all\"],\"compileTestJava\":[\"-parameters\"]},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().javac().args()).containsExactly("-parameters", "-Xlint:all");
        assertThat(Objects.requireNonNull(api.build().javac().test()).args()).containsExactly("-parameters");
        assertThat(api.build().nullness()).isNull();
    }

    /** The test task's JVM arguments and system properties are [java.test] jvm-args and system-properties. */
    @Test
    void the_test_tasks_jvm_settings_are_the_test_jvm() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"test\":{\"systemProperties\":{\"user.timezone\":\"America/Denver\"},"
                        + "\"jvmArgs\":[\"--enable-native-access=ALL-UNNAMED\"]},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().testJvm().jvmArgs()).containsExactly("--enable-native-access=ALL-UNNAMED");
        assertThat(api.build().testJvm().systemProperties())
                .containsExactly(Map.entry("user.timezone", "America/Denver"));
    }

    /**
     * The arguments a test task's argument providers give (mockito-errorprone's --add-exports) are
     * in its jvmArgs; those naming a path on the importing machine are a warning, never written.
     */
    @Test
    void provider_jvm_args_naming_a_machine_path_are_reported_not_imported() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"test\":{\"systemProperties\":{},"
                        + "\"jvmArgs\":[\"--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED\"],"
                        + "\"machineJvmArgs\":[\"-javaagent:/home/u/.gradle/caches/agent.jar\"]},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        assertThat(api.build().testJvm().jvmArgs())
                .containsExactly("--add-exports=jdk.compiler/com.sun.tools.javac.api=ALL-UNNAMED");
        assertThat(messages(result.report()))
                .anySatisfy(m -> assertThat(m)
                        .contains("-javaagent:/home/u/.gradle/caches/agent.jar")
                        .contains("not imported"));
    }

    /**
     * Gradle evaluates {@code systemProperty("bff.rootDir", rootDir)} to this machine's checkout: it is
     * written from the module, where jk starts the test JVM. A path outside the checkout is a row.
     */
    @Test
    void test_task_paths_in_the_checkout_are_relative_and_others_are_reported() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"test\":{\"systemProperties\":{\"root\":\"/work/shop\",\"data\":\"/work/shop/data/x.json\","
                        + "\"url\":\"https://h/work/shop\",\"api\":\"/api/v1\",\"near\":\"/work/other/x\"},"
                        + "\"jvmArgs\":[\"-Dconf=/work/shop/conf\",\"-Dother=/work/other/y\"],"
                        + "\"machineJvmArgs\":[\"-javaagent:/work/shop/tools/agent.jar=x\"]},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/work/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        assertThat(api.build().testJvm().systemProperties())
                .containsOnly(
                        Map.entry("root", ".."),
                        Map.entry("data", "../data/x.json"),
                        Map.entry("url", "https://h/work/shop"),
                        Map.entry("api", "/api/v1"));
        assertThat(api.build().testJvm().jvmArgs())
                .containsExactly("-Dconf=../conf", "-javaagent:../tools/agent.jar=x");
        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("system property near names a path on this machine"))
                .anyMatch(m -> m.contains("-Dother=/work/other/y") && m.contains("not imported"));
    }

    /**
     * junit-pioneer: the JaCoCo plugin's agent and a --patch-module naming Gradle's classes are not
     * written, nor a javac argument with this checkout's path; all but the agent are rows.
     */
    @Test
    void arguments_that_load_what_gradle_built_are_reported_not_imported() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"buildDir\":\"build\",\"test\":{\"systemProperties\":{},"
                        + "\"jvmArgs\":[\"--add-opens=java.base/java.util=m\",\"--patch-module=m=/work/shop/api/build/classes\"],"
                        + "\"filters\":[\"*Tests\"],"
                        + "\"machineJvmArgs\":[\"-javaagent:/work/shop/api/build/tmp/jacocoagent.jar=x\"]},"
                        + "\"compilerArgs\":{\"compileJava\":[\"-Xlint:all\"],"
                        + "\"compileTestJava\":[\"-Xlint:all\",\"--patch-module\",\"m=/work/shop/api/build/classes\"]},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/work/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        assertThat(api.build().testJvm().jvmArgs()).containsExactly("--add-opens=java.base/java.util=m");
        assertThat(JkBuildRenderer.render(api)).contains("-Xlint:all").doesNotContain("patch-module", "/work/");
        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("--patch-module=m=build/classes") && m.contains("not imported"))
                .anyMatch(m -> m.contains("javac arguments --patch-module m=/work/shop/api/build/classes"))
                .anyMatch(m -> m.contains("test filter *Tests: not imported"))
                .noneMatch(m -> m.contains("jacocoagent"));
    }

    /** junit-pioneer: under -Werror a processor javac finds on the class path fails what Gradle compiles. */
    @Test
    void a_compile_whose_warnings_are_errors_looks_for_no_processor_gradle_does_not() {
        String model = """
                {"gradle":"8.6","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["java"],
                   "compilerArgs":{"compileJava":["-Xlint:all"],"compileTestJava":["-Xlint:all","-Werror"]},
                   "configurations":[{"name":"PROCESSOR","dependencies":[
                     {"kind":"module","group":"org.x","artifact":"lib","version":"1"}],"constraints":[]}],
                   "tasks":[]}]}
                """;
        JkBuild none = GradleModelImporter.importModel(
                        model.replace("PROCESSOR", "implementation"), Path.of("/work/m"), RefreshVersions.NONE)
                .root();
        JkBuild declared = GradleModelImporter.importModel(
                        model.replace("PROCESSOR", "annotationProcessor"), Path.of("/work/m"), RefreshVersions.NONE)
                .root();

        assertThat(none.build().javac().args()).containsExactly("-Xlint:all");
        assertThat(none.build().javac().forTests().args()).containsExactly("-Xlint:all", "-Werror", "-proc:none");
        assertThat(declared.build().javac().forTests().args()).containsExactly("-Xlint:all", "-Werror");
    }

    /**
     * junit-pioneer's jacksonImplementation: a configuration of the build's own that a class path
     * extends is written to the scope it reaches; one that reaches none stays a row.
     */
    @Test
    void a_configuration_of_the_builds_own_has_the_scope_it_feeds() {
        String own = "{\"name\":\"%s\",\"feeds\":\"%s\",\"dependencies\":[{\"kind\":\"module\",\"group\":\"org.own\","
                + "\"artifact\":\"%s\",\"version\":\"1\",\"excludes\":[]}],\"constraints\":[]},";
        String model = THREE_MODULES.replace(
                "{\"name\":\"intTestImplementation\"",
                own.formatted("suites", "test", "agent")
                        + own.formatted("jacksonImplementation", "provided", "feature")
                        + own.formatted("shaded", "main", "shaded")
                        + own.formatted("agents", "test", "agent")
                        + "{\"name\":\"intTestImplementation\"");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);
        JkBuild.Dependencies deps = module(result, "api").dependencies();

        assertThat(deps.of(Scope.PROVIDED)).extracting(Dependency::module).contains("org.own:feature");
        assertThat(deps.of(Scope.MAIN)).extracting(Dependency::module).contains("org.own:shaded");
        assertThat(deps.of(Scope.TEST)).extracting(Dependency::module).containsOnlyOnce("org.own:agent");
        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("configuration jacksonImplementation is not published with the library"))
                .anyMatch(m -> m.contains("configuration intTestImplementation has no jk table"))
                .noneMatch(m -> m.contains("collides"))
                .noneMatch(m -> m.contains("configuration shaded") || m.contains("configuration agents"));
    }

    /**
     * java-jwt's src/jmh: jk compiles a src/<name> that holds sources with the tests, so the source
     * set's dependencies are the tests' and the row says how it runs, not that it was left out.
     */
    @Test
    void a_source_set_jk_compiles_as_a_suite_brings_its_dependencies(@TempDir Path tmp) throws Exception {
        Path bench = Files.createDirectories(tmp.resolve("api/src/bench/java"));
        Files.writeString(bench.resolve("DbTest.java"), "class DbTest {}\n");
        String model = THREE_MODULES
                .replace("intTestImplementation", "benchImplementation")
                .replace(
                        "\"sourceSets\":[{\"name\":\"main\"",
                        "\"sourceSets\":[{\"name\":\"bench\",\"java\":[\"src/bench/java\"],\"resources\":[],\"kotlin\":[]},"
                                + "{\"name\":\"main\"")
                .replaceFirst(
                        "\"sourceSets\"",
                        "\"compilerArgs\":{\"compileJava\":[\"-Werror\"],\"compileTestJava\":[\"-Xlint:all\",\"-Werror\"]},\"sourceSets\"");

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, tmp, RefreshVersions.NONE);

        assertThat(module(result, "api").dependencies().of(Scope.TEST))
                .extracting(Dependency::module)
                .contains("org.testcontainers:postgresql");
        assertThat(module(result, "api").build().javac().args()).contains("-Werror");
        assertThat(module(result, "api").build().javac().forTests().args()).containsExactly("-Xlint:all");
        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("source set bench: src/bench is a test suite"))
                .anyMatch(m -> m.contains("compileTestJava's -Werror is not imported"))
                .noneMatch(m -> m.contains("benchImplementation has no jk table"));
    }

    /** An included build's modules are not here: each is a row, and so is a library this build takes from one. */
    @Test
    void an_included_build_is_reported() {
        String model = THREE_MODULES
                .replace(
                        "\"projects\":[\n",
                        "\"includedBuilds\":[{\"name\":\"tools\",\"dir\":\"../tools\"}],\"projects\":[\n")
                .replace(
                        "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                        "\"fromIncluded\":[\"com.google.guava:guava\"],"
                                + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/work/shop"), RefreshVersions.NONE);

        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("includeBuild ../tools: not imported"))
                .anyMatch(m -> m.contains("com.google.guava:guava is built by an included build"));
    }

    /**
     * jk locks kotlin-stdlib at the compiler's version: a compiler older than the library Gradle
     * resolved is written as that one, below jk's oldest or not, and any other is the build's own.
     */
    @ParameterizedTest
    @CsvSource({"2.4.10,2.4.21,2.4.21", "2.3.0,2.4.21,2.4.21", "2.3.0,2.3.0,2.4.10", "2.4.21,2.4.21,2.4.21"})
    void kotlin_is_no_older_than_the_library_gradle_resolved(String plugin, String library, String wrote) {
        String model = """
                {"gradle":"9.5.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["org.jetbrains.kotlin.jvm"],
                   "pluginVersions":{"org.jetbrains.kotlin.jvm":"PLUGIN"},"kotlinVersion":"PLUGIN",
                   "resolved":["org.jetbrains.kotlin:kotlin-stdlib@LIBRARY","org.x:lib@3.1"],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.x","artifact":"lib","version":"3.1"}],"constraints":[]}],
                   "tasks":[]}]}
                """.replace("PLUGIN", plugin).replace("LIBRARY", library);

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/work/m"), RefreshVersions.NONE);

        assertThat(Objects.requireNonNull(result.root().project().kotlin()).raw())
                .isEqualTo(wrote);
        assertThat(messages(result.report()).stream().filter(m -> m.contains("wrote kotlin = \"" + wrote + "\"")))
                .hasSize(plugin.equals(wrote) ? 0 : 1);
    }

    /**
     * mockito-kotlin: the Kotlin plugin gives a version-less kotlin-stdlib its own version, and a
     * plugin may give any library one. Without a BOM to manage it, what Gradle resolved is written.
     */
    @Test
    void a_versionless_library_no_bom_manages_takes_the_version_gradle_resolved() {
        String model = """
                {"gradle":"9.5.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["org.jetbrains.kotlin.jvm"],
                   "pluginVersions":{"org.jetbrains.kotlin.jvm":"2.4.10"},"kotlinVersion":"2.4.10",
                   "resolved":["org.jetbrains.kotlin:kotlin-stdlib@2.4.10","org.x:lib@3.1"],"supplied":[SUPPLIED],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.jetbrains.kotlin","artifact":"kotlin-stdlib","version":""},
                     {"kind":"module","group":"org.x","artifact":"lib","version":""}PLATFORM],"constraints":[]}],
                   "tasks":[]}]}
                """;
        String bom =
                ",{\"kind\":\"module\",\"group\":\"org.x\",\"artifact\":\"bom\",\"version\":\"3\",\"category\":\"platform\"}";

        JkBuild plain = GradleModelImporter.importModel(
                        model.replace("PLATFORM", "").replace("SUPPLIED", ""), Path.of("/work/m"), RefreshVersions.NONE)
                .root();
        JkBuild managed = GradleModelImporter.importModel(
                        model.replace("PLATFORM", bom).replace("SUPPLIED", "\"org.x:lib@3.1\""),
                        Path.of("/work/m"),
                        RefreshVersions.NONE)
                .root();

        assertThat(plain.dependencies().byScope().get(Scope.MAIN))
                .extracting(d -> d.version().raw())
                .containsExactly("2.4.10", "3.1");
        assertThat(managed.dependencies().byScope().get(Scope.MAIN))
                .extracting(Dependency::module, Dependency::isPlatformManaged)
                .containsExactly(tuple("org.jetbrains.kotlin:kotlin-stdlib", false), tuple("org.x:lib", true));
    }

    /**
     * An enforced platform beside Boot's holds its whole family in Gradle, and a project the module
     * uses may raise a library past the module's platform. jk takes the highest a platform gives, so
     * each library the two differ on is a managed entry; one that only the tests have newer is not.
     */
    @Test
    void a_library_gradle_runs_at_another_version_than_the_highest_of_its_platforms_is_managed() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["java"],
                   "resolved":["j:core@2.18","j:databind@2.18","x:raised@4","x:same@1","x:tests@6","x:tests@5"],
                   "running":["x:tests@5"],
                   "supplied":["j:core@2.18","j:core@2.19","j:databind@2.18","j:databind@2.19","x:raised@3","x:same@1",
                     "x:tests@5","x:nowhere@1"],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"x","artifact":"boot","version":"1","category":"platform"},
                     {"kind":"module","group":"j","artifact":"bom","version":"2.18","category":"enforced-platform"},
                     {"kind":"module","group":"j","artifact":"databind","version":""}],"constraints":[]}],
                   "tasks":[]}]}
                """, Path.of("/work/m"), RefreshVersions.NONE);

        assertThat(result.root().dependencies().of(Scope.MANAGED))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly("j:core:2.18", "x:raised:4");
        assertThat(result.root().dependencies().of(Scope.MAIN))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly("j:databind:2.18");
        assertThat(messages(result.report()))
                .contains("Gradle takes j:core 2.18, x:raised 4, which is not the version of the build's platforms jk"
                        + " would take (the highest): written to [java.managed-dependencies]");
    }

    /** Gradle's tests run with Logback again where starter-test brings the starter the program excludes it under. */
    @Test
    void what_a_test_dependency_brings_past_an_exclusion_of_the_program_is_the_tests() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel("""
                {"gradle":"9.5.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["java"],
                   "resolved":["b:logging@3"],"supplied":["b:logging@3"],"testsReach":["b:logging@3","b:other@2"],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"b","artifact":"boot","version":"3","category":"platform"}],"constraints":[]}],
                   "tasks":[]}]}
                """, Path.of("/work/m"), RefreshVersions.NONE);

        assertThat(result.root().dependencies().of(Scope.TEST))
                .extracting(Dependency::module, Dependency::isPlatformManaged)
                .containsExactly(tuple("b:logging", true), tuple("b:other", false));
        assertThat(messages(result.report()))
                .anyMatch(m -> m.contains("b:logging 3, b:other 2 went to" + " [java.test-dependencies]"));
    }

    /**
     * Gradle's {@code compileOnly} takes nothing off the runtime class path, as jk's provided table
     * does: what another dependency brings there, a library or a project, is a plain dependency.
     */
    @Test
    void a_compile_only_dependency_the_program_runs_with_is_a_plain_one() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel("""
                {"gradle":"9.2.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":[],"configurations":[],"tasks":[]},
                  {"path":":core","projectName":"core","dir":"core","group":"g","version":"1","plugins":["java"],"configurations":[],"tasks":[]},
                  {"path":":spi","projectName":"spi","dir":"spi","group":"g","version":"1","plugins":["java"],"configurations":[],"tasks":[]},
                  {"path":":app","projectName":"app","dir":"app","group":"g","version":"1","plugins":["java"],
                   "shipped":[":core","org.x:brought","org.x:direct"],
                   "configurations":[{"name":"compileOnly","dependencies":[
                     {"kind":"project","projectPath":":core","excludes":[]},
                     {"kind":"project","projectPath":":spi","excludes":[]},
                     {"kind":"module","group":"org.x","artifact":"brought","version":"1.0","excludes":[]},
                     {"kind":"module","group":"org.x","artifact":"direct","version":"1.0","excludes":[]},
                     {"kind":"module","group":"org.x","artifact":"container","version":"1.0","excludes":[]}],"constraints":[]},
                    {"name":"runtimeOnly","dependencies":[
                     {"kind":"module","group":"org.x","artifact":"direct","version":"1.0","excludes":[]}],"constraints":[]}],
                   "tasks":[]}]}
                """, Path.of("/work/m"), RefreshVersions.NONE);

        JkBuild app = requireNonNull(result.modules().get("app"));
        assertThat(app.dependencies().of(Scope.MAIN))
                .extracting(Dependency::library)
                .containsExactly("core", "brought");
        assertThat(app.dependencies().of(Scope.PROVIDED))
                .extracting(Dependency::library)
                .containsExactly("spi", "direct", "container");
        assertThat(app.dependencies().of(Scope.RUNTIME))
                .extracting(Dependency::library)
                .containsExactly("direct");
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .anyMatch(m -> m.contains("compileOnly core, org.x:brought went to [java.dependencies]"));
    }

    /**
     * start.spring.io's war: Gradle leaves out of the war all that {@code providedRuntime} brings, also what
     * a starter brings too, and {@code compileOnly} is in neither the war nor what Boot runs.
     */
    @Test
    void what_a_boot_war_leaves_out_is_provided_and_compile_only_is_the_compilers() {
        JkBuild build = GradleModelImporter.importModel("""
                {"gradle":"9.7.1","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1",
                   "plugins":["java","war","org.springframework.boot","io.spring.dependency-management"],
                   "pluginVersions":{"org.springframework.boot":"4.2.1"},
                   "springBootBom":"org.springframework.boot:spring-boot-dependencies:4.2.1",
                   "leftOut":["org.springframework.boot:spring-boot-tomcat:4.2.1:managed","org.x:both:1.2"],
                   "configurations":[
                     {"name":"providedRuntime","dependencies":[
                       {"kind":"module","group":"org.springframework.boot","artifact":"spring-boot-starter-tomcat-runtime"}],"constraints":[]},
                     {"name":"compileOnly","dependencies":[
                       {"kind":"module","group":"org.projectlombok","artifact":"lombok"},
                       {"kind":"module","group":"org.x","artifact":"both","version":"1.2"}],"constraints":[]}],
                   "tasks":[]}]}
                """, Path.of("/work/m"), RefreshVersions.NONE)
                .root();

        assertThat(build.dependencies().of(Scope.PROVIDED))
                .extracting(Dependency::name, Dependency::isPlatformManaged, Dependency::optional)
                .containsExactlyInAnyOrder(
                        tuple("spring-boot-starter-tomcat-runtime", true, false),
                        tuple("spring-boot-tomcat", true, false),
                        tuple("lombok", true, true),
                        tuple("both", false, false));
    }

    /** concurrency-limits: a dependencies.lock holds spring-test 6.+ at a version that is not the newest. */
    @Test
    void a_dynamic_version_is_written_as_the_one_gradle_resolved() {
        JkBuild build = GradleModelImporter.importModel("""
                {"gradle":"8.6","rootName":"m","projects":[
                  {"path":":","projectName":"m","dir":"","group":"g","version":"1","plugins":["java"],
                   "resolved":["org.x:lib@6.1.5"],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.x","artifact":"lib","version":"6.+"}],"constraints":[]}],
                   "tasks":[]}]}
                """, Path.of("/work/m"), RefreshVersions.NONE)
                .root();

        assertThat(build.dependencies().byScope().get(Scope.MAIN))
                .extracting(d -> d.version().raw())
                .containsExactly("6.1.5");
    }

    /**
     * mockito-core: the test task's include patterns are [java.test] include-classes, a test
     * classpath holding the project's own jar in place of its classes is on-jar, and the jar task's
     * excludes are [java.jar] exclude, so the tests see what Gradle's tests see.
     */
    @Test
    void the_test_tasks_includes_its_jar_classpath_and_the_jar_excludes_are_imported() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"test\":{\"systemProperties\":{},\"jvmArgs\":[],\"includes\":[\"**/*Test.class\"],"
                        + "\"excludes\":[\"**/*Slow*.class\"],\"readsJar\":true},"
                        + "\"jarExcludes\":[\"org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class\"],"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().testScan()).isEqualTo(new BuildBlock.TestScan(List.of("*Test"), false, true));
        assertThat(api.build().testExcludeClasses()).containsExactly("*Slow*");
        assertThat(api.build().jarExclude())
                .containsExactly("org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class");
        String rendered = JkBuildRenderer.render(api);
        assertThat(rendered)
                .contains("include-classes = [\"*Test\"]\non-jar = true\n")
                .contains(
                        "\n[java.jar]\nexclude = [\"org/mockito/internal/creation/bytebuddy/inject/MockMethodDispatcher.class\"]\n");
        JkBuild reparsed = JkBuildParser.parse(rendered);
        assertThat(reparsed.build().testScan()).isEqualTo(api.build().testScan());
        assertThat(reparsed.build().jarExclude()).isEqualTo(api.build().jarExclude());
        JkBuild plain = module(
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");
        assertThat(plain.build().testScan()).isEqualTo(BuildBlock.TestScan.DEFAULT);
        assertThat(plain.build().jarExclude()).isEmpty();
    }

    /**
     * A source set's Java include and exclude patterns are [java.build] / [java.test] include-src and
     * exclude-src: the sources Gradle's compile leaves out are the ones jk's leaves out.
     */
    @Test
    void the_source_sets_java_patterns_are_include_src_and_exclude_src() {
        String model = THREE_MODULES.replace(
                "\"sourceSets\":[{\"name\":\"main\",\"java\":[\"src/main/java\"],\"resources\":[\"src/main/resources\"],\"kotlin\":[],\"compile\":{\"task\":\"compileJava\",\"release\":17,\"args\":[]}}]",
                "\"sourceSets\":[{\"name\":\"main\",\"java\":[\"src/main/java\"],\"resources\":[\"src/main/resources\"],\"kotlin\":[],"
                        + "\"javaExcludes\":[\"**/Force*\",\"com/acme/internal/\"]},"
                        + "{\"name\":\"test\",\"java\":[\"src/test/java\"],\"resources\":[],\"kotlin\":[],"
                        + "\"javaIncludes\":[\"**/*Test.java\"],\"javaExcludes\":[\"**/Slow*\"]}]");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().sourceGlobs())
                .isEqualTo(new BuildBlock.SourceGlobs(
                        List.of(), List.of("**/Force*", "com/acme/internal/"), List.of("**/*Test.java")));
        assertThat(api.build().testExcludeSrc()).containsExactly("**/Slow*");
        JkBuild reparsed = JkBuildParser.parse(JkBuildRenderer.render(api));
        assertThat(reparsed.build().sourceGlobs()).isEqualTo(api.build().sourceGlobs());
        assertThat(reparsed.build().testExcludeSrc()).isEqualTo(api.build().testExcludeSrc());
        JkBuild plain = module(
                GradleModelImporter.importModel(THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");
        assertThat(plain.build().sourceGlobs()).isEqualTo(BuildBlock.SourceGlobs.DEFAULT);
    }

    /** The test task's forkEvery is [java.test] classes-per-jvm: a fresh JVM after that many classes. */
    @Test
    void the_test_tasks_fork_every_is_classes_per_jvm() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"test\":{\"systemProperties\":{},\"jvmArgs\":[],\"forkEvery\":1},"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        JkBuild api = module(GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE), "api");

        assertThat(api.build().testJvm().classesPerJvm()).isEqualTo(1);
        assertThat(module(
                                GradleModelImporter.importModel(
                                        THREE_MODULES, Path.of("/tmp/shop"), RefreshVersions.NONE),
                                "api")
                        .build()
                        .testJvm()
                        .classesPerJvm())
                .as("no forkEvery, no limit")
                .isZero();
    }

    /** A module is named by the artifact it publishes, siblings follow, and the POM's name and description come along. */
    @Test
    void a_module_is_named_by_its_published_artifact_id() {
        String model = THREE_MODULES.replace(
                "\"repositories\":[{\"url\":\"https://repo.maven.apache.org",
                "\"archivesName\":\"shop-api\",\"publications\":[{\"name\":\"library\",\"groupId\":\"com.acme\","
                        + "\"artifactId\":\"shop-api\",\"pomName\":\"Shop API\",\"pomDescription\":\"The shop's API.\"}],"
                        + "\"repositories\":[{\"url\":\"https://repo.maven.apache.org");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);
        JkBuild api = module(result, "api");

        assertThat(api.project().name()).isEqualTo("shop-api");
        assertThat(api.project().description()).isEqualTo("The shop's API.");
        assertThat(Objects.requireNonNull(api.publish()).name()).isEqualTo("Shop API");
        assertThat(module(result, "core")
                        .dependencies()
                        .of(Scope.MAIN)
                        .getFirst()
                        .library())
                .isEqualTo("shop-api");
        assertThat(Objects.requireNonNull(result.root().workspace()).modules()).containsExactly("api", "app", "core");
    }

    /** A module on a Kotlin below jk's floor imports at the floor, with a row saying so. */
    @Test
    void a_kotlin_below_jks_floor_comes_out_at_the_floor_with_a_row() {
        String model = THREE_MODULES.replace("\"kotlinVersion\":\"2.4.10\"", "\"kotlinVersion\":\"2.2.21\"");

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/shop"), RefreshVersions.NONE);

        JkBuild core = module(result, "core");
        assertThat(Objects.requireNonNull(core.project().kotlin()).raw()).isEqualTo(LanguageCompiler.KOTLIN.floor());
        assertThat(result.report().issues())
                .extracting(ImportReport.Issue::message)
                .anySatisfy(m -> assertThat(m).contains("Kotlin 2.2.21 is below JumpKick's minimum"));
    }

    @Test
    void a_single_project_build_imports_as_one_manifest() {
        String single = """
                {"gradle":"9.5.1","rootName":"widget","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"widget","dir":"","group":"com.acme","version":"0.1.0","plugins":["java"],
                   "pluginClasses":[],"pluginVersions":{},"java":{"sourceCompatibility":"25","targetCompatibility":"25"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[{"kind":"module","group":"com.google.guava","artifact":"guava","version":"33.4.8-jre","excludes":[]}],"constraints":[]}],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(single, Path.of("/tmp/widget"), RefreshVersions.NONE);

        assertThat(result.modules()).isEmpty();
        assertThat(result.root().isWorkspaceRoot()).isFalse();
        assertThat(result.root().project().name()).isEqualTo("widget");
        assertThat(only(result.root(), Scope.MAIN).module()).isEqualTo("com.google.guava:guava");
    }

    @Test
    void same_artifact_from_two_groups_keeps_both_edges_under_distinct_handles() {
        String twoUtils = """
                {"gradle":"9.5.1","rootName":"widget","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"widget","dir":"","group":"com.acme","version":"0.1.0","plugins":["java"],
                   "pluginClasses":[],"pluginVersions":{},"java":{"sourceCompatibility":"25","targetCompatibility":"25"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"com.acme","artifact":"util","version":"1.0.0","excludes":[]},
                     {"kind":"module","group":"org.other","artifact":"util","version":"2.0.0","excludes":[]}],"constraints":[]}],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(twoUtils, Path.of("/tmp/widget"), RefreshVersions.NONE);

        assertThat(result.root().dependencies().of(Scope.MAIN))
                .extracting(Dependency::library, Dependency::module)
                .containsExactly(tuple("util", "com.acme:util"), tuple("util-2", "org.other:util"));
        JkBuild reparsed = JkBuildParser.parse(JkBuildRenderer.render(result.root()));
        assertThat(reparsed.dependencies().of(Scope.MAIN))
                .extracting(Dependency::module)
                .containsExactlyInAnyOrder("com.acme:util", "org.other:util");
        assertThat(messages(result.report())).anyMatch(m -> m.contains("org.other:util written as util-2"));
    }

    @Test
    void shadow_relocations_on_a_library_model_are_reported() {
        String shaded = """
                {"gradle":"9.5.1","rootName":"lucene9-shaded","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"lucene9-shaded","dir":"","group":"org.demo","version":"2.1.0",
                   "plugins":["java-library","com.gradleup.shadow"],"pluginClasses":["com.github.jengelman.gradle.plugins.shadow.ShadowPlugin"],
                   "pluginVersions":{"com.gradleup.shadow":"9.0.0"},"java":{"sourceCompatibility":"25","targetCompatibility":"25"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[],"tasks":[],
                   "relocations":[
                     {"pattern":"org.apache.lucene","shadedPattern":"org.demo.shaded.lucene9","rawString":false,"includes":[],"excludes":[]},
                     {"pattern":"org/apache/lucene","shadedPattern":"org/demo/shaded/lucene9","rawString":true,"includes":[],"excludes":[]}
                   ]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(shaded, Path.of("/tmp/lucene9-shaded"), RefreshVersions.NONE);

        JkBuild root = result.root();
        assertThat(root.applicationOpt()).isEmpty();
        assertThat(root.relocate()).isEmpty();
        assertThat(messages(result.report()))
                .contains("Shadow relocate org.apache.lucene: use [java.application] to relocate");
    }

    @Test
    void a_boot_library_module_takes_the_boot_bom_as_its_platform_and_an_unknown_plugin_is_a_row() {
        String boot = """
                {"gradle":"9.3.1","rootName":"gs-multi-module","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"gs-multi-module","dir":"","group":"","version":"unspecified","plugins":[],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                  {"path":":library","projectName":"library","dir":"library","group":"com.example","version":"0.0.1-SNAPSHOT",
                   "plugins":["java","io.spring.dependency-management"],"pluginClasses":["io.spring.gradle.dependencymanagement.DependencyManagementPlugin","com.acme.gradle.HousePlugin"],
                   "pluginVersions":{"io.spring.dependency-management":"1.1.7"},"java":{"sourceCompatibility":"17","targetCompatibility":"17"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[{"kind":"module","group":"org.springframework.boot","artifact":"spring-boot","version":"","excludes":[]}],"constraints":[]}],
                   "managedVersions":{"org.springframework.boot:spring-boot":"3.5.11"},
                   "springBootBom":"org.springframework.boot:spring-boot-dependencies:3.5.11","tasks":[]},
                  {"path":":application","projectName":"application","dir":"application","group":"com.example","version":"0.0.1-SNAPSHOT",
                   "plugins":["java","org.springframework.boot","io.spring.dependency-management"],"pluginClasses":["org.springframework.boot.gradle.plugin.SpringBootPlugin"],
                   "pluginVersions":{"org.springframework.boot":"3.5.11","io.spring.dependency-management":"1.1.7"},"java":{"sourceCompatibility":"17","targetCompatibility":"17"},"bootBuildInfo":true,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[{"kind":"module","group":"org.springframework.boot","artifact":"spring-boot-starter-web","version":"","excludes":[]},{"kind":"project","projectPath":":library"}],"constraints":[]}],
                   "managedVersions":{"org.springframework.boot:spring-boot-starter-web":"3.5.11"},
                   "springBootBom":"org.springframework.boot:spring-boot-dependencies:3.5.11","tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(boot, Path.of("/tmp/gs"), RefreshVersions.NONE);

        JkBuild library = module(result, "library");
        Dependency bom = only(library, Scope.PLATFORM);
        assertThat(bom.module()).isEqualTo("org.springframework.boot:spring-boot-dependencies");
        assertThat(bom.version().raw()).isEqualTo("3.5.11");
        assertThat(only(library, Scope.MAIN).isPlatformManaged()).isTrue();

        JkBuild application = module(result, "application");
        assertThat(application.pluginConfig("spring-boot").orElseThrow().string("version"))
                .isEqualTo("3.5.11");
        assertThat(application.dependencies().of(Scope.PLATFORM))
                .as("the Boot table brings the BOM")
                .isEmpty();
        assertThat(application.build().buildInfo()).isNotNull();
        assertThat(result.root().project().name()).isEqualTo("gs-multi-module");
        assertThat(messages(result.report()))
                .anySatisfy(m ->
                        assertThat(m).isEqualTo("library: Gradle plugin com.acme.gradle.HousePlugin: not imported"));
    }

    /** A library under dependency-management importing Spring Cloud's BOM beside Boot's, as the script text names them. */
    @Test
    void the_boms_a_dependency_management_block_imports_are_platform_rows_and_the_managed_versions_stay_managed() {
        String cloud = """
                {"gradle":"9.3.1","rootName":"cloud-lib","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"cloud-lib","dir":"","group":"com.example","version":"1.0",
                   "plugins":["java","io.spring.dependency-management"],"pluginClasses":["io.spring.gradle.dependencymanagement.DependencyManagementPlugin"],
                   "pluginVersions":{"io.spring.dependency-management":"1.1.7"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.springframework.cloud","artifact":"spring-cloud-starter-config","version":"","excludes":[]},
                     {"kind":"module","group":"org.springframework.boot","artifact":"spring-boot-starter","version":"","excludes":[]}]}],
                   "managedVersions":{"org.springframework.cloud:spring-cloud-starter-config":"5.0.0","org.springframework.boot:spring-boot-starter":"3.5.11"},
                   "springBootBom":"org.springframework.boot:spring-boot-dependencies:3.5.11",
                   "importedBoms":["org.springframework.boot:spring-boot-dependencies:3.5.11","org.springframework.cloud:spring-cloud-dependencies:2025.0.0","com.acme:acme-bom:${acmeVersion}"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(cloud, Path.of("/tmp/cloud"), RefreshVersions.NONE);

        JkBuild lib = result.root();
        assertThat(lib.dependencies().of(Scope.PLATFORM))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly(
                        "org.springframework.boot:spring-boot-dependencies:3.5.11",
                        "org.springframework.cloud:spring-cloud-dependencies:2025.0.0");
        assertThat(lib.dependencies().of(Scope.MAIN))
                .as("the BOMs manage the versions; no exact pin is written")
                .allMatch(Dependency::isPlatformManaged);
        List<String> rows = messages(result.report());
        assertThat(rows).noneMatch(m -> m.contains("pinned exactly"));
        assertThat(rows)
                .anySatisfy(m -> assertThat(m)
                        .contains("BOM com.acme:acme-bom:${acmeVersion}: version reads an undefined property"));
    }

    /** A `dependencyManagement { dependencies { } }` block with no BOM: the plugin's version is all there is to write. */
    @Test
    void a_managed_version_from_no_bom_is_an_exact_pin_with_a_row() {
        String direct = """
                {"gradle":"9.3.1","rootName":"lib","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"lib","dir":"","group":"com.example","version":"1.0",
                   "plugins":["java","io.spring.dependency-management"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"com.google.guava","artifact":"guava","version":"","excludes":[]}]}],
                   "managedVersions":{"com.google.guava:guava":"33.4.8-jre"},"importedBoms":[],"tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(direct, Path.of("/tmp/lib"), RefreshVersions.NONE);

        Dependency guava = only(result.root(), Scope.MAIN);
        assertThat(guava.version().raw()).isEqualTo("33.4.8-jre");
        assertThat(result.root().dependencies().of(Scope.PLATFORM)).isEmpty();
        assertThat(messages(result.report()))
                .anySatisfy(m -> assertThat(m)
                        .isEqualTo("com.google.guava:guava 33.4.8-jre from dependencyManagement { }; pinned exactly"));
    }

    @Test
    void two_modules_sharing_a_name_are_named_by_their_paths_and_a_row_says_so() {
        String shared = """
                {"gradle":"9.5.1","rootName":"retrofit-root","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"retrofit-root","dir":"","group":"com.squareup.retrofit2","version":"3.0.0","plugins":[],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                  {"path":":retrofit-adapters:guava","projectName":"guava","dir":"retrofit-adapters/guava","group":"com.squareup.retrofit2","version":"3.0.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
                  {"path":":retrofit-converters:guava","projectName":"guava","dir":"retrofit-converters/guava","group":"com.squareup.retrofit2","version":"3.0.0","plugins":["java"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[{"kind":"project","projectPath":":retrofit-adapters:guava"}],"constraints":[]}],"tasks":[]},
                  {"path":":retrofit-bom","projectName":"retrofit-bom","dir":"retrofit-bom","group":"com.squareup.retrofit2","version":"3.0.0","plugins":["java-platform"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(shared, Path.of("/tmp/retrofit"), RefreshVersions.NONE);

        assertThat(result.modules().keySet()).containsExactly("retrofit-adapters/guava", "retrofit-converters/guava");
        assertThat(module(result, "retrofit-adapters/guava").project().name()).isEqualTo("retrofit-adapters-guava");
        assertThat(module(result, "retrofit-converters/guava").project().name()).isEqualTo("retrofit-converters-guava");
        Dependency edge = only(module(result, "retrofit-converters/guava"), Scope.MAIN);
        assertThat(edge.isWorkspace()).isTrue();
        assertThat(edge.library()).isEqualTo("retrofit-adapters-guava");
        assertThat(messages(result.report()))
                .anySatisfy(m -> assertThat(m).contains("share the name guava").contains("retrofit-adapters/guava"))
                .anySatisfy(m -> assertThat(m).contains("retrofit-bom").contains("java-platform"));
    }

    /** kotlin4example: Gradle reports the declared version {@code _}; the pin is in versions.properties at the root. */
    @Test
    void a_refresh_versions_placeholder_reads_its_pin_from_the_roots_versions_properties(@TempDir Path root)
            throws Exception {
        Files.writeString(root.resolve("versions.properties"), """
                version.kotlinx.coroutines=1.10.2
                version.io.github.microutils..kotlin-logging=3.0.5
                """);
        String model = """
                {"gradle":"9.0.0","rootName":"kotlin4example","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"kotlin4example","dir":"","group":"com.github.jillesvangurp","version":"1.0","plugins":["org.jetbrains.kotlin.jvm"],
                   "pluginClasses":[],"pluginVersions":{},"kotlinVersion":"2.4.20","bootBuildInfo":false,"repositories":[],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.jetbrains.kotlinx","artifact":"kotlinx-coroutines-core","version":"_","excludes":[]},
                     {"kind":"module","group":"io.github.microutils","artifact":"kotlin-logging","version":"_","excludes":[]},
                     {"kind":"module","group":"io.kotest","artifact":"kotest-assertions-core","version":"_","excludes":[]}]}],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, root, RefreshVersions.beside(root));

        List<Dependency> main = result.root().dependencies().of(Scope.MAIN);
        assertThat(main.subList(0, 2))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly(
                        "org.jetbrains.kotlinx:kotlinx-coroutines-core:1.10.2",
                        "io.github.microutils:kotlin-logging:3.0.5");
        assertThat(main.get(2).module()).isEqualTo("io.kotest:kotest-assertions-core");
        assertThat(main.get(2).isPlatformManaged()).as("no key fits kotest").isTrue();
        assertThat(messages(result.report()))
                .hasSize(1)
                .first()
                .asString()
                .startsWith("io.kotest:kotest-assertions-core: no ")
                .contains("in versions.properties; pin it in jk.toml");
    }

    /**
     * junit-multiple-engines: Kotlin and Groovy plugins over Java test sources, {@code --release}
     * set on every JavaCompile. The module declares java at that release so its Java compiles, and
     * no Groovy: the tests have it on their class path, and the module would ship what it declares.
     */
    @Test
    void a_kotlin_and_groovy_project_with_java_sources_declares_java_and_kotlin(@TempDir Path dir) throws Exception {
        Path test = dir.resolve("src/test/java/junit/JupiterTests.java");
        Files.createDirectories(test.getParent());
        Files.writeString(test, "package junit; class JupiterTests {}");
        String model = """
                {"gradle":"9.8.0","rootName":"junit-multiple-engines","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"junit-multiple-engines","dir":"","group":"","version":"unspecified",
                   "plugins":["java","groovy","org.jetbrains.kotlin.jvm"],"pluginClasses":["org.jetbrains.kotlin.gradle.plugin.KotlinPluginWrapper"],
                   "pluginVersions":{"org.jetbrains.kotlin.jvm":"2.4.20"},"kotlinVersion":"2.4.20","kotlinJvmTarget":"17",
                   "java":{"sourceCompatibility":"25","targetCompatibility":"25"},"bootBuildInfo":false,"repositories":[],
                   "sourceSets":[{"name":"test","java":["src/test/java"],"resources":["src/test/resources"],"kotlin":["src/test/kotlin","src/test/java"]}],
                   "configurations":[
                     {"name":"testImplementation","dependencies":[
                       {"kind":"module","group":"org.spockframework","artifact":"spock-core","version":"2.4-groovy-5.0","excludes":[]},
                       {"kind":"module","group":"org.apache.groovy","artifact":"groovy-bom","version":"5.1.2","category":"platform","excludes":[]}],"constraints":[]}],
                   "resolved":["org.apache.groovy:groovy@5.1.2","org.spockframework:spock-core@2.4-groovy-5.0"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, dir, RefreshVersions.NONE);

        JkBuild build = result.root();
        assertThat(build.project().java()).isEqualTo(17);
        assertThat(Objects.requireNonNull(build.project().kotlin()).raw()).isEqualTo("2.4.20");
        assertThat(build.project().groovy()).isNull();
        assertThat(messages(result.report())).noneSatisfy(m -> assertThat(m).contains("groovy: no version found"));
    }

    /** A Groovy module over Java sources declares the Groovy its classpath resolves and java at the release. */
    @Test
    void a_groovy_project_declares_the_resolved_groovy(@TempDir Path dir) throws Exception {
        Path source = dir.resolve("src/main/java/a/A.java");
        Files.createDirectories(source.getParent());
        Files.writeString(source, "package a; class A {}");
        write(dir, "src/main/groovy/a/G.groovy");
        String model = """
                {"gradle":"9.8.0","rootName":"g","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"g","dir":"","group":"com.acme","version":"1.0",
                   "plugins":["java","groovy"],"pluginClasses":[],"pluginVersions":{},
                   "java":{"sourceCompatibility":"21","targetCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
                   "sourceSets":[{"name":"main","java":["src/main/java"],"resources":[],"kotlin":[],"groovy":["src/main/groovy"]}],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.apache.groovy","artifact":"groovy","version":"","excludes":[]}],"constraints":[]}],
                   "resolved":["org.apache.groovy:groovy@5.0.2"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, dir, RefreshVersions.NONE);

        assertThat(Objects.requireNonNull(result.root().project().groovy()).raw())
                .isEqualTo("5.0.2");
        assertThat(result.root().project().java()).isEqualTo(21);
        assertThat(messages(result.report())).noneMatch(m -> m.contains("groovy: no version found"));
    }

    /** Compilers jk does not drive are written as the versions it advises, their libraries with them, and each has a row. */
    @Test
    void a_groovy_and_a_scala_below_jks_floor_are_written_as_versions_jk_takes(@TempDir Path dir) throws Exception {
        write(dir, "src/main/groovy/a/G.groovy");
        write(dir, "src/main/scala/a/S.scala");
        String model = """
                {"gradle":"9.8.0","rootName":"g","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"g","dir":"","group":"com.acme","version":"1.0",
                   "plugins":["java","groovy","scala"],"pluginClasses":[],"pluginVersions":{},
                   "java":{"sourceCompatibility":"21","targetCompatibility":"21"},"bootBuildInfo":false,"repositories":[],
                   "sourceSets":[{"name":"main","java":["src/main/java"],"resources":[],"kotlin":[],"groovy":["src/main/groovy"],"scala":["src/main/scala"]}],
                   "configurations":[{"name":"implementation","dependencies":[
                     {"kind":"module","group":"org.codehaus.groovy","artifact":"groovy-json","version":"3.0.25","excludes":[]},
                     {"kind":"module","group":"org.scala-lang","artifact":"scala-library","version":"2.13.16","excludes":[]}],"constraints":[]}],
                   "resolved":["org.codehaus.groovy:groovy@3.0.25","org.scala-lang:scala-library@2.13.16"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result = GradleModelImporter.importModel(model, dir, RefreshVersions.NONE);

        JkBuild read = JkBuildParser.parse(JkBuildRenderer.render(result.root()));
        assertThat(read.project().groovy()).isEqualTo(VersionSelector.parse("6.0.2"));
        assertThat(read.project().scala()).isEqualTo(VersionSelector.parse("3.10.1"));
        assertThat(read.dependencies().of(Scope.MAIN))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactlyInAnyOrder(
                        "org.apache.groovy:groovy-json:6.0.2", "org.scala-lang:scala-library:3.10.1");
        assertThat(messages(result.report()))
                .contains(
                        "Groovy 3.0.25 is below JumpKick's minimum 5.0; wrote groovy = \"6.0.2\". Check for new compiler"
                                + " warnings and errors",
                        "org.codehaus.groovy:groovy-json 3.0.25 raised to 6.0.2, the Groovy that compiles the module",
                        "Scala 2.13.16 is below JumpKick's minimum 3.1.2; wrote scala = \"3.10.1\". Check for new compiler"
                                + " warnings and errors",
                        "org.scala-lang:scala-library 2.13.16 raised to 3.10.1, the Scala that compiles the module");
    }

    /**
     * junit-pioneer: {@code useJUnitJupiter()} adds junit-jupiter at Gradle's default, and the
     * project's junit-bom lifts it; the pin is the version Gradle resolves.
     */
    @Test
    void a_declared_version_below_what_gradle_resolves_is_pinned_at_the_resolved_one() {
        String model = """
                {"gradle":"9.8.0","rootName":"junit-pioneer","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"junit-pioneer","dir":"","group":"org.junit-pioneer","version":"unspecified",
                   "plugins":["java"],"pluginClasses":[],"pluginVersions":{},
                   "java":{"sourceCompatibility":"17","targetCompatibility":"17"},"bootBuildInfo":false,"repositories":[],
                   "configurations":[
                     {"name":"implementation","dependencies":[
                       {"kind":"module","group":"org.junit","artifact":"junit-bom","version":"6.1.0","category":"platform","excludes":[]}],"constraints":[]},
                     {"name":"testImplementation","dependencies":[
                       {"kind":"module","group":"org.junit.jupiter","artifact":"junit-jupiter","version":"5.12.2","excludes":[]},
                       {"kind":"module","group":"org.strict","artifact":"pinned","version":"1.0","strict":"1.0","excludes":[]}],"constraints":[]}],
                   "resolved":["org.junit.jupiter:junit-jupiter@6.1.0","org.strict:pinned@1.0"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/pioneer"), RefreshVersions.NONE);

        assertThat(result.root().dependencies().of(Scope.TEST))
                .extracting(d -> d.module() + ":" + d.version().raw())
                .containsExactly("org.junit.jupiter:junit-jupiter:6.1.0", "org.strict:pinned:1.0");
        assertThat(messages(result.report()))
                .anySatisfy(m -> assertThat(m).contains(" 5.12.2 resolves to 6.1.0 in Gradle; wrote 6.1.0"));
    }

    /**
     * gs-producing-web-service: the xjc plugin adds jakarta.xml.bind-api at its own version, below
     * the one Boot's BOM manages, and dependency-management lets it stand. The import leaves the
     * version to the platform, and the plugin's extension is the [java.jaxb] table.
     */
    @Test
    void a_declared_version_below_the_boms_is_platform_managed_and_xjc_is_the_jaxb_table() {
        String model = """
                {"gradle":"9.8.0","rootName":"producing-web-service","settingsRepositories":[],"projects":[
                  {"path":":","projectName":"producing-web-service","dir":"","group":"com.example","version":"0.0.1-SNAPSHOT",
                   "plugins":["java","org.springframework.boot","io.spring.dependency-management","com.github.bjornvester.xjc"],
                   "pluginClasses":["org.springframework.boot.gradle.plugin.SpringBootPlugin","com.github.bjornvester.xjc.XjcPlugin"],
                   "pluginVersions":{"org.springframework.boot":"4.0.8"},"java":{"toolchain":17,"sourceCompatibility":"17","targetCompatibility":"17"},
                   "bootBuildInfo":false,"repositories":[],
                   "configurations":[
                     {"name":"implementation","dependencies":[
                       {"kind":"module","group":"org.springframework.boot","artifact":"spring-boot-starter-webservices","version":"","excludes":[]},
                       {"kind":"module","group":"jakarta.xml.bind","artifact":"jakarta.xml.bind-api","version":"4.0.4","excludes":[]}],"constraints":[]},
                     {"name":"xjc","dependencies":[{"kind":"module","group":"org.glassfish.jaxb","artifact":"jaxb-xjc","version":"4.0.4","excludes":[]}],"constraints":[]}],
                   "managedVersions":{"org.springframework.boot:spring-boot-starter-webservices":"4.0.8","jakarta.xml.bind:jakarta.xml.bind-api":"4.0.5"},
                   "springBootBom":"org.springframework.boot:spring-boot-dependencies:4.0.8",
                   "xjc":{"xsdDir":"src/main/resources/META-INF/schemas","bindingFiles":[],"options":[]},
                   "resolved":["jakarta.xml.bind:jakarta.xml.bind-api@4.0.4"],
                   "tasks":[]}]}
                """;

        GradleBuildImport.Result result =
                GradleModelImporter.importModel(model, Path.of("/tmp/gs"), RefreshVersions.NONE);

        JkBuild build = result.root();
        Dependency bind = build.dependencies().of(Scope.MAIN).stream()
                .filter(d -> d.module().equals("jakarta.xml.bind:jakarta.xml.bind-api"))
                .findFirst()
                .orElseThrow();
        assertThat(bind.isPlatformManaged()).isTrue();
        assertThat(build.pluginConfig("jaxb").orElseThrow().string("src"))
                .isEqualTo("src/main/resources/META-INF/schemas");
        assertThat(messages(result.report()))
                .anySatisfy(m -> assertThat(m).contains(" 4.0.4 is below its BOM's 4.0.5; wrote managed"))
                .noneMatch(m -> m.contains("Gradle plugin") && m.contains("xjc"))
                .noneMatch(m -> m.contains("com.github.bjornvester.xjc.XjcPlugin"));
    }

    /**
     * java-test-fixtures, as a 51-module Spring build used it: the producer's fixtures read a
     * sibling, and that sibling's tests read the fixtures back.
     */
    private static final String TEST_FIXTURES = """
            {"gradle":"9.8.0","rootName":"shop","settingsRepositories":[],"projects":[
              {"path":":","projectName":"shop","dir":"","group":"com.acme","version":"1.0","plugins":[],"pluginClasses":[],
               "pluginVersions":{},"bootBuildInfo":false,"repositories":[],"configurations":[],"tasks":[]},
              {"path":":arch","projectName":"arch","dir":"arch","group":"com.acme","version":"1.0",
               "plugins":["java","java-library","java-test-fixtures"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
               "sourceSets":[{"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[]},
                             {"name":"test","java":["src/test/java"],"resources":["src/test/resources"],"kotlin":[]},
                             {"name":"testFixtures","java":["src/testFixtures/java"],"resources":["src/testFixtures/resources"],"kotlin":[]}],
               "configurations":[
                 {"name":"testFixturesApi","dependencies":[{"kind":"project","projectPath":":arch"},
                   {"kind":"module","group":"com.tngtech.archunit","artifact":"archunit-junit5","version":"1.4.2","excludes":[]}],"constraints":[]},
                 {"name":"testFixturesImplementation","dependencies":[{"kind":"project","projectPath":":infra"}],"constraints":[]},
                 {"name":"testImplementation","dependencies":[{"kind":"project","projectPath":":arch","fixtures":true},
                   {"kind":"project","projectPath":":infra"}],"constraints":[]}
               ],"tasks":[]},
              {"path":":infra","projectName":"infra","dir":"infra","group":"com.acme","version":"1.0",
               "plugins":["java","java-library"],"pluginClasses":[],"pluginVersions":{},"bootBuildInfo":false,"repositories":[],
               "sourceSets":[{"name":"main","java":["src/main/java"],"resources":["src/main/resources"],"kotlin":[]}],
               "configurations":[
                 {"name":"testImplementation","dependencies":[{"kind":"project","projectPath":":arch","fixtures":true},
                   {"kind":"project","projectPath":":arch"}],"constraints":[]}
               ],"tasks":[]}
            ]}
            """;

    @Test
    void test_fixtures_import_as_the_producers_fixtures_root_and_fixtures_edges() {
        GradleBuildImport.Result result =
                GradleModelImporter.importModel(TEST_FIXTURES, Path.of("/tmp/shop"), RefreshVersions.NONE);

        JkBuild arch = module(result, "arch");
        assertThat(arch.build().fixtures()).isEqualTo("src/testFixtures/java");
        assertThat(arch.dependencies().of(Scope.TEST))
                .as("its own fixtures and main are implicit; the fixtures' sibling and libraries are test dependencies")
                .extracting(Dependency::library)
                .containsExactly("archunit-junit5", "infra");

        List<Dependency> infraTests = module(result, "infra").dependencies().of(Scope.TEST);
        assertThat(infraTests)
                .as("one edge per sibling, with fixtures; the fixtures' api libraries ride along")
                .extracting(Dependency::library)
                .containsExactly("arch", "archunit-junit5");
        assertThat(infraTests.getFirst().fixtures()).isTrue();
        assertThat(infraTests.getFirst().isWorkspace()).isTrue();

        assertThat(messages(result.report()))
                .noneMatch(m -> m.contains("testFixtures") || m.contains("java-test-fixtures"));
        assertThat(result.pinsResolved()).isTrue();
    }

    /** The fixtures' own resources come with their root; another directory's are said to be left. */
    @Test
    void fixtures_resources_elsewhere_are_reported(@TempDir Path root) throws Exception {
        for (String dir : List.of("src/testFixtures/resources", "shared-resources")) {
            Files.createDirectories(root.resolve("arch").resolve(dir));
            Files.writeString(root.resolve("arch").resolve(dir).resolve("a.txt"), "a");
        }
        String model = TEST_FIXTURES.replace(
                "\"src/testFixtures/resources\"", "\"src/testFixtures/resources\",\"shared-resources\"");
        assertThat(messages(GradleModelImporter.importModel(model, root, RefreshVersions.NONE)
                        .report()))
                .filteredOn(m -> m.contains("testFixtures"))
                .singleElement()
                .satisfies(m -> assertThat(m).contains("shared-resources"));
    }

    private static JkBuild module(GradleBuildImport.Result result, String path) {
        return Objects.requireNonNull(result.modules().get(path), path);
    }

    private static Dependency only(JkBuild build, Scope scope) {
        List<Dependency> deps = build.dependencies().of(scope);
        assertThat(deps).as(scope + " of " + build.project().name()).hasSize(1);
        return deps.getFirst();
    }

    private static List<String> messages(ImportReport report) {
        return report.issues().stream().map(ImportReport.Issue::message).toList();
    }

    private static void write(Path dir, String source) throws Exception {
        Path at = dir.resolve(source);
        Files.createDirectories(at.getParent());
        Files.writeString(at, "package a\n");
    }
}
