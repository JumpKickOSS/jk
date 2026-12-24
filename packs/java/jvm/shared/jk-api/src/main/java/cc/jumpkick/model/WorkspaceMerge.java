// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.host.GroupClaims;
import cc.jumpkick.host.GroupClaims.Claim;
import java.net.URI;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.stream.Collectors;

/**
 * Merges workspace root + modules into a synthetic {@link JkBuild} for single-pass locking.
 * Resolves {@code workspace:*} placeholders (sibling coord, then {@code [workspace.java.dependencies]}).
 */
public final class WorkspaceMerge {

    private WorkspaceMerge() {}

    /**
     * Resolve workspace placeholders on one module and drop sibling coords (classpath injects them).
     * Returns external Maven deps only for lock orchestration.
     */
    public static JkBuild applyToModule(JkBuild root, JkBuild module, Collection<JkBuild> allModules) {
        return applyToModuleCarrying(root, module, allModules).manifest();
    }

    /**
     * A member as {@link #applyToModule} folds it, and the {@code group:artifact}s it carries only
     * because a sibling it depends on declares them. Such a version is the sibling's: in the member's
     * own graph it is an ordinary transitive version, as a Maven dependency's own pin is to its
     * consumers.
     */
    public record Applied(JkBuild manifest, Set<String> carried) {
        public Applied {
            carried = Set.copyOf(carried);
        }
    }

