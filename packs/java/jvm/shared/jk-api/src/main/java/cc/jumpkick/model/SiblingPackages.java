// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.model.MemberPaths.Held;
import cc.jumpkick.model.MemberPaths.Reached;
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
 * else the highest that an entry asks for ({@link #lent}). What is left out below it is the member's own to
 * say where it declares the package, else what every path to it excludes. A lock solves the tables
 * but {@code test} as one graph, so there a package is what the paths of all of them make it.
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
            Set<Scope> in = EnumSet.noneOf(Scope.class);
            in.addAll(own.getOrDefault(key, Map.of()).keySet());
            Set<Scope> added = new LinkedHashSet<>();
            place(key, main, MAIN, Scope.MAIN, in, added);
            place(key, shipped, SHIPPED, Scope.RUNTIME, in, added);
            place(key, compile, COMPILE, Scope.PROVIDED, in, added);
            Scope started = testDev.packages().containsKey(key) ? Scope.TEST_DEV : Scope.DEV;
            place(key, launch, LAUNCH, started, in, added);
            place(key, testCompile, TEST_COMPILE, Scope.TEST, in, added);
            place(key, tests, TESTS, Scope.TEST, in, added);
            add(key, found, added, List.of(compile, launch), tests);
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

    /** Puts {@code key} in table {@code into} when {@code path} has it and none of its tables does. */
    private static void place(
            String key, Reached<String> path, Set<Scope> scopes, Scope into, Set<Scope> in, Set<Scope> added) {
        if (!path.packages().containsKey(key)) return;
        for (Scope scope : in) if (scopes.contains(scope)) return;
        in.add(into);
        added.add(into);
    }

    private void add(
            String key, Dependency found, Set<Scope> added, List<Reached<String>> main, Reached<String> tests) {
        Map<Scope, Dependency> declared = own.getOrDefault(key, Map.of());
        Dependency governs = governing(declared);
        Dependency entry = (governs == null ? managed(found) : governs).withOptional(false);
        boolean mainOwn = governs != null && !declared.keySet().equals(Set.of(Scope.TEST));
        List<String> excluded = mainOwn ? entry.exclusions() : excluded(key, main);
        Held<String> inTests = tests.packages().get(key);
        List<String> testExcluded = mainOwn || inTests == null ? excluded : inTests.exclusions();
        // The tests reach it by a path that excludes less: a root of their own graph says so.
        if (declared.isEmpty() && !added.contains(Scope.TEST) && !MemberPaths.keeps(excluded, testExcluded)) {
            added = new LinkedHashSet<>(added);
            added.add(Scope.TEST);
        }
        for (Scope scope : added) {
            tables.computeIfAbsent(scope, k -> new ArrayList<>())
                    .add(entry.withExclusions(scope == Scope.TEST ? testExcluded : excluded));
        }
        if (!mainOwn && !added.isEmpty()) carried.add(entry.module());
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
        for (Dependency d : managed) if (d.module().equals(found.module())) return found.withVersion(d.version());
        return found;
    }

    /** What every path of {@code paths} to {@code key} excludes. */
    private static List<String> excluded(String key, List<Reached<String>> paths) {
        List<String> out = null;
        for (Reached<String> path : paths) {
            Held<String> held = path.packages().get(key);
            if (held != null) out = out == null ? held.exclusions() : MemberPaths.meet(out, held.exclusions());
        }
        return out == null ? List.of() : out;
    }
}
