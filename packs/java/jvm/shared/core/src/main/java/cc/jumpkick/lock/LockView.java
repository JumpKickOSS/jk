// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * A member's lock on one class path ({@link Lockfile#on}): one row for each package, the version that
 * class path has. The lock itself holds a row for every version it resolved, and main, the tests and
 * the annotation processors may each have a package at another one, so a package is only ever looked
 * up here, where the class path is named.
 *
 * <p>The test class path is main's and what the tests add: a package both have is there at main's
 * version, the one the member was built against. The processors run on a path of their own, which
 * shares no version with the others.
 */
public final class LockView {

    /** What main sources compile and run against, the development loop's libraries among it. */
    public static final Set<Scope> MAIN =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV));

    /** The test class path: {@link #MAIN} and what the tests add. */
    public static final Set<Scope> TEST = Collections.unmodifiableSet(
            EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV, Scope.TEST, Scope.TEST_DEV));

    /** What the annotation processors of main and test sources run on. */
    public static final Set<Scope> PROCESSOR =
            Collections.unmodifiableSet(EnumSet.of(Scope.PROCESSOR, Scope.TEST_PROCESSOR));

    private final List<Lockfile.Artifact> rows;
    private final Map<String, Lockfile.Artifact> byKey = new HashMap<>();

    LockView(List<Lockfile.Artifact> artifacts, Set<Scope> classPath) {
        Map<String, Lockfile.Artifact> best = new LinkedHashMap<>();
        for (Lockfile.Artifact row : artifacts) {
            if (!row.inAnyScope(classPath)) continue;
            Lockfile.Artifact held = best.get(row.name());
            if (held == null || preference(row, classPath) > preference(held, classPath)) best.put(row.name(), row);
        }
        this.rows = List.copyOf(best.values());
        for (Lockfile.Artifact row : rows) {
            byKey.put(row.name(), row);
            byKey.put(row.packageKey(), row);
            if (!PackageId.isMavenPackageKey(row.name())) continue;
            PackageId id = PackageId.parse(row.name());
            if (id.isDefaultJar()) byKey.put(id.ga(), row);
            else byKey.putIfAbsent(id.ga(), row);
        }
    }

    /** How much {@code row} is the class path's own: main's before the tests', a processor's last but on its own path. */
    private static int preference(Lockfile.Artifact row, Set<Scope> classPath) {
        boolean processors = PROCESSOR.containsAll(classPath);
        boolean main = row.inAnyScope(MAIN);
        boolean test = row.scopes().contains(Scope.TEST) || row.scopes().contains(Scope.TEST_DEV);
        if (processors) return main || test ? 0 : 1;
        return main ? 2 : test ? 1 : 0;
    }

    /** The class path's rows, in lock order. */
    public List<Lockfile.Artifact> rows() {
        return rows;
    }

    /** The row of a package, named by its key ({@code g:a:type:classifier}) or its {@code group:artifact}; null when it is not on the class path. */
    public Lockfile.@Nullable Artifact row(@Nullable String moduleOrKey) {
        if (moduleOrKey == null) return null;
        Lockfile.Artifact direct = byKey.get(moduleOrKey);
        if (direct != null || !PackageId.isMavenPackageKey(moduleOrKey)) return direct;
        try {
            PackageId id = PackageId.parse(moduleOrKey);
            Lockfile.Artifact hit = byKey.get(id.key());
            return hit != null ? hit : byKey.get(id.ga());
        } catch (RuntimeException notAPackage) {
            return null;
        }
    }

    /** Each row's name to its version, in lock order. */
    public Map<String, String> versions() {
        Map<String, String> out = new LinkedHashMap<>();
        for (Lockfile.Artifact row : rows) out.put(row.name(), row.version());
        return out;
    }

    /**
     * Every {@code group:artifact} on the class path, beside each row's full package key: what a
     * {@code classpath-has} condition and the processor-dependency check read.
     */
    public Set<String> modules() {
        Set<String> out = new HashSet<>();
        for (Lockfile.Artifact row : rows) {
            out.add(row.name());
            out.add(row.moduleGroup() + ":" + row.moduleArtifact());
        }
        return out;
    }

    /**
     * The rows {@code roots} reach through the rows' own edges, breadth first: the roots in the order
     * given, then each row's edges by name, so the walk is the same however a row's edges were
     * listed. A root or edge that has no row is skipped.
     */
    public List<Lockfile.Artifact> reachable(Collection<String> roots) {
        return reachable(roots, Set.of());
    }

    /** As above, never through a package of {@code left}, by package key. */
    public List<Lockfile.Artifact> reachable(Collection<String> roots, Set<String> left) {
        LinkedHashSet<Lockfile.Artifact> visited = new LinkedHashSet<>();
        Set<String> enqueued = new LinkedHashSet<>(roots);
        Queue<String> queue = new ArrayDeque<>(enqueued);
        while (!queue.isEmpty()) {
            Lockfile.Artifact row = row(queue.poll());
            if (row == null || left.contains(row.packageKey()) || !visited.add(row)) continue;
            List<String> edges = new ArrayList<>();
            for (String edge : row.deps()) edges.add(module(edge));
            Collections.sort(edges);
            for (String edge : edges) if (enqueued.add(edge)) queue.add(edge);
        }
        return new ArrayList<>(visited);
    }

    /** A row's edge ({@code g:a:jar:@1.2.3}) less its version: the package it names. */
    public static String module(String edge) {
        int at = edge.indexOf('@');
        return at > 0 ? edge.substring(0, at) : edge;
    }
}
