// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.guard.extract.WorkspaceFacts;
import cc.jumpkick.guard.facts.FactsIndex;
import cc.jumpkick.guard.rules.RuleSet;
import cc.jumpkick.guard.schema.Lane;
import java.io.IOException;
import java.nio.file.Path;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.WeakHashMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/**
 * What a lane hands its evaluators. The module lane supplies one module's facts; the model lane the
 * workspace root and its module directories; the tree lane the root. Suppliers are lazy so a lane
 * with no rule of a kind never loads what that kind reads.
 *
 * @param module the module's workspace-relative path, or {@code ""} at the root
 * @param modules every module directory of the workspace (root lanes), else just this module's
 * @param classpath the main source set's compile classpath, which {@link #hierarchy()} reads
 * @param testClasspath where a test's supertypes and annotations are read from beyond the module's
 *     own classes, the one the engine routes test tags through ({@link #testHierarchy()})
 * @param workspace what the run compiled of every module, for a rule that looks beyond this lane's
 * @param rules every loaded rule, for kinds that refer to another rule ({@code metric matches:<id>})
 */
public record EvalContext(
        Lane lane,
        Path root,
        String module,
        @Nullable Path moduleDir,
        List<Path> modules,
        Supplier<FactsIndex> factsSupplier,
        Supplier<@Nullable FactsIndex> testFactsSupplier,
        Supplier<List<Path>> classpath,
        Supplier<List<Path>> testClasspath,
        WorkspaceFacts workspace,
        RuleSet rules) {

    /**
     * Without a rule set, the tests' types read from {@code classpath}: for lanes that judge no test
     * classes, and for tests.
     */
    public EvalContext(
            Lane lane,
            Path root,
            String module,
            @Nullable Path moduleDir,
            List<Path> modules,
            Supplier<FactsIndex> factsSupplier,
            Supplier<@Nullable FactsIndex> testFactsSupplier,
            Supplier<List<Path>> classpath) {
        this(
                lane,
                root,
                module,
                moduleDir,
                modules,
                factsSupplier,
                testFactsSupplier,
                classpath,
                classpath,
                WorkspaceFacts.NONE,
                RuleSet.EMPTY);
    }

    public EvalContext withRules(RuleSet set) {
        return with(workspace, set);
    }

    public EvalContext withWorkspace(WorkspaceFacts facts) {
        return with(facts, rules);
    }

    private EvalContext with(WorkspaceFacts facts, RuleSet set) {
        return new EvalContext(
                lane,
                root,
                module,
                moduleDir,
                modules,
                factsSupplier,
                testFactsSupplier,
                classpath,
                testClasspath,
                facts,
                set);
    }

    /** A context is one lane run: two runs over equal inputs still keep their own memos. */
    @Override
    public boolean equals(@Nullable Object o) {
        return this == o;
    }

    @Override
    public int hashCode() {
        return System.identityHashCode(this);
    }

    /** The memo keys of the hierarchies {@link #hierarchy()} and {@link #testHierarchy()} build. */
    private static final Object HIERARCHY = new Object();

    private static final Object TEST_HIERARCHY = new Object();

    private static final Map<EvalContext, Map<Object, Memo>> MEMOS = new WeakHashMap<>();

    /** One memoised value, computed under its own lock: a compute may ask for another key's. */
    private static final class Memo {
        private @Nullable Object value;

        synchronized Object get(EvalContext ctx, Function<EvalContext, ?> compute) {
            Object known = value;
            if (known != null) return known;
            Object computed = Objects.requireNonNull(compute.apply(ctx), "memo");
            value = computed;
            return computed;
        }

        synchronized @Nullable Object known() {
            return value;
        }
    }

    /**
     * A value derived once per lane run under {@code key}; released with the hierarchies. No lock is
     * held but the key's: what one module's lane computes holds up no other lane.
     */
    @SuppressWarnings("unchecked")
    public <T> T memo(Object key, Function<EvalContext, T> compute) {
        Map<Object, Memo> mine;
        synchronized (MEMOS) {
            mine = MEMOS.computeIfAbsent(this, c -> new ConcurrentHashMap<>());
        }
        return (T) mine.computeIfAbsent(key, k -> new Memo()).get(this, compute);
    }

    /**
     * The module's type hierarchy (facts, then classpath, then JDK), built once per lane run. A module's facts load under
     * that lane run's own lock, so one module's slow load holds up no other's.
     */
    public TypeHierarchy hierarchy() {
        return memo(HIERARCHY, c -> new TypeHierarchy(c.facts(), c.classpath()));
    }

    /**
     * The module's type hierarchy as its tests see it (facts, then the test classpath, then JDK),
     * built once per lane run: a composed annotation or base class a test-only library declares is
     * read here.
     */
    public TypeHierarchy testHierarchy() {
        return memo(TEST_HIERARCHY, c -> new TypeHierarchy(c.facts(), c.testClasspath()));
    }

    /**
     * Release the hierarchies built for this context, closing the classpath jars they opened; the lane
     * run calls this once its rules are evaluated, and the next {@link #hierarchy()} builds afresh.
     */
    public void closeHierarchy() {
        Map<Object, Memo> memos;
        synchronized (MEMOS) {
            memos = MEMOS.remove(this);
        }
        if (memos == null) return;
        for (Object key : List.of(HIERARCHY, TEST_HIERARCHY)) {
            Memo memo = memos.get(key);
            if (memo != null && memo.known() instanceof TypeHierarchy built) built.close();
        }
    }

    /** This module's main-source-set facts; loaded on first use. */
    public FactsIndex facts() {
        return factsSupplier.get();
    }

    /** The test source set's facts, or {@code null} when the module has no compiled tests. */
    public @Nullable FactsIndex testFacts() {
        return testFactsSupplier.get();
    }

    /** Lift a checked reader into a supplier; the failure surfaces as {@code scanner-failed}. */
    public static <T> Supplier<T> lazy(IoSupplier<T> body) {
        return new Supplier<>() {
            private @Nullable T value;
            private boolean done;

            @Override
            public synchronized T get() {
                if (!done) {
                    try {
                        value = body.get();
                    } catch (IOException e) {
                        throw new IllegalStateException(e.getMessage(), e);
                    }
                    done = true;
                }
                return Objects.requireNonNull(value, "lazy value");
            }
        };
    }

    public interface IoSupplier<T> {
        T get() throws IOException;
    }
}
