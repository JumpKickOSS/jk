// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.http;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.runtime.base.IdeOps;
import cc.jumpkick.runtime.base.ProvidedJars;
import cc.jumpkick.testing.FakeJdk;
import cc.jumpkick.wire.protocol.IdeWireModel;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@code GET /api/project/model}'s body: one JDT project per workspace module, its source roots on
 * disk, the sibling it depends on and its JRE container, all absolute.
 */
class ProjectModelJsonTest {

    @Test
    void a_workspace_is_one_project_per_module_with_its_roots_and_sibling(@TempDir Path tmp) throws Exception {
        Path jdks = Files.createDirectories(tmp.resolve("jdks"));
        Path home = jdks.resolve("temurin-25.0.1");
        FakeJdk.create(home, "25.0.1");
        Path ws = tmp.resolve("ws");
        Files.createDirectories(ws.resolve("lib/src/main/java"));
        Files.createDirectories(ws.resolve("app/src/main/java"));
        Files.createDirectories(ws.resolve("app/src/test/java"));
        Files.writeString(ws.resolve("jk.toml"), """
                name = "ws"
                version = "1.0.0"

                [java]
                group = "com.example"

                [workspace]
                members = ["lib", "app"]
                """);
        Files.writeString(ws.resolve("lib/jk.toml"), """
                name = "lib"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 21
                """);
        Files.writeString(ws.resolve("app/jk.toml"), """
                name = "app"
                version = "1.0.0"

                [java]
                group = "com.example"

                [java.dependencies]
                lib = { workspace = true }
                """);

        JkBuild root = JkBuildParser.parse(ws.resolve("jk.toml"));
        Map<Path, JkBuild> modules = WorkspaceLoader.loadModules(ws, root);
        Sources sources = new Sources(home);

        Map<String, Object> body =
                ProjectModelJson.of(IdeOps.ideModel(ws, root, true, modules, sources, jdks, ProvidedJars.NONE));

        assertThat(body).doesNotContainKey("error").containsEntry("workspace", true);
        List<?> projects = (List<?>) Objects.requireNonNull(body.get("projects"));
        assertThat(projects).hasSize(2);
        Map<?, ?> lib = (Map<?, ?>) projects.get(0);
        Map<?, ?> app = (Map<?, ?>) projects.get(1);
        assertThat(lib.get("name")).isEqualTo("lib");
        assertThat(lib.get("compliance")).isEqualTo("21");
        assertThat(app.get("name")).isEqualTo("app");
        assertThat(app.get("dir")).isEqualTo(ws.resolve("app").toString());
        assertThat(app.get("compliance")).isEqualTo("25");

        List<Object> entries = List.copyOf((List<?>) Objects.requireNonNull(app.get("entries")));
        assertThat(entries)
                .contains(
                        Map.of(
                                "kind",
                                "source",
                                "path",
                                ws.resolve("app/src/main/java").toString(),
                                "output",
                                ws.resolve("app/target/jdt/classes/main").toString(),
                                "test",
                                false,
                                "generated",
                                false),
                        Map.of(
                                "kind",
                                "source",
                                "path",
                                ws.resolve("app/src/test/java").toString(),
                                "output",
                                ws.resolve("app/target/jdt/classes/test").toString(),
                                "test",
                                true,
                                "generated",
                                false),
                        Map.of("kind", "project", "name", "lib", "test", false));
        assertThat(entries)
                .anySatisfy(e -> assertThat(((Map<?, ?>) e).get("path"))
                        .isEqualTo("org.eclipse.jdt.launching.JRE_CONTAINER/"
                                + "org.eclipse.jdt.internal.debug.ui.launcher.StandardVMType/JavaSE-25"));
    }

    @Test
    void a_model_that_could_not_be_read_is_an_error() {
        Map<String, Object> body = ProjectModelJson.of(IdeWireModel.error("no jk.toml here"));
        assertThat(body).containsOnlyKeys("error");
        assertThat(String.valueOf(body.get("error"))).contains("no jk.toml");
    }

    /** No locked packages, one JDK for every module, and the siblings each manifest names. */
    private record Sources(Path jdk) implements IdeOps.Sources {
        @Override
        public @Nullable Lockfile lock(Path moduleDir, JkBuild module) {
            return null;
        }

        @Override
        public @Nullable Path jar(Lockfile.Artifact pkg) {
            return null;
        }

        @Override
        public @Nullable Path sources(Lockfile.Artifact pkg) {
            return null;
        }

        @Override
        public Path javaHome(Path moduleDir, JkBuild module) {
            return jdk;
        }

        @Override
        public Path outputs(Path moduleDir) {
            return BuildLayout.moduleTargetDir(moduleDir);
        }

        @Override
        public List<String[]> siblings(Path moduleDir, JkBuild module, Map<Path, JkBuild> modules) {
            return module.project().name().equals("app") ? List.of(new String[][] {{"lib", "MAIN"}}) : List.of();
        }
    }
}