    /** {@link #applyToModule}, naming what the member carries from its siblings ({@link Applied}). */
    public static Applied applyToModuleCarrying(JkBuild root, JkBuild module, Collection<JkBuild> allModules) {
        // No sibling and no catalog: nothing to fold. A catalog alone still pins the module's
        // workspace references (jkd plans `jk build -m guava` with no sibling of guava's).
        boolean catalog =
                root.workspace() != null && !root.workspace().dependencies().isEmpty();
        if (allModules.isEmpty() && !catalog) return new Applied(Variants.unionDependencies(module), Set.of());

        // Lock scopes see the UNION of every variant value's dependency overlays — one lockfile
        // covers every variant (Variants.unionDependencies; the build folds only the selected
        // value's deps). Siblings union too: their variant-only externals fold transitively.
        module = Variants.unionDependencies(module);
        List<JkBuild> unionModules = new ArrayList<>(allModules.size());
        for (JkBuild m : allModules) unionModules.add(Variants.unionDependencies(m));
        allModules = unionModules;

        Map<String, JkBuild> siblingByArtifact = siblingIndex(root, allModules);
        Set<String> internal = new HashSet<>();
        for (JkBuild m : allModules)
            internal.add(m.project().group() + ":" + m.project().name());
        internal.add(root.project().group() + ":" + root.project().name());
        Map<String, Workspace.WorkspaceDependency> wsDeps =
                root.workspace() != null ? root.workspace().dependencies() : Map.of();

        // First pass: resolve this module's own deps, strip sibling refs, and track which
        // siblings are direct dependencies (for export propagation) by their group:name — two
        // siblings may share a name — apart by whether only the module's tests depend on them.
        Set<String> mainSiblings = new LinkedHashSet<>();
        Set<String> testSiblings = new LinkedHashSet<>();
        Map<Scope, List<Dependency>> resolvedByScope = new EnumMap<>(Scope.class);
        for (Scope scope : Scope.values()) {
            List<Dependency> resolved = new ArrayList<>();
            for (Dependency d : module.dependencies().of(scope)) {
                Dependency r = resolve(d, siblingByArtifact, wsDeps);
                if (internal.contains(r.module())) {
                    (isTest(scope) ? testSiblings : mainSiblings).add(r.module());
                    continue;
                }
                resolved.add(r);
            }
            if (!resolved.isEmpty()) resolvedByScope.put(scope, resolved);
        }

        // The platform table a member's own graph is solved under: the root's BOMs first, then the
        // member's own, then those of the siblings it depends on — a BOM constrains the member that
        // declares it and the members that depend on that member, never an unrelated one.
        List<Dependency> platform = new ArrayList<>();
        addTable(platform, root.dependencies().of(Scope.PLATFORM), siblingByArtifact, wsDeps, internal);
        for (Dependency d : resolvedByScope.getOrDefault(Scope.PLATFORM, List.of())) addPlatform(platform, d);
        // The managed table folds the same way: the root's entries first, then the member's own.
        List<Dependency> managed = new ArrayList<>();
        addTable(managed, root.dependencies().of(Scope.MANAGED), siblingByArtifact, wsDeps, internal);
        for (Dependency d : resolvedByScope.getOrDefault(Scope.MANAGED, List.of())) addPlatform(managed, d);

        Set<String> own = new HashSet<>();
        for (List<Dependency> deps : resolvedByScope.values()) for (Dependency d : deps) own.add(d.module());
        Set<String> carried = new LinkedHashSet<>();

        // The non-optional externals of every sibling the member reaches, transitively over the
        // siblings' own edges, by scope as Maven folds a dependency's scopes: a sibling's main and
        // export externals into the member's main scope, its runtime externals (and everything of a
        // sibling reached only through a runtime edge) into the member's runtime scope; into its test
        // scope when only its test tables reach the sibling. A sibling's provided, optional, test and
        // dev dependencies are its own. Main's walk runs first, then runtime's, then test's, so a
        // sibling more than one reach is the first's. A sibling a processor table names is main's
        // too: a processor path reads a sibling's closure off the main rows.
        Set<String> runtimeSiblings = new LinkedHashSet<>();
        for (Dependency d : module.dependencies().of(Scope.RUNTIME)) {
            Dependency r = resolve(d, siblingByArtifact, wsDeps);
            if (internal.contains(r.module())) runtimeSiblings.add(r.module());
        }
        Set<String> visited = new LinkedHashSet<>();
        Set<String> runtimeQueued = new LinkedHashSet<>();
        for (Scope into : List.of(Scope.MAIN, Scope.RUNTIME, Scope.TEST)) {
            ArrayDeque<String> queue = new ArrayDeque<>();
            Set<String> starts =
                    into == Scope.MAIN ? mainSiblings : into == Scope.RUNTIME ? runtimeQueued : testSiblings;
            if (into == Scope.MAIN) {
                for (String start : starts) {
                    if (runtimeSiblings.contains(start)) runtimeQueued.add(start);
                    else if (visited.add(start)) queue.add(start);
                }
            } else {
                for (String start : starts) {
                    if (visited.add(start)) queue.add(start);
                }
            }
            while (!queue.isEmpty()) {
                JkBuild sibling = siblingByArtifact.get(queue.poll());
                if (sibling == null) continue;
                addTable(platform, sibling.dependencies().of(Scope.PLATFORM), siblingByArtifact, wsDeps, internal);
                addTable(managed, sibling.dependencies().of(Scope.MANAGED), siblingByArtifact, wsDeps, internal);
                for (Scope scope : List.of(Scope.MAIN, Scope.EXPORT, Scope.RUNTIME)) {
                    // A sibling's runtime edges reach the member's runtime, never its compile.
                    Scope target = into == Scope.TEST ? Scope.TEST : scope == Scope.RUNTIME ? Scope.RUNTIME : into;
                    for (Dependency d : sibling.dependencies().of(scope)) {
                        // A sibling's optional dependency is its own, as a POM's optional edge is.
                        if (d.optional()) continue;
                        Dependency r = resolve(d, siblingByArtifact, wsDeps);
                        if (internal.contains(r.module())) {
                            if (target == Scope.RUNTIME && into == Scope.MAIN) {
                                runtimeQueued.add(r.module());
                            } else if (visited.add(r.module())) {
                                queue.add(r.module());
                            }
                            continue;
                        }
                        if (holds(resolvedByScope, scopesHolding(target), r)) continue;
                        resolvedByScope
                                .computeIfAbsent(target, k -> new ArrayList<>())
                                .add(r);
                        if (!own.contains(r.module())) carried.add(r.module());
                    }
                }
            }
        }
        if (platform.isEmpty()) {
            resolvedByScope.remove(Scope.PLATFORM);
        } else {
            resolvedByScope.put(Scope.PLATFORM, platform);
        }
        if (managed.isEmpty()) {
            resolvedByScope.remove(Scope.MANAGED);
        } else {
            resolvedByScope.put(Scope.MANAGED, managed);
        }

        return new Applied(module.withDependencyScopes(resolvedByScope), carried);
    }

