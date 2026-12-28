// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What reaches a class path of a workspace member, by every path of edges from its tables: the
 * members whose classes are on it, and the packages those declare. The lock ({@link WorkspaceMerge}),
 * a build's plan and a reader of a lock all ask this one walk.
 *
 * <p>A class path is the set of the member's own tables that make it. The rules:
 *
 * <ul>
 *   <li>The member's own entries are on it, its optional ones too. Below them, an optional entry is
 *       its declarer's own.
 *   <li>A member passes on its {@code export} and main tables, and its runtime table to a class path
 *       that runs, and below an edge of any other table ({@code provided}, {@code test}, …), as
 *       Maven folds the scopes.
 *   <li>What an edge excludes, a member or a package, is not taken on a path through that edge. It
 *       is off the class path only when every path to it excludes it.
 *   <li>What the member itself declares {@code provided}, and nothing of the class path's own tables
 *       declares, is on no class path without that table, whatever else brings it.
 *   <li>A package the member itself declares in one of the tables is as it declares it.
 * </ul>
 */
public final class MemberPaths {

    /** The tables a member passes on to what compiles against it. */
    private static final Set<Scope> COMPILED = Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN));

    /** The tables a member passes on to what runs it. */
    private static final Set<Scope> RUN =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME));

    /**
     * How many paths that exclude different things are followed through one member. Past it they are
     * read as one that excludes what they all do, which keeps a package too many rather than walk a
     * number of paths that doubles with every member.
     */
    private static final int PATHS = 32;

    private MemberPaths() {}

    /**
     * An entry of a member's table: {@code declared} as written, the {@code group:artifact} {@code
     * module} an exclusion names it by, and the member it is, or null for a package.
     */
    public record Edge<M>(@Nullable M member, String module, Dependency declared) {}

    /** The entries of a member's table of one scope, in its order. */
    @FunctionalInterface
    public interface Tables<M> {
        List<Edge<M>> of(M member, Scope scope);
    }

    /**
     * A package on the class path, as the nearest entry declares it, of {@code by}. {@code
     * exclusions} are what every path to it excludes, the entries' own included.
     */
    public record Held<M>(M by, Dependency declared, List<String> exclusions) {}

    /** The members on a class path, nearest first, and its packages by {@link Dependency#packageKey}. */
    public record Reached<M>(Set<M> members, Map<String, Held<M>> packages) {}

    /** What reaches the class path of {@code from} that its tables of {@code scopes} make. */
    public static <M> Reached<M> reach(M from, Set<Scope> scopes, Tables<M> tables) {
        return new Walk<>(from, tables, providedOnly(from, scopes, tables)).over(scopes);
    }

    /**
     * What {@code from} declares {@code provided} alone, so that it is off its class path of {@code
     * scopes}: members, and the keys of packages.
     */
    private static <M> Set<Object> providedOnly(M from, Set<Scope> scopes, Tables<M> tables) {
        if (!withoutProvided(scopes)) return Set.of();
        Set<Object> out = new HashSet<>();
        for (Edge<M> e : tables.of(from, Scope.PROVIDED)) out.add(target(e));
        if (out.isEmpty()) return out;
        for (Scope scope : scopes) for (Edge<M> e : tables.of(from, scope)) out.remove(target(e));
        return out;
    }

    /** Whether a class path of {@code scopes} is one that what a member declares {@code provided} is left off. */
    public static boolean withoutProvided(Set<Scope> scopes) {
        return scopes.contains(Scope.MAIN) && !scopes.contains(Scope.PROVIDED);
    }

    private static Object target(Edge<?> e) {
        return e.member() != null ? e.member() : e.declared().packageKey();
    }

    /** One member as a path comes to it: what the path excludes, and whether its runtime table is passed on. */
    private record Visit<M>(M member, List<String> exclusions, boolean runs) {

        /** Whether all {@code other} brings, this brings too. */
        boolean covers(Visit<M> other) {
            return (runs || !other.runs) && keeps(exclusions, other.exclusions);
        }
    }

    private static final class Walk<M> {
        private final M from;
        private final Tables<M> tables;
        private final Set<Object> left;
        private final Map<M, List<Visit<M>>> visits = new LinkedHashMap<>();
        private final Map<String, Held<M>> packages = new LinkedHashMap<>();
        private final Set<String> own = new HashSet<>();
        private final ArrayDeque<Visit<M>> queue = new ArrayDeque<>();

        Walk(M from, Tables<M> tables, Set<Object> left) {
            this.from = from;
            this.tables = tables;
            this.left = left;
        }

        Reached<M> over(Set<Scope> scopes) {
            // In the order of the scopes, whatever set holds them, so a class path is the same in
            // every JVM: a Set.of iterates in an order salted per JVM.
            for (Scope scope : Scope.values()) {
                if (!scopes.contains(scope)) continue;
                boolean runs = scopes.contains(Scope.RUNTIME) || !COMPILED.contains(scope);
                for (Edge<M> e : tables.of(from, scope)) {
                    take(from, e, List.of(), runs);
                    if (e.member() == null) own.add(e.declared().packageKey());
                }
            }
            while (!queue.isEmpty()) {
                Visit<M> at = queue.remove();
                for (Scope scope : at.runs() ? RUN : COMPILED) {
                    for (Edge<M> e : tables.of(at.member(), scope)) {
                        if (e.declared().optional() || excludes(at.exclusions(), e.module())) continue;
                        take(at.member(), e, at.exclusions(), at.runs());
                    }
                }
            }
            return new Reached<>(Collections.unmodifiableSet(visits.keySet()), Collections.unmodifiableMap(packages));
        }

        private void take(M by, Edge<M> e, List<String> above, boolean runs) {
            if (left.contains(target(e))) return;
            List<String> below = union(e.declared().exclusions(), above);
            if (e.member() != null) {
                if (!e.member().equals(from)) enter(new Visit<>(e.member(), below, runs));
                return;
            }
            String key = e.declared().packageKey();
            if (own.contains(key)) return;
            Held<M> held = packages.get(key);
            if (held == null) packages.put(key, new Held<>(by, e.declared(), below));
            else packages.put(key, new Held<>(held.by(), held.declared(), meet(held.exclusions(), below)));
        }

        private void enter(Visit<M> visit) {
            List<Visit<M>> before = visits.computeIfAbsent(visit.member(), k -> new ArrayList<>());
            for (Visit<M> v : before) if (v.covers(visit)) return;
            Visit<M> next = visit;
            if (before.size() >= PATHS) {
                for (Visit<M> v : before) {
                    next = new Visit<>(next.member(), meet(next.exclusions(), v.exclusions()), next.runs() || v.runs());
                }
            }
            before.add(next);
            queue.add(next);
        }
    }

    /** {@code first}, then what only {@code second} names. */
    static List<String> union(List<String> first, List<String> second) {
        if (second.isEmpty()) return first;
        Set<String> out = new LinkedHashSet<>(first);
        out.addAll(second);
        return List.copyOf(out);
    }

    /** Whether one of {@code patterns} ({@link Dependency#exclusion}) names {@code module}, a {@code group:artifact}. */
    static boolean excludes(List<String> patterns, String module) {
        if (module.indexOf(':') < 0) return false;
        for (String pattern : patterns) if (covers(pattern, module)) return true;
        return false;
    }

    /** The patterns for what both {@code a} and {@code b} exclude. */
    static List<String> meet(List<String> a, List<String> b) {
        if (a.equals(b)) return a;
        Set<String> both = new LinkedHashSet<>();
        for (String p : a) {
            for (String q : b) {
                String pattern = both(p, q);
                if (pattern != null) both.add(pattern);
            }
        }
        List<String> out = new ArrayList<>();
        for (String p : both) {
            if (both.stream().noneMatch(q -> !q.equals(p) && covers(q, p))) out.add(p);
        }
        return List.copyOf(out);
    }

    /** Whether what {@code fewer} excludes, {@code more} excludes too. */
    static boolean keeps(List<String> fewer, List<String> more) {
        for (String p : fewer) if (!excludes(more, p)) return false;
        return true;
    }

    /** Whether {@code pattern} names all that {@code other}, a pattern or a module, does. */
    private static boolean covers(String pattern, String other) {
        int p = pattern.indexOf(':');
        int o = other.indexOf(':');
        return named(pattern.substring(0, p), other.substring(0, o))
                && named(pattern.substring(p + 1), other.substring(o + 1));
    }

    private static boolean named(String part, String other) {
        return part.equals("*") || part.equals(other);
    }

    private static @Nullable String both(String p, String q) {
        int i = p.indexOf(':');
        int j = q.indexOf(':');
        String group = both(p, 0, i, q, 0, j);
        String artifact = both(p, i + 1, p.length(), q, j + 1, q.length());
        return group == null || artifact == null ? null : group + ":" + artifact;
    }

    private static @Nullable String both(String p, int from, int to, String q, int start, int end) {
        String a = p.substring(from, to);
        String b = q.substring(start, end);
        if (named(a, b)) return b;
        return named(b, a) ? a : null;
    }
}
