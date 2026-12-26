// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.facts.ClassFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/**
 * A scope floor, and the output lane's packaged-set check, are judged only by a lane whose view
 * covers every module they count: a build scoped to one module leaves the rest unseen, not gone.
 */
class PartialViewScopeTest {

    @Test
    void a_workspace_view_missing_modules_does_not_call_the_scope_shrunk(@TempDir Path root) throws IOException {
        Path module = root.resolve("m");
        List<String> packages = List.of("a", "b", "c", "d", "e", "f", "g", "h");
        for (String p : packages) {
            Path f = module.resolve("src/main/java/p/" + p + "/" + p.toUpperCase(Locale.ROOT) + ".java");
            Files.createDirectories(f.getParent());
            Files.writeString(f, "");
        }
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), """
                [guards.r]
                kind           = "cycles"
                matching       = "p.(**)"
                across-modules = true
                baseline       = true
                why            = "w"
                """);
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        Rule rule = load.rules().rule("r").orElseThrow();
        assertThat(Evaluators.laneOf(rule)).isEqualTo(Lane.WORKSPACE);
        // three of the eight packages have no class in the view: their module is not indexed yet
        Map<String, ClassFacts> classes = new LinkedHashMap<>();
        for (String p : packages.subList(3, packages.size())) {
            String simple = p.toUpperCase(Locale.ROOT);
            String name = "p/" + p + "/" + simple;
            classes.put(
                    name,
                    new ClassFacts(
                            name,
                            1,
                            "java/lang/Object",
                            List.of(),
                            simple + ".java",
                            List.of(),
                            List.of(),
                            List.of(),
                            Set.of()));
        }
        FactsIndex partial = new FactsIndex(classes, Map.of(), "");
        EvalContext ctx =
                new EvalContext(Lane.WORKSPACE, root, "", null, List.of(module), () -> partial, () -> null, List::of);
        Baseline banked = Baseline.EMPTY.with("r", RuleBaseline.EMPTY.withLane("", Map.of("slices", 8L), List.of()));

        LaneRun.Result result = LaneRun.run(Lane.WORKSPACE, List.of(rule), ctx, banked);

        assertThat(result.reports()).singleElement().satisfies(r -> {
            assertThat(r.outcome()).isNotEqualTo(Outcome.SCOPE_SHRUNK);
            assertThat(r.red()).as(r.note()).isFalse();
        });
        assertThat(result.baseline().of("r").population("")).containsEntry("slices", 8L);
    }
}
