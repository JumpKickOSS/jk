// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.pubgrub;

import static java.util.Objects.requireNonNull;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Random;
import net.jqwik.api.Arbitraries;
import net.jqwik.api.Arbitrary;
import net.jqwik.api.EdgeCasesMode;
import net.jqwik.api.Example;
import net.jqwik.api.ForAll;
import net.jqwik.api.Property;
import net.jqwik.api.Provide;
import org.jspecify.annotations.Nullable;

/**
 * Solver invariants over generated dependency universes. A universe is a handful of packages,
 * each with a few versions drawn from a pool that mixes stables and pre-releases, and each
 * version declaring constraints on other packages. The invariants are the solver's contract:
 * a solution satisfies every constraint it selected; unsatisfiable means unsatisfiable (checked
 * by exhaustive search on small universes); the answer does not depend on input order; and a
 * pre-release is never selected while a stable candidate is allowed.
 */
class PubGrubSolverPropertyTest {

    /** A looping solve on a four-package universe fails fast rather than stalling the suite. */
    static final int BUDGET = 2_000;

    /** No wall-clock stall window: the step budget bounds a loop, and a loaded host cannot trip it. */
    static final long TIMEOUT_MS = 0;

    /** Versions in ascending order; three stables, two pre-releases, one more stable. */
    static final List<String> POOL = List.of("1.0", "1.1", "2.0", "3.0-rc1", "3.0-rc2", "3.0");

    /** One generated universe: package, then version, then constraints on other packages. */
    record Universe(Map<String, Map<String, Map<String, VersionSet>>> table, List<Term> rootDeps) {
        List<String> packages() {
            return new ArrayList<>(table.keySet());
        }

        PackageSource source(Random order) {
            InMemoryPackageSource.Builder b = InMemoryPackageSource.builder();
            List<String> pkgs = packages();
            Collections.shuffle(pkgs, order);
            for (String pkg : pkgs) {
                List<String> versions =
                        new ArrayList<>(requireNonNull(table.get(pkg)).keySet());
                Collections.shuffle(versions, order);
                for (String v : versions) {
                    Map<String, VersionSet> deps =
                            requireNonNull(requireNonNull(table.get(pkg)).get(v));
                    b.version(pkg, v, d -> deps.forEach(d::require));
                }
            }
            return b.build();
        }

        /** Every root dep and every selected version's dep is satisfied by {@code assignment}. */
        boolean isValidSolution(Map<String, String> assignment) {
            for (Term t : rootDeps) {
                String v = assignment.get(t.pkg());
                if (v == null || !t.versions().contains(v)) return false;
            }
            for (var e : assignment.entrySet()) {
                if (e.getKey().equals("root")) continue;
                Map<String, VersionSet> deps =
                        table.getOrDefault(e.getKey(), Map.of()).get(e.getValue());
                if (deps == null) return false;
                for (var d : deps.entrySet()) {
                    String v = assignment.get(d.getKey());
                    if (v == null || !d.getValue().contains(v)) return false;
                }
            }
            return true;
        }

        /** Exhaustive search: does any assignment satisfy the root deps and every selected dep? */
        boolean satisfiableByBruteForce() {
            return search(new HashMap<>(), new ArrayList<>(rootDeps));
        }

        private boolean search(Map<String, String> chosen, List<Term> pending) {
            // Every pending constraint on an already-chosen package must hold.
            for (Term t : pending) {
                String v = chosen.get(t.pkg());
                if (v != null && !t.versions().contains(v)) return false;
            }
            Term open = pending.stream()
                    .filter(t -> !chosen.containsKey(t.pkg()))
                    .findFirst()
                    .orElse(null);
            if (open == null) return true;
            Map<String, Map<String, VersionSet>> versions = table.getOrDefault(open.pkg(), Map.of());
            for (String v : versions.keySet()) {
                if (!open.versions().contains(v)) continue;
                chosen.put(open.pkg(), v);
                List<Term> next = new ArrayList<>(pending);
                versions.get(v).forEach((dep, set) -> next.add(Term.positive(dep, set)));
                if (search(chosen, next)) return true;
                chosen.remove(open.pkg());
            }
            return false;
        }
    }

