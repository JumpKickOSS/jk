// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static cc.jumpkick.runtime.PreflightMemoFixtures.writeProject;
import static cc.jumpkick.runtime.PreflightMemoFixtures.writeWorkspace;
import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.JkBuildParser;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Optional;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The graph rebuild memo. */
class PreflightGraphMemoTest {

    @Test
    void resolve_says_whether_the_graph_came_from_the_memo(@TempDir Path tmp) throws Exception {
        writeProject(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result graph = BuildGraph.resolve(tmp, entry);
        assertThat(graph.fromMemo()).isFalse();
        PreflightMemo.storeGraph(tmp, graph);
        assertThat(PreflightMemo.graphMemoFile(tmp)).exists();

        BuildGraph.Result again = BuildGraph.resolve(tmp, entry);
        assertThat(again.fromMemo()).isTrue();
        assertThat(again.restrict(Set.of(tmp)).fromMemo()).isTrue();
        assertThat(again.topoOrder().stream().map(BuildGraph.BuildUnit::coord).toList())
                .containsExactlyElementsOf(graph.topoOrder().stream()
                        .map(BuildGraph.BuildUnit::coord)
                        .toList());
    }

    @Test
    void tryLoadGraph_rebuilds_without_workspace_loader(@TempDir Path tmp) throws Exception {
        // Multi-module workspace so membership walk would otherwise load modules/
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        assertThat(full.hasErrors()).isFalse();
        assertThat(full.topoOrder()).hasSize(2);
        PreflightMemo.storeGraph(tmp, full);

        Optional<BuildGraph.Result> hit = PreflightMemo.tryLoadGraph(tmp);
        assertThat(hit).isPresent();
        BuildGraph.Result loaded = hit.get();
        assertThat(loaded.hasErrors()).isFalse();
        assertThat(loaded.topoOrder()).hasSize(2);
        assertThat(loaded.topoOrder().stream().map(BuildGraph.BuildUnit::coord).toList())
                .containsExactlyElementsOf(full.topoOrder().stream()
                        .map(BuildGraph.BuildUnit::coord)
                        .toList());
        // Edges: same prereq counts
        assertThat(loaded.edges().keySet()).hasSize(full.edges().keySet().size());
    }

    @Test
    void tryLoadGraph_misses_when_module_toml_changes(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        PreflightMemo.storeGraph(tmp, full);

        Files.writeString(tmp.resolve("a/jk.toml"), """
                name = "a"
                version = "0.2.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25
                """);
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void tryLoadGraph_misses_when_root_gains_sources(@TempDir Path tmp) throws Exception {
        // Root buildability depends on it having sources, not on any toml — the structure key
        // must see the transition or the root module is silently never built.
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        PreflightMemo.storeGraph(tmp, full);
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();

        Files.createDirectories(tmp.resolve("src/main/java"));
        Files.writeString(tmp.resolve("src/main/java/Root.java"), "class Root {}\n");
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void tryLoadGraph_misses_when_workspace_module_list_changes(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        PreflightMemo.storeGraph(tmp, full);
        // Drop b from the workspace list (folder still exists) — entry toml changes structure key.
        Files.writeString(tmp.resolve("jk.toml"), """
                name = "ws"
                version = "0.1.0"

                [java]
                group = "t"
                jdk = { version = "25" }
                version = 25

                [workspace]
                members = ["a"]
                """);
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void resolve_uses_graph_memo_on_second_call(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result first = BuildGraph.resolve(tmp, entry);
        PreflightMemo.storeGraph(tmp, first);
        // Second resolve should hit memo path (same structure)
        BuildGraph.Result second = BuildGraph.resolve(tmp, entry);
        assertThat(second.topoOrder().stream().map(BuildGraph.BuildUnit::coord).toList())
                .isEqualTo(first.topoOrder().stream()
                        .map(BuildGraph.BuildUnit::coord)
                        .toList());
    }

    @Test
    void costOf_from_shape_weights_matches_schedule_inputs(@TempDir Path tmp) {
        // ETA path builds ModuleCost without assembling a plan.
        var cost = EffortWeights.costOf(tmp, Set.of(), 100, 15);
        assertThat(cost.weight()).isEqualTo(100);
        assertThat(cost.testWeight()).isEqualTo(15);
        assertThat(cost.dir()).isEqualTo(tmp);
    }

    @Test
    void tryLoadGraph_misses_when_logic_or_guards_appear_or_leave(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        PreflightMemo.storeGraph(tmp, full);
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();

        Files.createDirectories(tmp.resolve(".jk/scripts"));
        Files.writeString(tmp.resolve(".jk/scripts/after-build.kts"), "println(1)\n");
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();

        PreflightMemo.storeGraph(tmp, BuildGraph.resolve(tmp, entry));
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();
        Files.writeString(tmp.resolve("jk-guards.toml"), "# rules\n");
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();

        PreflightMemo.storeGraph(tmp, BuildGraph.resolve(tmp, entry));
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();
        Files.delete(tmp.resolve("jk-guards.toml"));
        Files.delete(tmp.resolve(".jk/scripts/after-build.kts"));
        Files.delete(tmp.resolve(".jk/scripts"));
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void tryLoadGraph_misses_when_a_sourced_root_gains_a_guard_script(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        Files.createDirectories(tmp.resolve("src/main/java"));
        Files.writeString(tmp.resolve("src/main/java/Root.java"), "class Root {}\n");
        Files.createDirectories(tmp.resolve(".jk/scripts"));
        Files.writeString(tmp.resolve(".jk/scripts/after-build.kts"), "println(1)\n");
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        PreflightMemo.storeGraph(tmp, BuildGraph.resolve(tmp, entry));
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();

        // The root now runs after every member, which only a fresh resolve wires.
        Files.writeString(tmp.resolve(".jk/scripts/guard.kts"), "println(2)\n");

        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void tryLoadGraph_misses_when_a_member_gains_the_first_guard_suite(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        Files.createDirectories(tmp.resolve("src/main/java"));
        Files.writeString(tmp.resolve("src/main/java/Root.java"), "class Root {}\n");
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        PreflightMemo.storeGraph(tmp, BuildGraph.resolve(tmp, entry));
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();

        Files.createDirectories(tmp.resolve("a/src/guard/java"));
        Files.writeString(tmp.resolve("a/src/guard/java/RulesTest.java"), "class RulesTest {}\n");

        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
    }

    @Test
    void tryLoadGraph_misses_when_a_module_glob_gains_a_member(@TempDir Path tmp) throws Exception {
        writeWorkspace(tmp);
        Files.writeString(
                tmp.resolve("jk.toml"),
                Files.readString(tmp.resolve("jk.toml"))
                        .replace("members = [\"a\", \"b\"]", "members = [\"a\", \"b\", \"libs/*\"]"));
        Path one = tmp.resolve("libs/one");
        Files.createDirectories(one);
        Files.writeString(
                one.resolve("jk.toml"), "name = \"one\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"t\"\nversion = 25\n");
        var entry = JkBuildParser.parse(Files.readString(tmp.resolve("jk.toml")));
        BuildGraph.Result full = BuildGraph.resolve(tmp, entry);
        assertThat(full.hasErrors()).isFalse();
        PreflightMemo.storeGraph(tmp, full);
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isPresent();

        // A new member under the glob edits no existing file.
        Path two = tmp.resolve("libs/two");
        Files.createDirectories(two);
        Files.writeString(
                two.resolve("jk.toml"), "name = \"two\"\nversion = \"0.1.0\"\n\n[java]\ngroup = \"t\"\nversion = 25\n");
        assertThat(PreflightMemo.tryLoadGraph(tmp)).isEmpty();
        assertThat(BuildGraph.resolve(tmp, entry).fromMemo()).isFalse();
    }
}
