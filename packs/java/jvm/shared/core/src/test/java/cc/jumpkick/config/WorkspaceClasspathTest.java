// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Objects;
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

    /**
     * A sibling's {@code optional = true} edge onto another module is the sibling's own: it is on
     * the sibling's classpath and never chains to the sibling's consumers.
     */
    @Test
    void a_siblings_optional_module_edge_does_not_chain_to_its_consumer(@TempDir Path root) throws Exception {
        workspace(root, "lib", "app", "top");
        module(root, "lib", "");
        module(root, "app", """
                [java.dependencies]
                lib = { workspace = true, optional = true }
                """);
        module(root, "top", """
                [java.dependencies]
                app = { workspace = true }
                """);

        assertThat(siblings(root, "app", Set.of(Scope.MAIN))).containsExactly("lib");
        assertThat(siblings(root, "top", Set.of(Scope.MAIN))).containsExactly("app");
    }

    /** A Kotlin module takes platform contributions under a full parse; its workspace edges chain as any other's. */
    @Test
    void the_sibling_closure_is_transitive_through_a_kotlin_module(@TempDir Path root) throws Exception {
        workspace(root, "core", "mid", "app");
        module(root, "core", "");
        module(root, "mid", """
                kotlin = "2.0.21"

                [java.export-dependencies]
                core = { workspace = true }
                """);
        module(root, "app", """
                [java.dependencies]
                mid = { workspace = true }
                """);

        assertThat(siblings(root, "app", Set.of(Scope.MAIN))).containsExactly("mid", "core");
    }

    /**
     * The closure walks a module's tables in {@link Scope} order, whatever set names them: a
     * {@code Set.of} iterates in an order salted per JVM, and a classpath keyed on that order would
     * differ from one JVM to the next. Main edges come first, as Maven puts compile dependencies
     * ahead of test ones.
     */
    @Test
    void the_sibling_closure_takes_main_edges_before_test_edges_whatever_order_the_scope_set_iterates(
            @TempDir Path root) throws Exception {
        workspace(root, "model", "host", "kit", "core");
        module(root, "model", "");
        module(root, "host", """
                [java.test]
                fixtures = true
                """);
        module(root, "kit", "");
        module(root, "core", """
                [java.dependencies]
                model = { workspace = true }
                host = { workspace = true }

                [java.test-dependencies]
                kit = { workspace = true }
                host = { workspace = true, fixtures = true }
                """);
        Set<Scope> testFirst =
                new LinkedHashSet<>(List.of(Scope.TEST_DEV, Scope.TEST, Scope.PROVIDED, Scope.MAIN, Scope.EXPORT));
        Set<Scope> mainFirst =
                new LinkedHashSet<>(List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.TEST, Scope.TEST_DEV));

        for (Set<Scope> scopes : List.of(mainFirst, testFirst)) {
            assertThat(siblings(root, "core", scopes))
                    .as("closure for scopes iterated as %s", scopes)
                    .containsExactly("model", "host", "kit");
        }
    }

    /** A {@code [java.provided-dependencies]} sibling is seen by a compile and a test, and by nothing that runs. */
    @Test
    void a_provided_sibling_is_in_the_compile_closure_and_out_of_the_runtime_one(@TempDir Path root) throws Exception {
        workspace(root, "api", "plugin");
        module(root, "api", "");
        module(root, "plugin", """
                [java.provided-dependencies]
                api = { workspace = true }
                """);

        assertThat(siblings(root, "plugin", Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED)))
                .containsExactly("api");
        assertThat(siblings(root, "plugin", Set.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)))
                .isEmpty();
    }

    /**
     * A published coordinate in the lock names a workspace member. The member, with the manifest
     * its own dependencies are read from, and the siblings it depends on join the consumer.
     */
    @Test
    void a_lock_edge_onto_a_member_puts_that_member_and_its_siblings_in_the_closure(@TempDir Path root)
            throws Exception {
        workspace(root, "base", "lib", "app");
        module(root, "base", "");
        module(root, "lib", """
                [java.dependencies]
                base = { workspace = true }
                leaf = "com.foo:leaf:1.0"
                """);
        module(root, "app", """
                [java.dependencies]
                middle = "com.foo:middle:1.0"
                """);
        assertThat(siblings(root, "app", Set.of(Scope.MAIN)))
                .as("with no lock nothing says middle needs a member")
                .isEmpty();
        Files.writeString(root.resolve("jk-lock.toml"), """
                version = 1
                generated-by = "test"
                resolution-algorithm = "pubgrub-v1"

                [[artifact]]
                name     = "com.foo:middle:jar:"
                version  = "1.0"
                source   = "central+https://repo.maven.apache.org/maven2/"
                checksum = "sha256:00"
                scopes   = ["main"]
                deps = [
                  "com.ex:lib:jar:@0.1.0",
                ]
                """);

        JkBuild app = JkBuildParser.parse(root.resolve("app/jk.toml"));
        var closure = WorkspaceClasspath.closureSiblings(root.resolve("app"), app, Set.of(Scope.MAIN));

        assertThat(closure.keySet()).containsExactly(root.resolve("lib"), root.resolve("base"));
        assertThat(Objects.requireNonNull(closure.get(root.resolve("lib")))
                        .dependencies()
                        .of(Scope.MAIN))
                .extracting(Dependency::module)
                .contains("com.foo:leaf");
    }

    /** The names of the siblings {@code module} reaches over {@code scopes}, in the closure's order. */
    private static List<String> siblings(Path root, String module, Set<Scope> scopes) throws IOException {
        Path dir = root.resolve(module);
        JkBuild build = JkBuildParser.parse(dir.resolve("jk.toml"));
        return WorkspaceClasspath.closureSiblings(dir, build, scopes).values().stream()
                .map(m -> m.project().name())
                .toList();
    }

    private static void workspace(Path root, String... members) throws IOException {
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "com.ex"
                jdk = { version = "25" }
                [workspace]
                members = ["%s"]
                """.formatted(String.join("\", \"", members)));
    }
}