    @Provide
    Arbitrary<VersionSet> constraints() {
        Arbitrary<String> v = Arbitraries.of(POOL);
        return Arbitraries.oneOf(
                v.map(VersionSet::exact),
                v.map(min -> VersionSet.atLeast(min, true)),
                v.map(max -> VersionSet.lessThan(max, false)),
                Arbitraries.just(VersionSet.ALL),
                Arbitraries.integers().between(0, POOL.size() - 2).flatMap(PubGrubSolverPropertyTest::rangesFrom));
    }

    /** Every half-open range from pool version {@code lo} to a later one. */
    private static Arbitrary<VersionSet> rangesFrom(int lo) {
        Arbitrary<Integer> later = Arbitraries.integers().between(lo + 1, POOL.size() - 1);
        return later.map(hi -> VersionSet.between(POOL.get(lo), true, POOL.get(hi), false));
    }

    @Provide
    Arbitrary<Universe> universes() {
        Arbitrary<Integer> width = Arbitraries.integers().between(1, 4);
        return width.flatMap(n -> {
            List<String> names = new ArrayList<>();
            for (int i = 0; i < n; i++) names.add("p" + i);
            Arbitrary<List<Term>> roots = Arbitraries.maps(Arbitraries.of(names), constraints())
                    .ofMinSize(1)
                    .ofMaxSize(3)
                    .map(m -> m.entrySet().stream()
                            .map(e -> Term.positive(e.getKey(), e.getValue()))
                            .toList());
            return tables(names).flatMap(t -> roots.map(r -> new Universe(t, r)));
        });
    }

    /** A few versions of each of {@code names}, each version with constraints on the others. */
    private Arbitrary<Map<String, Map<String, Map<String, VersionSet>>>> tables(List<String> names) {
        Arbitrary<Map<String, Map<String, Map<String, VersionSet>>>> table = Arbitraries.just(new LinkedHashMap<>());
        for (String pkg : names) {
            Arbitrary<Map<String, Map<String, VersionSet>>> versions = versionsOf(pkg, names);
            table = table.flatMap(m -> versions.map(vs -> with(m, pkg, vs)));
        }
        return table;
    }

    /** Versions of {@code pkg}. Their dependencies name other packages only: nothing depends on itself. */
    private Arbitrary<Map<String, Map<String, VersionSet>>> versionsOf(String pkg, List<String> names) {
        List<String> others = names.stream().filter(o -> !o.equals(pkg)).toList();
        Arbitrary<Map<String, VersionSet>> deps = Arbitraries.just(Map.of());
        if (!others.isEmpty()) {
            deps = Arbitraries.maps(Arbitraries.of(others), constraints())
                    .ofMinSize(0)
                    .ofMaxSize(2);
        }
        return Arbitraries.maps(Arbitraries.of(POOL), deps).ofMinSize(1).ofMaxSize(4);
    }

    private static <V> Map<String, V> with(Map<String, V> map, String key, V value) {
        Map<String, V> copy = new LinkedHashMap<>(map);
        copy.put(key, value);
        return copy;
    }

    /**
     * A universe the generator found: {@code p0 1.0} needs nothing, while its 3.0 and 1.1 each lead
     * to a conflict through {@code p1} and {@code p3}. Every input order must find a solution.
     */
    @Example
    void a_conflict_through_two_packages_backs_off_to_the_version_that_needs_nothing() throws Exception {
        Map<String, Map<String, Map<String, VersionSet>>> table = new LinkedHashMap<>();
        table.put("p0", new LinkedHashMap<>());
        table.get("p0").put("1.0", Map.of());
        table.get("p0")
                .put("3.0", ordered("p1", VersionSet.lessThan("1.1", false), "p2", VersionSet.atLeast("1.0", true)));
        table.get("p0").put("3.0-rc2", Map.of());
        table.get("p0")
                .put(
                        "1.1",
                        ordered(
                                "p3",
                                VersionSet.between("1.0", true, "3.0-rc2", false),
                                "p1",
                                VersionSet.atLeast("1.0", true)));
        table.put("p1", new LinkedHashMap<>());
        table.get("p1").put("3.0-rc2", Map.of("p3", VersionSet.atLeast("3.0-rc1", true)));
        table.get("p1").put("3.0", Map.of("p3", VersionSet.atLeast("3.0", true)));
        table.put("p2", new LinkedHashMap<>(Map.of("1.0", Map.of())));
        table.put("p3", new LinkedHashMap<>(Map.of("3.0-rc1", Map.of("p1", VersionSet.exact("1.0")))));
        Universe u = new Universe(table, List.of(Term.positive("p0", VersionSet.ALL)));
        assertThat(u.satisfiableByBruteForce()).isTrue();

        for (int seed = 0; seed < 64; seed++) {
            Map<String, String> solution = solveOrNull(u, new Random(seed));
            assertThat(solution).as("input order %d", seed).isNotNull();
            assertThat(u.isValidSolution(requireNonNull(solution)))
                    .as("input order %d", seed)
                    .isTrue();
        }
    }

