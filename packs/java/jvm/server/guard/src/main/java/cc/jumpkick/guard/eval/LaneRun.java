// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.baseline.Baseline;
import cc.jumpkick.guard.baseline.Reconciliation;
import cc.jumpkick.guard.baseline.RuleBaseline;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.guard.schema.Kind;
import cc.jumpkick.guard.schema.Lane;
import cc.jumpkick.guard.validate.EngineValidations;
import cc.jumpkick.run.ParallelMap;
import java.io.IOException;
import java.util.ArrayList;
import java.util.EnumMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * Runs every rule a lane owns. Collected: one run reports every red rule. A throwing evaluator is
 * that rule's {@code scanner-failed}; the next rule still runs. Reconciliation against the baseline
 * is applied per rule; the tightened baseline is returned for the engine to write (never under CI).
 */
public final class LaneRun {

    private LaneRun() {}

    /**
     * @param reports one per rule the lane owns, in id order
     * @param baseline the baseline after tightening (identical to the input when nothing tightened)
     * @param tightened how many entries were dropped or lowered
     * @param unseen what the lane's view lacks of what it counts ({@link #unseen(EvalContext)});
     *     non-empty only when a rule would have tightened or called its scope shrunk, which it then
     *     did not
     * @param unseenModules how many of the lane's modules this run has not seen ({@link
     *     UnseenModules}), counted only when {@code unseen} is non-empty
     */
    public record Result(
            Lane lane,
            List<RuleReport> reports,
            Baseline baseline,
            int tightened,
            List<String> unseen,
            int unseenModules) {

        public Result(Lane lane, List<RuleReport> reports, Baseline baseline, int tightened) {
            this(lane, reports, baseline, tightened, List.of(), 0);
        }

        public Result {
            unseen = List.copyOf(unseen);
        }

        public boolean red() {
            for (RuleReport r : reports) if (r.red()) return true;
            return false;
        }

        public List<RuleReport> redReports() {
            List<RuleReport> out = new ArrayList<>();
            for (RuleReport r : reports) if (r.red()) out.add(r);
            return out;
        }

        /** Guard tests that did not run on this machine; each carries the notice to print. */
        public List<RuleReport> skippedReports() {
            List<RuleReport> out = new ArrayList<>();
            for (RuleReport r : reports) {
                if (r.outcome() == Outcome.SKIPPED || r.outcome() == Outcome.NOT_HERE) out.add(r);
            }
            return out;
        }

        /**
         * The tools the lane's verdict stands on, or empty when it reached none: a guard skipped for
         * want of tools it names makes the verdict this machine's while every one of them is
         * missing, one that names none is judged again next build, and one that does not apply on
         * this platform is part of this platform's verdict.
         */
        public Optional<Set<String>> verdictTools() {
            Set<String> tools = new TreeSet<>();
            for (RuleReport r : reports) {
                if (r.outcome() != Outcome.SKIPPED) continue;
                List<String> named = r.evaluation().tools();
                if (named.isEmpty()) return Optional.empty();
                tools.addAll(named);
            }
            return Optional.of(tools);
        }

        public int freshCount() {
            int n = 0;
            for (RuleReport r : reports) n += r.fresh().size();
            return n;
        }
    }

    /**
     * What the lane's view lacks of what its rules count, sorted as the lane reports it: main
     * source files with no class for a bytecode lane, modules with no packaged artefact for the
     * output lane; empty for a lane that sees the tree itself. A view that cannot be read lacks
     * everything it would have shown.
     */
    static List<String> unseen(EvalContext ctx) {
        return switch (ctx.lane()) {
            case MODULE, WORKSPACE -> ClassesView.uncompiled(ctx);
            case OUTPUT -> {
                try {
                    yield OutputArtifacts.unbuilt(OutputArtifacts.of(
                            ctx.root(), ctx.modules(), ctx.rules().config().coverageReport()));
                } catch (IOException unreadable) {
                    yield List.of("root");
                }
            }
            default -> List.of();
        };
    }

    /** The rules of {@code set} this lane owns for {@code module} ({@code ""} at the root). */
    public static List<Rule> rulesFor(Lane lane, RuleSet set, String module) {
        List<Rule> out = new ArrayList<>();
        for (String id : set.ids()) {
            Rule r = set.rules().get(id);
            if (r == null || Evaluators.laneOf(r) != lane) continue;
            if (lane == Lane.MODULE && !r.applies(module)) continue;
            out.add(r);
        }
        return out;
    }

