// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.gradle;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compat.ExportProcessors.Found;
import cc.jumpkick.compat.ImportReport;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.model.JkBuild;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.params.ParameterizedTest;
import org.junit.jupiter.params.provider.CsvSource;

class GradleExporterTest {

    private static JkBuild parse(String toml) {
        return JkBuildParser.parse(toml);
    }

    @Test
    void application_project_emits_plugins_toolchain_and_mainClass() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                jdk  = { version = "25" }
                version = 25

                [java.application]
                main = "com.example.Main"

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.0.0-jre" }
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts).contains("plugins {");
        assertThat(kts).contains("    java");
        assertThat(kts).contains("    application");
        assertThat(kts).contains("group = \"com.example\"");
        assertThat(kts).contains("version = \"1.2.3\"");
        assertThat(kts).contains("implementation(\"com.google.guava:guava:33.0.0-jre\")");
        assertThat(kts).contains("languageVersion = JavaLanguageVersion.of(25)");
        assertThat(kts).contains("mainClass = \"com.example.Main\"");
        assertThat(kts).contains("mavenCentral()");
    }

    @Test
    void managed_dependencies_export_as_constraints() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                version = 25

                [java.managed-dependencies]
                commons-io = "commons-io:commons-io:2.16.1"
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains(
                        "    constraints {\n        implementation(\"commons-io:commons-io\") { version { strictly(\"2.16.1\") } }\n    }\n");
        assertThat(kts).doesNotContain("\n    implementation(\"commons-io");
    }

    /** A constraint of Gradle's excludes nothing. */
    @Test
    void a_managed_entry_that_only_excludes_is_a_row_of_the_export() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.managed-dependencies]
                commons-io = { group = "commons-io", exclude = ["org.example:noise"] }
                """);

        GradleExporter.Result exported = GradleExporter.export(b, Map.of());

        assertThat(exported.buildFiles().get("")).doesNotContain("constraints", "commons-io");
        assertThat(exported.report().issues())
                .anyMatch(i -> i.message().startsWith("commons-io:commons-io: exclusions org.example:noise dropped"));
    }

    /** Gradle resolves a processor path apart, where no constraint of the class path's reaches. */
    @Test
    void managed_dependencies_hold_on_the_processor_paths() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = { group = "org.projectlombok", name = "lombok", version = "1.18.42" }

                [java.managed-dependencies]
                commons-io = "commons-io:commons-io:2.16.1"
                """);

        assertThat(GradleExporter.export(b, Map.of()).buildFiles().get("")).contains("""
                    constraints {
                        for (path in listOf("implementation", "annotationProcessor", "testAnnotationProcessor")) {
                            path("commons-io:commons-io") { version { strictly("2.16.1") } }
                        }
                    }
                """);
    }

    @Test
    void test_processors_export_as_testAnnotationProcessor() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = { group = "org.projectlombok", name = "lombok", version = "1.18.42" }

                [java.test-processor-dependencies]
                mapstruct-ap = { group = "org.mapstruct", name = "mapstruct-processor", version = "1.6.3" }
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains("    annotationProcessor(\"org.projectlombok:lombok:1.18.42\")")
                .contains("    testAnnotationProcessor(\"org.mapstruct:mapstruct-processor:1.6.3\")");
    }

    @Test
    void exclusions_export_as_exclude_blocks_and_a_constraint_cannot_carry_one() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                kafka = { group = "org.apache.kafka", name = "kafka-clients", version = "4.1.0", exclude = ["org.slf4j:slf4j-api", "com.github.luben:*", "*:snappy-java"] }
                netty = { group = "io.netty", name = "netty-all", version = "4.2.7.Final", exclude = ["*:*"] }

                [java.managed-dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre", exclude = ["*:listenablefuture"] }
                """);

        GradleExporter.Result result = GradleExporter.export(b, Map.of());
        String kts = result.buildFiles().get("");

        assertThat(kts)
                .contains("    implementation(\"org.apache.kafka:kafka-clients:4.1.0\") {\n"
                        + "        exclude(group = \"org.slf4j\", module = \"slf4j-api\")\n"
                        + "        exclude(group = \"com.github.luben\")\n"
                        + "        exclude(module = \"snappy-java\")\n"
                        + "    }\n")
                .contains("    implementation(\"io.netty:netty-all:4.2.7.Final\") {\n"
                        + "        isTransitive = false\n"
                        + "    }\n")
                .contains(
                        "        implementation(\"com.google.guava:guava\") { version { strictly(\"33.5.0-jre\") } }\n");
        assertThat(result.report().issues())
                .anySatisfy(i -> assertThat(i.message())
                        .contains("com.google.guava:guava")
                        .contains("*:listenablefuture")
                        .contains("dropped; add them where the dependency is declared"));
    }

    @Test
    void locked_version_overrides_declared_selector() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }
                """);

        String kts = GradleExporter.export(b, Map.of("com.google.guava:guava", "33.4.0-jre"))
                .buildFiles()
                .get("");

        assertThat(kts).contains("implementation(\"com.google.guava:guava:33.4.0-jre\")");
        assertThat(kts).doesNotContain("33.0.0-jre");
    }

    @Test
    void floating_selector_without_lock_warns() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }
                """);

        GradleExporter.Result r = GradleExporter.export(b, Map.of());

        assertThat(r.buildFiles().get("")).contains("guava:33.0.0-jre");
        assertThat(r.report().issues()).anyMatch(i -> i.message().contains("guava"));
    }

    @Test
    void kotlin_shadow_and_native_emit_their_plugins() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                kotlin = "2.5.0"

                [java.application]
                main       = "com.example.Main"
                assembly = true

                [java.native]
                enabled = "always"
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts).contains("kotlin(\"jvm\") version \"2.5.0\"");
        assertThat(kts).contains("id(\"com.gradleup.shadow\")");
        assertThat(kts).contains("id(\"org.graalvm.buildtools.native\")");
    }

    @Test
    void kotlinc_s_arguments_are_free_compiler_args() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                kotlin = "2.5.0"

                [java.kotlinc]
                args = ["-opt-in=a.B", "-Werror"]
                """);
        assertThat(GradleExporter.export(b, Map.of()).buildFiles().get(""))
                .contains("freeCompilerArgs.addAll(\"-opt-in=a.B\", \"-Werror\")");
    }

    /** jk's compile-test runs the main compile's processors; Gradle's reads testAnnotationProcessor alone. */
    @Test
    void the_tests_run_the_main_processors_unless_they_inherit_none() {
        String manifest = """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.processor-dependencies]
                lombok = "1.18.48"

                [java.test-processor-dependencies]
                picocli-codegen = "4.7.7"
                """;
        assertThat(GradleExporter.export(parse(manifest), Map.of()).buildFiles().get(""))
                .contains("    annotationProcessor(\"org.projectlombok:lombok:1.18.48\")")
                .contains("    testAnnotationProcessor(\"org.projectlombok:lombok:1.18.48\")")
                .contains("    testAnnotationProcessor(\"info.picocli:picocli-codegen:4.7.7\")");
        assertThat(GradleExporter.export(parse(manifest + "inherit = false\n"), Map.of())
                        .buildFiles()
                        .get(""))
                .contains("    annotationProcessor(\"org.projectlombok:lombok:1.18.48\")")
                .doesNotContain("testAnnotationProcessor(\"org.projectlombok");
    }

    /** Without a compiler for them the sources are skipped, and the build is green with no tests. */
    @Test
    void groovy_and_scala_sources_have_their_compilers() {
        String groovy = GradleExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 17
                jdk = { version = "25" }
                groovy = "6.0.2"

                [java.javac]
                args = ["-parameters"]
                """), Map.of()).buildFiles().get("");
        assertThat(groovy)
                .contains("    groovy\n")
                .contains("tasks.withType<GroovyCompile>()")
                .contains("targetCompatibility = \"17\"")
                .contains("groovyOptions.isParameters = true")
                .contains("disableAutoTargetJvm()");

        String scala = GradleExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                scala = "3.10.1"
                """), Map.of()).buildFiles().get("");
        assertThat(scala).contains("    scala\n").contains("scalaVersion = \"3.10.1\"");
    }

    /** javac refuses to open a package of the JDK beside --release. */
    @Test
    void options_that_open_the_jdk_are_compiled_by_source_and_target() {
        String built = GradleExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 11

                [java.javac]
                args = ["--add-exports", "java.base/sun.reflect.annotation=ALL-UNNAMED"]
                """), Map.of()).buildFiles().get("");
        assertThat(built)
                .contains("JavaLanguageVersion.of(25)")
                .contains("sourceCompatibility = \"11\"")
                .contains("targetCompatibility = \"11\"")
                .contains("--add-exports")
                .doesNotContain("options.release");
    }

    /** Gradle's {@code compileOnly} leaves on the runtime class path what another dependency brings there. */
    @Test
    void what_is_provided_is_on_the_tests_class_path_and_in_nothing_that_ships() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.provided-dependencies]
                servlet = "jakarta.servlet:jakarta.servlet-api:6.1.0"
                slf4j-api = "org.slf4j:slf4j-api:2.0.17"

                [java.runtime-dependencies]
                slf4j-api = "org.slf4j:slf4j-api:2.0.17"
                """);

        assertThat(GradleExporter.export(b, Map.of()).buildFiles().get(""))
                .contains("    compileOnly(\"jakarta.servlet:jakarta.servlet-api:6.1.0\")")
                .contains("    testImplementation(\"jakarta.servlet:jakarta.servlet-api:6.1.0\")")
                .contains("""
                        configurations.runtimeClasspath {
                            exclude(group = "jakarta.servlet", module = "jakarta.servlet-api")
                        }
                        """);
    }

    /** Spring Boot runs its program with what is provided: Gradle's run has it, and its war leaves it out. */
    @ParameterizedTest
    @CsvSource({"'[java.war]', providedCompile", "'', implementation"})
    void what_boot_runs_with_stays_where_the_program_runs(String war, String configuration) {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.spring-boot]
                version = "4.2.1"
                platform = false

                """ + war + """

                [java.provided-dependencies]
                tomcat = "org.apache.tomcat.embed:tomcat-embed-core:11.0.30"
                lombok = { group = "org.projectlombok", version = "1.18.48", optional = true }
                """);

        assertThat(GradleExporter.export(b, Map.of()).buildFiles().get(""))
                .contains("    " + configuration + "(\"org.apache.tomcat.embed:tomcat-embed-core:11.0.30\")")
                .contains("    compileOnly(\"org.projectlombok:lombok:1.18.48\")")
                .doesNotContain("module = \"tomcat-embed-core\"");
    }

    /** A Quarkus test asks the Gradle plugin for its application, and fails without it. */
    @Test
    void a_quarkus_project_has_its_gradle_plugin_at_the_boms_version() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.platform-dependencies]
                quarkus = "io.quarkus.platform:quarkus-bom:4.0.2.1"
                """);

        assertThat(GradleExporter.export(b, Map.of()).buildFiles().get(""))
                .contains("    id(\"io.quarkus\") version \"4.0.2.1\"\n");
    }

    /** Gradle refuses a build whose subprojects each load the Kotlin plugin. */
    @Test
    void a_workspace_loads_kotlin_once_in_its_root() {
        String member = """
                name  = "%s"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                kotlin = "%s"
                """;
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["a", "b"]
                """);
        GradleExporter.Result r = GradleExporter.export(
                root,
                Map.of("a", parse(member.formatted("a", "2.4.21")), "b", parse(member.formatted("b", "2.5.0"))),
                Map.of());

        assertThat(r.buildFiles().get("")).contains("    kotlin(\"jvm\") version \"2.5.0\" apply false\n");
        assertThat(r.buildFiles().get("a")).contains("    kotlin(\"jvm\")\n").doesNotContain("2.4.21");
        assertThat(r.buildFiles().get("b")).contains("    kotlin(\"jvm\")\n");
        assertThat(r.report().issues())
                .anyMatch(i -> i.message()
                        .equals("[java] kotlin: 2.4.21, 2.5.0 written as 2.5.0; a Gradle build has one" + " Kotlin"));
    }

    /** Two folders of one name in one group are one project to Gradle; its jar takes the project's name. */
    @Test
    void a_member_is_a_project_of_its_artifacts_name() {
        String member = "name = \"%s\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"%s\"\nversion = 25\n%s";
        Map<String, JkBuild> members = new LinkedHashMap<>();
        members.put("libs/core", parse(member.formatted("lib-core", "com.acme", "")));
        members.put(
                "apps/core",
                parse(member.formatted(
                        "app-core", "com.acme", "[java.dependencies]\nlib-core = { workspace = true }\n")));
        members.put("web", parse(member.formatted("web", "com.acme", "")));
        members.put("other/web", parse(member.formatted("web", "com.other", "")));
        JkBuild root = parse(member.formatted("root", "com.acme", "\n[workspace]\nmembers = [\"libs/*\"]\n"));

        GradleExporter.Result r = GradleExporter.export(root, members, Map.of());

        assertThat(r.settings())
                .contains("include(\":lib-core\")\nproject(\":lib-core\").projectDir = file(\"libs/core\")\n")
                .contains("include(\":app-core\")\nproject(\":app-core\").projectDir = file(\"apps/core\")\n")
                .contains("include(\":com.other.web\")\n");
        assertThat(r.buildFiles().get("apps/core")).contains("implementation(project(\":lib-core\"))");
        assertThat(r.buildFiles().get("other/web")).contains("base.archivesName = \"web\"");
        assertThat(r.buildFiles().get("libs/core")).doesNotContain("archivesName");
    }

    @Test
    void an_optional_dependency_is_on_its_own_projects_class_paths_alone() {
        String kts = GradleExporter.export(parse("""
                name  = "lib"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                a = { group = "com.x", name = "a", version = "1.0", optional = true }
                b = { group = "com.x", name = "b", version = "1.0" }

                [java.runtime-dependencies]
                c = { group = "com.x", name = "c", version = "1.0", optional = true }
                """), Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains("    optional(\"com.x:a:1.0\")\n")
                .contains("    implementation(\"com.x:b:1.0\")\n")
                .contains("    optionalRuntime(\"com.x:c:1.0\")\n")
                .contains("configurations.testCompileClasspath { extendsFrom(optional) }\n")
                .contains("configurations.runtimeClasspath { extendsFrom(optionalRuntime) }\n")
                .doesNotContain("configurations.compileClasspath { extendsFrom(optionalRuntime) }");
    }

    /** A war is as Maven's: nothing optional in it, but where Spring Boot before 4.0 has it. */
    @Test
    void a_war_holds_nothing_optional() {
        String war = """
                name  = "web"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.war]

                [java.dependencies]
                a = { group = "com.x", name = "a", version = "1.0", optional = true }
                b = { group = "com.x", name = "b", version = "1.0" }

                [java.provided-dependencies]
                servlet = { group = "com.x", name = "servlet", version = "1.0" }
                """;
        String kts = GradleExporter.export(parse(war), Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains("    shouldResolveConsistentlyWith(configurations.runtimeClasspath.get())\n"
                        + "    exclude(group = \"com.x\", module = \"a\")\n"
                        + "    exclude(group = \"com.x\", module = \"servlet\")\n}\n")
                .contains("tasks.war { setClasspath(sourceSets.main.get().output + warClasspath) }\n");
        assertThat(GradleExporter.export(parse(war.replace(", optional = true", "")), Map.of())
                        .buildFiles()
                        .get(""))
                .doesNotContain("warClasspath");
        String boot = war + "\n[java.spring-boot]\nversion = \"3.5.5\"\n";
        assertThat(GradleExporter.export(parse(boot), Map.of("org.springframework.boot:spring-boot", "3.5.5"))
                        .buildFiles()
                        .get(""))
                .doesNotContain("warClasspath");
        assertThat(GradleExporter.export(parse(boot), Map.of("org.springframework.boot:spring-boot", "4.1.2"))
                        .buildFiles()
                        .get(""))
                .contains("warClasspath");
    }

    @Test
    void a_fat_jar_merges_service_files_and_leaves_signatures_out() {
        String kts = GradleExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.application]
                main = "a.Main"
                assembly = true
                """), Map.of()).buildFiles().get("");

        assertThat(kts).contains("    mergeServiceFiles()\n").contains("\"META-INF/*.RSA\"");
    }

    @Test
    void what_a_repository_refuses_is_written_and_its_login_is_not() {
        GradleExporter.Result r = GradleExporter.export(parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.repositories]
                central = "https://mirror.example.com/m2"
                corp = { url = "https://repo.example.com/m2", token = "env:CORP", snapshots = false }
                """), Map.of());

        assertThat(r.buildFiles().get(""))
                .contains("maven { url = uri(\"https://repo.example.com/m2\"); mavenContent { releasesOnly() } }")
                .doesNotContain("mavenCentral()", "CORP");
        assertThat(r.report().issues())
                .extracting(ImportReport.Issue::message)
                .contains("[java.repositories.corp] credentials dropped");
    }

    @Test
    void settings_includes_foojay_and_workspace_modules() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["mod-a", "mod-b"]
                """);
        JkBuild a = parse("""
                name  = "mod-a"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);

        GradleExporter.Result r = GradleExporter.export(root, Map.of("mod-a", a), Map.of());

        assertThat(r.settings()).contains("rootProject.name = \"root\"");
        assertThat(r.settings()).contains("foojay-resolver-convention");
        assertThat(r.settings()).contains("include(\":mod-a\")");
        assertThat(r.buildFiles()).containsKey("");
        assertThat(r.buildFiles()).containsKey("mod-a");
    }

    // Note: inline `path = "..."` dependencies were removed from the manifest schema (path targets
    // are now declared as workspace modules), so there is no path→includeBuild export case to test.

    @Test
    void a_string_literal_escapes_templates_and_control_characters() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.manifest]
                Built-By = "${System.getenv(\\"USER\\")} $HOME"
                Notes = "line one\\nline two\\r\\tend"
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains("\"Built-By\" to \"\\${System.getenv(\\\"USER\\\")} \\$HOME\"")
                .contains("\"Notes\" to \"line one\\nline two\\r\\tend\"")
                .doesNotContain("line one\nline two");
    }

    @Test
    void export_dependencies_apply_java_library_for_api() {
        JkBuild b = parse("""
                name  = "lib"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.export-dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre" }
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts).contains("plugins {\n    `java-library`\n").doesNotContain("\n    java\n");
        assertThat(kts).contains("    api(\"com.google.guava:guava:33.5.0-jre\")");
    }

    @Test
    void without_export_dependencies_the_plain_java_plugin_is_applied() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts).contains("plugins {\n    java\n").doesNotContain("java-library");
    }

    @Test
    void classifier_and_tests_kind_keep_their_artifact_and_read_their_lock_row() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "^33.0.0-jre" }
                lwjgl = { group = "org.lwjgl", name = "lwjgl", version = "^3.3.0" }
                lwjgl-natives = { group = "org.lwjgl", name = "lwjgl", version = "^3.3.0", classifier = "natives-linux" }

                [java.test-dependencies]
                helpers = { group = "com.acme", name = "helpers", version = "^1.2.0", kind = "tests" }
                """);
        // Lock rows key on the package id, as jk-lock.toml writes them.
        Map<String, String> locked = Map.of(
                "com.google.guava:guava:jar:", "33.5.0-jre",
                "org.lwjgl:lwjgl:jar:", "3.3.6",
                "org.lwjgl:lwjgl:jar:natives-linux", "3.3.6",
                "com.acme:helpers:jar:tests", "1.2.9");

        GradleExporter.Result r = GradleExporter.export(b, locked);
        String kts = r.buildFiles().get("");

        assertThat(kts)
                .contains("    implementation(\"com.google.guava:guava:33.5.0-jre\")\n")
                .contains("    implementation(\"org.lwjgl:lwjgl:3.3.6\")\n")
                .contains("    implementation(\"org.lwjgl:lwjgl:3.3.6:natives-linux\")\n")
                .contains("    testImplementation(\"com.acme:helpers:1.2.9:tests\")\n");
        assertThat(r.report().issues()).as("every version came from the lock").isEmpty();
    }

    @Test
    void git_dependency_is_dropped_with_warning() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                acme = { git = "https://example.com/acme.git", tag = "v1.0" }
                """);

        GradleExporter.Result r = GradleExporter.export(b, Map.of());

        assertThat(r.report().issues()).anyMatch(i -> i.message().contains("git source dropped"));
    }

    @Test
    void a_workspace_sibling_is_a_project_reference() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["libs/core", "app"]

                [workspace.java.dependencies]
                guava = { group = "com.google.guava", name = "guava", version = "33.5.0-jre" }
                """);
        JkBuild core = parse("""
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);
        JkBuild app = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                core = { workspace = true }
                guava = { workspace = true }

                [java.test-dependencies]
                core-tests = { workspace = true, name = "core", kind = "tests" }
                """);
        Map<String, JkBuild> modules = new LinkedHashMap<>();
        modules.put("libs/core", core);
        modules.put("app", app);

        GradleExporter.Result r = GradleExporter.export(root, modules, Map.of());

        String kts = r.buildFiles().get("app");
        assertThat(kts).contains("    implementation(project(\":core\"))\n");
        assertThat(kts).contains("    implementation(\"com.google.guava:guava:33.5.0-jre\")\n");
        assertThat(kts).contains("    testImplementation(project(\":core\"))\n");
        assertThat(kts).doesNotContain("workspace:");
        assertThat(r.report().issues()).anyMatch(i -> i.message().startsWith("app: com.example:core: tests of"));
    }

    @Test
    void dev_dependencies_are_dropped_with_a_report_row() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dev-dependencies]
                devtools = { group = "org.springframework.boot", name = "spring-boot-devtools", version = "4.0.0" }
                """);

        GradleExporter.Result r = GradleExporter.export(b, Map.of());

        assertThat(r.buildFiles().get("")).doesNotContain("devtools");
        assertThat(r.report().issues()).anyMatch(i -> i.message().equals("[java.dev-dependencies] dropped"));
    }

    @Test
    void a_war_module_applies_the_war_plugin_and_reports_its_own_webapp() {
        JkBuild b = parse("""
                name  = "web"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.war]
                webapp = "web"
                """);

        GradleExporter.Result r = GradleExporter.export(b, Map.of());

        assertThat(r.buildFiles().get("")).contains("    java\n    war\n");
        assertThat(r.report().issues()).anyMatch(i -> i.message().startsWith("[java.war] name and webapp dropped"));
    }

    @Test
    void the_test_task_runs_the_junit_platform_over_jks_default_suite() {
        JkBuild b = parse("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                jdk = { version = "25" }
                kotlin = "2.5.0"

                [java.test]
                exclude-classes = ["*PerfTest"]
                jvm-args = ["-Xmx256m"]
                """);

        String kts = GradleExporter.export(b, Map.of()).buildFiles().get("");

        assertThat(kts)
                .contains("tasks.test {\n    useJUnitPlatform {\n        excludeTags(\"integration\")\n    }\n")
                .contains("    exclude(\"**/*PerfTest.class\", \"**/*PerfTest\\$*.class\")\n")
                .contains("    jvmArgs(\"-Xmx256m\")\n")
                .contains("options.release = 21")
                .contains("JvmTarget.fromTarget(\"21\")");
    }

    /** A member another compiles against hands its main dependencies on, as jk compiles it. */
    @Test
    void a_member_others_use_writes_its_main_dependencies_as_api() {
        JkBuild root = parse("""
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["core", "app"]
                """);
        String member = """
                name  = "%s"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                %s
                """;
        Map<String, JkBuild> modules = new LinkedHashMap<>();
        modules.put("core", parse(member.formatted("core", "commons-io = \"commons-io:commons-io:2.16.1\"")));
        modules.put("app", parse(member.formatted("app", "core.workspace = true")));

        Map<String, String> files =
                GradleExporter.export(root, modules, Map.of()).buildFiles();

        assertThat(files.get("core")).contains("`java-library`").contains("api(\"commons-io:commons-io:2.16.1\")");
        assertThat(files.get("app")).contains("implementation(project(\":core\"))");
    }

    private static final Found ON_BOTH = new Found(true, true, false, Set.of(), "2.3.16");

    private static final String SEARCH = "annotationProcessorPath = jarsOf(configurations.compileClasspath.get())";
    private static final String TEST_SEARCH =
            "jarsOf(configurations.testCompileClasspath.get()) + sourceSets.main.get().output";

    private static String build(String manifest, Found found) {
        return Objects.requireNonNull(
                GradleExporter.export(parse(manifest), Map.of(), Map.of(), Map.of(), Map.of("", found))
                        .buildFiles()
                        .get(""));
    }

    /** jk runs what the class path registers where no table declares a processor; Gradle never looks there. */
    @Test
    void a_compile_that_declares_no_processor_runs_those_of_its_class_path() {
        String app = """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                """;
        assertThat(build(app, ON_BOTH)).contains(SEARCH, TEST_SEARCH);
        assertThat(build(app, new Found(false, true, false, Set.of(), "")))
                .contains(TEST_SEARCH)
                .doesNotContain(SEARCH);
        assertThat(build(app, Found.NOTHING)).doesNotContain("annotationProcessorPath", "jarsOf");

        String declared = app + "[java.processor-dependencies]\nlombok = \"1.18.48\"\n";
        assertThat(build(declared, ON_BOTH)).doesNotContain("annotationProcessorPath");
        String apart = declared + "\n[java.test-processor-dependencies]\ninherit = false\n";
        assertThat(build(apart, ON_BOTH)).contains(TEST_SEARCH).doesNotContain(SEARCH);
        String testsOnly = app + "[java.test-processor-dependencies]\nlombok = \"1.18.48\"\n";
        assertThat(build(testsOnly, ON_BOTH)).contains(SEARCH).doesNotContain(TEST_SEARCH);

        String off = app + "[java.javac]\nargs = [\"-proc:none\"]\n";
        assertThat(build(off, ON_BOTH)).contains("\"-proc:none\"").doesNotContain("annotationProcessorPath");
        String named = app + "[java.javac]\nargs = [\"-processor\", \"a.B\"]\n";
        assertThat(build(named, Found.NOTHING)).contains(SEARCH, TEST_SEARCH);
    }

    @Test
    void the_tests_own_compiler_arguments_reach_their_compile_alone() {
        String kts = build("""
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                groovy = "5.0.0"

                [java.javac]
                args = ["-parameters"]

                [java.javac.test]
                args = ["-proc:none"]
                """, ON_BOTH);
        assertThat(kts)
                .contains(
                        "tasks.named<JavaCompile>(\"compileJava\") {\n    options.compilerArgs.addAll(listOf(\"-parameters\"))",
                        "tasks.named<JavaCompile>(\"compileTestJava\") {\n    options.compilerArgs.addAll(listOf(\"-proc:none\"))",
                        "tasks.named<GroovyCompile>(\"compileTestGroovy\")",
                        SEARCH)
                .doesNotContain(TEST_SEARCH, "withType<JavaCompile>");
    }

    /** KSP runs its own processors of a path ahead of the Kotlin compile, and javac the others. */
    @Test
    void ksp_processors_go_to_ksp() {
        String manifest = """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                %s
                [java.processor-dependencies]
                moshi = "com.squareup.moshi:moshi-kotlin-codegen:1.15.2"
                lombok = "1.18.48"

                [java.managed-dependencies]
                commons-io = "commons-io:commons-io:2.16.1"

                [java.build]
                ksp-options = ["a.b=c=d"]
                """;
        Found found = new Found(true, true, false, Set.of("com.squareup.moshi:moshi-kotlin-codegen"), "2.3.16");
        String moshi = "(\"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\")";
        assertThat(build(manifest.formatted("kotlin = \"2.4.20\"\n"), found))
                .contains(
                        "    id(\"com.google.devtools.ksp\") version \"2.3.16\"\n",
                        "    ksp" + moshi,
                        "    kspTest" + moshi,
                        "    ksp(\"org.projectlombok:lombok:1.18.48\")",
                        "    annotationProcessor(\"org.projectlombok:lombok:1.18.48\")",
                        "\"testAnnotationProcessor\", \"ksp\", \"kspTest\"",
                        "    arg(\"a.b\", \"c=d\")")
                .doesNotContain("nnotationProcessor" + moshi);
        assertThat(build(manifest.formatted(""), found))
                .contains("    annotationProcessor" + moshi)
                .doesNotContain("ksp");
    }

    @Test
    void a_workspace_loads_ksp_once_in_its_root() {
        String member = """
                name  = "%s"
                version = "1.0.0"

                [java]
                group = "com.acme"
                version = 21
                kotlin = "2.4.20"
                %s
                """;
        String processor =
                "\n[java.processor-dependencies]\nmoshi = \"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\"\n";
        JkBuild root = parse(member.formatted("root", "\n[workspace]\nmembers = [\"a\", \"b\"]\n"));
        Map<String, JkBuild> modules =
                Map.of("a", parse(member.formatted("a", processor)), "b", parse(member.formatted("b", "")));
        Found ksp = new Found(true, true, false, Set.of("com.squareup.moshi:moshi-kotlin-codegen"), "2.3.16");
        Map<String, String> files = GradleExporter.export(root, modules, Map.of(), Map.of(), Map.of("a", ksp))
                .buildFiles();
        assertThat(files.get("")).contains("id(\"com.google.devtools.ksp\") version \"2.3.16\" apply false");
        assertThat(files.get("a")).contains("    id(\"com.google.devtools.ksp\")\n");
        assertThat(files.get("b")).doesNotContain("ksp");
    }
}
