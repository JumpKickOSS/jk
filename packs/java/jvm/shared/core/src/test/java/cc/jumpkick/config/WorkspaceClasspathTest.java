// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * Workspace-internal classpath resolution, focused on {@code [java.export-dependencies]} acting like a
 * main dependency that also rides transitively to consumers.
 */
class WorkspaceClasspathTest {

    /**
     * The closure a consumer reads siblings' sources through is the classpath closure, as
     * directories and manifests: {@code top} depends on {@code app}, which exports {@code lib}, so
     * both are its siblings in that order, and {@code lib} — depending on nothing — has none.
     */
    @Test
    void closure_siblings_are_the_transitive_dependency_siblings_with_their_manifests(@TempDir Path root)
            throws Exception {
        scaffold(root);
        JkBuild top = JkBuildParser.parse(root.resolve("top/jk.toml"));
        JkBuild lib = JkBuildParser.parse(root.resolve("lib/jk.toml"));

        var siblings = WorkspaceClasspath.closureSiblings(root.resolve("top"), top, Set.of(Scope.EXPORT, Scope.MAIN));

        assertThat(siblings.keySet()).containsExactly(root.resolve("app"), root.resolve("lib"));
        assertThat(siblings.values()).extracting(m -> m.project().name()).containsExactly("app", "lib");
        assertThat(WorkspaceClasspath.closureSiblings(root.resolve("lib"), lib, Set.of(Scope.MAIN)))
                .isEmpty();
    }

    /** lib ←(export)— app ←(main)— top */
    /**
     * A member listed in {@code [workspace] members} with no {@code jk.toml} is fatal for a module
     * that has workspace dependencies. {@code JkBuildParser.parse} on the consumer runs
     * {@code applyWorkspace} → {@code loadModules} and fails before classpath resolve.
     */
    @Test
    void a_member_with_no_manifest_is_fatal_for_a_module_with_workspace_deps(@TempDir Path root) throws Exception {
        scaffold(root);
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [workspace]
                members = ["lib", "app", "top", "not-created-yet"]
                """);

        assertThatThrownBy(() -> JkBuildParser.parse(root.resolve("app/jk.toml")))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining("not-created-yet");
    }

    private static void scaffold(Path root) throws IOException {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [workspace]
                members = ["lib", "app", "top"]
                """);
        module(root, "lib", "");
        module(root, "app", """
                [java.export-dependencies]
                lib = { workspace = true }
                """);
        module(root, "top", """
                [java.dependencies]
                app = { workspace = true }
                """);
    }

    private static void module(Path root, String name, String depsBlock) throws IOException {
        Path dir = Files.createDirectories(root.resolve(name));
        Files.writeString(dir.resolve("jk.toml"), """
                name = "%s"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                %s""".formatted(name, depsBlock));
    }

    @Test
    void kind_tests_outside_test_scope_is_rejected(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [workspace]
                members = ["lib", "app"]
                """);
        module(root, "lib", "");
        Path appToml = root.resolve("app/jk.toml");
        Files.createDirectories(appToml.getParent());
        Files.writeString(appToml, """
                name = "app"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [java.dependencies]
                lib = { workspace = true, kind = "tests" }
                """);
        assertThatThrownBy(() -> JkBuildParser.parse(appToml)).isInstanceOf(JkBuildParseException.class);
    }

    @Test
    void fixtures_outside_test_scope_is_rejected(@TempDir Path root) throws Exception {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [workspace]
                members = ["lib", "app"]
                """);
        module(root, "lib", "");
        Path appToml = root.resolve("app/jk.toml");
        Files.createDirectories(appToml.getParent());
        Files.writeString(appToml, """
                name = "app"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [java.dependencies]
                lib = { workspace = true, fixtures = true }
                """);
        assertThatThrownBy(() -> JkBuildParser.parse(appToml)).isInstanceOf(JkBuildParseException.class);
    }
}
