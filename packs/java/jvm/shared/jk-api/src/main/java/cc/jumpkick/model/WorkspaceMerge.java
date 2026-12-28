// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.host.GroupClaims;
import cc.jumpkick.host.GroupClaims.Claim;
import cc.jumpkick.model.RepositorySpec.Permission;
import cc.jumpkick.model.RepositorySpec.Refusal;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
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
        // siblings may share a name — by the scope their externals fold into, each with what its edge
        // excludes.
        Map<Scope, Map<String, List<String>>> siblings = new EnumMap<>(Scope.class);
        Map<Scope, List<Dependency>> resolvedByScope = new EnumMap<>(Scope.class);
        for (Scope scope : Scope.values()) {
            List<Dependency> resolved = new ArrayList<>();
            for (Dependency d : module.dependencies().of(scope)) {
                Dependency r = resolve(d, siblingByArtifact, wsDeps);
                if (internal.contains(r.module())) {
                    siblings.computeIfAbsent(FOLDED.contains(scope) ? scope : Scope.MAIN, k -> new LinkedHashMap<>())
                            .putIfAbsent(r.module(), r.exclusions());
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
        // Each scope's packages, so what a sibling brings is not compared with every row held.
        Map<Scope, Set<String>> held = new EnumMap<>(Scope.class);
        resolvedByScope.forEach((scope, deps) -> {
            Set<String> packages = new HashSet<>();
            for (Dependency d : deps) packages.add(d.packageKey());
            held.put(scope, packages);
        });

        // The non-optional externals of every sibling the member reaches, transitively over the
        // siblings' own edges, by scope as Maven folds a dependency's scopes: a sibling's main and
        // export externals into the member's main scope, its runtime externals into the member's
        // runtime scope; everything of a sibling another table names into that table's scope. A
        // sibling's provided, optional, test and dev dependencies are its own. Main's walk runs
        // first, and a sibling it reaches is no other walk's; the others each make their own, since
        // no class path of one of them holds all of another's. A sibling a processor table names is
        // main's too: a processor path reads a sibling's closure off the main rows.
        // What an edge onto a sibling excludes is left out of all that comes through it, as under
        // Maven; a sibling itself is not, and one reached twice is read as the nearest edge has it.
        Set<String> inMain = new LinkedHashSet<>();
        for (Scope into : FOLDED) {
            Set<String> visited = into == Scope.MAIN ? inMain : new HashSet<>(inMain);
            ArrayDeque<Map.Entry<String, List<String>>> queue = new ArrayDeque<>();
            for (Map.Entry<String, List<String>> start :
                    siblings.getOrDefault(into, Map.of()).entrySet()) {
                if (visited.add(start.getKey())) queue.add(start);
            }
            while (!queue.isEmpty()) {
                Map.Entry<String, List<String>> next = queue.remove();
                JkBuild sibling = siblingByArtifact.get(next.getKey());
                if (sibling == null) continue;
                addTable(platform, sibling.dependencies().of(Scope.PLATFORM), siblingByArtifact, wsDeps, internal);
                addTable(managed, sibling.dependencies().of(Scope.MANAGED), siblingByArtifact, wsDeps, internal);
                for (Scope scope : List.of(Scope.MAIN, Scope.EXPORT, Scope.RUNTIME)) {
                    // A main sibling's runtime edges reach the member's runtime, never its compile.
                    Scope target = into == Scope.MAIN && scope == Scope.RUNTIME ? Scope.RUNTIME : into;
                    for (Dependency d : sibling.dependencies().of(scope)) {
                        // A sibling's optional dependency is its own, as a POM's optional edge is.
                        if (d.optional()) continue;
                        Dependency r = resolve(d, siblingByArtifact, wsDeps);
                        List<String> below = union(r.exclusions(), next.getValue());
                        if (internal.contains(r.module())) {
                            if (target == Scope.RUNTIME && into == Scope.MAIN) {
                                siblings.computeIfAbsent(Scope.RUNTIME, k -> new LinkedHashMap<>())
                                        .putIfAbsent(r.module(), below);
                            } else if (visited.add(r.module())) {
                                queue.add(Map.entry(r.module(), below));
                            }
                            continue;
                        }
                        if (excluded(r, next.getValue())) continue;
                        String key = r.packageKey();
                        if (holds(held, scopesHolding(target), key)) continue;
                        held.computeIfAbsent(target, k -> new HashSet<>()).add(key);
                        resolvedByScope
                                .computeIfAbsent(target, k -> new ArrayList<>())
                                .add(r.withExclusions(below));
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

    /**
     * The scopes a sibling's externals fold into, in the order they do: those that name a sibling
     * for a class path. The siblings of any other table are main's.
     */
    private static final List<Scope> FOLDED =
            List.of(Scope.MAIN, Scope.RUNTIME, Scope.PROVIDED, Scope.DEV, Scope.TEST_DEV, Scope.TEST);

    private static final Set<Scope> MAIN_ONLY = Set.of(Scope.MAIN);

    /** The member's scopes whose entries its runtime classpath already carries. */
    private static final Set<Scope> RUNTIME_CLASSPATH = Set.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);

    /** The member's scopes whose entries its compile classpath already carries. */
    private static final Set<Scope> COMPILE_CLASSPATH = Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED);

    /** The scopes whose entries what {@code jk run} starts already carries. */
    private static final Set<Scope> RUN_CLASSPATH =
            Set.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME, Scope.DEV, Scope.TEST_DEV);

    /** The scopes whose entries both that and the test compile already carry. */
    private static final Set<Scope> RUN_AND_TESTS = Set.of(Scope.EXPORT, Scope.MAIN, Scope.TEST_DEV);

    /** Where an entry carried into {@code target} is already held. */
    private static Set<Scope> scopesHolding(Scope target) {
        return switch (target) {
            case MAIN -> MAIN_ONLY;
            case RUNTIME -> RUNTIME_CLASSPATH;
            case PROVIDED -> COMPILE_CLASSPATH;
            case DEV -> RUN_CLASSPATH;
            case TEST_DEV -> RUN_AND_TESTS;
            default -> TEST_CLASSPATH;
        };
    }

    /** The member's scopes whose entries the compile of its tests, and their run, already carry. */
    private static final Set<Scope> TEST_CLASSPATH =
            Set.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.TEST, Scope.TEST_DEV);

    /** {@code first}, then what only {@code second} names. */
    private static List<String> union(List<String> first, List<String> second) {
        if (second.isEmpty()) return first;
        Set<String> out = new LinkedHashSet<>(first);
        out.addAll(second);
        return List.copyOf(out);
    }

    /** Whether {@code d} is a package one of {@code patterns} ({@link Dependency#exclusion}) names. */
    private static boolean excluded(Dependency d, List<String> patterns) {
        for (String pattern : patterns) {
            int colon = pattern.indexOf(':');
            String group = pattern.substring(0, colon);
            String artifact = pattern.substring(colon + 1);
            if ((group.equals("*") || group.equals(d.group())) && (artifact.equals("*") || artifact.equals(d.name())))
                return true;
        }
        return false;
    }

    /** True when one of {@code scopes} of {@code held} already holds the package {@code key}. */
    private static boolean holds(Map<Scope, Set<String>> held, Set<Scope> scopes, String key) {
        for (Scope scope : scopes) if (held.getOrDefault(scope, Set.of()).contains(key)) return true;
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
     * externals into the scope that names the sibling. That is right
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

    /**
     * The repositories one place declares: {@code where} a message names it, and how strongly it
     * speaks ({@link #USER}, then the rank its claims have: 0 the workspace's root, 1 the root of a
     * project built from source, 2 a member).
     */
    public record Declares(String where, int strength, List<RepositorySpec> repositories) {

        /**
         * The user's configuration, stronger than any manifest. Its claims have rank 0, as the root's.
         */
        public static final int USER = -1;

        public Declares {
            repositories = repositories.stream().map(r -> r.declaredIn(where)).toList();
        }

        /** {@code build}'s repositories, its claims at {@code rank}. */
        public static Declares of(JkBuild build, int rank) {
            return of(coordinate(build), build, rank);
        }

        /** As {@link #of(JkBuild, int)}, of the manifest {@code where}. */
        public static Declares of(String where, JkBuild build, int rank) {
            return new Declares(
                    where,
                    rank,
                    build.repositories().stream()
                            .map(r -> r.withClaims(Claim.of(r.groups(), rank)))
                            .toList());
        }
    }

    /** One table of a repository: what it says, where, and how strongly. */
    private record Table(RepositorySpec spec, String where, int strength) {
        boolean users() {
            return strength == Declares.USER;
        }
    }

    /**
     * The one repository set of {@code declaring}, in order (a workspace's root first, the user's
     * configuration last), keyed by id. One id at one URL is one repository, which every table of it
     * makes together ({@link #united}). One id at two URLs is refused naming both places: a request
     * and the lock know a repository by its id, so the two need two ids or one URL. Two spellings of
     * one origin are one URL — scheme or host case, an explicit default port, the trailing slash a
     * Maven layout is asked with either way ({@link RepositorySpec#normalizedUrl}) — because a
     * reactor's POMs spell the same repository several ways.
     *
     * <p>A built-in's id at the built-in's own address yields to a place at least as strong that gives
     * the id another URL, and its claims and refusals go with the id. To a weaker place it yields only
     * when it {@linkplain RepositorySpec#protects protects} nothing; another is refused, since a project
     * could otherwise take what the user keeps for Central to an address of its own.
     *
     * <p>A table of the user's configuration that protects nothing binds the id to a server: where the
     * project puts the id at another path of that origin, the project's URL stands with what the
     * project says of it alone, and the user's login, wherever it is kept, is found by id and origin
     * when it is asked. At another origin the table is refused as any other.
     *
     * <p>Every claim ({@code groups}) counts for the whole set at the rank of the place that
     * makes it ({@link GroupClaims}): a group the root claims is asked of the root's repository
     * alone, whatever a member claims it for.
     */
    public static List<RepositorySpec> joinRepositories(List<Declares> declaring) {
        Map<String, List<Table>> byId = new LinkedHashMap<>();
        for (Declares d : declaring) {
            for (RepositorySpec spec : d.repositories()) {
                byId.computeIfAbsent(spec.name(), id -> new ArrayList<>())
                        .add(new Table(spec, d.where(), d.strength()));
            }
        }
        return byId.values().stream().map(WorkspaceMerge::joined).toList();
    }

    private static RepositorySpec joined(List<Table> declared) {
        if (declared.size() == 1) return declared.getFirst().spec();
        List<Table> tables = withoutLogins(declared);
        List<Table> moved =
                tables.stream().filter(t -> !t.spec().isBuiltInAddress()).toList();
        Table at = moved.isEmpty() ? tables.getFirst() : moved.getFirst();
        int strongest = moved.stream().mapToInt(Table::strength).min().orElse(Integer.MAX_VALUE);
        for (Table t : tables) {
            boolean refused = moved.contains(t)
                    ? !t.spec().sameRepository(at.spec())
                    : !moved.isEmpty() && t.strength() < strongest && t.spec().protects();
            if (refused) throw twoUrls(tables.indexOf(t) < tables.indexOf(at) ? List.of(t, at) : List.of(at, t));
        }
        return united(at.spec(), tables);
    }

    /** {@code tables} without the user's, when that protects nothing and is of the project's origin at another path. */
    private static List<Table> withoutLogins(List<Table> tables) {
        Optional<RepositorySpec> project = tables.stream()
                .filter(t -> !t.users() && !t.spec().isBuiltInAddress())
                .map(Table::spec)
                .findFirst();
        if (project.isEmpty()) return tables;
        return tables.stream()
                .filter(t -> !t.users()
                        || t.spec().protects()
                        || t.spec().sameRepository(project.get())
                        || !RepositorySpec.sameOrigin(
                                t.spec().url(), project.get().url()))
                .toList();
    }

    private static IllegalStateException twoUrls(List<Table> two) {
        RepositorySpec one = two.getFirst().spec();
        RepositorySpec other = two.getLast().spec();
        String remedy = "; use one URL or two names";
        for (Table t : two) {
            if (t.users() && BUILT_INS.contains(one.name())) {
                remedy += "; this machine's proxy for " + one.name() + " is a mirror-of table in " + t.where();
            }
        }
        return new IllegalStateException("[java.repositories] " + one.name() + " is " + display(one) + " in "
                + two.getFirst().where() + " and " + display(other) + " in "
                + two.getLast().where() + remedy);
    }

    private static final List<String> BUILT_INS =
            List.of(RepositorySpec.CENTRAL, RepositorySpec.GOOGLE, RepositorySpec.JUMPKICK_NAME);

    private static String display(RepositorySpec spec) {
        return RepositorySpec.withoutUserInfo(spec.url().toString());
    }

    /**
     * The repository {@code at} with what every one of {@code tables} says of it: each claim, blocked
     * when one blocks it, and a kind of version (releases, snapshots) only when none leaves it out. The
     * login and object-store settings are the first that a table at this address has.
     *
     * <p>A permission ({@code allow-insecure}, {@code allow-unverified}, {@code optional}) holds when a
     * table at this address grants it and none refuses it with an explicit {@code false}. Silence
     * refuses nothing, but one: the strongest project manifest that declares the repository decides, so
     * a member's grant for a repository its root declares counts only when the root grants it too. The
     * member could name the URL a second time, and that repository would be asked for nothing the
     * root's one claims, nor make the root's one a repository the lock can do without. Silence is
     * no answer to the user's own grant, also when the project's tables were joined before. {@link
     * RepositorySpec#withheld} names who refused what was asked for.
     */
    private static RepositorySpec united(RepositorySpec at, List<Table> tables) {
        List<Claim> claims = new ArrayList<>();
        for (Table t : tables) {
            for (Claim c : t.spec().claims()) {
                if (claims.stream().noneMatch(j -> j.pattern().equals(c.pattern()) && j.rank() <= c.rank())) {
                    claims.add(c);
                }
            }
        }
        Optional<Table> noReleases =
                tables.stream().filter(t -> !t.spec().releases()).findFirst();
        Optional<Table> noSnapshots =
                tables.stream().filter(t -> !t.spec().snapshots()).findFirst();
        if (noReleases.isPresent() && noSnapshots.isPresent()) {
            throw new IllegalStateException("[java.repositories] " + at.name() + " is for releases alone in "
                    + noSnapshots.get().where() + " and for snapshots alone in "
                    + noReleases.get().where() + "; use two names");
        }
        List<Table> here =
                tables.stream().filter(t -> t.spec().sameRepository(at)).toList();
        Map<Permission, Refusal> withheld = new TreeMap<>();
        for (Table t : tables) {
            t.spec().withheld().forEach((permission, by) -> {
                boolean usersGrant = by.silent()
                        && here.stream().anyMatch(u -> u.users() && u.spec().grants(permission));
                if (!usersGrant) withheld.putIfAbsent(permission, by);
            });
        }
        return new RepositorySpec(
                at.name(),
                at.url(),
                here.stream()
                        .map(t -> t.spec().credential())
                        .filter(Objects::nonNull)
                        .findFirst()
                        .orElse(null),
                here.stream()
                        .map(t -> t.spec().objectStore())
                        .filter(Objects::nonNull)
                        .findFirst()
                        .orElse(null),
                claims,
                granted(Permission.ALLOW_INSECURE, here, withheld),
                granted(Permission.ALLOW_UNVERIFIED, here, withheld),
                noReleases.isEmpty(),
                noSnapshots.isEmpty(),
                tables.stream().anyMatch(t -> t.spec().blocked()),
                granted(Permission.OPTIONAL, here, withheld),
                at.publishUrl(),
                withheld);
    }

    /**
     * Whether {@code tables} grant {@code permission}, as {@link #united} says; one asked for and not
     * granted is added to {@code withheld} with the manifest that decides.
     */
    private static boolean granted(Permission permission, List<Table> tables, Map<Permission, Refusal> withheld) {
        if (withheld.containsKey(permission)) return false;
        List<Table> granting =
                tables.stream().filter(t -> t.spec().grants(permission)).toList();
        if (granting.isEmpty()) return false;
        int strongest = tables.stream()
                .filter(t -> !t.users())
                .mapToInt(Table::strength)
                .min()
                .orElse(Declares.USER);
        if (granting.stream().anyMatch(t -> t.users() || t.strength() == strongest)) return true;
        tables.stream()
                .filter(t -> t.strength() == strongest)
                .findFirst()
                .ifPresent(t -> withheld.put(permission, new Refusal(t.where(), true)));
        return false;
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
            List<String> exclusions = union(ws.exclusions(), d.exclusions());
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
