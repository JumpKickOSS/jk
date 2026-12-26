// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.minified;

import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Objects;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The parts of a program that static analysis cannot see, as far as R8 must be told of them:
 * reflection, proxies, serialization, service loading, JNI. Merging is a union in a fixed order, so
 * the sources combine without a precedence and the rules are the same on every run.
 */
record DynamicSurface(List<Entry> entries) {

    public DynamicSurface {
        Objects.requireNonNull(entries, "entries");
        entries = List.copyOf(entries);
    }

    public static DynamicSurface empty() {
        return new DynamicSurface(List.of());
    }

    public static DynamicSurface of(Entry... entries) {
        return new DynamicSurface(List.of(entries));
    }

    /** Why a name is in the surface, which decides the rule that keeps it. */
    public enum Kind {
        /** The type is looked up or instantiated reflectively. */
        REFLECTIVE_TYPE,
        /** A specific field or method is accessed reflectively; {@code members} names it. */
        REFLECTIVE_MEMBER,
        /**
         * A {@code java.lang.reflect.Proxy} declaration. {@code name} is the proxy's ordered,
         * comma-joined interface list ({@code "a.B,c.D"}: a class name holds no comma).
         */
        PROXY_INTERFACE,
        /** The type crosses a serialization boundary. */
        SERIALIZATION_TYPE,
        /** An implementation named by a service file or marker index. */
        SERVICE_IMPLEMENTATION,
        /** The type is reached from native code. */
        JNI_TYPE,
        /** A specific field or method is accessed from native code; {@code members} names it. */
        JNI_MEMBER
    }

    /**
     * Tag a member name as a field ({@code f:}). Members carry their kind as a prefix so a
     * field's rule is not written as a method's.
     */
    public static String fieldMember(String name) {
        return "f:" + name;
    }

    /** Tag a member name as a method ({@code m:}). See {@link #fieldMember}. */
    public static String methodMember(String name) {
        return "m:" + name;
    }

    /**
     * Tag a class name as a serialization {@code customTargetConstructorClass} ({@code c:}) —
     * carried in {@code members} on a {@link Kind#SERIALIZATION_TYPE} entry so that class's
     * constructors are kept too.
     */
    public static String customConstructorMember(String name) {
        return "c:" + name;
    }

    /**
     * One dynamic entry point.
     *
     * @param kind why {@code name} is in the surface
     * @param name a fully-qualified class name, or a proxy's interfaces
     * @param members member names for {@link Kind#REFLECTIVE_MEMBER}; empty means the whole type.
     *     Names are tagged {@code f:} or {@code m:} ({@link #fieldMember})
     * @param origin where this came from ({@code index}, {@code library}, {@code user}) — carried so a surprising rule can be traced back
     */
    public record Entry(Kind kind, String name, Set<String> members, String origin) implements Comparable<Entry> {

        public Entry {
            Objects.requireNonNull(kind, "kind");
            Objects.requireNonNull(name, "name");
            if (name.isBlank()) throw new IllegalArgumentException("name must not be blank");
            // Sorted and order-preserving: emitted rules must be byte-stable across runs, and
            // Set.copyOf would discard the ordering.
            members = members == null
                    ? Set.of()
                    : Collections.unmodifiableSet(new LinkedHashSet<>(new TreeSet<>(members)));
            origin = origin == null ? "" : origin;
        }

        public static Entry type(Kind kind, String name, String origin) {
            return new Entry(kind, name, Set.of(), origin);
        }

        /** Same entry from a different origin — the identity used when merging. */
        boolean sameTarget(Entry other) {
            return kind == other.kind && name.equals(other.name);
        }

        @Override
        public int compareTo(Entry other) {
            int byKind = kind.compareTo(other.kind);
            return byKind != 0 ? byKind : name.compareTo(other.name);
        }
    }

    /**
     * Union of {@code this} and {@code others}. Entries with the same kind and name collapse into
     * one whose members are the union of both and whose origin lists every contributor.
     */
    public DynamicSurface merge(@Nullable DynamicSurface... others) {
        List<Entry> all = new ArrayList<>(entries);
        for (DynamicSurface other : others) {
            if (other != null) all.addAll(other.entries());
        }
        return new DynamicSurface(collapse(all));
    }

    /** Every entry of {@code kind}, in sorted order. */
    public List<Entry> of(Kind kind) {
        return entries.stream().filter(e -> e.kind() == kind).toList();
    }

    /**
     * Sort, then fold adjacent entries with the same kind and name.
     *
     * <p>Sorting first is what makes same-target entries neighbours, so one pass collapses them.
     * A sorted set would be wrong here: {@link Entry#compareTo} orders by kind and name only, so
     * a set would discard the second entry instead of merging its members into the first.
     */
    private static List<Entry> collapse(Collection<Entry> input) {
        List<Entry> sorted = new ArrayList<>(input);
        Collections.sort(sorted);
        List<Entry> merged = new ArrayList<>(sorted.size());
        for (Entry candidate : sorted) {
            int last = merged.size() - 1;
            if (last >= 0 && merged.get(last).sameTarget(candidate)) {
                Entry existing = merged.get(last);
                Set<String> members = new TreeSet<>(existing.members());
                members.addAll(candidate.members());
                merged.set(
                        last, new Entry(existing.kind(), existing.name(), members, joinOrigins(existing, candidate)));
            } else {
                merged.add(candidate);
            }
        }
        return merged;
    }

    private static String joinOrigins(Entry a, Entry b) {
        Set<String> origins = new LinkedHashSet<>();
        for (String origin : a.origin().split(",")) {
            if (!origin.isBlank()) origins.add(origin.trim());
        }
        for (String origin : b.origin().split(",")) {
            if (!origin.isBlank()) origins.add(origin.trim());
        }
        return String.join(",", new TreeSet<>(origins));
    }
}
