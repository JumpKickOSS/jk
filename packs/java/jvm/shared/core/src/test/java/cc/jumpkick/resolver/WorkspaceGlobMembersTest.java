// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Every reader of {@code [workspace] members} takes the build's one expansion: a glob member list
 * gives every one of them the members the build loads, and a glob that matches nothing fails each of
 * them with the build's error.
 */
class WorkspaceGlobMembersTest {

    private static final String UNMATCHED = "[workspace] members entry `libs/*` matches no directory with a jk.toml";

    private static Path workspace(Path root, String modules) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "1.0"

                [java]
                group = "com.acme"

                [workspace]
                members = %s
                """.formatted(modules));
        return root;
    }

    private static void member(Path root, String rel, String dep) throws Exception {
        Path dir = Files.createDirectories(root.resolve(rel));
        String name = dir.getFileName().toString();
        Files.writeString(dir.resolve("jk.toml"), """
                name = "%s"

                [java.dependencies]
                %s = { group = "com.foo", name = "%s", version = "1.0" }
                """.formatted(name, dep, dep));
    }

    @Test
    void a_glob_member_list_gives_every_reader_the_modules_the_build_loads(@TempDir Path dir) throws Exception {
        Path root = workspace(dir, "[\"libs/*\", \"app\"]");
        member(root, "libs/one", "alpha");
        member(root, "libs/two", "beta");
        member(root, "app", "gamma");
        Files.createDirectories(root.resolve("libs/notes")); // no manifest: no module
        JkBuild rootBuild = JkBuildParser.parseLocal(root.resolve("jk.toml"));

        List<Path> build =
                List.copyOf(WorkspaceLoader.loadModules(root, rootBuild).keySet());
        assertThat(build).containsExactly(root.resolve("libs/one"), root.resolve("libs/two"), root.resolve("app"));
        for (String rel : List.of("libs/one", "libs/two", "app"))
            assertThat(WorkspaceModules.members(root)).as(rel).accepts(rel);
        assertThat(WorkspaceModules.members(root)).rejects("libs", "libs/notes", "libs/absent");
        assertThat(WorkspaceModules.members(root.resolve("app"))).rejects("libs/one");
        workspace(dir, "[\"./libs/one/\"]");
        assertThat(WorkspaceModules.members(root)).accepts("libs/one").rejects("app");
        assertThat(WorkspaceModules.memberDirs(root, rootBuild)).containsExactlyElementsOf(build);
        assertThat(DeclaredRoots.loadModules(rootBuild, root, FeatureSelection.DEFAULTS).stream()
                        .map(m -> m.project().name()))
                .containsExactly("one", "two", "app");
    }

    @Test
    void a_glob_that_matches_no_member_fails_every_reader_with_the_build_s_message(@TempDir Path dir) throws Exception {
        Path root = workspace(dir, "[\"libs/*\", \"app\"]");
        member(root, "app", "gamma");
        Files.createDirectories(root.resolve("libs/notes"));
        JkBuild rootBuild = JkBuildParser.parseLocal(root.resolve("jk.toml"));

        List<Supplier<Object>> readers = List.of(
                () -> {
                    try {
                        return WorkspaceLoader.loadModules(root, rootBuild); // the build
                    } catch (IOException e) {
                        throw new AssertionError(e);
                    }
                },
                () -> WorkspaceModules.memberDirs(root, rootBuild),
                () -> DeclaredRoots.loadModules(rootBuild, root, FeatureSelection.DEFAULTS));
        for (Supplier<Object> reader : readers) {
            assertThatThrownBy(reader::get)
                    .isInstanceOf(JkBuildParseException.class)
                    .hasMessage(root.resolve("jk.toml").toAbsolutePath().normalize() + ": " + UNMATCHED);
        }
    }
}
