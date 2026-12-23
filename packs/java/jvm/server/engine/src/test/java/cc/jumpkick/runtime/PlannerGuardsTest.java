// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.host.BuildStamps;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.function.Supplier;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * The guard planner names a module the way every evaluator and baseline entry does, and parses the
 * rule layers once per content stamp.
 */
class PlannerGuardsTest {

    @Test
    void a_lane_key_spells_an_out_of_root_member_by_its_workspace_relative_path(@TempDir Path dir) throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Path sib = Files.createDirectories(dir.resolve("sib"));
        List<String> tokens = GuardKeys.workspaceTokens(root, List.of(root, root.resolve("app"), sib));
        assertThat(tokens)
                .as("a key with an absolute path in it is a key no other machine can hit")
                .containsExactly("facts::absent", "facts:app:absent", "facts:../sib:absent");
    }

    @Test
    void the_workspace_lane_key_moves_when_a_gone_source_comes_back(@TempDir Path root) throws Exception {
        Path app = root.resolve("app");
        String internal = PlannerGuardsTest.class.getName().replace('.', '/');
        Path classes = BuildLayout.moduleTargetDir(app).resolve("classes");
        Path target = classes.resolve(internal + ".class");
        Files.createDirectories(target.getParent());
        try (InputStream in = PlannerGuardsTest.class.getClassLoader().getResourceAsStream(internal + ".class")) {
            Files.copy(in, target);
        }
        Path source = app.resolve("src/main/java").resolve(internal + ".java");
        Files.writeString(
                classes.resolve(BuildStamps.JAVA),
                "TASK compile-main\n" + BuildStamps.SOURCE_LINE + "none " + source + "\n");

        List<String> gone = GuardKeys.workspaceLaneTokens(root, List.of(app), false);
        assertThat(gone).contains("removed:app:" + internal);

        Files.createDirectories(source.getParent());
        Files.writeString(source, "");
        List<String> back = GuardKeys.workspaceLaneTokens(root, List.of(app), false);
        assertThat(back)
                .as("the class is the workspace's again, so a verdict cached without it does not answer")
                .isNotEqualTo(gone)
                .noneMatch(t -> t.startsWith("removed:"));
    }

    /**
     * A split-package allow is judged against sources no index shows yet, so a source added since
     * the last compile moves the key, as does one in a module with no index at all.
     */
    @Test
    void the_workspace_lane_key_moves_when_a_source_no_index_shows_appears(@TempDir Path root) throws Exception {
        Path app = root.resolve("app");
        Path lib = root.resolve("lib");
        String internal = PlannerGuardsTest.class.getName().replace('.', '/');
        Path classes = BuildLayout.moduleTargetDir(app).resolve("classes");
        Path target = classes.resolve(internal + ".class");
        Files.createDirectories(target.getParent());
        try (InputStream in = PlannerGuardsTest.class.getClassLoader().getResourceAsStream(internal + ".class")) {
            Files.copy(in, target);
        }
        Path source = app.resolve("src/main/java").resolve(internal + ".java");
        Files.createDirectories(source.getParent());
        Files.writeString(source, "");
        Files.writeString(
                classes.resolve(BuildStamps.JAVA),
                "TASK compile-main\n" + BuildStamps.SOURCE_LINE + "none " + source + "\n");
        List<Path> modules = List.of(app, lib);

        List<String> before = GuardKeys.workspaceLaneTokens(root, modules, true);
        Path added = app.resolve("src/main/java/org/example/shared/Added.java");
        Files.createDirectories(added.getParent());
        Files.writeString(added, "package org.example.shared;\nclass Added {}\n");
        List<String> unread = GuardKeys.workspaceLaneTokens(root, modules, true);
        assertThat(unread)
                .as("a source the last compile did not read may hold an allowed package")
                .isNotEqualTo(before)
                .contains("unseen:app:org.example.shared");

        Path libSource = lib.resolve("src/main/java/org/example/other/Lib.java");
        Files.createDirectories(libSource.getParent());
        Files.writeString(libSource, "package org.example.other;\nclass Lib {}\n");
        assertThat(GuardKeys.workspaceLaneTokens(root, modules, true))
                .as("a module with no index shows none of its packages")
                .contains("unseen:lib:org.example.other");
        assertThat(GuardKeys.workspaceLaneTokens(root, modules, false))
                .as("no allow to judge, no walk")
                .noneMatch(t -> t.startsWith("unseen:"));
    }

    /**
     * A rules file saved while the load runs moves the stamp. The memo is stored under the stamp
     * the load began with, so the next call reloads instead of serving the earlier read under the
     * new stamp for the engine's lifetime.
     */
    @Test
    void a_rules_file_saved_during_the_load_is_reloaded_by_the_next_call(@TempDir Path root) throws Exception {
        Path file = GuardsPresence.rulesFile(root);
        Files.writeString(file, "# first\n", StandardCharsets.UTF_8);
        PlannerGuards.GuardsPlan plan = new PlannerGuards.GuardsPlan(true, root, GuardsConfig.ABSENT);
        List<LoadResult> loads = new ArrayList<>();
        Supplier<LoadResult> loader = () -> {
            LoadResult load = new LoadResult(new RuleSet(Map.of(), Map.of(), GuardsConfig.ABSENT), List.of());
            loads.add(load);
            if (loads.size() == 1) {
                try {
                    Files.writeString(file, "# saved while the first load ran\n", StandardCharsets.UTF_8);
                } catch (IOException e) {
                    throw new UncheckedIOException(e);
                }
            }
            return load;
        };

        assertThat(PlannerGuards.rules(plan, loader)).isSameAs(loads.get(0));
        assertThat(PlannerGuards.rules(plan, loader))
                .as("the file moved under the first load, so its result is not served again")
                .isSameAs(loads.get(1));
        assertThat(PlannerGuards.rules(plan, loader))
                .as("the second load read the file as it is, so it is memoized")
                .isSameAs(loads.get(1));
        assertThat(loads).hasSize(2);
    }

    /**
     * The loaded rule set carries the manifest's {@code [guards]} table, which no rules file names:
     * an edit to it alone must reach the next build's lanes, not the table the engine read first.
     */
    @Test
    void a_changed_guards_table_is_not_served_the_rules_loaded_under_the_old_one(@TempDir Path root) throws Exception {
        Files.writeString(GuardsPresence.rulesFile(root), "# rules\n", StandardCharsets.UTF_8);
        GuardsConfig before = new GuardsConfig(true, null, true);
        GuardsConfig after = new GuardsConfig(true, "reports/jacoco.xml", true);

        LoadResult first = PlannerGuards.rules(new PlannerGuards.GuardsPlan(true, root, before), () -> loaded(before));
        LoadResult second = PlannerGuards.rules(new PlannerGuards.GuardsPlan(true, root, after), () -> loaded(after));

        assertThat(first.rules().config()).isEqualTo(before);
        assertThat(second.rules().config())
                .as("the coverage report the edited table names")
                .isEqualTo(after);
    }

    private static LoadResult loaded(GuardsConfig config) {
        return new LoadResult(new RuleSet(Map.of(), Map.of(), config), List.of());
    }

    @Test
    void the_model_output_and_tree_lanes_expand_a_glob_member_list_as_the_build_does(@TempDir Path dir)
            throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "1"

                [java]
                group = "p"

                [workspace]
                members = ["services/*"]
                """);
        for (String m : List.of("a", "b")) {
            Path d = Files.createDirectories(root.resolve("services").resolve(m));
            Files.writeString(
                    d.resolve("jk.toml"), "name = \"" + m + "\"\nversion = \"1\"\n\n[java]\n" + "group = \"p\"\n");
        }
        assertThat(PlannerGuards.workspaceModuleDirs(root, null))
                .hasSize(2)
                .containsExactlyElementsOf(
                        WorkspaceLoader.loadModules(root, JkBuildParser.parseLocal(root.resolve("jk.toml")))
                                .keySet());
    }

    @Test
    void a_glob_that_matches_no_member_fails_the_guard_s_member_reads_as_it_fails_the_build(@TempDir Path dir)
            throws Exception {
        Path root = Files.createDirectories(dir.resolve("ws"));
        Files.writeString(root.resolve("jk.toml"), """
                name = "ws"
                version = "1"

                [java]
                group = "p"

                [workspace]
                members = ["services/*"]
                """);
        Files.createDirectories(root.resolve("services/notes"));
        String message = root.resolve("jk.toml").toAbsolutePath().normalize()
                + ": [workspace] members entry `services/*` matches no directory with a jk.toml";

        assertThatThrownBy(() -> WorkspaceLoader.loadModules(root, JkBuildParser.parseLocal(root.resolve("jk.toml"))))
                .hasMessage(message);
        assertThatThrownBy(() -> PlannerGuards.workspaceModuleDirs(root, null)).hasMessage(message);
        assertThatThrownBy(() -> PlannerGuards.guardSuiteSeen(root)).hasMessage(message);
    }
}
