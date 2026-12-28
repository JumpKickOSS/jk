// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Scope;
import cc.jumpkick.wire.protocol.GeneratedFiles;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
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
                            "warning|core: src/fixtures: its sources dropped");
        }
    }

    private static Lockfile.Artifact row(String module, String version, Scope scope) {
        return new Lockfile.Artifact(
                module + ":jar:",
                version,
                "central+https://repo.maven.apache.org/maven2/",
                "sha256:a2af247ec4db6eb8947e18e23e0433e4871a7c5d0a40e1f92e46ede54ae1defe",
                null,
                List.of(scope),
                List.of());
    }
}