    /**
     * A universe the generator found whose only solution is {@code p0 3.0-rc1, p1 1.1, p2 3.0, p3
     * 1.0}. Ruling out {@code p0 1.0} resolves {@code p2 1.0 → p3 1.0} against {@code p2 3.0 → p3 *}
     * into "p2 selected, p3 absent"; learning "p2 selected" alone left no {@code p0} and no solution.
     */
    @Example
    void resolution_keeps_a_term_that_says_a_package_is_absent() throws Exception {
        Map<String, Map<String, Map<String, VersionSet>>> table = new LinkedHashMap<>();
        table.put("p0", new LinkedHashMap<>());
        table.get("p0")
                .put("2.0", ordered("p2", VersionSet.exact("3.0-rc1"), "p3", VersionSet.lessThan("3.0-rc2", false)));
        table.get("p0").put("1.0", Map.of());
        table.get("p0").put("3.0-rc1", Map.of("p3", VersionSet.lessThan("2.0", false)));
        table.put("p1", new LinkedHashMap<>());
        table.get("p1").put("3.0-rc1", ordered("p3", VersionSet.exact("2.0"), "p0", VersionSet.atLeast("1.1", true)));
        table.get("p1").put("1.1", ordered("p0", VersionSet.atLeast("1.1", true), "p2", VersionSet.ALL));
        table.put("p2", new LinkedHashMap<>());
        table.get("p2").put("3.0", Map.of("p3", VersionSet.ALL));
        table.get("p2").put("1.0", Map.of("p3", VersionSet.exact("1.0")));
        table.put("p3", new LinkedHashMap<>());
        table.get("p3").put("1.0", Map.of("p1", VersionSet.exact("1.1")));
        table.get("p3").put("1.1", Map.of("p0", VersionSet.exact("1.1")));
        Universe u = new Universe(
                table,
                List.of(
                        Term.positive("p0", VersionSet.lessThan("3.0-rc2", false)),
                        Term.positive("p2", VersionSet.atLeast("1.0", true))));
        Map<String, String> expected = Map.of("p0", "3.0-rc1", "p1", "1.1", "p2", "3.0", "p3", "1.0");
        assertThat(u.isValidSolution(expected)).isTrue();
        assertThat(u.satisfiableByBruteForce()).isTrue();

        for (int seed = 0; seed < 64; seed++) {
            Map<String, String> solution = solveOrNull(u, new Random(seed));
            assertThat(solution).as("input order %d", seed).isNotNull();
            assertThat(u.isValidSolution(requireNonNull(solution)))
                    .as("input order %d", seed)
                    .isTrue();
        }
    }

