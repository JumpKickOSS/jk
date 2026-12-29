// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.model.MemberPaths.Held;
import cc.jumpkick.model.MemberPaths.Reached;
import cc.jumpkick.model.MemberPaths.Shape;
import cc.jumpkick.model.MemberPaths.Tables;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.EnumMap;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * The packages a member has from its siblings, each put in the table of the member's own that sets it
 * on the class paths {@link MemberPaths} has it on: main where it is compiled and run with, runtime
 * or {@code provided} where it is one of the two, a development or test table where only those reach
 * it. One that only the tests' run reaches is in the test table, so their compile sees it too.
 *
 * <p>A package has one version on all of them: the member's own where it declares the package, in
 * whatever table, else what its managed table (or the root's) says, as of any package others bring,
 * else the highest that an entry asks for ({@link #lent}). What is left out below it is what every
 * path to it excludes, the member's own entry one of them: a package may so have an entry in a second
 * table, where the class path of that table keeps something the first one's leaves out. Each is marked
 * as the members' ({@link Dependency#MEMBERS}): the member itself said nothing.
 */
final class SiblingPackages {

    private static final Set<Scope> MAIN = Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN));
    private static final Set<Scope> SHIPPED =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME));
    private static final Set<Scope> COMPILE =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED));
    private static final Set<Scope> LAUNCH =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.DEV, Scope.TEST_DEV));
    private static final Set<Scope> TEST_COMPILE = Collections.unmodifiableSet(
            EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.TEST, Scope.TEST_DEV));
    private static final Set<Scope> TESTS = Collections.unmodifiableSet(
            EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST, Scope.TEST_DEV));

    /**
     * The tables of the class paths, in the order the lock takes a package's root from them: its
     * main graph's, then the tests'.
     */
    private static final List<Scope> DECLARED =
            List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV, Scope.TEST_DEV, Scope.TEST);

    private final List<Dependency> managed;
    private final Map<Scope, List<Dependency>> tables;
    private final Map<String, Map<Scope, Dependency>> own = new LinkedHashMap<>();
    private final Set<String> carried = new LinkedHashSet<>();
    private final Map<String, List<String>> lent = new LinkedHashMap<>();
    private final Set<String> members = new LinkedHashSet<>();

    /**
     * Adds to {@code tables}, those of member {@code self} with its sibling entries dropped, what they
     * bring. {@code managed} are the managed entries of its own and the root's.
     */
    SiblingPackages(
            String self, Tables<String> workspace, List<Dependency> managed, Map<Scope, List<Dependency>> tables) {
        this.managed = List.copyOf(managed);
        this.tables = tables;
        for (Scope scope : DECLARED) {
            for (Dependency d : tables.getOrDefault(scope, List.of())) {
                own.computeIfAbsent(d.packageKey(), k -> new EnumMap<>(Scope.class))
                        .putIfAbsent(scope, d);
            }
        }
        Reached<String> main = MemberPaths.reach(self, MAIN, workspace);
        Reached<String> shipped = MemberPaths.reach(self, SHIPPED, workspace);
        Reached<String> compile = MemberPaths.reach(self, COMPILE, workspace);
        Reached<String> launch = MemberPaths.reach(self, LAUNCH, workspace);
        Reached<String> tests = MemberPaths.reach(self, TESTS, workspace);
        Reached<String> testCompile = MemberPaths.reach(self, TEST_COMPILE, workspace);
        Reached<String> testDev = MemberPaths.reach(self, EnumSet.of(Scope.TEST_DEV), workspace);
        Reached<String> needed = MemberPaths.reach(self, new Shape(SHIPPED, Set.of()), workspace);
        Reached<String> neededToCompile = MemberPaths.reach(self, new Shape(COMPILE, Set.of()), workspace);

        Map<String, Dependency> nearest = new LinkedHashMap<>();
        Map<String, List<String>> versions = new HashMap<>();
        for (Reached<String> path : List.of(main, shipped, compile, launch, tests)) {
            members.addAll(path.members());
            path.packages().forEach((key, held) -> {
                nearest.putIfAbsent(key, held.declared());
                versions.merge(key, held.versions(), MemberPaths::union);
            });
        }
        nearest.forEach((key, found) -> {
            Map<Scope, List<String>> in = new EnumMap<>(Scope.class);
            Map<Scope, Dependency> mine = own.getOrDefault(key, Map.of());
            mine.forEach((scope, d) -> in.put(scope, d.exclusions()));
            List<Added> added = new ArrayList<>();
            place(key, main, MAIN, Scope.MAIN, in, added);
            place(key, shipped, SHIPPED, Scope.RUNTIME, in, added);
            place(key, compile, COMPILE, Scope.PROVIDED, in, added);
            Scope started = testDev.packages().containsKey(key) ? Scope.TEST_DEV : Scope.DEV;
            place(key, launch, LAUNCH, started, in, added);
            // The tests hold to what the main tables' own entry leaves out.
            boolean mainOwn = !mine.isEmpty() && !mine.keySet().equals(Set.of(Scope.TEST));
            Held<String> inTests = tests.packages().get(key);
            if (testCompile.packages().containsKey(key) && Collections.disjoint(in.keySet(), TEST_COMPILE))
                add(Scope.TEST, Objects.requireNonNull(inTests).exclusions(), in, added);
            if (!mainOwn || Collections.disjoint(in.keySet(), TESTS)) place(key, tests, TESTS, Scope.TEST, in, added);
            for (Added a : added) enter(key, found, a, needed, neededToCompile);
            if (!mainOwn && !added.isEmpty()) carried.add(found.module());
            if (!own.containsKey(key))
                lent.merge(found.module(), versions.getOrDefault(key, List.of()), MemberPaths::union);
        });
        // Its tests jar, or its jar under a classifier, is the member's word on the module too.
        own.values().forEach(declared -> declared.values().forEach(d -> lent.remove(d.module())));
    }

    /**
     * The {@code group:artifact}s that are in the main graph, or the tests', for a sibling alone: the
     * version of one is no pin of the member's there, though its tests may declare another.
     */
    Set<String> carried() {
        return carried;
    }

    /** The {@code group:artifact}s that no table of the member's names, each with every version a sibling writes. */
    Map<String, List<String>> lent() {
        return lent;
    }

    /** The members on the class paths, main's first. */
    Collection<String> members() {
        return members;
    }

    /** An entry of table {@code scope} that the siblings bring, and what is left out below it there. */
    private record Added(Scope scope, List<String> exclusions) {}

    /**
     * Puts {@code key} in table {@code into} when {@code path} has it and none of its tables does, or
     * all that do leave out below it what a path of these keeps.
     */
    private static void place(
            String key,
            Reached<String> path,
            Set<Scope> scopes,
            Scope into,
            Map<Scope, List<String>> in,
            List<Added> added) {
        Held<String> held = path.packages().get(key);
        if (held == null) return;
        List<String> left = null;
        for (Map.Entry<Scope, List<String>> e : in.entrySet()) {
            if (scopes.contains(e.getKey())) left = left == null ? e.getValue() : MemberPaths.meet(left, e.getValue());
        }
        if (left == null || !MemberPaths.keeps(left, held.exclusions())) add(into, held.exclusions(), in, added);
    }

    private static void add(Scope into, List<String> exclusions, Map<Scope, List<String>> in, List<Added> added) {
        in.merge(into, exclusions, MemberPaths::meet);
        added.add(new Added(into, exclusions));
    }

    /**
     * Enters {@code key} as {@code added} says. It is optional in a table that ships when only optional
     * entries of the member's bring it, and then a provided path that needs it has an entry of its own.
     */
    private void enter(
            String key, Dependency found, Added added, Reached<String> needed, Reached<String> neededToCompile) {
        Dependency governs = governing(own.getOrDefault(key, Map.of()));
        Dependency entry = (governs == null ? managed(found) : governs)
                .withExclusions(added.exclusions())
                .withImpliedBy(Dependency.MEMBERS);
        boolean toCompile = neededToCompile.packages().containsKey(key);
        boolean ships = SHIPPED.contains(added.scope());
        boolean optional = ships ? !needed.packages().containsKey(key) : added.scope() == Scope.PROVIDED && !toCompile;
        tables.computeIfAbsent(added.scope(), k -> new ArrayList<>()).add(entry.withOptional(optional));
        if (ships && optional && toCompile)
            tables.computeIfAbsent(Scope.PROVIDED, k -> new ArrayList<>()).add(entry.withOptional(false));
    }

    /** The member's own entry of a package, the one the lock's main graph is rooted at first, or null. */
    private static @Nullable Dependency governing(Map<Scope, Dependency> declared) {
        for (Scope scope : DECLARED) {
            Dependency d = declared.get(scope);
            if (d != null) return d;
        }
        return null;
    }

    /** {@code found} at the version the managed table gives its module, or as it is. */
    private Dependency managed(Dependency found) {
        for (Dependency d : managed) {
            if (d.module().equals(found.module()) && !d.isPlatformManaged()) return found.withVersion(d.version());
        }
        return found;
    }
}
