// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.compile.ClasspathProcessors;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class GenerateOpsTest {

    @TempDir
    Path dir;

    @Test
    void a_member_pom_names_its_sibling_by_coordinate() throws IOException {
        write("jk.toml", """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["core", "app"]
                """);
        write("core/jk.toml", """
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25
                """);
        write("app/jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                core = { workspace = true }
                """);

        GeneratedFiles out = GenerateOps.generate(dir, "export-maven", Map.of(), d -> null);

        assertThat(out.error()).isNull();
        String appPom = out.contents()
                .get(out.paths().indexOf(dir.resolve("app/pom.xml").toString()));
        assertThat(appPom)
                .contains("      <groupId>com.example</groupId>\n      <artifactId>core</artifactId>\n"
                        + "      <version>${project.version}</version>\n")
                .doesNotContain("workspace");
    }

    @Test
    void the_lock_comes_from_the_caller() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.2.3"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                commons-lang3 = "3.21.0"
                """);
        Lockfile held = new Lockfile(List.of(new Lockfile.Artifact(
                "org.apache.commons:commons-lang3:jar:",
                "3.21.0",
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:a2af247ec4db6eb8947e18e23e0433e4871a7c5d0a40e1f92e46ede54ae1defe",
                null,
                List.of(Scope.MAIN),
                List.of())));

        assertThat(GenerateOps.generate(dir, "export-bom", Map.of(), d -> null).error())
                .contains("no jk-lock.toml");
        GeneratedFiles bom = GenerateOps.generate(dir, "export-bom", Map.of(), d -> d.equals(dir) ? held : null);
        assertThat(bom.error()).isNull();
        assertThat(bom.paths())
                .containsExactly(dir.resolve("target/app-bom.pom").toString());
        assertThat(bom.contents().get(0))
                .contains("<artifactId>commons-lang3</artifactId>")
                .contains("<version>3.21.0</version>");
        GeneratedFiles pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> d.equals(dir) ? held : null);
        assertThat(pom.contents().get(0)).contains("<version>3.21.0</version>");
    }

    private void write(String rel, String text) throws IOException {
        Path file = dir.resolve(rel);
        Files.createDirectories(file.getParent());
        Files.writeString(file, text);
    }

    /** What jk brings unasked is written down: another tool brings none of it. */
    @Test
    void the_junit_and_the_kotlin_runtime_jk_adds_are_dependencies_of_the_export() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                kotlin = "^2"
                """);
        write("src/main/kotlin/App.kt", "fun main() {}\n");
        Lockfile held = new Lockfile(List.of(
                row("org.jetbrains.kotlin:kotlin-stdlib", "2.5.0", Scope.MAIN),
                row("org.junit.jupiter:junit-jupiter", "6.1.3", Scope.TEST),
                row("org.junit.jupiter:junit-jupiter-engine", "6.1.3", Scope.TEST),
                row("org.junit.platform:junit-platform-launcher", "6.1.3", Scope.TEST)));

        GeneratedFiles pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> held);
        assertThat(pom.error()).isNull();
        assertThat(pom.contents().getFirst())
                .contains("<artifactId>kotlin-stdlib</artifactId>\n      <version>2.5.0</version>")
                .contains("<artifactId>kotlin-maven-plugin</artifactId>\n        <version>2.5.0</version>")
                .contains("<artifactId>junit-jupiter</artifactId>\n      <version>6.1.3</version>")
                .doesNotContain("junit-jupiter-engine");
        assertThat(pom.notes()).isEmpty();

        GeneratedFiles gradle = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held);
        assertThat(gradle.contents().get(1))
                .contains("kotlin(\"jvm\") version \"2.5.0\"")
                .contains("implementation(\"org.jetbrains.kotlin:kotlin-stdlib:2.5.0\")")
                .contains("testImplementation(\"org.junit.jupiter:junit-jupiter:6.1.3\")")
                .contains("testImplementation(\"org.junit.platform:junit-platform-launcher:6.1.3\")");
        assertThat(gradle.notes()).isEmpty();
    }

    /** Specs in a module that names no groovy are compiled by jk, by the Groovy the lock holds. */
    @Test
    void groovy_sources_bring_their_compiler_and_another_packs_member_is_named() throws IOException {
        write("jk.toml", """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [workspace]
                members = ["lib", "web"]
                """);
        write("lib/jk.toml", "name = \"lib\"\n");
        write("lib/src/main/java/Lib.java", "class Lib {}\n");
        write("lib/src/test/groovy/LibSpec.groovy", "class LibSpec {}\n");
        write("web/jk.toml", "name = \"web\"\npack = \"node\"\n");
        Lockfile held = new Lockfile(List.of(row("org.apache.groovy:groovy", "5.0.4", Scope.TEST)));
        GeneratedFiles gradle = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held);
        assertThat(gradle.error()).isNull();
        assertThat(String.join("\n", gradle.contents()))
                .contains("    groovy\n")
                .contains("(\"org.apache.groovy:groovy:5.0.4\")");
        assertThat(gradle.notes()).contains("warning|web: pack = \"node\": what that pack builds dropped");
        GeneratedFiles pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> held);
        assertThat(String.join("\n", pom.contents())).contains("gmavenplus-plugin");
        assertThat(pom.notes()).contains("warning|web: pack = \"node\": what that pack builds dropped");
    }

    /** Gradle reads the metadata that points a multiplatform library at its JVM artifact; Maven does not. */
    @Test
    void maven_names_a_multiplatform_librarys_jvm_artifact_and_every_export_a_java_level() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                ktor-server-core = "io.ktor:ktor-server-core:3.6.3"
                """);
        write("src/main/java/A.java", "class A {}\n");
        Lockfile held = new Lockfile(List.of(
                row("io.ktor:ktor-server-core", "3.6.3", Scope.MAIN),
                row("io.ktor:ktor-server-core-jvm", "3.6.3", Scope.MAIN)));
        assertThat(GenerateOps.generate(dir, "export-maven", Map.of(), d -> held)
                        .contents()
                        .getFirst())
                .contains("<artifactId>ktor-server-core-jvm</artifactId>")
                .contains("<release>25</release>");
        assertThat(GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held)
                        .contents()
                        .get(1))
                .contains("(\"io.ktor:ktor-server-core:3.6.3\")")
                .contains("JavaLanguageVersion.of(25)");
    }

    /** A jar its publisher names in Gradle metadata alone: Maven is told its classifier, wherever it comes from. */
    @Test
    void maven_is_told_the_classifier_of_a_jar_only_a_module_file_names() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [java.dependencies]
                starter = "com.x:starter:1.0"
                """);
        write("src/main/java/A.java", "class A {}\n");
        Lockfile held = new Lockfile(List.of(
                row("com.x:starter", "1.0", Scope.MAIN, "starter-1.0-plain.jar"),
                row("com.x:auto", "1.0", Scope.MAIN, "auto-1.0-plain.jar")));
        assertThat(files("export-maven", d -> held).get("pom.xml"))
                .contains(
                        "<artifactId>starter</artifactId>\n      <version>1.0</version>\n"
                                + "      <classifier>plain</classifier>\n",
                        "<artifactId>auto</artifactId>\n      <version>1.0</version>\n"
                                + "      <classifier>plain</classifier>\n",
                        "<groupId>com.x</groupId>\n          <artifactId>auto</artifactId>\n        </exclusion>");
        assertThat(files("export-gradle", d -> held).get("build.gradle.kts"))
                .contains("implementation(\"com.x:starter:1.0\")")
                .doesNotContain("plain", "com.x:auto");
    }

    /** Maven takes the platform a test engine names, however old, beside the launcher the lock holds. */
    @Test
    void maven_runs_the_junit_platform_the_lock_holds() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [java.test-dependencies]
                spock-core = "org.spockframework:spock-core:2.4-groovy-5.0"
                """);
        write("src/main/java/A.java", "class A {}\n");
        Lockfile held = new Lockfile(List.of(
                row("org.spockframework:spock-core", "2.4-groovy-5.0", Scope.TEST),
                row("org.junit.platform:junit-platform-engine", "6.1.3", Scope.TEST),
                row("org.junit.platform:junit-platform-launcher", "6.1.3", Scope.TEST)));
        String pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> held)
                .contents()
                .getFirst();
        assertThat(pom.substring(pom.indexOf("<dependencyManagement>"), pom.indexOf("</dependencyManagement>")))
                .contains("<artifactId>junit-platform-engine</artifactId>")
                .contains("<version>6.1.3</version>");
    }

    /** jk asks JumpKick's own repository unasked; another tool has to be told of it. */
    @Test
    void jumpkicks_repository_is_written_for_a_project_that_uses_its_artifacts() throws IOException {
        write("jk.toml", """
                name  = "plug"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [java.dependencies]
                jk-plugin-sdk = "cc.jumpkick:jk-plugin-sdk:0.75.0"
                """);
        Lockfile held = new Lockfile(List.of(row("cc.jumpkick:jk-plugin-sdk", "0.75.0", Scope.MAIN)));
        assertThat(GenerateOps.generate(dir, "export-maven", Map.of(), d -> held)
                        .contents()
                        .getFirst())
                .contains("<url>https://jumpkick.build/repo/</url>");
        assertThat(GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held)
                        .contents()
                        .get(1))
                .contains("maven { url = uri(\"https://jumpkick.build/repo/\"); mavenContent { releasesOnly() } }");
    }

    /** Spring reads parameter names, and proxies classes Kotlin would write final: jk's compiles do both unasked. */
    @Test
    void what_a_framework_table_adds_to_the_compiles_is_written() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                kotlin = "2.5.0"

                [java.spring-boot]
                version = "4.2.1"
                """);
        write("src/main/kotlin/App.kt", "fun main() {}\n");
        Lockfile held = new Lockfile(List.of(
                row("org.jetbrains.kotlin:kotlin-stdlib", "2.5.0", Scope.MAIN),
                row("jakarta.persistence:jakarta.persistence-api", "3.2.0", Scope.MAIN)));

        assertThat(GenerateOps.generate(dir, "export-maven", Map.of(), d -> held)
                        .contents()
                        .getFirst())
                .contains("<arg>-parameters</arg>")
                .contains("<javaParameters>true</javaParameters>")
                .contains("<plugin>spring</plugin>")
                .contains("<plugin>jpa</plugin>")
                .contains("<artifactId>kotlin-maven-allopen</artifactId>")
                .contains("<artifactId>kotlin-maven-noarg</artifactId>");
        assertThat(GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held)
                        .contents()
                        .get(1))
                .contains("options.compilerArgs.addAll(listOf(\"-parameters\"))")
                .contains("javaParameters = true")
                .contains("kotlin(\"plugin.spring\") version \"2.5.0\"")
                .contains("kotlin(\"plugin.jpa\") version \"2.5.0\"");
    }

    @Test
    void the_junit_jk_adds_beside_a_test_library_is_a_dependency_of_the_export() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [java.test-dependencies]
                mockito-core = { group = "org.mockito", version = "5.20.0" }
                """);
        Lockfile held = new Lockfile(List.of(
                row("org.mockito:mockito-core", "5.20.0", Scope.TEST),
                row("org.junit.jupiter:junit-jupiter", "6.1.3", Scope.TEST),
                row("org.junit.platform:junit-platform-launcher", "6.1.3", Scope.TEST)));

        GeneratedFiles pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> held);

        assertThat(pom.contents().getFirst())
                .contains("<artifactId>junit-jupiter</artifactId>\n      <version>6.1.3</version>");
    }

    @Test
    void what_an_export_leaves_out_is_named_with_its_member() throws IOException {
        write("jk.toml", """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["core"]
                """);
        write("core/jk.toml", """
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.build-info]

                [test.suites.slow]
                tags = ["slow"]
                """);
        write("core/src/main/java/A.java", "class A {}\n");
        write("core/src/fixtures/java/F.java", "class F {}\n");

        for (String kind : List.of("export-maven", "export-gradle")) {
            assertThat(GenerateOps.generate(dir, kind, Map.of(), d -> null).notes())
                    .as(kind)
                    .contains(
                            "warning|core: [java.build-info] dropped",
                            "warning|core: [test.suites.slow] dropped; its tests are left out of the test run",
                            "warning|core: src/fixtures: its sources dropped; the tests that use them will not compile");
        }
    }

    private static final String ROOT = """
            name = "acme"
            version = "1.0.0"

            [java]
            group = "com.acme"
            version = 25

            """;

    private static String member(String name, String more) {
        return "name = \"" + name + "\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.acme\"\nversion = 25\n\n" + more;
    }

    private String file(GeneratedFiles out, String rel) {
        assertThat(out.error()).isNull();
        return out.contents().get(out.paths().indexOf(dir.resolve(rel).toString()));
    }

    /** A tool asks a member's own repositories alone. */
    @Test
    void a_member_has_the_roots_repositories() throws IOException {
        write("jk.toml", ROOT + """
                [workspace]
                members = ["core"]

                [java.repositories]
                corp = "https://repo.example.com/m2"
                """);
        write("core/jk.toml", member("core", "[java.repositories]\nown = \"https://own.example.com/m2\"\n"));

        assertThat(file(GenerateOps.generate(dir, "export-maven", Map.of(), d -> null), "core/pom.xml"))
                .contains("<url>https://repo.example.com/m2</url>", "<url>https://own.example.com/m2</url>");
        assertThat(file(GenerateOps.generate(dir, "export-gradle", Map.of(), d -> null), "core/build.gradle.kts"))
                .contains("uri(\"https://repo.example.com/m2\")", "uri(\"https://own.example.com/m2\")");
    }

    /** What a sibling pins strictly, Gradle refuses another version of in its dependents. */
    @Test
    void a_dependent_holds_what_its_sibling_pins_at_its_own_version() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"core\", \"app\"]\n");
        write("core/jk.toml", member("core", "[java.managed-dependencies]\njackson = \"com.x:jackson:2.18.0\"\n"));
        write("app/jk.toml", member("app", "[java.dependencies]\ncore.workspace = true\n"));
        Lockfile core = new Lockfile(List.of(row("com.x:jackson", "2.18.0", Scope.MAIN)));
        Lockfile app = new Lockfile(List.of(row("com.x:jackson", "2.19.0", Scope.MAIN)));

        GeneratedFiles out = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> d.endsWith("app") ? app : core);

        assertThat(file(out, "core/build.gradle.kts")).contains("strictly(\"2.18.0\")");
        assertThat(file(out, "app/build.gradle.kts")).contains("strictly(\"2.19.0\")");
    }

    @Test
    void fixtures_left_out_are_named_wherever_they_lie() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"core\", \"app\"]\n");
        write("core/jk.toml", member("core", "[java.test]\nfixtures = \"src/testFixtures/java\"\n"));
        write("app/jk.toml", member("app", "[java.test-dependencies]\ncore = { workspace = true, fixtures = true }\n"));

        for (String kind : List.of("export-maven", "export-gradle")) {
            assertThat(GenerateOps.generate(dir, kind, Map.of(), d -> null).notes())
                    .as(kind)
                    .contains(
                            "warning|core: [java.test] fixtures: src/testFixtures/java: its sources dropped; the tests"
                                    + " that use them will not compile",
                            "warning|app: com.acme:core: fixtures of a workspace member written as the member itself");
        }
    }

    /** The members are read as declared; so is the root, or the two are of two versions. */
    @Test
    void the_root_has_the_version_it_declares() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"core\"]\n");
        write("core/jk.toml", member("core", ""));

        GeneratedFiles out = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> null);

        assertThat(file(out, "build.gradle.kts")).contains("version = \"1.0.0\"");
        assertThat(file(out, "core/build.gradle.kts")).contains("version = \"1.0.0\"");
    }

    /** A tool without features gets what a plain build has; an optional dependency no feature names is that too. */
    @Test
    void what_no_default_feature_turns_on_is_left_out_and_named() throws IOException {
        write("jk.toml", ROOT + """
                [java.features]
                default = ["h2"]

                [java.features.h2]
                deps = ["h2"]

                [java.features.mysql]
                deps = ["mysql-old"]

                [java.runtime-dependencies]
                h2 = { group = "com.h2database", version = "2.3.232", optional = true }
                hsqldb = { group = "org.hsqldb", version = "2.7.4", optional = true }
                mysql-old = { group = "mysql", name = "mysql-connector-java", version = "8.1.0", optional = true }
                """);

        for (String kind : List.of("export-maven", "export-gradle")) {
            GeneratedFiles out = GenerateOps.generate(dir, kind, Map.of(), d -> null);
            assertThat(file(out, kind.equals("export-maven") ? "pom.xml" : "build.gradle.kts"))
                    .as(kind)
                    .contains("h2", "hsqldb")
                    .doesNotContain("mysql-connector-java");
            assertThat(out.notes())
                    .as(kind)
                    .anyMatch(n -> n.startsWith(
                            "warning|[java.features] dropped, with what no default feature turns on (mysql-old)"));
        }
    }

    @Test
    void a_root_without_sources_gives_its_name_to_the_member_that_has_it() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"lib\"]\n");
        // jbock: a src/ of the root's that holds no source.
        write("src/docs/index.md", "docs\n");
        write("lib/jk.toml", member("acme", ""));

        GeneratedFiles maven = GenerateOps.generate(dir, "export-maven", Map.of(), d -> null);
        assertThat(file(maven, "pom.xml")).contains("<artifactId>acme-parent</artifactId>");
        assertThat(file(maven, "lib/pom.xml")).contains("<artifactId>acme</artifactId>");
        assertThat(maven.notes()).contains("warning|name: acme is a member's too; the root is written as acme-parent");
        GeneratedFiles gradle = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> null);
        assertThat(file(gradle, "settings.gradle.kts")).contains("rootProject.name = \"acme-parent\"");
    }

    /** A member inherits the root's tables: each is said once. */
    @Test
    void a_member_does_not_repeat_what_the_root_said() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"core\"]\n\n[publish]\nsign = false\n");
        write("core/jk.toml", member("core", ""));

        for (String kind : List.of("export-maven", "export-gradle")) {
            assertThat(GenerateOps.generate(dir, kind, Map.of(), d -> null).notes())
                    .as(kind)
                    .filteredOn(n -> n.contains("[publish]"))
                    .containsExactly("warning|[publish] dropped");
        }
    }

    /** A Gradle platform gives way to a library that asks for a newer version; jk's does not. */
    @Test
    void gradle_holds_what_a_platform_pinned_at_the_locks_version() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.platform-dependencies]
                bom = { group = "com.x", name = "bom", version = "1" }

                [java.dependencies]
                web = { group = "com.x", name = "web", version = "1.0" }
                """);
        Lockfile held = new Lockfile(List.of(
                row("com.x:web", "1.0", Scope.MAIN),
                pinned("com.y:json", "3.1.7"),
                pinned("com.y:apart", "3.1.7"),
                row("com.y:apart", "2.0", Scope.PROCESSOR)));

        assertThat(GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held)
                        .contents()
                        .get(1))
                .contains("implementation(\"com.y:json\") { version { strictly(\"3.1.7\") } }")
                .doesNotContain("implementation(\"com.x:web\") {")
                .doesNotContain("com.y:apart");
    }

    private static Lockfile.Artifact pinned(String module, String version) {
        return new Lockfile.Artifact(
                module + ":jar:", version, "central", null, null, List.of(Scope.MAIN), List.of(), "com.x:bom:1");
    }

    private static Lockfile.Artifact row(String module, String version, Scope scope) {
        return row(module, version, scope, null);
    }

    private static Lockfile.Artifact row(String module, String version, Scope scope, @Nullable String file) {
        return new Lockfile.Artifact(
                module + ":jar:",
                version,
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:a2af247ec4db6eb8947e18e23e0433e4871a7c5d0a40e1f92e46ede54ae1defe",
                file,
                List.of(scope),
                List.of());
    }

    /** Each dependency has the version of its own class path: a processor's from the processors', the rest from main's. */
    @Test
    void an_export_pins_each_class_path_at_its_own_versions() throws IOException {
        write("jk.toml", """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21

                [java.dependencies]
                guava = "com.google.guava:guava:^32"

                [java.test-dependencies]
                truth = "com.google.truth:truth:^1"

                [java.processor-dependencies]
                tools = "com.google.guava:guava:^33"
                """);
        write("src/main/java/A.java", "class A {}\n");
        List<Lockfile.Artifact> rows = List.of(
                row("com.google.guava:guava", "32.1.3-jre", Scope.MAIN),
                row("com.google.guava:guava", "33.4.0-jre", Scope.PROCESSOR),
                row("com.google.truth:truth", "1.4.0", Scope.TEST),
                row("com.google.truth:truth", "1.9.0", Scope.TEST_PROCESSOR));
        for (List<Lockfile.Artifact> order : List.of(rows, rows.reversed())) {
            Lockfile held = new Lockfile(order);
            String pom = GenerateOps.generate(dir, "export-maven", Map.of(), d -> held)
                    .contents()
                    .getFirst();
            int processors = pom.indexOf("<annotationProcessorPaths>");
            assertThat(pom.substring(0, processors))
                    .contains("<version>32.1.3-jre</version>", "<version>1.4.0</version>")
                    .doesNotContain("33.4.0", "1.9.0");
            assertThat(pom.substring(processors))
                    .contains("<version>33.4.0-jre</version>")
                    .doesNotContain("32.1.3");
            String gradle = GenerateOps.generate(dir, "export-gradle", Map.of(), d -> held)
                    .contents()
                    .get(1);
            assertThat(gradle)
                    .contains(
                            "implementation(\"com.google.guava:guava:32.1.3-jre\")",
                            "annotationProcessor(\"com.google.guava:guava:33.4.0-jre\")",
                            "testImplementation(\"com.google.truth:truth:1.4.0\")");
        }
    }

    /** The locks of a workspace whose jars are {@code jars}, by {@code group:artifact}; another's is not on this machine. */
    private static GenerateOps.Locks held(Map<String, Path> jars, Lockfile lock) {
        return new GenerateOps.Locks() {
            @Override
            public Lockfile of(Path dir) {
                return lock;
            }

            @Override
            public @Nullable Path jar(Lockfile.Artifact row) {
                return jars.get(row.moduleGroup() + ":" + row.moduleArtifact());
            }
        };
    }

    private Path jar(String name, String entry) throws IOException {
        Path jar = dir.resolve(name);
        try (JarOutputStream out = new JarOutputStream(Files.newOutputStream(jar))) {
            out.putNextEntry(new JarEntry(entry));
            out.closeEntry();
        }
        return jar;
    }

    private static final String FULL = "<maven.compiler.proc>full</maven.compiler.proc>";
    private static final String SEARCH = "annotationProcessorPath = jarsOf(configurations.compileClasspath.get())";

    /** Lombok among the provided, as an import writes it: jk's compile finds it, so the exported one does. */
    @Test
    void a_processor_of_the_class_path_runs_in_the_exported_build() throws IOException {
        String head = "name  = \"app\"\nversion = \"1.0.0\"\n\n[java]\ngroup = \"com.example\"\nversion = 21\n\n";
        write("jk.toml", head + "[java.provided-dependencies]\nlombok = \"org.projectlombok:lombok:1.18.48\"\n");
        write("src/main/java/A.java", "class A {}\n");
        Lockfile lock = new Lockfile(List.of(row("org.projectlombok:lombok", "1.18.48", Scope.PROVIDED)));
        Path plain = jar("plain.jar", "a/A.class");
        Path processor = jar("processor.jar", ClasspathProcessors.SERVICE);
        for (Map<String, Path> jars : List.of(Map.of("org.projectlombok:lombok", processor), Map.<String, Path>of())) {
            assertThat(files("export-maven", held(jars, lock)).get("pom.xml")).contains(FULL);
            assertThat(files("export-gradle", held(jars, lock)).get("build.gradle.kts"))
                    .contains(SEARCH);
        }
        GenerateOps.Locks none = held(Map.of("org.projectlombok:lombok", plain), lock);
        assertThat(files("export-maven", none).get("pom.xml")).doesNotContain(FULL);
        assertThat(files("export-gradle", none).get("build.gradle.kts")).doesNotContain(SEARCH);
    }

    /** A member's processor is on the class path of each that uses it, and of its own tests, never of its own main. */
    @Test
    void a_members_processor_runs_where_it_is_on_the_class_path() throws IOException {
        write("jk.toml", ROOT + "[workspace]\nmembers = [\"ap\", \"mid\", \"app\", \"other\"]\n");
        write("ap/jk.toml", member("ap", ""));
        write("ap/src/main/resources/" + ClasspathProcessors.SERVICE, "a.P\n");
        write("mid/jk.toml", member("mid", "[java.dependencies]\nap.workspace = true\n"));
        write("app/jk.toml", member("app", "[java.dependencies]\nmid.workspace = true\n"));
        write("other/jk.toml", member("other", ""));
        for (String m : List.of("ap", "mid", "app", "other")) write(m + "/src/main/java/A.java", "class A {}\n");
        GenerateOps.Locks locks = held(Map.of(), new Lockfile(List.of()));
        Map<String, String> maven = files("export-maven", locks);
        assertThat(maven.get("ap/pom.xml")).contains("<id>default-compile</id>", "<proc>none</proc>", FULL);
        assertThat(maven.get("app/pom.xml")).contains(FULL).doesNotContain("<proc>none</proc>");
        assertThat(maven.get("other/pom.xml")).doesNotContain(FULL);
        Map<String, String> gradle = files("export-gradle", locks);
        assertThat(gradle.get("ap/build.gradle.kts"))
                .contains("testCompileClasspath.get()) + sourceSets.main.get().output")
                .doesNotContain(SEARCH);
        assertThat(gradle.get("app/build.gradle.kts")).contains(SEARCH);
        assertThat(gradle.get("other/build.gradle.kts")).doesNotContain("annotationProcessorPath");
    }

    /** The files of an export by their path in the project. */
    private Map<String, String> files(String kind, GenerateOps.Locks locks) {
        GeneratedFiles out = GenerateOps.generate(dir, kind, Map.of(), locks);
        assertThat(out.error()).isNull();
        Map<String, String> files = new HashMap<>();
        for (int i = 0; i < out.paths().size(); i++) {
            String rel = dir.relativize(Path.of(out.paths().get(i))).toString().replace('\\', '/');
            files.put(rel, out.contents().get(i));
        }
        return files;
    }
}
