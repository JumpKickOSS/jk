// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.PathTargets;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceLocator;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.host.Log;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.WorkspaceMerge;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * The workspace siblings a {@code jk tree} render can see, and the disk reads that found them.
 *
 * <p>This is the "who are my neighbours" question, which {@link DependencyTree} asks but does not
 * answer: parsing each module's {@code jk.toml}, memoising the one shared {@code jk-lock.toml},
 * and deciding whether a given dependency string names a sibling. It is a separate owner from the
 * render because it is the only part that touches the filesystem — the render is a pure function of
 * this graph plus a {@link LockGraph}.
 *
 * <p>{@code byGa} being non-empty is what "the tree is rooted at a <em>member</em>" means, and it is
 * the whole of the expand-vs-collapse decision: only {@link #forMember} fills it, so only a
 * member-rooted tree can resolve a sibling to a real module node and walk into it. A root-rooted
 * tree gets {@link #collapse}, which fills the name map alone, and every sibling edge renders as a
 * {@code [workspace]} reference. There was a third component, {@code expandSiblings}, asserting the
 * same thing as a boolean; nothing ever read it, and a field that restates a structural invariant
 * without checking it is one more thing that can disagree with the structure.
 */
record WorkspaceGraph(Map<String, String> byName, Map<String, LoadedModule> byGa) {

    /** A workspace module loaded for the scope-first view (build is required; lock may be absent). */
    record LoadedModule(JkBuild build, @Nullable Lockfile lock) {}

    static WorkspaceGraph none() {
        return new WorkspaceGraph(Map.of(), Map.of());
    }

    static WorkspaceGraph collapse(Map<String, String> byName) {
        return new WorkspaceGraph(byName == null ? Map.of() : byName, Map.of());
    }

    /** Member-scoped tree: map sibling GAV → loaded module so workspace deps expand. */
    static WorkspaceGraph forMember(Path projectDir, Lockfile lock) {
        return forMember(projectDir, lock, FeatureSelection.DEFAULTS);
    }

    /** As {@link #forMember(Path, Lockfile)}, each sibling read under {@code selection}. */
    static WorkspaceGraph forMember(Path projectDir, Lockfile lock, FeatureSelection selection) {
        if (projectDir == null) return none();
        Path root;
        JkBuild rootBuild;
        try {
            var rootDir = WorkspaceLocator.findRoot(projectDir);
            if (rootDir.isEmpty()) return none();
            root = rootDir.get();
            rootBuild = JkBuildParser.parseLocal(ManifestPaths.manifestIn(root));
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception e) {
            return none();
        }
        if (!rootBuild.isWorkspaceRoot()) return none();
        // Outside the fallback: a glob that selects nothing fails the tree as it fails the build.
        List<LoadedModule> loaded = loadModules(rootBuild, root, lock, selection);
        try {
            List<JkBuild> siblingBuilds = new ArrayList<>(loaded.size());
            for (LoadedModule m : loaded) siblingBuilds.add(m.build());
            Map<String, String> byName = new HashMap<>();
            Map<String, LoadedModule> byGa = new HashMap<>();
            for (LoadedModule m : loaded) {
                JkBuild rewritten = WorkspaceMerge.resolveSiblingCoordinates(rootBuild, m.build(), siblingBuilds);
                // Members share the workspace lock GraphOps already loaded.
                Lockfile moduleLock = lock != null ? lock : m.lock();
                String ga = moduleGa(rewritten);
                byName.put(rewritten.project().name(), ga);
                byGa.put(ga, new LoadedModule(rewritten, moduleLock));
            }
            String rootGa = moduleGa(rootBuild);
            byName.putIfAbsent(rootBuild.project().name(), rootGa);
            byGa.putIfAbsent(rootGa, new LoadedModule(rootBuild, lock));
            return new WorkspaceGraph(byName, byGa);
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (Exception e) {
            return none();
        }
    }

    /**
     * Map of each workspace module's short name → its full {@code group:artifact} coord, used to
     * resolve a sibling's {@code workspace:<name>} dep reference back to a readable coordinate when
     * collapsing it in a module's subtree.
     */
    static Map<String, String> modulesByName(JkBuild root, Path rootDir) {
        Map<String, String> byName = new HashMap<>();
        if (rootDir == null) return byName;
        for (String m : WorkspaceModules.expand(rootDir, root.workspaceModules())) {
            try {
                JkBuild b = JkBuildParser.parse(
                        ManifestPaths.manifestIn(rootDir.resolve(m).normalize()));
                byName.put(
                        b.project().name(),
                        b.project().group() + ":" + b.project().name());
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // config.toml's own error, with its position — never this site's fallback
            } catch (Exception e) {
                // unreadable module jk.toml — sibling refs to it fall back to the raw module
                Log.debug("modulesByName: unreadable module jk.toml", e);
            }
        }
        return byName;
    }

    /**
     * {@code modules} with the workspace root ahead of them as a unit of its own when its manifest
     * declares any dependency — its {@code [java.platform-dependencies]} and {@code [java.managed-dependencies]}
     * tables are the workspace's facts and belong to no member's node; {@code modules} alone
     * otherwise.
     */
    static List<LoadedModule> withRoot(JkBuild root, @Nullable Lockfile lock, List<LoadedModule> modules) {
        boolean declares = root.dependencies().byScope().values().stream().anyMatch(deps -> !deps.isEmpty());
        if (!declares) return modules;
        List<LoadedModule> units = new ArrayList<>(modules.size() + 1);
        units.add(new LoadedModule(root, lock));
        units.addAll(modules);
        return units;
    }

    /**
     * Load each module {@code root}, the manifest at {@code rootDir}, lists (declaration order, globs
     * expanded as the build expands them); a module whose jk.toml can't be parsed is dropped. A glob
     * that matches nothing is the build's error, not an empty workspace.
     */
    static List<LoadedModule> loadModules(JkBuild root, Path rootDir, FeatureSelection selection) {
        return loadModules(root, rootDir, null, selection);
    }

    /**
     * As {@link #loadModules(JkBuild, Path, FeatureSelection)}, but when {@code sharedLock} is non-null every member
     * reads it directly — modules never own a lockfile ({@code LockPaths} resolves each to the same
     * root {@code jk-lock.toml}), and re-parsing that ~2,300-line file once per member threw away
     * ~15 identical parses per render. With no shared lock, each distinct lock path is still
     * parsed at most once. Either way a member's node carries the lock as that member reads it:
     * its own partition rows in place of the workspace's ({@link MemberRows#view}) — and its
     * manifest as {@code selection} reads it, an optional dependency of an inactive feature left out.
     */
    static List<LoadedModule> loadModules(
            JkBuild root, Path rootDir, @Nullable Lockfile sharedLock, FeatureSelection selection) {
        List<String> moduleRels =
                rootDir == null ? List.of() : WorkspaceModules.expand(rootDir, root.workspaceModules());
        JkBuild rootBuild = null;
        if (rootDir != null) {
            try {
                Path rootToml = ManifestPaths.manifestIn(rootDir);
                if (Files.isRegularFile(rootToml)) rootBuild = JkBuildParser.parse(rootToml);
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // config.toml's own error, with its position — never this site's fallback
            } catch (Exception e) {
                // inheritance best-effort
                Log.debug("loadModules: inheritance best-effort", e);
            }
        }
        List<LoadedModule> modules = new ArrayList<>();
        Map<Path, Lockfile> lockMemo = new HashMap<>();
        for (String rel : moduleRels) {
            Path dir = rootDir == null ? null : rootDir.resolve(rel).normalize();
            JkBuild build = null;
            Lockfile lock = sharedLock;
            try {
                Path toml = dir == null ? null : ManifestPaths.manifestIn(dir);
                if (toml != null && Files.isRegularFile(toml)) build = JkBuildParser.parseLocal(toml);
                Path lf = dir == null ? null : LockPaths.lockFile(dir);
                if (lock == null && lf != null && Files.isRegularFile(lf)) {
                    Path key = lf.toAbsolutePath().normalize();
                    if (!lockMemo.containsKey(key)) lockMemo.put(key, readLockOrNull(key));
                    lock = lockMemo.get(key);
                }
                if (lock != null && lf != null && dir != null) lock = MemberRows.view(lock, lf, dir);
            } catch (UserConfigParseException unparsed) {
                throw unparsed; // config.toml's own error, with its position — never this site's fallback
            } catch (Exception e) {
                // unreadable module — dropped (can't read its scopes)
                Log.debug("loadModules: unreadable module", e);
            }
            if (build != null) {
                if (rootBuild != null) {
                    build = WorkspaceLoader.inheritFromRoot(build, rootBuild);
                }
                JkBuild selected = selection.apply(build);
                modules.add(new LoadedModule(dir == null ? selected : PathTargets.named(selected, dir), lock));
            }
        }
        return modules;
    }

    private static @Nullable Lockfile readLockOrNull(Path lockFile) {
        try {
            return LockfileReader.read(lockFile);
        } catch (Exception e) {
            return null;
        }
    }

    static String moduleGa(JkBuild build) {
        return build.project().group() + ":" + build.project().name();
    }

    private static String toGa(String module) {
        if (module == null || module.isEmpty()) return module;
        if (PackageId.isMavenPackageKey(module)) {
            try {
                return PackageId.parse(module).ga();
            } catch (RuntimeException e) {
                // fall through
                Log.debug("toGa: fall through", e);
            }
        }
        String[] p = module.split(":", 3);
        return p.length >= 2 ? p[0] + ":" + p[1] : module;
    }

    /** The loaded sibling {@code module} names, or {@code null} when it names no sibling here. */
    @Nullable
    LoadedModule sibling(String module) {
        if (byGa.isEmpty() && byName.isEmpty()) return null;
        if (Dependency.isWorkspaceRef(module)) {
            String ga = Dependency.workspaceCoordinate(module);
            if (ga == null) ga = byName.get(Dependency.workspaceName(module));
            return ga == null ? null : byGa.get(ga);
        }
        return byGa.get(toGa(module));
    }

    /** True when {@code module} names a workspace sibling (either form) in this graph. */
    boolean isSiblingDep(String module) {
        return Dependency.isWorkspaceRef(module) || sibling(module) != null;
    }

    /** The readable coordinate for a collapsed {@code workspace:<name>} reference. */
    String collapsedCoord(String module) {
        String qualified = Dependency.workspaceCoordinate(module);
        return qualified != null ? qualified : byName.getOrDefault(Dependency.workspaceName(module), module);
    }

    /**
     * The scope surface a consumed workspace sibling contributes to its consumer: export, main,
     * runtime — matching {@code ModuleRuntimeClasspath}/{@code WorkspaceClasspath}. A sibling's
     * test/dev/processor deps never ride the member's classpath, and its export/runtime deps
     * always do — regardless of which section of the member declared the sibling.
     */
    static List<Scope> siblingContributedScopes() {
        return List.of(Scope.EXPORT, Scope.MAIN, Scope.RUNTIME);
    }

    /**
     * True when a sibling's dependencies in {@code s} chain onward as module (workspace) edges.
     * {@code WorkspaceClasspath} never adds a sibling's RUNTIME module deps to the consumer's
     * classpath, so the tree must not draw them either.
     */
    static boolean chainsModuleEdges(Scope s) {
        return WorkspaceClasspath.SIBLING_MODULE_SCOPES.contains(s);
    }
}