    /**
     * Whether lane {@code lane} evaluating {@code rules} reaches a verdict, for its run and its
     * forecast alike: with no rule and no validation it evaluates nothing and keeps nothing.
     */
    public static boolean judges(Lane lane, List<Rule> rules) {
        return !rules.isEmpty() || EngineValidations.applies(lane);
    }

    /**
     * The baseline slice a lane's verdict on {@code rule} owns: the module for a module lane, the
     * root otherwise — except a workspace-scoped guard test, which runs in its suite's module lane
     * but judges the whole tree, so its entries live in the root slice where freeze puts them.
     */
    public static String sliceOf(Lane lane, Rule rule, String module) {
        if (rule.kind() == Kind.TEST && Evaluators.laneOf(rule) == Lane.WORKSPACE) return "";
        return lane == Lane.MODULE ? module : "";
    }

    public static Result run(Lane lane, List<Rule> rules, EvalContext ctx, Baseline baseline) {
        List<RuleReport> reports = new ArrayList<>();
        Baseline current = baseline;
        int tightened = 0;
        List<String> unseen = null;
        Map<String, Evaluation> evaluations = evaluate(rules, ctx);
        for (Rule rule : rules) {
            Evaluation ev = evaluations.getOrDefault(rule.id(), Evaluation.failed("the evaluator returned no result"));
            // Entries are tolerated only for a rule that says `baseline = true`: dropping the flag
            // makes the sites it tolerated red again. The population floor is kept either way.
            RuleBaseline before = !Evaluators.acceptsBaseline(rule)
                    ? RuleBaseline.EMPTY
                    : Evaluators.toleratesEntries(rule)
                            ? current.of(rule.id())
                            : current.of(rule.id()).withoutEntries();
            if (ev.outcome() == Outcome.CLEAN || ev.outcome() == Outcome.VIOLATIONS) {
                String slice = sliceOf(lane, rule, ctx.module());
                Reconciliation rec = Reconciliation.of(
                        rule.id(), before, ev.observations(), ev.population(), slice, Evaluators.toleranceOf(rule));
                if (rec.tighteningNeeded() || rec.scopeShrunk() != null) {
                    // A banked entry may be missing, or the population smaller, only because the
                    // lane's view is: tighten and judge the floor from a view that covers
                    // everything it counts, or not at all.
                    if (unseen == null) unseen = unseen(ctx);
                    if (!unseen.isEmpty()) rec = rec.withheld();
                }
                if (rec.scopeShrunk() != null) {
                    reports.add(
                            new RuleReport(rule, Outcome.SCOPE_SHRUNK, ev, rec, "scope-shrunk: " + rec.scopeShrunk()));
                    continue;
                }
                if (rec.tighteningNeeded()) {
                    tightened += rec.stale().size()
                            + Math.max(
                                    0,
                                    before.entries(slice).size() - rec.stale().size() - unchanged(before, rec));
                    current = current.with(rule.id(), rec.tightened());
                }
                Outcome outcome =
                        rec.fresh().isEmpty() && rec.baselined().isEmpty() ? Outcome.CLEAN : Outcome.VIOLATIONS;
                if (outcome == Outcome.CLEAN && !ev.bites() && lane != Lane.MODULE) {
                    // A module lane sees one module; its bite is judged over every lane's (BiteEvidence).
                    FixtureProof proof = rule.fixture() == null
                            ? null
                            : FixtureProof.of(ctx.root(), rule, ctx.classpath().get());
                    if (proof == null || proof.problem() != null) {
                        reports.add(new RuleReport(rule, Outcome.NO_BITE, ev, rec, noBiteNote(rule, proof)));
                        continue;
                    }
                    ev = ev.withBite(true);
                }
                reports.add(new RuleReport(rule, outcome, ev, rec, ev.note()));
            } else {
                reports.add(new RuleReport(rule, ev.outcome(), ev, null, ev.note()));
            }
        }
        List<String> missing = unseen == null ? List.of() : unseen;
        int modules = missing.isEmpty()
                ? 0
                : UnseenModules.of(ctx.root(), ctx.modules(), ctx.workspace()).size();
        return new Result(lane, reports, current, tightened, missing, modules);
    }

