// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.baseline.Tolerance;
import cc.jumpkick.guard.rules.Rule;
import cc.jumpkick.guard.schema.Kind;
import cc.jumpkick.guard.schema.Lane;
import java.util.EnumMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlTable;

/**
 * Kind → evaluator. A kind with no evaluator loads (the schema is complete on day one) and reports
 * {@code unsupported}, never {@code clean}.
 */
public final class Evaluators {

    private static final Map<Kind, Evaluator> BY_KIND = new EnumMap<>(Kind.class);

    static {
        installBuiltins();
    }

    private static void installBuiltins() {
        BY_KIND.put(Kind.FORBID, new ForbidEvaluator());
        BY_KIND.put(Kind.TEXT, new TextEvaluator());
        BY_KIND.put(Kind.VOCABULARY, new VocabularyEvaluator());
        BY_KIND.put(Kind.DEPEND, new DependEvaluator());
        BY_KIND.put(Kind.METRIC, new MetricEvaluator());
        BY_KIND.put(Kind.ANNOTATE, new AnnotateEvaluator());
        BY_KIND.put(Kind.CLASSES, new ClassesEvaluator());
        BY_KIND.put(Kind.STATICS, new StaticsEvaluator());
        BY_KIND.put(Kind.LAYERS, new LayersEvaluator());
        BY_KIND.put(Kind.CYCLES, new CyclesEvaluator());
        BY_KIND.put(Kind.COUPLING, new CouplingEvaluator());
        BY_KIND.put(Kind.SPLIT_PACKAGE, new SplitPackageEvaluator());
        BY_KIND.put(Kind.API, new ApiEvaluator());
        BY_KIND.put(Kind.TIERS, new TiersEvaluator());
        BY_KIND.put(Kind.TOOLCHAIN, new ToolchainEvaluator());
        BY_KIND.put(Kind.TEST, new TestEvaluator());
        BY_KIND.put(Kind.PARITY, new ParityEvaluator());
        BY_KIND.put(Kind.GENERATED, new GeneratedEvaluator());
        BY_KIND.put(Kind.OUTPUT, new OutputEvaluator());
    }

    /** Test seam: drop every registration and reinstall the shipped evaluators. */
    public static synchronized void restoreDefaults() {
        BY_KIND.clear();
        installBuiltins();
    }

    private Evaluators() {}

    public static synchronized void register(Kind kind, Evaluator evaluator) {
        BY_KIND.put(kind, evaluator);
    }

    public static synchronized Evaluator forKind(Kind kind) {
        Evaluator e = BY_KIND.get(kind);
        if (e != null) return e;
        return (rule, ctx) -> Evaluation.unsupported("kind " + kind.id() + " has no evaluator yet");
    }

    /**
     * Why no lane of a guard run judges {@code rule}, or {@code null} when one does. A run says it of
     * every such rule: the person who wrote it believes it holds.
     */
    public static @Nullable String unjudged(Rule rule) {
        return switch (laneOf(rule)) {
            case OUTPUT -> "jk guard does not read jars, POMs, coverage or lint reports yet";
            case HOOK -> "jk has no commit-message hook";
            default ->
                rule.kind() == Kind.TEST
                        ? "jk runs no guard tests"
                        : readsTestClasses(rule)
                                ? "jk guard compiles no tests, and the rule reads their classes"
                                : null;
        };
    }

    /**
     * Whether a rule's baseline entries apply to it at all. Every ratcheting kind's do; an {@code api}
     * rule with {@code breaking = "forbid"} stays red no matter what the baseline says.
     */
    /**
     * How a metric rule's baselined entries are read: a floor when it names {@code min} and no
     * {@code cap}, with its {@code band}; every other rule is a plain cap.
     */
    public static Tolerance toleranceOf(Rule rule) {
        if (rule.kind() != Kind.METRIC) return Tolerance.CAP;
        TomlTable t = rule.table();
        boolean floor = t.contains("min") && !t.contains("cap");
        Object band = t.contains("band") ? t.get(List.of("band")) : null;
        double width = band instanceof Number n ? n.doubleValue() : 0;
        return new Tolerance(floor, width);
    }

    /**
     * Whether the rule judges the module's test classes ({@code tiers}, or {@code annotate} on a
     * test class): a run that does not compile them leaves it out, so its population is only ever
     * measured over test classes the run built.
     */
    public static boolean readsTestClasses(Rule rule) {
        return switch (rule.kind()) {
            case TIERS -> true;
            case ANNOTATE -> "test-class".equals(rule.table().getString("on"));
            default -> false;
        };
    }

    public static boolean acceptsBaseline(Rule rule) {
        return rule.kind() != Kind.API || ApiEvaluator.acceptsBaseline(rule);
    }

    /**
     * Whether {@code rule} tolerates the sites its baseline entries name: {@code baseline = true},
     * or for an API rule {@code breaking = "baseline"}. Any other rule's entries are read as absent.
     */
    public static boolean toleratesEntries(Rule rule) {
        return rule.kind() == Kind.API ? ApiEvaluator.acceptsBaseline(rule) : rule.baseline();
    }

    /** The lane a rule runs in; the kind's default unless one of its keys moves it. */
    public static Lane laneOf(Rule rule) {
        return switch (rule.kind()) {
            case TEST -> "workspace".equals(rule.table().getString("lane")) ? Lane.WORKSPACE : Lane.MODULE;
            case LAYERS -> {
                String edges = rule.table().isString("edges")
                        ? String.valueOf(rule.table().getString("edges"))
                        : "manifest";
                yield edges.equals("manifest") ? Lane.MODEL : Lane.WORKSPACE;
            }
            case CYCLES -> {
                if (rule.table().contains("over")) yield Lane.MODEL;
                yield Boolean.TRUE.equals(rule.table().getBoolean("across-modules")) ? Lane.WORKSPACE : Lane.MODULE;
            }
            case CLASSES -> {
                // Who accesses a class is a question about every module; the rest reads one index.
                var should = rule.table().getTable("should");
                yield should != null && should.contains("only-be-accessed-by") ? Lane.WORKSPACE : Lane.MODULE;
            }
            case METRIC -> {
                String measure = String.valueOf(rule.table().getString("measure"));
                if (measure.startsWith("coverage.")
                        || measure.startsWith("lint.")
                        || measure.equals("jar-size")
                        || measure.equals("native-size")) {
                    yield Lane.OUTPUT;
                }
                if (measure.equals("methods")
                        || measure.equals("params")
                        || measure.equals("public-members")
                        || measure.equals("cyclomatic")) yield Lane.MODULE;
                yield Lane.TREE;
            }
            default -> rule.kind().lane();
        };
    }
}