    /**
     * A universe the generator found (integ gate 46) with no solution: the root admits only {@code
     * p0 1.0}, which needs {@code p1 2.0}, which needs {@code p2 ≥ 1.0} (only {@code 3.0-rc1},
     * needing {@code p3 < 1.1}), and {@code p3 1.0} needs {@code p2 < 2.0}. Every input order must
     * prove that within the budget rather than give up at the decision limit.
     */
    @Example
    void a_small_unsatisfiable_universe_is_proved_unsatisfiable_not_given_up_on() throws Exception {
        Map<String, Map<String, Map<String, VersionSet>>> table = new LinkedHashMap<>();
        table.put("p0", new LinkedHashMap<>());
        table.get("p0").put("1.0", Map.of("p1", VersionSet.exact("2.0")));
        table.get("p0").put("3.0-rc2", Map.of());
        table.put("p1", new LinkedHashMap<>());
        table.get("p1").put("2.0", ordered("p3", VersionSet.ALL, "p2", VersionSet.atLeast("1.0", true)));
        table.get("p1").put("1.0", ordered("p3", VersionSet.lessThan("3.0-rc1", false), "p2", VersionSet.ALL));
        table.put("p2", new LinkedHashMap<>());
        table.get("p2").put("3.0-rc1", Map.of("p3", VersionSet.lessThan("1.1", false)));
        table.put("p3", new LinkedHashMap<>());
        table.get("p3").put("3.0-rc1", Map.of("p2", VersionSet.exact("3.0-rc1")));
        table.get("p3").put("1.0", Map.of("p2", VersionSet.lessThan("2.0", false)));
        Universe u = new Universe(table, List.of(Term.positive("p0", VersionSet.lessThan("1.1", false))));
        assertThat(u.satisfiableByBruteForce()).isFalse();

        for (int seed = 0; seed < 64; seed++) {
            assertThat(solveOrNull(u, new Random(seed)))
                    .as("input order %d", seed)
                    .isNull();
        }
    }

    /**
     * Another unsatisfiable universe of the same family, found by a long run of the properties: no
     * {@code p0} the root admits has its dependencies ({@code 1.0} needs a {@code p1 ≥ 3.0}, {@code
     * 1.1} a {@code p2 3.0-rc1}, {@code 3.0-rc2} a {@code p2 3.0-rc2}, which needs a {@code p1 1.1}).
     */
    @Example
    void an_unsatisfiable_universe_whose_conflict_repeats_a_dependency_is_proved_unsatisfiable() throws Exception {
        Map<String, Map<String, Map<String, VersionSet>>> table = new LinkedHashMap<>();
        table.put("p0", new LinkedHashMap<>());
        table.get("p0")
                .put(
                        "1.0",
                        ordered("p2", VersionSet.lessThan("3.0-rc2", false), "p1", VersionSet.atLeast("3.0", true)));
        table.get("p0").put("3.0-rc2", Map.of("p2", VersionSet.between("3.0-rc2", true, "3.0", false)));
        table.get("p0").put("1.1", ordered("p2", VersionSet.exact("3.0-rc1"), "p1", VersionSet.ALL));
        table.put("p1", new LinkedHashMap<>(Map.of("1.0", Map.of())));
        table.put("p2", new LinkedHashMap<>());
        table.get("p2").put("3.0-rc2", Map.of("p1", VersionSet.exact("1.1")));
        Universe u = new Universe(table, List.of(Term.positive("p0", VersionSet.lessThan("3.0", false))));
        assertThat(u.satisfiableByBruteForce()).isFalse();

        for (int seed = 0; seed < 64; seed++) {
            assertThat(solveOrNull(u, new Random(seed)))
                    .as("input order %d", seed)
                    .isNull();
        }
    }

    private static Map<String, VersionSet> ordered(String a, VersionSet aSet, String b, VersionSet bSet) {
        Map<String, VersionSet> m = new LinkedHashMap<>();
        m.put(a, aSet);
        m.put(b, bSet);
        return m;
    }

    @Property(tries = 300, edgeCases = EdgeCasesMode.NONE)
    void a_solution_satisfies_every_constraint_it_selected(@ForAll("universes") Universe u) throws Exception {
        Map<String, String> solution = solveOrNull(u, new Random(1));
        if (solution == null) return; // the unsat half is its own property
        for (Term root : u.rootDeps()) {
            assertThat(solution).as("root dep %s selected", root.pkg()).containsKey(root.pkg());
            assertThat(root.versions().contains(requireNonNull(solution.get(root.pkg()))))
                    .as("root dep %s admits %s", root, solution.get(root.pkg()))
                    .isTrue();
        }
        for (var e : solution.entrySet()) {
            if (e.getKey().equals("root")) continue;
            Map<String, VersionSet> deps = requireNonNull(
                    requireNonNull(u.table().get(e.getKey())).get(e.getValue()),
                    () -> e.getKey() + "@" + e.getValue() + " is a version the universe has");
            deps.forEach((dep, set) -> {
                assertThat(solution)
                        .as("%s@%s needs %s", e.getKey(), e.getValue(), dep)
                        .containsKey(dep);
                assertThat(set.contains(requireNonNull(solution.get(dep))))
                        .as("%s@%s needs %s in %s, got %s", e.getKey(), e.getValue(), dep, set, solution.get(dep))
                        .isTrue();
            });
        }
    }

