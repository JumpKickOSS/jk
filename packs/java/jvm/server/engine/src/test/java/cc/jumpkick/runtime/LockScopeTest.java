// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParseException;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PathSource;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Objects;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * {@link LockPlans#lockScope}: every lock entry point (JSONL cascade, HTTP/MCP job) must
 * resolve the same single scope — workspace root with the merged union — so a module-scoped lock
 * can never overwrite the root {@code jk-lock.toml} with one module's closure.
 */
class LockScopeTest {

    private static void workspace(Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                version = 25

                [workspace]
                members = ["core", "app"]
                """);
        Files.createDirectories(tmp.resolve("core"));
        Files.writeString(tmp.resolve("core/jk.toml"), """
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                version = 25

                [java.dependencies]
                gson = { group = "com.google.code.gson", name = "gson", version = "2.11.0" }
                """);
        Files.createDirectories(tmp.resolve("app"));
        Files.writeString(tmp.resolve("app/jk.toml"), """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                version = 25

                [java.dependencies]
                core = { group = "com.example", name = "core", version = "1.0.0" }
                """);
    }

    private static List<String> depModules(JkBuild build) {
        return build.dependencies().byScope().values().stream()
                .flatMap(List::stream)
                .map(Dependency::module)
                .toList();
    }

    @Test
    void workspace_root_locks_the_merged_union(@TempDir Path tmp) throws Exception {
        workspace(tmp);

        var scope = LockPlans.lockScope(tmp);

        assertThat(scope.lockDir()).isEqualTo(tmp);
        // The merged model carries a dependency declared only in a member.
        assertThat(depModules(scope.effective())).anyMatch(m -> m.contains("gson"));
    }

    @Test
    void workspace_member_redirects_to_the_root_scope(@TempDir Path tmp) throws Exception {
        workspace(tmp);

        var scope = LockPlans.lockScope(tmp.resolve("app"));

        // Never the member dir: a module-scoped resolution over the root lock truncates it.
        assertThat(scope.lockDir()).isEqualTo(tmp);
        // And never just the member's closure: the union includes the sibling-only dep.
        assertThat(depModules(scope.effective())).anyMatch(m -> m.contains("gson"));
    }

    @Test
    void a_member_pinned_at_unresolved_is_refused_at_its_manifest_line(@TempDir Path tmp) throws Exception {
        workspace(tmp);
        Files.writeString(tmp.resolve("core/jk.toml"), """
                name  = "core"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                gson = { group = "com.google.code.gson", name = "gson", version = "2.11.0" }

                [java.platform-dependencies]
                netty-bom = { group = "io.netty", version = "unresolved" }
                """);

        assertThatThrownBy(() -> LockPlans.lockScope(tmp))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(tmp.resolve("core/jk.toml") + ":12 [java.platform-dependencies] netty-bom")
                .hasMessageContaining("io.netty:netty-bom has placeholder version `unresolved`");
    }

    @Test
    void a_standalone_project_pinned_at_unresolved_is_refused_before_it_resolves(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name  = "solo"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                guava = { group = "com.google.guava", version = "unresolved" }
                """);

        assertThatThrownBy(() -> LockPlans.lockScope(tmp))
                .isInstanceOf(JkBuildParseException.class)
                .hasMessageContaining(tmp.resolve("jk.toml") + ":9 [java.dependencies] guava");
    }

    @Test
    void standalone_project_locks_itself(@TempDir Path tmp) throws Exception {
        Files.writeString(tmp.resolve("jk.toml"), """
                name  = "solo"
                version = "1.0.0"

                [java]
                group = "com.example"
                jdk = { version = "25" }
                version = 25
                """);

        var scope = LockPlans.lockScope(tmp);

        assertThat(scope.lockDir()).isEqualTo(tmp);
    }

    @Test
    void a_members_path_dependencies_reach_the_merged_union_relative_to_the_root(@TempDir Path tmp) throws Exception {
        Path ws = Files.createDirectories(tmp.resolve("ws"));
        Files.writeString(ws.resolve("jk.toml"), """
                name  = "root"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [workspace]
                members = ["libs/app"]
                """);
        Files.createDirectories(ws.resolve("libs/app"));
        Files.writeString(ws.resolve("libs/app/jk.toml"), """
                name  = "app"
                version = "1.0.0"

                [java]
                group = "com.example"
                version = 25

                [java.dependencies]
                outside = { path = "../../../outside" }

                [java.variants.tier]
                default = "paid"
                [java.variants.tier.free]
                [java.variants.tier.paid]
                [java.variants.tier.paid.dependencies]
                vendored = { path = "../vendored" }
                """);

        var scope = LockPlans.lockScope(ws);

        assertThat(scope.effective().dependencies().byScope().values().stream()
                        .flatMap(List::stream)
                        .map(Dependency::pathSource)
                        .filter(Objects::nonNull)
                        .map(PathSource::rawPath))
                .containsExactlyInAnyOrder("../outside", "libs/vendored");
    }
}
