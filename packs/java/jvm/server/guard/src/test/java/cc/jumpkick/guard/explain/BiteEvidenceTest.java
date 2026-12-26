// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.explain;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.model.GuardsConfig;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Set;
import java.util.stream.Stream;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class BiteEvidenceTest {

    private static RuleSet rules(Path root) throws IOException {
        Files.writeString(root.resolve(GuardsPresence.RULES_FILE), """
                [guards.no-uuid]
                kind       = "forbid"
                signatures = ["java.util.UUID#randomUUID()"]
                instead    = "Ids.next()"
                why        = "one id source"

                [guards.no-todo]
                kind    = "text"
                pattern = "TODO"
                instead = "TODO(<owner>)"
                why     = "owned todos"
                """);
        LoadResult load = GuardRules.load(root, GuardsConfig.ABSENT);
        assertThat(load.hasErrors()).as(load.problems().toString()).isFalse();
        return load.rules();
    }

    private static void lane(Path root, String lane, String line) throws IOException {
        Path dir = Files.createDirectories(RuleSummaries.dir(root));
        Files.writeString(dir.resolve(lane + RuleSummaries.SUFFIX), line + "\n");
    }

    private static String summary(String code, String outcome, String bite) {
        return "{\"code\":\"" + code + "\",\"lane\":\"guard\",\"outcome\":\"" + outcome
                + "\",\"population\":\"classes=3\",\"fresh\":0,\"baselined\":0" + bite + ",\"ts\":1}";
    }

    @Test
    void a_module_rule_no_lane_found_evidence_for_is_missing(@TempDir Path root) throws Exception {
        RuleSet rules = rules(root);
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .as("never evaluated: silence")
                .isEmpty();
        lane(root, "guard_a", summary("no-uuid", "clean", ",\"bite\":false"));
        lane(root, "guard_b", summary("no-uuid", "clean", ",\"bite\":false"));
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .singleElement()
                .satisfies(m -> {
                    assertThat(m.rule().id()).isEqualTo("no-uuid");
                    assertThat(m.note()).contains("add `owner`");
                });
        lane(root, "guard_c", summary("no-uuid", "clean", ",\"bite\":true"));
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .as("one lane with evidence is enough")
                .isEmpty();
    }

    @Test
    void a_signature_no_lane_resolves_is_said_and_one_a_lane_resolves_is_not(@TempDir Path root) throws Exception {
        RuleSet rules = rules(root);
        String both = ",\"bite\":true,\"unresolved\":[\"org.acme.A#x()\",\"org.acme.B#y()\"]";
        lane(root, "guard_a", summary("no-uuid", "clean", both));
        lane(root, "guard_b", summary("no-uuid", "clean", ",\"bite\":true,\"unresolved\":[\"org.acme.B#y()\"]"));
        BiteEvidence evidence = BiteEvidence.of(root, rules, List::of);
        assertThat(evidence.missing()).isEmpty();
        assertThat(evidence.unresolved())
                .extracting(BiteEvidence.Unresolved::signature)
                .containsExactly("org.acme.B#y()");
    }

    @Test
    void the_files_of_a_lane_that_did_not_run_are_deleted(@TempDir Path root) throws Exception {
        rules(root);
        lane(root, "guard_module_a", summary("no-uuid", "clean", ",\"bite\":false"));
        lane(root, "guard_module_gone", summary("no-uuid", "clean", ",\"bite\":true"));
        Files.writeString(RuleSummaries.observations(root, "guard:module:gone"), "{}\n");
        RuleSummaries.keep(root, Set.of("guard:module:a"));
        try (Stream<Path> left = Files.list(RuleSummaries.dir(root))) {
            assertThat(left.map(f -> f.getFileName().toString()))
                    .containsExactly("guard_module_a" + RuleSummaries.SUFFIX);
        }
    }

    @Test
    void records_without_the_bite_field_and_red_rules_are_left_alone(@TempDir Path root) throws Exception {
        RuleSet rules = rules(root);
        lane(root, "guard_a", summary("no-uuid", "clean", ""));
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .as("a record from before the bite field")
                .isEmpty();
        lane(root, "guard_a", summary("no-uuid", "owner-missing", ",\"bite\":false"));
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .as("already red with its own diagnostic")
                .isEmpty();
        lane(root, "guard_a", summary("no-todo", "clean", ",\"bite\":false"));
        assertThat(BiteEvidence.of(root, rules, List::of).missing())
                .as("a tree-lane rule judges its own bite")
                .isEmpty();
    }
}
