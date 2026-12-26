// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.BaselineFile;
import cc.jumpkick.guard.baseline.Baselines;
import cc.jumpkick.guard.baseline.Reconciliation;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.rules.GuardRules;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.guard.rules.LoadResult;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.GuardsConfig;
import cc.jumpkick.util.FileLocks;
import java.io.IOException;
import java.nio.file.Path;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * {@code jk guard freeze}: accept a rule's current new violations into the baseline with a reason,
 * or retire a removed rule's entries. Evaluates the one rule in the contexts the judging run would
 * give it. Growth is the only privileged write; the engine tightens on its own.
 *
 * <p>A rule examining far less than its baseline recorded is {@code scope-shrunk}: a plain freeze
 * refuses it, because a shrink is a question, and {@code acceptScope} is the answer that the
 * corpus legitimately shrank — the observed population becomes the floor, with the reason beside
 * it. The floor is every rule's, so {@code acceptScope} answers for one that tolerates no site too:
 * where such a rule finds one, nothing is written.
 */
public final class Freezer {

    /**
     * @param accepted sites (or metric units) newly frozen, or entries dropped by a retire
     * @param total the baseline's entry count after the write
     * @param rebased lanes whose smaller population was accepted as the new floor
     */
    public record Result(@Nullable String error, int accepted, int total, int rebased) {}

    private Freezer() {}

    /**
     * Where a freeze judges a rule: the contexts the judging run gives it, one per module for the
     * module lane and one over the root otherwise; none when no lane judges it.
     */
    @FunctionalInterface
    public interface Contexts {
        List<EvalContext> of(Path root, Lane lane, Rule rule) throws IOException;
    }

    /**
     * Freeze or retire {@code ruleId}'s entries, judging the rule in {@code contexts}, holding the
     * {@link GuardsPresence#baselineLock baseline lock} from the read to the write, so a lane
     * tightening its slice meanwhile neither loses this write nor has its own lost.
     */
    public static Result freeze(
            Path root, String ruleId, @Nullable String reason, boolean retire, boolean acceptScope, Contexts contexts)
            throws IOException {
        return FileLocks.withLock(
                GuardsPresence.baselineLock(root),
                () -> freezeLocked(root, ruleId, reason, retire, acceptScope, contexts));
    }

