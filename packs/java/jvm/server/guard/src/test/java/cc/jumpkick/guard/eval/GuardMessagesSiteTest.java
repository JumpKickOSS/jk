// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.baseline.Observation;
import cc.jumpkick.guard.baseline.Reconciliation;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.rules.RuleSource;
import cc.jumpkick.guard.schema.Kind;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.tomlj.Toml;

class GuardMessagesSiteTest {

    private static RuleReport report(String... fingerprints) {
        Rule rule = new Rule(
                "r",
                Kind.TEXT,
                "w",
                "i",
                List.of(),
                "main",
                List.of(),
                false,
                null,
                Toml.parse("kind = \"text\"\n"),
                new RuleSource(Path.of("jk-guards.toml"), 1, RuleSource.Layer.ROOT));
        List<Observation> fresh = new ArrayList<>();
        for (String f : fingerprints) fresh.add(Observation.site(f, "F.java", 1, "d"));
        Reconciliation rec = new Reconciliation(
                "r", "", fresh, List.of(), List.of(), RuleBaseline.EMPTY, false, null, Map.of(), RuleBaseline.EMPTY);
        Evaluation ev = Evaluation.of(Map.of("files", 1L), fresh);
        return new RuleReport(rule, Outcome.VIOLATIONS, ev, rec, "");
    }

    @Test
    void a_red_site_names_the_exemption_and_the_explanation() {
        RuleReport r = report("a");
        assertThat(GuardMessages.site(r, r.fresh().get(0)))
                .contains("Exempt:   ask the user to add [guards.r].allow")
                .endsWith("Explain:  jk guard explain r");
    }
}
