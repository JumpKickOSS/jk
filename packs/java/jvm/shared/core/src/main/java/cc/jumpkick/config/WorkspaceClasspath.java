// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.DependencyKind;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Path;
import java.util.AbstractMap;
import java.util.AbstractSet;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collections;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Queue;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * Resolves workspace-sibling dependencies (and tests kinds / fixtures) for one module's build.
 * Workspace coords are not in the lockfile; matching siblings contribute under the shared {@link
 * BuildLayout} {@code target/}: their {@code target/classes} tree to a compile classpath and their
 * main jar to a runtime one, their test classes when an edge selects {@link DependencyKind#TESTS},
 * and their fixtures directory when {@code fixtures = true}.
 *
 * <p>The two views exist because they are ready at different moments. A sibling's classes tree is
 * whole once its compile (and the classes assembler of a mixed module) has run; its jar only once
 * it has packaged. A consumer's compile reads the tree, so it can be admitted before the sibling
 * packages, tests or builds its native tail; everything that runs the sibling — packaging,
 * tests, a native image — reads the jar, which carries the resources and the plugin-contributed
 * classes the tree alone does not.
 */
public final class WorkspaceClasspath {

    /**
     * Scopes through which a consumed sibling's MODULE (workspace) deps propagate to its
     * consumer's classpath. A sibling's {@code runtime-dependencies} that are themselves
     * workspace modules do NOT ride — only export/main module edges chain. This is the single
     * source of truth: {@code jk tree}'s sibling walk mirrors it, so display and the
     * real classpath cannot drift apart again.
     */
    public static final List<Scope> SIBLING_MODULE_SCOPES = List.of(Scope.EXPORT, Scope.MAIN);

    /**
     * The direct edges a module's main compile reads: its export, main and provided siblings, as
     * Maven's compile classpath holds a {@code provided} dependency.
     */
    public static final Set<Scope> COMPILE_SCOPES =
            Collections.unmodifiableSet(EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED));

    /** The direct edges a module's test compile and test run read: {@link #COMPILE_SCOPES} plus the test scopes. */
    public static final Set<Scope> TEST_SCOPES = Collections.unmodifiableSet(
            EnumSet.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.TEST, Scope.TEST_DEV));

    private WorkspaceClasspath() {}

    /**
     * The workspace siblings {@code projectDir} depends on through {@code scopes}, transitively
     * over {@link #SIBLING_MODULE_SCOPES}, each as its directory and manifest in discovery order.
     * Empty for a module outside a workspace.
     */
    public static Map<Path, JkBuild> closureSiblings(Path projectDir, JkBuild project, Set<Scope> scopes)
            throws IOException {
        Root workspace = locateRoot(projectDir, project);
        if (workspace == null) return Map.of();
        Siblings sib = indexSiblings(
                workspace.dir(),
                workspace.manifest(),
                projectDir.toAbsolutePath().normalize());
        Map<Path, JkBuild> out = new LinkedHashMap<>();
        for (String coord : substitutedMembers(
                        workspace.dir(), project, scopes, workspaceClosure(project, scopes, sib), sib)
                .visited()) {
            Path dir = sib.dirByModule().get(coord);
            JkBuild manifest = sib.manifestByCoord().get(coord);
            if (dir != null && manifest != null) out.put(dir, manifest);
        }
        return out;
    }

    /** The workspace root and its manifest. */
    private record Root(Path dir, JkBuild manifest) {}

    /** The workspace {@code projectDir} belongs to — itself when it is the root — or null outside one. */
    private static @Nullable Root locateRoot(Path projectDir, JkBuild project) throws IOException {
        if (project.isWorkspaceRoot()) return new Root(projectDir, project);
        var rootOpt = WorkspaceLocator.findRoot(projectDir);
        if (rootOpt.isEmpty()) return null;
        JkBuild rootManifest = JkBuildParser.parse(ManifestPaths.manifestIn(rootOpt.get()));
        return rootManifest.isWorkspaceRoot() ? new Root(rootOpt.get(), rootManifest) : null;
    }

    /**
     * Every other build unit in the workspace, by {@code group:name} coord, with its layout paths.
     */
    private record Siblings(
            Map<String, Path> dirByModule,
            Map<String, Path> jarByModule,
            Map<String, Path> classesByModule,
            Map<String, Path> testClassesByModule,
            Map<String, Path> fixturesByModule,
            Map<String, JkBuild> manifestByCoord,
            Map<String, String> coordByName) {

        /** This index seen by the unit {@code coord} (named {@code name}): every unit but itself, no copy. */
        Siblings without(String coord, String name) {
            return new Siblings(
                    Excluding.map(dirByModule, coord),
                    Excluding.map(jarByModule, coord),
                    Excluding.map(classesByModule, coord),
                    Excluding.map(testClassesByModule, coord),
                    Excluding.map(fixturesByModule, coord),
                    Excluding.map(manifestByCoord, coord),
                    coord.equals(coordByName.get(name)) ? Excluding.map(coordByName, name) : coordByName);
        }
    }

    /** Read-only views of a map or set less one key, so a caller's view of a shared index costs nothing. */
    private static final class Excluding {
        private Excluding() {}

        static <V> Map<String, V> map(Map<String, V> all, String gone) {
            if (!all.containsKey(gone)) return all;
            return new AbstractMap<>() {
                @Override
                public @Nullable V get(Object key) {
                    return gone.equals(key) ? null : all.get(key);
                }

                @Override
                public boolean containsKey(Object key) {
                    return !gone.equals(key) && all.containsKey(key);
                }

                @Override
                public Set<Map.Entry<String, V>> entrySet() {
                    return new AbstractSet<>() {
                        @Override
                        public Iterator<Map.Entry<String, V>> iterator() {
                            return all.entrySet().stream()
                                    .filter(e -> !gone.equals(e.getKey()))
                                    .iterator();
                        }

                        @Override
                        public int size() {
                            return all.size() - 1;
                        }
                    };
                }
            };
        }
    }

    /**
     * Every build unit in the workspace — the members AND the buildable root — is a resolvable
     * sibling. Inter-unit dependencies are explicit (`x = { workspace = true }`) and may point in
     * any acyclic direction: member→member, member→root, or root→member (Cargo/uv style; no
     * implicit "root depends on all members"). The unit doing the resolving ({@code self}) is
     * excluded from its own sibling set.
     */
    private static Siblings indexSiblings(Path root, JkBuild rootManifest, Path self) throws IOException {
        Index index = index(root, rootManifest);
        Unit own = index.unitByDir().get(self);
        return own == null
                ? index.all()
                : index.all().without(own.coord(), own.manifest().project().name());
    }

    /** Every unit indexed once, by coord, and by normalized dir so a caller can leave itself out. */
    private record Index(Siblings all, Map<Path, Unit> unitByDir) {}

    /** The members' key for {@link #index}. */
    private record IndexKey(Object members) {}

    /**
     * The workspace's units indexed once per request: every module's resolve asks, and building
     * seven maps over every unit per call made a wide workspace's resolves quadratic.
     */
    private static Index index(Path root, JkBuild rootManifest) throws IOException {
        Object members = WorkspaceLoader.requestKey(root, rootManifest);
        if (members == null) return computeIndex(root, rootManifest);
        try {
            return RequestScope.current()
                    .getOnce(
                            new IndexKey(members),
                            k -> {
                                try {
                                    return computeIndex(root, rootManifest);
                                } catch (IOException e) {
                                    throw new UncheckedIOException(e);
                                }
                            },
                            ix -> 512L * ix.unitByDir().size());
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static Index computeIndex(Path root, JkBuild rootManifest) throws IOException {
        Map<String, Path> siblingDirByModule = new HashMap<>();
        Map<String, Path> siblingJarByModule = new HashMap<>();
        Map<String, Path> siblingClassesByModule = new HashMap<>();
        Map<String, Path> siblingTestClassesByModule = new HashMap<>();
        Map<String, Path> siblingFixturesByModule = new HashMap<>();
        Map<String, JkBuild> siblingManifestByCoord = new HashMap<>();
        Map<String, String> siblingCoordByName = new HashMap<>(); // name → full coord
        Map<Path, Unit> byDir = new HashMap<>();
        for (Unit unit : units(root, rootManifest)) {
            byDir.put(unit.normDir(), unit);
            String coord = unit.coord();
            siblingDirByModule.put(coord, unit.dir());
            siblingJarByModule.put(coord, unit.jar());
            siblingClassesByModule.put(coord, unit.classes());
            siblingTestClassesByModule.put(coord, unit.testClasses());
            siblingFixturesByModule.put(coord, unit.fixtures());
            siblingManifestByCoord.put(coord, unit.manifest());
            siblingCoordByName.put(unit.manifest().project().name(), coord);
        }
        Siblings all = new Siblings(
                Map.copyOf(siblingDirByModule),
                Map.copyOf(siblingJarByModule),
                Map.copyOf(siblingClassesByModule),
                Map.copyOf(siblingTestClassesByModule),
                Map.copyOf(siblingFixturesByModule),
                Map.copyOf(siblingManifestByCoord),
                Map.copyOf(siblingCoordByName));
        return new Index(all, Map.copyOf(byDir));
    }

    /** One build unit as a sibling reads it: its coordinate and where its outputs land. */
    private record Unit(
            Path dir,
            Path normDir,
            JkBuild manifest,
            String coord,
            Path jar,
            Path classes,
            Path testClasses,
            Path fixtures) {}

    /** The members' key ({@link WorkspaceLoader#requestKey}): the units are a function of it. */
    private record UnitsKey(Object members) {}

    /**
     * Every build unit of the workspace at {@code root}, the root last, asked once per request:
     * each module's resolve indexed every member again, which made a 223-module build's resolves
     * quadratic in the member count. Keyed by value, as the member list is: a member's parse hands
     * in a fresh root object each time.
     */
    private static List<Unit> units(Path root, JkBuild rootManifest) throws IOException {
        Object members = WorkspaceLoader.requestKey(root, rootManifest);
        if (members == null) return computeUnits(root, rootManifest);
        try {
            return RequestScope.current()
                    .getOnce(
                            new UnitsKey(members),
                            k -> {
                                try {
                                    return computeUnits(root, rootManifest);
                                } catch (IOException e) {
                                    throw new UncheckedIOException(e);
                                }
                            },
                            u -> 512L * u.size());
        } catch (UncheckedIOException e) {
            throw e.getCause();
        }
    }

    private static List<Unit> computeUnits(Path root, JkBuild rootManifest) throws IOException {
        // One load for the whole workspace, not one parse per sibling.
        // loadModules returns every member with root inheritance applied — the index below. It
        // throws for a member with no manifest; applyWorkspace already rethrows for any module
        // carrying workspace deps, so a caller never reaches here with a broken workspace.
        // WorkspaceClasspathTest pins that from both sides.
        Map<Path, JkBuild> members = WorkspaceLoader.loadModules(root, rootManifest);
        Map<Path, JkBuild> all = new LinkedHashMap<>(members);
        all.put(root, rootManifest); // the root is a unit too
        List<Unit> out = new ArrayList<>(all.size());
        for (Map.Entry<Path, JkBuild> e : all.entrySet()) {
            Path unitDir = e.getKey();
            JkBuild unit = e.getValue();
            String coord = unit.project().group() + ":" + unit.project().name();
            // The root is known here: every unit is one of its members or the root itself. Locating
            // it again per unit walks the unit's ancestors and scans the root manifest's module list
            // each time — a thousand-module reactor asked this for every module of a forecast paid
            // a million such walks.
            BuildLayout layout = BuildLayout.of(root, unitDir, unit);
            Path jar;
            Path classes;
            if (NodeShape.kind(unit, unitDir) == NodeShape.Kind.MODULE) {
                // A node module compiles nothing; its resource jar is the sibling in both views.
                jar = layout.mainJar();
                classes = layout.mainJar();
            } else {
                jar = layout.mainJar();
                classes = layout.classesDir();
            }
            out.add(new Unit(
                    unitDir,
                    unitDir.toAbsolutePath().normalize(),
                    unit,
                    coord,
                    jar,
                    classes,
                    layout.testClassesDir(),
                    layout.testFixturesClassesDir()));
        }
        return List.copyOf(out);
    }

    /**
     * {@code scopes} in {@link Scope}'s declaration order, whatever set holds them: main edges
     * before test edges, so a sibling both a main and a test table name sits where its main edge
     * puts it, and the closure, and so every classpath and key built from it, is the same in every
     * JVM. A {@code Set.of} iterates in an order salted per JVM, which put a fixtures sibling
     * before or after the main siblings from one engine to the next.
     */
    static List<Scope> declarationOrder(Set<Scope> scopes) {
        List<Scope> out = new ArrayList<>(scopes.size());
        for (Scope scope : Scope.values()) if (scopes.contains(scope)) out.add(scope);
        return out;
    }

    /** The transitive workspace closure in discovery order, plus the direct tests/fixtures asks. */
    private record Closure(LinkedHashSet<String> visited, Set<String> testsKinds, Set<String> fixturesKinds) {}

    /**
     * Collect the full transitive workspace closure via BFS. Direct deps seed the queue; each
     * discovered sibling's own workspace deps are then enqueued so that e.g. io→core→model are all
     * on the classpath even though the module's jk.toml only declares the direct dep (core).
     * Modules requested with kind=tests also contribute their test classes (direct edges only —
     * tests kind does not ride transitively). fixtures = true is the same shape for the fixtures
     * directory.
     */
    private static Closure workspaceClosure(JkBuild project, Set<Scope> scopes, Siblings sib) {
        Map<String, Path> siblingJarByModule = sib.jarByModule();
        Map<String, String> siblingCoordByName = sib.coordByName();
        LinkedHashSet<String> visited = new LinkedHashSet<>();
        Set<String> testsKinds = new HashSet<>();
        Set<String> fixturesKinds = new HashSet<>();
        Queue<String> queue = new ArrayDeque<>();
        for (Scope scope : declarationOrder(scopes)) {
            for (Dependency dep : project.dependencies().of(scope)) {
                String module = resolveWorkspaceRef(dep.module(), siblingCoordByName);
                if (!siblingJarByModule.containsKey(module)) continue;
                if (dep.kind() == DependencyKind.TESTS) {
                    testsKinds.add(module);
                }
                if (dep.fixtures()) {
                    fixturesKinds.add(module);
                }
                if (visited.add(module)) {
                    queue.add(module);
                }
            }
        }
        while (!queue.isEmpty()) {
            String coord = queue.poll();
            JkBuild sibBuild = sib.manifestByCoord().get(coord);
            if (sibBuild == null) continue;
            // MAIN and EXPORT propagate transitively: a sibling's exported deps
            // (api semantics) ride along to anything that depends on it, and MAIN
            // deps stay visible down the workspace chain (io→core→model).
            // Tests kind never propagates transitively, and neither does an optional
            // edge: it is the sibling's own, as a POM's optional dependency is.
            for (Scope scope : SIBLING_MODULE_SCOPES) {
                for (Dependency dep : sibBuild.dependencies().of(scope)) {
                    if (dep.optional()) continue;
                    String depModule = resolveWorkspaceRef(dep.module(), siblingCoordByName);
                    if (siblingJarByModule.containsKey(depModule) && visited.add(depModule)) {
                        queue.add(depModule);
                    }
                }
            }
        }
        return new Closure(visited, testsKinds, fixturesKinds);
    }

    /**
     * A published POM edge onto a workspace coordinate is not a lock row. The parent's dep list
     * still names the member, and that member — plus the closure its own manifest declares — joins
     * the classpath the same way a {@code workspace = true} edge would.
     */
    private static Closure substitutedMembers(
            Path root, JkBuild project, Set<Scope> scopes, Closure closure, Siblings sib) {
        List<Dependency> declared = new ArrayList<>();
        for (Scope scope : declarationOrder(scopes))
            declared.addAll(project.dependencies().of(scope));
        Set<String> behind = PomSubstitution.membersBehindPublishedEdges(
                root, declared, sib.jarByModule().keySet());
        if (behind.isEmpty()) return closure;
        LinkedHashSet<String> visited = new LinkedHashSet<>(closure.visited());
        Queue<String> members = new ArrayDeque<>();
        for (String member : behind) {
            if (visited.add(member)) members.add(member);
        }
        while (!members.isEmpty()) {
            String coord = members.poll();
            JkBuild sibBuild = sib.manifestByCoord().get(coord);
            if (sibBuild == null) continue;
            for (Scope scope : SIBLING_MODULE_SCOPES) {
                for (Dependency dep : sibBuild.dependencies().of(scope)) {
                    if (dep.optional()) continue;
                    String depModule = resolveWorkspaceRef(dep.module(), sib.coordByName());
                    if (sib.jarByModule().containsKey(depModule) && visited.add(depModule)) members.add(depModule);
                }
            }
        }
        if (visited.equals(closure.visited())) return closure;
        return new Closure(visited, closure.testsKinds(), closure.fixturesKinds());
    }

    /** Resolve a {@code workspace:<name>} or group-qualified dep reference to its full {@code group:name} coord. */
    private static String resolveWorkspaceRef(String module, Map<String, String> coordByName) {
        if (!Dependency.isWorkspaceRef(module)) return module;
        String qualified = Dependency.workspaceCoordinate(module);
        if (qualified != null) return qualified;
        String coord = coordByName.get(Dependency.workspaceName(module));
        return coord != null ? coord : module;
    }
}
