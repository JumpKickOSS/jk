// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import java.nio.file.Path;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The one dependency-graph substrate every graph surface walks: {@code jk tree} (forward render),
 * {@code jk why} (reverse provenance), and the dashboard graph ({@code GET /api/project/graph}).
 * Built once per project and class path — index, canonicalization, declared roots, and both
 * adjacencies come from here, so the surfaces cannot disagree on what the graph <em>is</em> and a
 * request never rebuilds the same walk twice.
 *
 * <p>Lookups accept an artifact name, full package key ({@code g:a:type:classifier}), or bare GA —
 * the aliasing of {@link LockView#row}. A graph is of one class path, so a coordinate the lock holds
 * at one version for main and another for the processors is one row in each of two graphs. The
 * reverse adjacency is materialized lazily: tree/graph renders never pay for it.
 */
public final class LockGraph {

    private final LockView view;
    /** Artifact name → version-stripped dep modules, lock order. */
    private final Map<String, List<String>> forward = new HashMap<>();
    /** Artifact name → same children, natural-sorted (tree render order). */
    private final Map<String, List<String>> forwardSorted = new HashMap<>();

    /** The scopes whose declarations root it. */
    private final Set<Scope> declared;

    private final Set<String> declaredRoots;
    /** Declared root GA → the selector the manifest wrote for it and the units that declared it. */
    private final Map<String, RootDeclaration> rootDeclarations;
    /** Dep module (and its GA alias) → parent artifact names; built on first reverse walk. */
    private @Nullable Map<String, Set<String>> reverse;

    private LockGraph(
            LockView view,
            Set<Scope> declared,
            Set<String> declaredRoots,
            Map<String, RootDeclaration> rootDeclarations) {
        this.view = view;
        this.declared = declared;
        this.declaredRoots = declaredRoots;
        this.rootDeclarations = rootDeclarations;
        for (Lockfile.Artifact row : view.rows()) {
            List<String> children = row.deps().stream().map(LockView::module).toList();
            forward.put(row.name(), children);
            forwardSorted.put(row.name(), children.stream().sorted().toList());
        }
    }

    /**
     * How a manifest declares a root: the selector text of its first declaration and, in a
     * workspace, the units whose tables list it — each as {@code group:name}, the coordinate the
     * tree renders the unit under, in unit order and comma-joined; {@code null} for a single
     * project, whose one manifest declares every root.
     */
    public record RootDeclaration(String selector, @Nullable String units) {
        RootDeclaration withUnit(String unit) {
            return new RootDeclaration(selector, units == null ? unit : units + ", " + unit);
        }
    }

    /** What roots a class path beside its own tables: a platform, and what jk adds for a plugin. */
    private static final Set<Scope> MAIN_ROOTS = Collections.unmodifiableSet(EnumSet.of(
            Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV, Scope.PLATFORM, Scope.PLUGIN));

    private static final Set<Scope> TEST_ROOTS = Collections.unmodifiableSet(EnumSet.of(Scope.TEST, Scope.TEST_DEV));

    /**
     * The graphs of {@code project}'s class paths, main's, the tests' and the processors', each rooted
     * at what the manifest declares for it; one nothing is declared for is left out, and a project that
     * declares nothing is the whole test class path with no roots. {@code projectDir} lets a workspace root union every
     * member's declared deps.
     *
     * @param lock the project's own lock ({@link Lockfile#forMember})
     */
    public static List<LockGraph> classPaths(
            JkBuild project, Lockfile lock, @Nullable Path projectDir, FeatureSelection selection) {
        LockGraph tests = of(project, lock.on(LockView.TEST), TEST_ROOTS, projectDir, selection);
        List<LockGraph> rooted = Stream.of(
                        of(project, lock.on(LockView.MAIN), MAIN_ROOTS, projectDir, selection),
                        tests,
                        of(project, lock.on(LockView.PROCESSOR), LockView.PROCESSOR, projectDir, selection))
                .filter(graph -> !graph.declaredRoots().isEmpty())
                .toList();
        return rooted.isEmpty() ? List.of(tests) : rooted;
    }

    private static LockGraph of(
            JkBuild project,
            LockView view,
            Set<Scope> declared,
            @Nullable Path projectDir,
            FeatureSelection selection) {
        return new LockGraph(
                view,
                declared,
                new LinkedHashSet<>(DeclaredRoots.collectRoots(project, projectDir, selection, declared)),
                DeclaredRoots.collectRootDeclarations(project, projectDir, selection, declared));
    }

    /** Whether what is declared in {@code scope} is a root of this class path. */
    public boolean rootedIn(Scope scope) {
        return declared.contains(scope);
    }

    /** The rows of the class path, in lock order. */
    public List<Lockfile.Artifact> rows() {
        return view.rows();
    }

    /** The selector the manifest declares for root {@code module}, or null when it is not a declared root. */
    public @Nullable String rootSelector(String module) {
        RootDeclaration d = rootDeclarations.get(ga(module));
        return d == null ? null : d.selector();
    }

    /**
     * The workspace units that declare root {@code module}, as {@link RootDeclaration#units()};
     * null for a single project or a module that is not a root.
     */
    public @Nullable String rootUnits(String module) {
        RootDeclaration d = rootDeclarations.get(ga(module));
        return d == null ? null : d.units();
    }

    /** The lock row for {@code moduleOrGa} (name / package key / GA alias), or null. */
    public Lockfile.@Nullable Artifact artifact(String moduleOrGa) {
        return view.row(moduleOrGa);
    }

    /** Version-stripped children of {@code module} in lock order; empty when not in the lock. */
    public List<String> forward(String module) {
        Lockfile.Artifact pkg = artifact(module);
        if (pkg == null) return List.of();
        return forward.getOrDefault(pkg.name(), List.of());
    }

    /** As {@link #forward}, natural-sorted — the {@code jk tree} child order. */
    public List<String> forwardSorted(String module) {
        Lockfile.Artifact pkg = artifact(module);
        if (pkg == null) return List.of();
        return forwardSorted.getOrDefault(pkg.name(), List.of());
    }

    /** Parent artifact names of {@code module} (GA-alias aware); empty at a lock top. */
    public Set<String> parents(String module) {
        Map<String, Set<String>> rev = reverseAdjacency();
        Set<String> parents = rev.get(module);
        if (parents == null || parents.isEmpty()) parents = rev.get(ga(module));
        return parents == null ? Set.of() : parents;
    }

    /** Declared dependency modules ({@code jk.toml} roots across the workspace when built with one). */
    public Set<String> declaredRoots() {
        return declaredRoots;
    }

    /** True when {@code module} is a declared root, matching package key or GA form. */
    public boolean isRoot(String module) {
        if (declaredRoots.contains(module)) return true;
        String moduleGa = ga(module);
        if (declaredRoots.contains(moduleGa)) return true;
        for (String root : declaredRoots) {
            if (ga(root).equals(moduleGa)) return true;
        }
        return false;
    }

    private Map<String, Set<String>> reverseAdjacency() {
        Map<String, Set<String>> rev = reverse;
        if (rev != null) return rev;
        rev = new HashMap<>();
        for (Map.Entry<String, List<String>> e : forward.entrySet()) {
            for (String depModule : e.getValue()) {
                rev.computeIfAbsent(depModule, k -> new TreeSet<>()).add(e.getKey());
                String depGa = ga(depModule);
                if (!depGa.equals(depModule)) {
                    rev.computeIfAbsent(depGa, k -> new TreeSet<>()).add(e.getKey());
                }
            }
        }
        reverse = rev;
        return rev;
    }

    // ---- the one home for the shared primitives --------------------------------------------

    /** {@code group:artifact} for Maven package keys; identity otherwise. */
    public static String ga(@Nullable String nameOrKey) {
        if (nameOrKey == null || nameOrKey.isBlank()) return nameOrKey == null ? "" : nameOrKey;
        if (PackageId.isMavenPackageKey(nameOrKey)) {
            try {
                return PackageId.parse(nameOrKey).ga();
            } catch (RuntimeException ignored) {
                return nameOrKey;
            }
        }
        return nameOrKey;
    }
}