    /**
     * Why a clean pass with no bite evidence is red, in the kind's own terms; {@code proof} is what
     * the rule's fixture came to, {@code null} when it names none.
     */
    public static String noBiteNote(Rule rule, @Nullable FixtureProof proof) {
        if (proof != null && proof.problem() != null)
            return "the rule fired nowhere, and its fixture proves nothing: " + proof.problem();
        String path =
                switch (rule.kind()) {
                    case FORBID ->
                        "add `owner` (a class that legitimately uses the primitive) so the rule proves it can see one";
                    case TEXT -> "add `hit` (a snippet the pattern must match through its view)";
                    default -> "give the rule something to examine";
                };
        return "the rule fired nowhere and carries no evidence it can — " + path
                + ", or `fixture` (a directory with a Bad file the rule must catch and an Ok file it must not)";
    }

    /**
     * Every rule's evaluation: batch kinds (the text lane) run once over all their rules, the rest one
     * by one. A throwing evaluator is that rule's — or, for a batch, those rules' — {@code
     * scanner-failed}; the next kind still runs. The type hierarchy the rules resolved through, and
     * the classpath jars it opened, are released once the last rule has run.
     */
    static Map<String, Evaluation> evaluate(List<Rule> rules, EvalContext ctx) {
        try {
            return evaluateAll(rules, ctx);
        } finally {
            ctx.closeHierarchy();
        }
    }

    private static Map<String, Evaluation> evaluateAll(List<Rule> rules, EvalContext ctx) {
        Map<String, Evaluation> out = new LinkedHashMap<>();
        Map<Kind, List<Rule>> batches = new EnumMap<>(Kind.class);
        List<Rule> forbids = new ArrayList<>();
        for (Rule rule : rules) {
            Evaluator e = Evaluators.forKind(rule.kind());
            if (e instanceof BatchEvaluator) {
                batches.computeIfAbsent(rule.kind(), k -> new ArrayList<>()).add(rule);
                continue;
            }
            if (rule.kind() == Kind.FORBID) {
                forbids.add(rule);
                continue;
            }
            out.put(rule.id(), evaluateOne(e, rule, ctx));
        }
        // Forbid rules only read the facts and the shared hierarchy, so they run side by side.
        Evaluator forbid = Evaluators.forKind(Kind.FORBID);
        List<Evaluation> judged = ParallelMap.map(forbids, 2, r -> evaluateOne(forbid, r, ctx));
        for (int i = 0; i < forbids.size(); i++) out.put(forbids.get(i).id(), judged.get(i));
        for (var e : batches.entrySet()) {
            try {
                out.putAll(((BatchEvaluator) Evaluators.forKind(e.getKey())).evaluateAll(e.getValue(), ctx));
            } catch (Throwable t) {
                for (Rule r : e.getValue()) out.put(r.id(), failed(t));
            }
        }
        return out;
    }

    private static Evaluation evaluateOne(Evaluator e, Rule rule, EvalContext ctx) {
        try {
            return e.evaluate(rule, ctx);
        } catch (Throwable t) {
            return failed(t);
        }
    }

    private static Evaluation failed(Throwable t) {
        return Evaluation.failed(failureNote(t));
    }

    /**
     * What a scanner failure says: the exception and its message, then the frame that threw it —
     * the innermost frame of the exception's own code and, when that is a JDK frame, the innermost
     * jk frame under it — so a one-off can be placed from the report alone.
     */
    static String failureNote(Throwable t) {
        StringBuilder sb =
                new StringBuilder(t.getClass().getSimpleName()).append(": ").append(t.getMessage());
        StackTraceElement[] frames = t.getStackTrace();
        if (frames.length > 0) {
            sb.append(" at ").append(frame(frames[0]));
            if (!frames[0].getClassName().startsWith("cc.jumpkick.")) {
                for (StackTraceElement f : frames) {
                    if (f.getClassName().startsWith("cc.jumpkick.")) {
                        sb.append(" from ").append(frame(f));
                        break;
                    }
                }
            }
        }
        return sb.toString();
    }

    private static String frame(StackTraceElement f) {
        String cls = f.getClassName();
        String file = f.getFileName() == null ? "?" : f.getFileName();
        return cls.substring(cls.lastIndexOf('.') + 1) + "." + f.getMethodName() + "(" + file + ":" + f.getLineNumber()
                + ")";
    }

    /** Entries carried over unchanged, so the tightened count is drops plus lowered lines. */
    private static int unchanged(RuleBaseline before, Reconciliation rec) {
        int n = 0;
        for (var e : before.entries(rec.lane())) if (rec.tightened().entries().contains(e)) n++;
        return n;
    }
}
