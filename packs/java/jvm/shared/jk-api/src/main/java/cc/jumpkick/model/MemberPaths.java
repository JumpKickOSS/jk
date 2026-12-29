// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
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
 *       is off the class path only when every path to it excludes it. Libraries bring what they
 *       depend on by the same rule.
 *   <li>What the member itself declares {@code provided}, and nothing of the class path's own tables
 *       declares, is on no class path without that table, whatever else brings it. So are its optional
 *       entries on a class path that takes none ({@link Shape#optional}). That is said of the entry
 *       alone ({@link Shape#leaves}): what a provided member or library brings is off the class path
 *       only when no other path has it there.
 *   <li>A package the member itself declares in one of the tables has the version it declares.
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
     * What a class path is made of: the member's own tables of {@code scopes}, and of which of them the
     * optional entries are on it too. An optional entry of another table is off it with what it alone
     * brings, as one declared {@code provided} is off a class path without that table.
     */
    public record Shape(Set<Scope> scopes, Set<Scope> optional) {

        public Shape {
            scopes = Collections.unmodifiableSet(EnumSet.copyOf(scopes));
            optional = Set.copyOf(optional);
        }

        /** The tables of {@code scopes}, every entry of them. */
        public static Shape of(Set<Scope> scopes) {
            return new Shape(scopes, scopes);
        }

        /** Whether the member's own entry {@code d} of {@code scope} is on it. */
        public boolean takes(Scope scope, Dependency d) {
            return scopes.contains(scope) && (!d.optional() || optional.contains(scope));
        }

        /**
         * Whether the member's own entry {@code d} of {@code scope} is kept off it, whatever else brings
         * it. One that is only implied, as what its siblings bring is, keeps nothing off.
         */
        public boolean leaves(Scope scope, Dependency d) {
            if (d.impliedBy() != null) return false;
            return scopes.contains(scope) ? !takes(scope, d) : scope == Scope.PROVIDED && scopes.contains(Scope.MAIN);
        }

        /** The tables one of whose entries it may leave off. */
        public Set<Scope> leaving() {
            Set<Scope> out = EnumSet.copyOf(scopes);
            out.removeAll(optional);
            if (scopes.contains(Scope.MAIN) && !scopes.contains(Scope.PROVIDED)) out.add(Scope.PROVIDED);
            return out;
        }
    }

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
     * exclusions} are what every path to it excludes, the entries' own included, and {@code versions}
     * the ones the entries that bring it write as such.
     */
    public record Held<M>(M by, Dependency declared, List<String> exclusions, List<String> versions) {}

    /** The members on a class path, nearest first, and its packages by {@link Dependency#packageKey}. */
    public record Reached<M>(Set<M> members, Map<String, Held<M>> packages) {}

    /** What reaches the class path of {@code from} that its tables of {@code scopes} make. */
    public static <M> Reached<M> reach(M from, Set<Scope> scopes, Tables<M> tables) {
        return reach(from, Shape.of(scopes), tables);
    }

    /** What reaches the class path of {@code from} that is of {@code shape}. */
    public static <M> Reached<M> reach(M from, Shape shape, Tables<M> tables) {
        return new Walk<>(from, tables, left(from, shape, tables)).over(shape.scopes());
    }

    /** What {@code from}'s own entries keep off its class path of {@code shape}: members, and the keys of packages. */
    private static <M> Set<Object> left(M from, Shape shape, Tables<M> tables) {
        Set<Object> out = new HashSet<>();
        for (Scope scope : shape.leaving()) {
            for (Edge<M> e : tables.of(from, scope)) if (shape.leaves(scope, e.declared())) out.add(target(e));
        }
        if (out.isEmpty()) return out;
        for (Scope scope : shape.scopes()) {
            for (Edge<M> e : tables.of(from, scope)) if (shape.takes(scope, e.declared())) out.remove(target(e));
        }
        return out;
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
                for (Edge<M> e : tables.of(from, scope)) take(from, e, List.of(), runs);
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
            Held<M> held = packages.get(key);
            List<String> version =
                    e.declared().version() instanceof VersionSelector.Exact at ? List.of(at.version()) : List.of();
            if (held == null) {
                packages.put(key, new Held<>(by, e.declared(), below, version));
                return;
            }
            List<String> exclusions = meet(held.exclusions(), below);
            packages.put(key, new Held<>(held.by(), held.declared(), exclusions, union(held.versions(), version)));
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
    static boolean excludes(Collection<String> patterns, String module) {
        if (module.indexOf(':') < 0) return false;
        for (String pattern : patterns) if (covers(pattern, module)) return true;
        return false;
    }

    /**
     * The patterns for what both {@code a} and {@code b} exclude, each once however another covers it:
     * {@code g:*} and {@code g:a} come to {@code g:a}, {@code g:*} and {@code *:a} too.
     */
    public static Set<String> common(Collection<String> a, Collection<String> b) {
        if (a.isEmpty() || b.isEmpty()) return Set.of();
        Set<String> others = b instanceof Set<String> set ? set : new HashSet<>(b);
        Set<String> out = new LinkedHashSet<>();
        for (String p : a) if (others.contains(p)) out.add(p);
        if (out.size() == a.size() && out.size() == b.size()) return out;
        List<String> wide = a.stream().filter(MemberPaths::wide).toList();
        List<String> otherWide = b.stream().filter(MemberPaths::wide).toList();
        for (String p : a) for (String q : otherWide) addBoth(p, q, out);
        for (String p : wide) for (String q : b) addBoth(p, q, out);
        return out;
    }

    private static boolean wide(String pattern) {
        return pattern.indexOf('*') >= 0;
    }

    private static void addBoth(String p, String q, Set<String> out) {
        String pattern = both(p, q);
        if (pattern != null) out.add(pattern);
    }

    /** {@link #common}, without a pattern that another of them covers. */
    public static List<String> meet(List<String> a, List<String> b) {
        if (a.equals(b)) return a;
        Set<String> both = common(a, b);
        List<String> out = new ArrayList<>();
        for (String p : both) {
            if (both.stream().noneMatch(q -> !q.equals(p) && covers(q, p))) out.add(p);
        }
        return List.copyOf(out);
    }

    /** Whether what {@code fewer} excludes, {@code more} excludes too. */
    public static boolean keeps(Collection<String> fewer, Collection<String> more) {
        for (String p : fewer) if (!more.contains(p) && !excludes(more, p)) return false;
        return true;
    }

    /** Whether {@code pattern} names all that {@code other}, a pattern or a module, does. */
    public static boolean covers(String pattern, String other) {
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
