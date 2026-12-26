// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.explain;

import cc.jumpkick.guard.eval.Evaluators;
import cc.jumpkick.guard.eval.FixtureProof;
import cc.jumpkick.guard.eval.LaneRun;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.guard.schema.Lane;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * What only every module lane together can say, answered from their summaries once they have run. A
 * module lane sees one module, so a {@code forbid} whose owner and sites live elsewhere is rightly
 * clean there, and a type it cannot resolve may be another module's.
 *
 * <p>A module-lane rule that no lane found evidence for is {@code missing} its bite, unless its
 * fixture proves it ({@link FixtureProof}). A signature whose type no lane resolved bans nothing: a
 * typo, or a library no module has. Rules no lane has evaluated are left alone — silence is not a
 * verdict either way.
 *
 * @param missing the rules with no bite evidence anywhere
 * @param unresolved the signatures nothing was judged against, of rules that otherwise hold
 */
public record BiteEvidence(List<Missing> missing, List<Unresolved> unresolved) {

    /** One rule with no bite evidence anywhere, and the note that says what to add. */
    public record Missing(Rule rule, String note) {}

    /** One signature of {@code rule} whose type no module, classpath or JDK class of the run has. */
    public record Unresolved(Rule rule, String signature) {}

    /** The evidence of the lanes that ran over {@code root}; {@code classpath} is what a fixture compiles against. */
    public static BiteEvidence of(Path root, RuleSet rules, Supplier<List<Path>> classpath) throws IOException {
        Map<String, List<RuleSummaries.Summary>> byRule = new TreeMap<>();
        for (RuleSummaries.Summary s : RuleSummaries.read(root)) {
            byRule.computeIfAbsent(s.code(), k -> new ArrayList<>()).add(s);
        }
        List<Missing> missing = new ArrayList<>();
        List<Unresolved> unresolved = new ArrayList<>();
        for (Rule rule : new LinkedHashMap<>(rules.rules()).values()) {
            if (Evaluators.laneOf(rule) != Lane.MODULE) continue;
            List<RuleSummaries.Summary> seen = byRule.getOrDefault(rule.id(), List.of());
            boolean silent = toothless(seen);
            Set<String> nowhere = nowhere(seen);
            if (!silent && nowhere.isEmpty()) continue;
            FixtureProof proof = rule.fixture() == null ? null : FixtureProof.of(root, rule, classpath.get());
            boolean proved = proof != null && proof.problem() == null;
            if (silent && !proved) {
                missing.add(new Missing(rule, note(rule, seen, proof)));
                continue;
            }
            for (String signature : nowhere) {
                if (proof == null || !proved || proof.unresolved().contains(signature))
                    unresolved.add(new Unresolved(rule, signature));
            }
        }
        return new BiteEvidence(missing, unresolved);
    }

    /** Whether the lanes judged the rule and none found evidence it can fire; one already red has its own diagnostic. */
    private static boolean toothless(List<RuleSummaries.Summary> seen) {
        boolean any = false;
        for (RuleSummaries.Summary s : seen) {
            if (s.bite() == null) continue;
            if (s.bite() || !s.outcome().equals("clean") && !s.outcome().equals("violations")) return false;
            any = true;
        }
        return any;
    }

    /** The signatures every lane that judged the rule failed to resolve. */
    private static Set<String> nowhere(List<RuleSummaries.Summary> seen) {
        Set<String> out = new TreeSet<>();
        for (int i = 0; i < seen.size(); i++) {
            if (i == 0) out.addAll(seen.get(i).unresolved());
            else out.retainAll(seen.get(i).unresolved());
        }
        return out;
    }

    private static String note(Rule rule, List<RuleSummaries.Summary> seen, @Nullable FixtureProof proof) {
        Set<String> notes = new TreeSet<>();
        for (RuleSummaries.Summary s : seen) if (!s.note().isEmpty()) notes.add(s.note());
        String note = LaneRun.noBiteNote(rule, proof);
        // Every lane said the same thing — a type no module resolves is a typo, or a name no module
        // depends on.
        return notes.size() == 1 ? "in every module: " + notes.iterator().next() + " — " + note : note;
    }
}
