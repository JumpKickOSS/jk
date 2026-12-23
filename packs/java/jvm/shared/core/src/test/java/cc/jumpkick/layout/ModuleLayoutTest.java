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

        List<Path> dirs = ModuleLayout.fingerprintDirs(tmp, false);
        assertThat(dirs).anyMatch(p -> p.endsWith("integration") || p.toString().contains("integration"));
        assertThat(dirs).anyMatch(p -> p.endsWith("resources"));
        assertThat(dirs).anyMatch(p -> p.endsWith("test") || p.toString().contains("test/src"));
        assertThat(dirs)
                .anyMatch(p ->
                        p.toString().contains("integration") && p.toString().contains("resources"));
    }

    @Test
    void watch_dirs_are_the_simple_layouts_source_and_resource_trees(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        for (String dir :
                List.of("src", "resources", "test/src", "test/resources", "integration/src", "integration/resources")) {
            Files.createDirectories(tmp.resolve(dir));
        }
        Files.writeString(tmp.resolve("src/Main.java"), "class Main {}");
        Files.writeString(tmp.resolve("integration/src/I.java"), "class I {}");

        assertThat(ModuleLayout.watchDirs(tmp, false))
                .as("a suite's whole directory is not a root: a stray file beside test/src wakes no loop")
                .containsExactly(
                        tmp.resolve("src"),
                        tmp.resolve("resources"),
                        tmp.resolve("test/src"),
                        tmp.resolve("test/resources"),
                        tmp.resolve("integration/src"),
                        tmp.resolve("integration/resources"));
        assertThat(ModuleLayout.watchDirs(tmp, true)).containsExactly(tmp.resolve("src"), tmp.resolve("resources"));
    }

    @Test
    void watch_dirs_name_trees_not_made_yet(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("src"));
        Files.createDirectories(tmp.resolve("integration/src"));
        Files.writeString(tmp.resolve("integration/src/I.java"), "class I {}");

        assertThat(ModuleLayout.watchDirs(tmp, false))
                .as("a tree made after the loop starts is watched once it appears")
                .containsExactly(
                        tmp.resolve("src"),
                        tmp.resolve("resources"),
                        tmp.resolve("test/src"),
                        tmp.resolve("test/resources"),
                        tmp.resolve("integration/src"),
                        tmp.resolve("integration/resources"));
        assertThat(ModuleLayout.watchDirs(tmp, true)).containsExactly(tmp.resolve("src"), tmp.resolve("resources"));
    }

    @Test
    void watch_dirs_of_the_traditional_layout_are_src(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        Files.createDirectories(tmp.resolve("src/main/java"));
        Files.createDirectories(tmp.resolve("src/main/resources"));
        Files.createDirectories(tmp.resolve("src/test/resources"));

        assertThat(ModuleLayout.watchDirs(tmp, false)).containsExactly(tmp.resolve("src"));
        assertThat(ModuleLayout.watchDirs(tmp, true)).containsExactly(tmp.resolve("src"));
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

        List<Path> dirs = ModuleLayout.fingerprintDirs(tmp, false);
        assertThat(dirs).contains(tmp.resolve("src"), tmp.resolve("test/src"), tmp.resolve("test"));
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
    void named_suite_resources_convention(@TempDir Path tmp) throws Exception {
        writeToml(tmp);
        assertThat(ModuleLayout.suiteResourcesDir(tmp, true, "test")).isEqualTo(tmp.resolve("test/resources"));
        assertThat(ModuleLayout.suiteResourcesDir(tmp, true, "integration"))
                .isEqualTo(tmp.resolve("integration/resources"));
        Files.createDirectories(tmp.resolve("integration/src"));
        Files.writeString(tmp.resolve("integration/src/ITest.java"), "class ITest {}");
        Files.createDirectories(tmp.resolve("integration/resources"));
        Files.writeString(tmp.resolve("integration/resources/f.txt"), "x");
        assertThat(ModuleLayout.suiteResourceDirs(tmp, true, List.of("integration")))
                .anyMatch(p -> p.endsWith("resources") && p.toString().contains("integration"));
        assertThat(ModuleLayout.roots(tmp).stream().map(ModuleLayout.Root::relative))
                .contains("integration/src", "integration/resources");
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
