// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.layout;

import static org.assertj.core.api.Assertions.assertThat;

import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ModuleLayoutTest {

    @Test
    void simple_main_resources_is_top_level_resources(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("resources"));
        assertThat(ModuleLayout.mainResourcesDir(tmp, true)).isEqualTo(tmp.resolve("resources"));
        assertThat(ModuleLayout.roots(tmp).stream().map(ModuleLayout.Root::relative))
                .contains("resources");
    }

    @Test
    void fingerprint_dirs_include_compact_named_suite(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Files.createDirectories(tmp.resolve("test/src"));
        Files.writeString(tmp.resolve("test/src/T.java"), "class T {}");
        Files.createDirectories(tmp.resolve("integration/src"));
        Files.writeString(tmp.resolve("integration/src/I.java"), "class I {}");
        Files.createDirectories(tmp.resolve("resources"));
        Files.writeString(tmp.resolve("resources/a.txt"), "a");
        Files.createDirectories(tmp.resolve("integration/resources"));
        Files.writeString(tmp.resolve("integration/resources/f.txt"), "f");

        List<Path> dirs = ModuleLayout.fingerprintDirs(tmp);
        assertThat(dirs)
                .containsExactly(
                        tmp.resolve("src"), tmp.resolve("resources"), tmp.resolve("test"), tmp.resolve("integration"));
    }

    /** A root that is not there yet is one all the same: what is keyed on it sees it appear. */
    @Test
    void fingerprint_dirs_name_the_roots_that_are_not_there(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("src/main/java"));
        assertThat(ModuleLayout.fingerprintDirs(tmp)).containsExactly(tmp.resolve("src"));
        Files.createDirectories(tmp.resolve("simple"));
        Files.writeString(
                tmp.resolve("simple/jk.toml"),
                "name = \"s\"\nversion = \"1\"\n\n[java]\ngroup = \"t\"\nlayout = \"simple\"\n");
        assertThat(ModuleLayout.fingerprintDirs(tmp.resolve("simple")))
                .containsExactly(
                        tmp.resolve("simple/src"), tmp.resolve("simple/resources"), tmp.resolve("simple/test"));
    }

    /**
     * In the compact layout a sibling directory holding {@code src/} is a test suite; under a
     * workspace root that sibling is a member, so the root's walk stays at its own roots.
     */
    @Test
    void a_workspace_roots_fingerprint_dirs_stop_at_its_own_roots_not_its_members(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "t"
                version = 25

                [workspace]
                members = ["core", "libs/*"]
                """);
        Files.createDirectories(tmp.resolve("src"));
        Files.writeString(tmp.resolve("src/Root.java"), "class Root {}");
        Files.createDirectories(tmp.resolve("test/src"));
        Files.writeString(tmp.resolve("test/src/RootTest.java"), "class RootTest {}");
        for (String member : List.of("core", "libs/util")) {
            Files.createDirectories(tmp.resolve(member).resolve("src"));
            Files.writeString(tmp.resolve(member).resolve("jk.toml"), "name = \"m\"\n");
            Files.writeString(tmp.resolve(member).resolve("src/M.java"), "class M {}");
        }

        List<Path> dirs = ModuleLayout.fingerprintDirs(tmp);
        assertThat(dirs).containsExactly(tmp.resolve("src"), tmp.resolve("resources"), tmp.resolve("test"));
        assertThat(dirs).noneMatch(p -> p.startsWith(tmp.resolve("core")) || p.startsWith(tmp.resolve("libs")));
        assertThat(TestSuites.discover(tmp, ModuleLayout.isCompact(tmp))).containsExactly("test");
        assertThat(ModuleLayout.roots(tmp).stream().map(ModuleLayout.Root::relative))
                .contains("src", "test/src")
                .noneMatch(rel -> rel.startsWith("core") || rel.startsWith("libs"));
    }

    @Test
    void traditional_main_resources_under_src_main(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("src/main/resources"));
        assertThat(ModuleLayout.mainResourcesDir(tmp, false).endsWith("src/main/resources"))
                .isTrue();
    }

    @Test
    void traditional_main_scala_roots(@TempDir Path tmp) {
        assertThat(ModuleLayout.mainScalaRoots(tmp, false))
                .containsExactly(tmp.resolve("src/main/scala"), tmp.resolve("src/main/java"));
        assertThat(ModuleLayout.mainScalaRoots(tmp, true)).containsExactly(tmp.resolve("src"));
    }

    @Test
    void member_inherits_the_workspace_root_layout(@TempDir Path tmp) throws Exception {
        // : a workspace member that omits `layout` inherits the root's — isCompact must honor
        // that, or raw-scan call sites disagree with compile on an ambiguous tree.
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "root"
                version = "1.0.0"

                [java]
                group = "t"
                layout = "simple"
                [workspace]
                members = ["mod"]
                """);
        Path mod = Files.createDirectories(tmp.resolve("mod"));
        Files.writeString(mod.resolve("jk.toml"), """
                name = "mod"
                """);
        // A traditional-looking tree that would otherwise probe to non-compact.
        Files.createDirectories(mod.resolve("src/main/java"));
        Files.writeString(mod.resolve("src/main/java/Foo.java"), "class Foo {}");

        assertThat(ModuleLayout.isCompact(mod))
                .as("member inherits root layout = simple")
                .isTrue();

        // A member with its own explicit layout wins over the root.
        Files.writeString(mod.resolve("jk.toml"), """
                name = "mod"

                [java]
                layout = "traditional"
                """);
        assertThat(ModuleLayout.isCompact(mod)).isFalse();
    }

    private static void writeToml(Path dir) throws Exception {
        Files.writeString(dir.resolve("jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
    }
}
