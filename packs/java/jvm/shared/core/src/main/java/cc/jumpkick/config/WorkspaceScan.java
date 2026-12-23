// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;

/**
 * Twin of {@link WorkspaceLocator} that reads {@code [workspace] members} of a manifest and nothing
 * else ({@link TomlFile}), so a manifest the model refuses still says where its workspace is.
 *
 * <p>A directory built from its {@code pom.xml} (no {@code jk.toml}) is a workspace root when the
 * POM lists modules and no outer reactor lists it; its members are what {@link PomReactorScan}
 * reads from the raw POMs. The shadow manifest the engine renders for such a root carries the same
 * list as {@code [workspace] members}.
 */
public final class WorkspaceScan {

    private static final int MAX_DEPTH = 8192;

    private static final String MEMBERS = "workspace.members";

    private WorkspaceScan() {}

    /**
     * The {@code [workspace] members} entries of {@code jkToml}, as written; empty when it is
     * absent, unreadable or lists none, or while each project is read alone ({@link ProjectAlone}).
     */
    public static List<String> membersListed(Path jkToml) {
        return ProjectAlone.active()
                ? List.of()
                : TomlFile.read(WorkingDirectory.resolve(jkToml)).strings(MEMBERS);
    }

    /**
     * The nearest strict ancestor below any {@link SearchCeiling} whose {@code jk.toml} declares
     * workspace members, or empty.
     * Mirrors {@link WorkspaceLocator#findEnclosingWorkspace} (no membership requirement — used
     * by commands about to create/register a module, which is why only a {@code jk.toml} root
     * counts: a POM-built root has no manifest to register the module in).
     */
    public static Optional<Path> findEnclosingWorkspace(Path dir) {
        SearchCeiling ceiling = SearchCeiling.current();
        Path candidate = WorkingDirectory.resolve(dir);
        for (int depth = 0; depth < MAX_DEPTH; depth++) {
            Path parent = ceiling.above(candidate);
            if (parent == null) break;
            if (declaresMembers(parent)) return Optional.of(parent);
            candidate = parent;
        }
        return Optional.empty();
    }

    /**
     * The workspace root that owns {@code moduleDir}, or empty: the nearest ancestor whose {@code
     * jk.toml} lists it in {@code [workspace] members}, else the outermost POM-built ancestor whose
     * reactor lists it, neither of them at or above a {@link SearchCeiling}. Mirrors {@link
     * WorkspaceLocator#findRoot}.
     */
    public static Optional<Path> findRoot(Path moduleDir) {
        SearchCeiling ceiling = SearchCeiling.current();
        Path normalized = WorkingDirectory.resolve(moduleDir);
        Path candidate = normalized;
        for (int depth = 0; depth < MAX_DEPTH; depth++) {
            Path parent = ceiling.above(candidate);
            if (parent == null) break;
            Path rootJkToml = parent.resolve(ManifestPaths.MANIFEST);
            if (Files.exists(rootJkToml)) {
                String relative = parent.relativize(normalized).toString().replace('\\', '/');
                if (WorkspaceModules.lists(parent, membersListed(rootJkToml), relative)) {
                    return Optional.of(parent);
                }
            }
            candidate = parent;
        }
        return PomReactorScan.reactorRootOf(normalized);
    }

    /**
     * The workspace root {@code dir} belongs to — {@code dir} itself when it is a root, otherwise
     * the ancestor that lists it — or empty when {@code dir} is a standalone project. Callers
     * deciding "workspace build or single project?" want this, not {@link #findRoot}: a root is
     * not one of its own {@code [workspace] members}, so {@code findRoot} answers empty there.
     */
    public static Optional<Path> owningRoot(Path dir) {
        Path normalized = WorkingDirectory.resolve(dir);
        return isWorkspaceRoot(normalized) ? Optional.of(normalized) : findRoot(normalized);
    }

    /**
     * True when {@code dir/jk.toml} declares a non-empty {@code [workspace] members} list, or when
     * {@code dir} is built from a {@code pom.xml} that lists modules and no outer reactor lists
     * {@code dir} itself (a nested aggregator belongs to the reactor above it).
     */
    public static boolean isWorkspaceRoot(Path dir) {
        if (Files.exists(dir.resolve(ManifestPaths.MANIFEST))) return declaresMembers(dir);
        return ManifestPaths.isShadowed(dir)
                && PomReactorScan.declaresModules(dir.resolve(ManifestPaths.POM))
                && PomReactorScan.reactorRootOf(dir).isEmpty();
    }

    private static boolean declaresMembers(Path dir) {
        return !membersListed(dir.resolve(ManifestPaths.MANIFEST)).isEmpty();
    }
}
