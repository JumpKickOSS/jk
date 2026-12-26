// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.ide;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class IdeSourceRootsTest {

    @Test
    void simple_layout_includes_integration_as_test(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Files.createDirectories(tmp.resolve("test").resolve("src"));
        Files.writeString(tmp.resolve("test/src/UnitTest.java"), "class UnitTest {}");
        Files.createDirectories(tmp.resolve("integration").resolve("src"));
        Files.writeString(tmp.resolve("integration/src/SlowIT.java"), "class SlowIT {}");

        List<IdeSourceRoots.Root> roots = IdeSourceRoots.of(tmp);
        assertThat(roots.stream().map(IdeSourceRoots.Root::relative)).contains("src", "test/src", "integration/src");
        assertThat(roots.stream().filter(r -> "integration".equals(r.relative())))
                .allMatch(IdeSourceRoots.Root::test);
        assertThat(IdeSourceRoots.suites(tmp)).containsExactly("test", "integration");
    }

    /** A fixtures root the member declares is a test root of the IDE too, with its resources. */
    @Test
    void a_declared_fixtures_root_is_a_test_root(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                version = 25

                [java.test]
                fixtures = "src/testFixtures/java"
                """);
        for (String dir : List.of("src/main/java", "src/testFixtures/java", "src/testFixtures/resources")) {
            Files.createDirectories(tmp.resolve(dir));
            Files.writeString(tmp.resolve(dir).resolve("x"), "x");
        }
        assertThat(IdeSourceRoots.of(tmp).stream()
                        .filter(IdeSourceRoots.Root::test)
                        .map(IdeSourceRoots.Root::relative))
                .contains("src/testFixtures/java", "src/testFixtures/resources");
    }

    /** A class-pattern suite has no directory of its own, and is still a suite the IDE runs by name. */
    @Test
    void suites_include_class_pattern_suites(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "m"
                version = "1.0.0"

                [java]
                group = "t"
                version = 25

                [java.test.suites.integration]
                classes = ["*IT"]
                """);
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Files.createDirectories(tmp.resolve("test/src"));
        Files.writeString(tmp.resolve("test/src/UnitTest.java"), "class UnitTest {}");
        Files.writeString(tmp.resolve("test/src/SlowIT.java"), "class SlowIT {}");

        assertThat(IdeSourceRoots.suites(tmp)).containsExactly("test", "integration");
    }

    /** A suite the workspace root declares is a suite of every member, tests of it there or not. */
    @Test
    void a_member_lists_the_suites_its_workspace_root_declares(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "root"
                version = "1.0.0"

                [java]
                group = "t"
                version = 25

                [workspace]
                members = ["m"]

                [test.suites.integration]
                tags = ["integration"]
                """);
        Path member = tmp.resolve("m");
        Files.createDirectories(member.resolve("test/src"));
        Files.writeString(member.resolve("jk.toml"), "name = \"m\"\n");
        Files.createDirectories(member.resolve("src"));
        Files.writeString(member.resolve("src/Main.java"), "class Main {}");
        Files.writeString(member.resolve("test/src/UnitTest.java"), "class UnitTest {}");

        assertThat(IdeSourceRoots.suites(member)).containsExactly("test", "integration");
    }

    @Test
    void traditional_layout_includes_src_integration_java(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        Path main = tmp.resolve("src/main/java");
        Files.createDirectories(main);
        Files.writeString(main.resolve("Main.java"), "class Main {}");
        Path test = tmp.resolve("src/test/java");
        Files.createDirectories(test);
        Files.writeString(test.resolve("UTest.java"), "class UTest {}");
        Path integ = tmp.resolve("src/integration/java");
        Files.createDirectories(integ);
        Files.writeString(integ.resolve("ITest.java"), "class ITest {}");

        List<IdeSourceRoots.Root> roots = IdeSourceRoots.of(tmp);
        assertThat(roots.stream().map(IdeSourceRoots.Root::relative))
                .contains("src/main/java", "src/test/java", "src/integration/java");
        assertThat(roots.stream().filter(r -> r.relative().contains("integration/src")))
                .allMatch(IdeSourceRoots.Root::test);
    }

    @Test
    void traditional_groovy_module_surfaces_groovy_roots(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                groovy = "5.0.4"
                """);
        Path main = tmp.resolve("src/main/groovy");
        Files.createDirectories(main);
        Files.writeString(main.resolve("Main.groovy"), "class Main {}");
        Path test = tmp.resolve("src/test/groovy");
        Files.createDirectories(test);
        Files.writeString(test.resolve("MainTest.groovy"), "class MainTest {}");

        List<IdeSourceRoots.Root> roots = IdeSourceRoots.of(tmp);
        assertThat(roots.stream().map(IdeSourceRoots.Root::relative)).contains("src/main/groovy", "src/test/groovy");
        assertThat(roots.stream().filter(r -> "src/test/groovy".equals(r.relative())))
                .allMatch(IdeSourceRoots.Root::test);
    }

    @Test
    void reserved_top_level_dirs_are_not_suites(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Files.createDirectories(tmp.resolve("docs"));
        Files.writeString(tmp.resolve("docs/Note.java"), "class Note {}");
        assertThat(IdeSourceRoots.suites(tmp)).doesNotContain("docs");
    }

    @Test
    void intellij_iml_contains_integration_root(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        Files.createDirectories(tmp.resolve("src"));
        Files.createDirectories(tmp.resolve("test").resolve("src"));
        Files.writeString(tmp.resolve("test/src/T.java"), "class T {}");
        Files.createDirectories(tmp.resolve("integration").resolve("src"));
        Files.writeString(tmp.resolve("integration/src/I.java"), "class I {}");

        // Unit-level: IdeSourceRoots is what imlXml consumes.
        assertThat(IdeSourceRoots.of(tmp).stream().map(IdeSourceRoots.Root::relative))
                .contains("integration/src");
    }
}