    @Property(tries = 300, edgeCases = EdgeCasesMode.NONE)
    void unsatisfiable_means_no_assignment_exists(@ForAll("universes") Universe u) throws Exception {
        boolean solved = solveOrNull(u, new Random(2)) != null;
        assertThat(solved).as("solver agrees with exhaustive search on %s", u).isEqualTo(u.satisfiableByBruteForce());
    }

    @Property(tries = 100)
    void the_solution_does_not_depend_on_input_order(@ForAll("universes") Universe u, @ForAll long seed)
            throws Exception {
        Map<String, String> a = solveOrNull(u, new Random(seed));
        Map<String, String> b = solveOrNull(u, new Random(seed ^ 0x5DEECE66DL));
        assertThat(a).isEqualTo(b);
    }

    @Property(tries = 300, edgeCases = EdgeCasesMode.NONE)
    void a_pre_release_is_never_selected_while_a_stable_swap_would_also_solve(@ForAll("universes") Universe u)
            throws Exception {
        Map<String, String> solution = solveOrNull(u, new Random(3));
        if (solution == null) return;
        for (var e : solution.entrySet()) {
            if (e.getKey().equals("root") || Versions.isStable(e.getValue())) continue;
            // The stable preference is local: with every other choice held fixed, no stable version
            // of this package may complete the same solution. (A stable version whose own
            // dependencies conflict with the rest is not a candidate the preference could take.)
            for (String candidate : requireNonNull(u.table().get(e.getKey())).keySet()) {
                if (!Versions.isStable(candidate)) continue;
                Map<String, String> swapped = new HashMap<>(solution);
                swapped.put(e.getKey(), candidate);
                assertThat(u.isValidSolution(swapped))
                        .as(
                                "%s: stable %s completes the solution yet pre-release %s was chosen",
                                e.getKey(), candidate, e.getValue())
                        .isFalse();
            }
        }
    }

    @Property(tries = 100)
    void an_exact_root_dep_on_an_unknown_version_is_unsatisfiable(@ForAll("universes") Universe u) {
        String pkg = u.packages().getFirst();
        List<Term> deps = List.of(Term.positive(pkg, VersionSet.exact("9.9.9")));
        assertThatThrownBy(
                        () -> new PubGrubSolver(u.source(new Random(4)), BUDGET, TIMEOUT_MS).solve("root", "1.0", deps))
                .isInstanceOf(UnsatisfiableException.class);
    }

    /**
     * The production contract ({@code PubGrubResolver}): a narrow solve, then one wide retry when
     * the narrow verdict was unsat over a possibly-incomplete universe. Null means unsatisfiable.
     */
    private static @Nullable Map<String, String> solveOrNull(Universe u, Random order) throws Exception {
        PackageSource source = u.source(order);
        PubGrubSolver narrow = new PubGrubSolver(source, BUDGET, TIMEOUT_MS);
        try {
            return narrow.solve("root", "1.0", u.rootDeps());
        } catch (UnsatisfiableException first) {
            assertThat(first.rootCause())
                    .as("an unsat result names its root incompatibility")
                    .isNotNull();
            assertConclusive(first, u);
            if (!narrow.maybeIncomplete()) return null;
            try {
                return new PubGrubSolver(source, BUDGET, TIMEOUT_MS)
                        .withWideUniverses()
                        .solve("root", "1.0", u.rootDeps());
            } catch (UnsatisfiableException second) {
                assertThat(second.rootCause()).isNotNull();
                assertConclusive(second, u);
                return null;
            }
        }
    }

    /** A solve that ran out of budget proved nothing; it must not pass for an unsatisfiable verdict. */
    private static void assertConclusive(UnsatisfiableException unsat, Universe u) {
        assertThat(unsat.rootCause().cause())
                .as("the solver gave up on %s", u)
                .isNotInstanceOf(Incompatibility.Cause.BudgetExceeded.class);
    }
}
