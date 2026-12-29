// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.lock.LockView;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.MemberPaths;
import cc.jumpkick.model.Scope;
import java.util.ArrayDeque;
import java.util.Collection;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;

/**
 * The scopes the rows of the main graph are in. The main tables are solved as one graph, whose edges
 * are the ones some path keeps; each class path is made of some of those tables, and by {@link
 * MemberPaths}' rules a package is on it when a path from their entries reaches it that no exclusion
 * cuts and that passes nothing the module itself declares only {@code provided}. So a library that
 * {@code provided} brings whole, and {@code main} without its logging, is in the program without it.
 */
final class ScopeTags {

    /** The class paths main's tables make, narrowest first, each with the scope of what only it as a whole has. */
    private static final List<Map.Entry<Scope, Set<Scope>>> CLASS_PATHS = List.of(
            Map.entry(Scope.MAIN, EnumSet.of(Scope.EXPORT, Scope.MAIN)),
            Map.entry(Scope.RUNTIME, EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME)),
            Map.entry(Scope.PROVIDED, EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED)),
            Map.entry(Scope.DEV, EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.DEV)));

    private final JkBuild project;
    private final Resolution graph;
    private final Map<String, Map<String, Set<String>>> exclusions;

    private ScopeTags(JkBuild project, Resolution graph, Map<String, Map<String, Set<String>>> exclusions) {
        this.project = project;
        this.graph = graph;
        this.exclusions = exclusions;
    }

    /**
     * The scopes of each module of {@code graph}, the main tables of {@code project} solved.
     *
     * @param exclusions what each edge leaves out below it ({@link ExclusionLedger#onEdges})
     */
    static Map<String, EnumSet<Scope>> ofMain(
            JkBuild project, Resolution graph, Map<String, Map<String, Set<String>>> exclusions) {
        Map<String, EnumSet<Scope>> tags = new HashMap<>();
        if (graph.modules().isEmpty()) return tags;
        ScopeTags walk = new ScopeTags(project, graph, exclusions);
        for (Scope scope : LockRoots.MAIN_SCOPES) {
            Set<Scope> only = EnumSet.of(scope);
            for (String module : walk.reached(only, scope == Scope.PROVIDED ? Set.of() : walk.leftBy(only))) {
                tags.computeIfAbsent(module, k -> EnumSet.noneOf(Scope.class)).add(scope);
            }
        }
        for (Map.Entry<Scope, Set<Scope>> path : CLASS_PATHS) {
            Set<Scope> scopes = path.getValue();
            Set<String> left = scopes.contains(Scope.PROVIDED) ? Set.of() : walk.leftBy(scopes);
            for (String module : walk.reached(scopes, left)) {
                EnumSet<Scope> in = tags.computeIfAbsent(module, k -> EnumSet.noneOf(Scope.class));
                if (in.stream().noneMatch(scopes::contains)) in.add(path.getKey());
            }
        }
        // What a program that runs its provided entries has through one of them, and then the tests.
        for (String module : walk.reached(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME), Set.of()))
            tags.putIfAbsent(module, EnumSet.of(Scope.RUNTIME));
        for (String module : walk.reached(EnumSet.copyOf(LockRoots.MAIN_SCOPES), Set.of()))
            tags.putIfAbsent(module, EnumSet.of(Scope.TEST));
        // A plugin's conditional dependency has no path of its own past an exclusion.
        for (Scope scope : LockRoots.MAIN_SCOPES) {
            Set<String> roots = new HashSet<>();
            for (Dependency d : project.dependencies().of(scope)) roots.add(d.packageKey());
            for (String module : LockfileAssembler.reachableFrom(roots, graph))
                tags.putIfAbsent(module, EnumSet.of(scope));
        }
        return tags;
    }

    /** The packages the module itself declares {@code provided} and in none of {@code scopes}. */
    private Set<String> leftBy(Set<Scope> scopes) {
        Set<String> out = new HashSet<>();
        for (Dependency d : project.dependencies().of(Scope.PROVIDED))
            if (d.impliedBy() == null) out.add(d.packageKey());
        for (Scope scope : scopes) {
            for (Dependency d : project.dependencies().of(scope)) out.remove(d.packageKey());
        }
        return out;
    }

    /** The modules a path from the entries of {@code scopes} reaches, none through one of {@code left}. */
    private Set<String> reached(Set<Scope> scopes, Set<String> left) {
        Map<String, Set<String>> found = new HashMap<>();
        ArrayDeque<String> queue = new ArrayDeque<>();
        for (Scope scope : scopes) {
            for (Dependency d : project.dependencies().of(scope)) {
                String key = d.packageKey();
                Set<String> below = new HashSet<>(d.exclusions());
                below.addAll(onEdge(key, ExclusionLedger.MANIFEST_ORIGIN + d.library()));
                take(key, below, found, queue);
            }
        }
        for (String at = queue.poll(); at != null; at = queue.poll()) {
            Resolution.ResolvedModule module = graph.modules().get(at);
            if (module == null) continue;
            Set<String> view = Objects.requireNonNull(found.get(at));
            for (String dep : module.deps()) {
                String child = LockView.module(dep);
                if (left.contains(child) || ExclusionLedger.isExcluded(child, view)) continue;
                Set<String> below = new HashSet<>(view);
                below.addAll(onEdge(child, at + "@" + module.version()));
                take(child, below, found, queue);
            }
        }
        return found.keySet();
    }

    private Collection<String> onEdge(String module, String origin) {
        return exclusions.getOrDefault(module, Map.of()).getOrDefault(origin, Set.of());
    }

    /** One more path to {@code module}: what is left out below it is what this one and the ones before all do. */
    private static void take(
            String module, Set<String> excluded, Map<String, Set<String>> found, ArrayDeque<String> queue) {
        Set<String> before = found.get(module);
        if (before == null) {
            found.put(module, excluded);
        } else if (MemberPaths.keeps(before, excluded)) {
            return;
        } else {
            found.put(module, MemberPaths.common(before, excluded));
        }
        queue.add(module);
    }
}