    private static Result freezeLocked(
            Path root, String ruleId, @Nullable String reason, boolean retire, boolean acceptScope, Contexts contexts)
            throws IOException {
        String refusal = Baselines.freezeRefusal(retire ? "retire" : reason, Baselines.ciMode());
        if (refusal != null) return new Result(refusal, 0, 0, 0);
        Path baselineFile = GuardsPresence.baselineFile(root);
        Baseline baseline = BaselineFile.read(baselineFile);
        GuardsConfig cfg = JkBuildParser.guardsConfig(ManifestPaths.manifestIn(root));
        LoadResult load = GuardRules.load(root, cfg);
        if (load.hasErrors())
            return new Result(
                    "jk-guards.toml did not load: " + load.errors().get(0).render(), 0, 0, 0);
        if (retire) {
            if (load.rules().rule(ruleId).isPresent())
                return new Result(
                        "`" + ruleId + "` is still declared; remove the rule first, then retire its baseline entries",
                        0,
                        0,
                        0);
            int dropped = baseline.of(ruleId).entries().size();
            if (dropped == 0 && baseline.of(ruleId).isEmpty())
                return new Result("the baseline has no entries for `" + ruleId + "`", 0, baseline.entryCount(), 0);
            Baseline after = baseline.without(ruleId);
            BaselineFile.write(baselineFile, after);
            return new Result(null, dropped, after.entryCount(), 0);
        }
        Rule rule = load.rules().rule(ruleId).orElse(null);
        if (rule == null)
            return new Result(
                    "no rule `" + ruleId + "` in jk-guards.toml; ids are "
                            + String.join(", ", load.rules().ids()),
                    0,
                    0,
                    0);
        if (rule.locked() && !acceptScope)
            return new Result(
                    "`" + ruleId + "` is a locked pack rule: its sites are fixed, never accepted",
                    0,
                    baseline.entryCount(),
                    0);
        if (!Evaluators.acceptsBaseline(rule))
            return new Result(
                    "`" + ruleId
                            + "` has breaking = \"forbid\": a breaking change stays red; set breaking = \"baseline\" to accept one with a reason",
                    0,
                    baseline.entryCount(),
                    0);
        boolean tolerates = !rule.locked() && Evaluators.toleratesEntries(rule);
        if (!tolerates && !acceptScope)
            return new Result(
                    "`" + ruleId + "` has no baseline = true, so it tolerates no site; add it to accept today's",
                    0,
                    baseline.entryCount(),
                    0);
        RuleBaseline current = baseline.of(ruleId);
        int accepted = 0;
        int rebased = 0;
        Lane lane = Evaluators.laneOf(rule);
        boolean judged = false;
        String blind = "no lane of a guard run judges it";
        for (EvalContext bare : contexts.of(root, lane, rule)) {
            // The measure may name another rule (`metric matches:<id>`); the lane run hands every
            // evaluator the loaded set, and so must the freeze.
            EvalContext ctx = bare.withRules(load.rules());
            Evaluation e = LaneRun.evaluate(List.of(rule), ctx).get(ruleId);
            if (e == null) continue;
            // A module with nothing to examine (resources only, never built) is not this rule's
            // concern; the lane reports it, the freeze skips it.
            if (e.outcome() == Outcome.BLIND) {
                blind = e.note();
                continue;
            }
            judged = true;
            if (e.outcome() != Outcome.CLEAN
                    && e.outcome() != Outcome.VIOLATIONS
                    && e.outcome() != Outcome.STALE_ALLOW) {
                return new Result(
                        "`" + ruleId + "` is " + e.outcome().id() + " (" + e.note()
                                + "); only violations can be frozen",
                        0,
                        baseline.entryCount(),
                        0);
            }
            String slice = LaneRun.sliceOf(lane, ctx.module());
            Reconciliation rec = Reconciliation.of(
                    ruleId, current, e.observations(), e.population(), slice, Evaluators.toleranceOf(rule));
            String shrunk = rec.scopeShrunk();
            if (shrunk != null && !acceptScope)
                return new Result(
                        "`" + ruleId + "` examines less than its baseline recorded (" + shrunk
                                + (slice.isEmpty() ? "" : " in " + slice)
                                + "); if that is right, run jk guard freeze " + ruleId
                                + " --accept-scope -W \"…\"",
                        0,
                        baseline.entryCount(),
                        0);
            if (!tolerates) {
                if (shrunk == null) continue;
                // Judged as the lane judges it: entries recorded for it are no answer to a site.
                int sites = Reconciliation.of(
                                ruleId,
                                current.withoutEntries(),
                                e.observations(),
                                e.population(),
                                slice,
                                Evaluators.toleranceOf(rule))
                        .fresh()
                        .size();
                if (sites > 0)
                    return new Result(
                            "`" + ruleId + "` tolerates no site"
                                    + (rule.locked() ? " (a locked pack rule)" : " (it has no baseline = true)")
                                    + " and finds " + sites + (slice.isEmpty() ? "" : " in " + slice)
                                    + "; fix that first, then accept its scope",
                            0,
                            baseline.entryCount(),
                            0);
            }
            if (rec.fresh().isEmpty() && shrunk == null) continue;
            accepted += rec.fresh().size();
            String why = reason == null ? "" : reason;
            current = rec.frozen(why, shrunk != null);
            if (shrunk != null) {
                rebased++;
                current = current.withScopeReason(slice, why);
            }
        }
        // A rule that examined nothing anywhere has nothing to accept, which is not "nothing new".
        if (!judged)
            return new Result(
                    "`" + ruleId + "` was not frozen, it examined nothing: " + blind, 0, baseline.entryCount(), 0);
        if (accepted == 0 && rebased == 0) return new Result(null, 0, baseline.entryCount(), 0);
        Baseline after = baseline.with(ruleId, current);
        BaselineFile.write(baselineFile, after);
        return new Result(null, accepted, after.entryCount(), rebased);
    }
}
