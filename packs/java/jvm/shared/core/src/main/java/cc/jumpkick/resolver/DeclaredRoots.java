// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.PathTargets;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.host.Log;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.FeatureSelection;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.Scope;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What a project's manifests declare at the top of its dependency graph: the modules a {@link
 * LockGraph} is rooted at and how each was written, a workspace root's members included.
 */
final class DeclaredRoots {

    private DeclaredRoots() {}

    /**
     * Every module declared in {@code scopes} but the {@code [java.managed-dependencies]} entries, which
     * pin versions and root nothing.
     */
    private static List<String> collectRoots(JkBuild project, Set<Scope> scopes) {
        return scopes.stream()
                .filter(s -> s != Scope.MANAGED)
                .flatMap(s -> project.dependencies().of(s).stream())
                .map(Dependency::module)
                .sorted()
                .distinct()
                .collect(ArrayList::new, List::add, List::addAll);
    }

    /** {@link #collectRoots(JkBuild, Set)} of the project and its members, read under {@code selection}. */
    static List<String> collectRoots(
            JkBuild declared, @Nullable Path projectDir, FeatureSelection selection, Set<Scope> scopes) {
        JkBuild project = selection.apply(declared);
        if (!project.isWorkspaceRoot() || projectDir == null) {
            return collectRoots(project, scopes);
        }
        Set<String> roots = new LinkedHashSet<>(collectRoots(project, scopes));
        for (JkBuild m : loadModules(project, projectDir, selection)) {
            roots.addAll(collectRoots(m, scopes));
        }
        return new ArrayList<>(roots);
    }

    /**
     * How each declared Maven root was written, by {@code group:artifact} — the same roots as
     * {@link #collectRoots(JkBuild, Path, FeatureSelection, Set)}, with the manifest text ({@code ^2.21}, {@code =1.15.0},
     * …) of its first declaration and, for a workspace root, every unit that declares it: the root
     * for its own tables, then the members in declaration order. Workspace, git, path and file edges
     * have no Maven selector and are left out.
     */
    static Map<String, LockGraph.RootDeclaration> collectRootDeclarations(
            JkBuild declared, @Nullable Path projectDir, FeatureSelection selection, Set<Scope> scopes) {
        Map<String, LockGraph.RootDeclaration> out = new LinkedHashMap<>();
        JkBuild project = selection.apply(declared);
        if (!project.isWorkspaceRoot() || projectDir == null) {
            putRootDeclarations(project, false, scopes, out);
            return out;
        }
        putRootDeclarations(project, true, scopes, out);
        for (JkBuild m : loadModules(project, projectDir, selection)) {
            putRootDeclarations(m, true, scopes, out);
        }
        return out;
    }

    private static void putRootDeclarations(
            JkBuild build, boolean workspace, Set<Scope> scopes, Map<String, LockGraph.RootDeclaration> out) {
        String unit = build.project().group() + ":" + build.project().name();
        for (Scope s : scopes) {
            if (s == Scope.MANAGED) continue;
            for (Dependency d : build.dependencies().of(s)) {
                if (d.isWorkspace() || d.isGit() || d.isPath() || d.isFile()) continue;
                String ga = LockGraph.ga(d.module());
                LockGraph.RootDeclaration first = out.get(ga);
                if (first == null) {
                    out.put(ga, new LockGraph.RootDeclaration(d.version().raw().trim(), workspace ? unit : null));
                } else if (workspace) {
                    String units = first.units();
                    if (units == null || !(", " + units).endsWith(", " + unit)) out.put(ga, first.withUnit(unit));
                }
            }
        }
    }

    /**
     * The manifest of each module {@code root}, the manifest at {@code rootDir}, lists, as {@code
     * selection} reads it (declaration order, globs expanded as the build expands them); a module
     * whose jk.toml can't be parsed is dropped. A glob that matches nothing is the build's error, not
     * an empty workspace.
     */
    static List<JkBuild> loadModules(JkBuild root, Path rootDir, FeatureSelection selection) {
        JkBuild rootBuild = parsed(ManifestPaths.manifestIn(rootDir), JkBuildParser::parse);
        List<JkBuild> modules = new ArrayList<>();
        for (String rel : WorkspaceModules.expand(rootDir, root.workspaceModules())) {
            Path dir = rootDir.resolve(rel).normalize();
            JkBuild build = parsed(ManifestPaths.manifestIn(dir), JkBuildParser::parseLocal);
            if (build == null) continue;
            if (rootBuild != null) build = WorkspaceLoader.inheritFromRoot(build, rootBuild);
            modules.add(PathTargets.named(selection.apply(build), dir));
        }
        return modules;
    }

    /** {@code toml} read by {@code reader}; null when it is absent or cannot be parsed. */
    private static @Nullable JkBuild parsed(Path toml, ManifestReader reader) {
        try {
            return Files.isRegularFile(toml) ? reader.read(toml) : null;
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position
        } catch (Exception e) {
            Log.debug("loadModules: unreadable " + toml, e);
            return null;
        }
    }

    @FunctionalInterface
    private interface ManifestReader {
        JkBuild read(Path toml) throws Exception;
    }
}