    private static final Set<Scope> MAIN_ONLY = Set.of(Scope.MAIN);

    /** The member's scopes whose entries its runtime classpath already carries. */
    private static final Set<Scope> RUNTIME_CLASSPATH = Set.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    /** Where an entry carried into {@code target} is already held. */
    private static Set<Scope> scopesHolding(Scope target) {
        return switch (target) {
            case MAIN -> MAIN_ONLY;
            case RUNTIME -> RUNTIME_CLASSPATH;
            default -> TEST_CLASSPATH;
        };
    }

    /** The member's scopes whose entries its test classpath already carries. */
    private static final Set<Scope> TEST_CLASSPATH =
            Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME, Scope.TEST, Scope.TEST_DEV);

    /** The scopes whose sibling edges only a member's tests follow. */
    private static boolean isTest(Scope scope) {
        return scope == Scope.TEST || scope == Scope.TEST_DEV;
    }

    /** True when one of {@code scopes} of {@code byScope} already holds {@code d}'s package. */
    private static boolean holds(Map<Scope, List<Dependency>> byScope, Set<Scope> scopes, Dependency d) {
        for (Scope scope : scopes) {
            for (Dependency e : byScope.getOrDefault(scope, List.of())) {
                if (e.packageKey().equals(d.packageKey())) return true;
            }
        }
        return false;
    }

    /** Add a BOM or managed entry to a member's table unless an earlier entry already manages that module. */
    private static void addPlatform(List<Dependency> platform, Dependency bom) {
        if (platform.stream().noneMatch(e -> e.module().equals(bom.module()))) platform.add(bom);
    }

    /**
     * Add the root's or a sibling's BOM or managed table to a member's, each {@code workspace = true}
     * entry read as its coordinate; an entry naming a member of the workspace is no BOM a
     * repository serves, and is left out as {@link #merge} leaves it out.
     */
    private static void addTable(
            List<Dependency> table,
            List<Dependency> entries,
            Map<String, JkBuild> siblingByArtifact,
            Map<String, Workspace.WorkspaceDependency> wsDeps,
            Set<String> internal) {
        for (Dependency d : entries) {
            Dependency r = resolve(d, siblingByArtifact, wsDeps);
            if (!internal.contains(r.module())) addPlatform(table, r);
        }
    }

    /**
     * {@code module} with every {@code workspace:<name>} placeholder rewritten to the sibling's real
     * {@code group:artifact} at an exact version — sibling deps <em>kept</em>, not stripped.
     *
     * <p>This is the counterpart to {@link #applyToModule}, which exists for lock orchestration and
     * therefore drops sibling edges (they are not resolvable Maven coordinates) after folding their
     * externals into MAIN, or TEST for a sibling only the module's tests depend on. That is right
     * for locking and wrong for anything describing the module to the outside world: a published
     * POM must still declare the sibling, just by its real coordinate. Emitting the raw placeholder
     * produced {@code <groupId>workspace</groupId>} / {@code <version>LATEST</version>} POMs;
     * dropping the edge instead would silently lose a real dependency, which is worse.
     *
     * <p>Unresolvable placeholders are left untouched rather than throwing — the caller is usually
     * rendering, and a partial answer beats an exception at that point.
     */
    public static JkBuild resolveSiblingCoordinates(JkBuild root, JkBuild module, Collection<JkBuild> allModules) {
        // Most members name no sibling: indexing every unit of a wide workspace for them is waste.
        if (!hasWorkspaceDeps(module)) return module;
        Map<String, JkBuild> siblingByArtifact = siblingIndex(root, allModules);
        Map<String, Workspace.WorkspaceDependency> wsDeps =
                root.workspace() != null ? root.workspace().dependencies() : Map.of();

        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        boolean rewroteAny = false;
        for (Scope scope : Scope.values()) {
            List<Dependency> deps = module.dependencies().of(scope);
            if (deps.isEmpty()) continue;
            List<Dependency> out = new ArrayList<>(deps.size());
            for (Dependency d : deps) {
                Dependency resolved = d;
                if (d.isWorkspace()) {
                    try {
                        resolved = resolve(d, siblingByArtifact, wsDeps);
                        rewroteAny = true;
                    } catch (IllegalStateException e) {
                        resolved = d; // leave the placeholder; the build surfaces the real error
                    }
                }
                out.add(resolved);
            }
            byScope.put(scope, out);
        }
        if (!rewroteAny) return module;

        return module.withDependencyScopes(byScope);
    }

    /** True when any declared dependency of {@code module} is a {@code workspace:<name>} sibling placeholder. */
    public static boolean hasWorkspaceDeps(JkBuild module) {
        for (Scope scope : Scope.values()) {
            for (Dependency d : module.dependencies().of(scope)) {
                if (d.isWorkspace()) return true;
            }
        }
        return false;
    }

    /**
     * {@code module} with each {@code x.workspace = true} that names a root
     * {@code [workspace.java.dependencies]} entry rewritten to that entry's coordinate. Sibling edges stay
     * workspace placeholders, as the sibling closure reads them; a name both a sibling and a shared
     * entry carry is the sibling, as {@link #resolveSiblingCoordinates} decides it.
     */
    public static JkBuild resolveSharedDependencies(JkBuild root, JkBuild module, Collection<JkBuild> allModules) {
        Map<String, Workspace.WorkspaceDependency> wsDeps =
                root.workspace() != null ? root.workspace().dependencies() : Map.of();
        if (wsDeps.isEmpty()) return module;
        Map<String, JkBuild> siblingByArtifact = siblingIndex(root, allModules);
        Map<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        boolean rewroteAny = false;
        for (Scope scope : Scope.values()) {
            List<Dependency> deps = module.dependencies().of(scope);
            if (deps.isEmpty()) continue;
            List<Dependency> out = new ArrayList<>(deps.size());
            for (Dependency d : deps) {
                Dependency resolved = d;
                String name = d.isWorkspace() ? d.workspaceName() : null;
                if (name != null
                        && Dependency.workspaceCoordinate(d.module()) == null
                        && !siblingByArtifact.containsKey(name)
                        && wsDeps.containsKey(name)) {
                    resolved = resolve(d, siblingByArtifact, wsDeps);
                    rewroteAny = true;
                }
                out.add(resolved);
            }
            byScope.put(scope, out);
        }
        return rewroteAny ? module.withDependencyScopes(byScope) : module;
    }

    /**
     * The one manifest a workspace lock resolves: the root's dependencies, then every member's, in
     * {@code [workspace] members} order and each in declaration order, one row per package (the
     * first declaration wins). Its repositories are the root's followed by every member's, keyed by
     * id ({@link #joinRepositories}). The root's {@code [java.resolve]} table travels with it — a
     * workspace's pin and platform policies are the root's.
     */
    public static JkBuild merge(JkBuild root, Collection<JkBuild> modules) {
        return merge(root, modules, FeatureSelection.DEFAULTS);
    }

    /**
     * As {@link #merge(JkBuild, Collection)} under a feature selection: each member's optional
     * dependencies join as {@code selection} reads that member — a name reaches the members whose
     * {@code [java.features]} declare it and is left out for the rest.
     */
    public static JkBuild merge(JkBuild root, Collection<JkBuild> modules, FeatureSelection selection) {
        if (modules.isEmpty()) return Variants.unionDependencies(root);

        // Union variant dep overlays into every manifest before folding (see applyToModule).
        root = Variants.unionDependencies(root);
        List<JkBuild> unionModules = new ArrayList<>(modules.size());
        for (JkBuild m : modules) unionModules.add(Variants.unionDependencies(m));
        modules = unionModules;

        Map<String, JkBuild> siblingByArtifact = siblingIndex(root, modules);
        Set<String> internal = new HashSet<>();
        for (JkBuild module : modules)
            internal.add(module.project().group() + ":" + module.project().name());
        internal.add(root.project().group() + ":" + root.project().name());

        Map<String, Workspace.WorkspaceDependency> wsDeps =
                root.workspace() != null ? root.workspace().dependencies() : Map.of();

        Map<Scope, List<Dependency>> mergedByScope = new EnumMap<>(Scope.class);
        for (Scope scope : Scope.values()) {
            // Dedup on packageKey(), not bare module(): LockOrchestrator roots per package
            // (e65323f6), so the main jar and the test-jar of one GA are distinct rows here too.
            Map<String, Dependency> dedup = new LinkedHashMap<>();
            for (Dependency d : root.dependencies().of(scope)) {
                Dependency resolved = resolve(d, siblingByArtifact, wsDeps);
                if (internal.contains(resolved.module())) continue;
                dedup.putIfAbsent(resolved.packageKey(), resolved);
            }
            for (JkBuild module : modules) {
                for (Dependency d : asMemberReads(module, module.dependencies().of(scope), selection)) {
                    Dependency resolved = resolve(d, siblingByArtifact, wsDeps);
                    if (internal.contains(resolved.module())) continue;
                    dedup.putIfAbsent(resolved.packageKey(), resolved);
                }
            }
            if (!dedup.isEmpty()) {
                mergedByScope.put(scope, new ArrayList<>(dedup.values()));
            }
        }
        List<Declares> declaring = new ArrayList<>(List.of(Declares.of(root, 0)));
        for (JkBuild module : modules) declaring.add(Declares.of(module, 1));
        // The root as written, with the folded dependencies and joined repositories: every other
        // table rides along unchanged.
        return root.withDependencyScopes(mergedByScope).withRepositories(joinRepositories(declaring));
    }

    /**
     * A member's declarations as its own graph reads them: an optional dependency no feature of the
     * member names is the member's own root, one a feature names rides only while {@code selection}
     * activates that feature for this member, and both arrive as plain roots.
     */
    private static List<Dependency> asMemberReads(
            JkBuild member, List<Dependency> declared, FeatureSelection selection) {
        List<Dependency> out = new ArrayList<>(declared.size());
        Set<String> active = null;
        for (Dependency d : declared) {
            if (!d.optional()) {
                out.add(d);
                continue;
            }
            if (member.features().names(d.library())) {
                if (active == null) {
                    active = selection.apply(member).dependencies().byScope().values().stream()
                            .flatMap(List::stream)
                            .map(Dependency::library)
                            .collect(Collectors.toSet());
                }
                if (!active.contains(d.library())) continue;
            }
            out.add(d.withOptional(false));
        }
        return out;
    }

    /** The repositories one place declares, each claim at its rank; {@code where} names the place in a refusal. */
    public record Declares(String where, List<RepositorySpec> repositories) {
        /** {@code build}'s repositories, its claims at {@code rank}. */
        public static Declares of(JkBuild build, int rank) {
            return of(coordinate(build), build, rank);
        }

        /** As {@link #of(JkBuild, int)}, of the manifest {@code where}. */
        public static Declares of(String where, JkBuild build, int rank) {
            return new Declares(
                    where,
                    build.repositories().stream()
                            .map(r -> r.withClaims(Claim.of(r.groups(), rank)))
                            .toList());
        }
    }

    /**
     * The one repository set of {@code declaring}, in order (a workspace's root first, the user's
     * configuration last), keyed by id. One id at one URL is one repository, united by {@link
     * RepositorySpec#united}. One id at two URLs is refused naming both places: a request and the lock
     * know a repository by its id, so the two need two ids or one URL. Two spellings of one origin are
     * one URL — scheme or host case, an explicit default port, the trailing slash a Maven layout is
     * asked with either way ({@link RepositorySpec#normalizedUrl}) — because a reactor's POMs spell
     * the same repository several ways. A built-in's id at the built-in's own address says no more
     * than leaving it out would, so it yields to a place that gives the id another URL.
     *
     * <p>Every claim ({@code groups}) counts for the whole set at the rank of the place that
     * makes it ({@link GroupClaims}): a group the root claims is asked of the root's repository
     * alone, whatever a member claims it for.
     */
    public static List<RepositorySpec> joinRepositories(List<Declares> declaring) {
        Map<String, RepositorySpec> byId = new LinkedHashMap<>();
        Map<String, String> declaredIn = new HashMap<>();
        for (Declares d : declaring) {
            for (RepositorySpec spec : d.repositories()) {
                RepositorySpec first = byId.putIfAbsent(spec.name(), spec);
                if (first == null) {
                    declaredIn.put(spec.name(), d.where());
                } else if (first.sameRepository(spec)) {
                    byId.put(spec.name(), first.united(spec));
                } else if (spec.isBuiltInAddress()) {
                    byId.put(spec.name(), first.alsoClaiming(spec));
                } else if (first.isBuiltInAddress()) {
                    byId.put(spec.name(), spec.alsoClaiming(first));
                    declaredIn.put(spec.name(), d.where());
                } else {
                    throw new IllegalStateException("[java.repositories] " + spec.name() + " is "
                            + withoutUserInfo(first.url()) + " in " + declaredIn.get(spec.name()) + " and "
                            + withoutUserInfo(spec.url()) + " in " + d.where() + "; use one URL or two names");
                }
            }
        }
        return List.copyOf(byId.values());
    }

    /** {@code url} without its user information, which may be a credential. */
    private static String withoutUserInfo(URI url) {
        String userInfo = url.getRawUserInfo();
        return userInfo == null ? url.toString() : url.toString().replace(userInfo + "@", "");
    }

    private static String coordinate(JkBuild build) {
        return build.project().group() + ":" + build.project().name();
    }

    /**
     * Every unit of the workspace under two keys: its bare name, which a {@code workspace = true}
     * edge spells, and its {@code group:name}, which a group-qualified edge spells. The root is a
     * unit too (Cargo/uv style: a member can {@code <root> = { workspace = true }}).
     */
    private static Map<String, JkBuild> siblingIndex(JkBuild root, Collection<JkBuild> allModules) {
        Map<String, JkBuild> index = new LinkedHashMap<>();
        for (JkBuild m : allModules) {
            index.put(m.project().name(), m);
            index.put(m.project().group() + ":" + m.project().name(), m);
        }
        index.put(root.project().name(), root);
        index.put(root.project().group() + ":" + root.project().name(), root);
        return index;
    }

    /**
     * Rewrites a placeholder {@code workspace:<name>} dep into the real coord, using the sibling list
     * first and then the workspace's shared-dep table. A group-qualified placeholder names the
     * sibling by {@code group:name} and never reaches the shared-dep table. Non-placeholder deps
     * pass through unchanged.
     */
    private static Dependency resolve(
            Dependency d, Map<String, JkBuild> siblingByArtifact, Map<String, Workspace.WorkspaceDependency> wsDeps) {
        if (!d.isWorkspace()) return d;
        String name = Objects.requireNonNull(d.workspaceName());
        String coordinate = Dependency.workspaceCoordinate(d.module());
        JkBuild sibling = siblingByArtifact.get(coordinate != null ? coordinate : name);
        if (sibling == null && coordinate != null) {
            throw new IllegalStateException("no workspace member `" + coordinate + "`");
        }
        if (sibling != null) {
            Project p = sibling.project();
            String module = p.group() + ":" + p.name();
            // Preserve kind, fixtures and optional so classpath resolution and a [java.features] list
            // still see the edge as written. For lock, siblings are dropped.
            return Dependency.of(d.library(), module, VersionSelector.parse("=" + p.version()))
                    .withKind(d.kind())
                    .withFixtures(d.fixtures())
                    .withOptional(d.optional())
                    .withExclusions(d.exclusions());
        }
        Workspace.WorkspaceDependency ws = wsDeps.get(name);
        if (ws != null) {
            // The shared entry's own exclusions, then the edge's: both prune the resolved subtree.
            List<String> exclusions = new ArrayList<>(ws.exclusions());
            for (String own : d.exclusions()) if (!exclusions.contains(own)) exclusions.add(own);
            if (ws.gitSource() != null) {
                return Dependency.git(d.library(), ws.module(), ws.gitSource())
                        .withKind(d.kind())
                        .withFixtures(d.fixtures())
                        .withOptional(d.optional())
                        .withExclusions(exclusions);
            }
            return Dependency.of(d.library(), ws.module(), Objects.requireNonNull(ws.version()))
                    .withKind(d.kind())
                    .withFixtures(d.fixtures())
                    .withOptional(d.optional())
                    .withExclusions(exclusions);
        }
        throw new IllegalStateException("no workspace dependency or sibling named `" + name + "`");
    }
}
