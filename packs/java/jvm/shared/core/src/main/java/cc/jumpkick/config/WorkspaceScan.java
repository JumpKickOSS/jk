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
        return ProjectAlone.active() ? List.of() : membersWritten(jkToml);
    }

    /** As {@link #membersListed}, however the projects are read. */
    static List<String> membersWritten(Path jkToml) {
        return TomlFile.read(WorkingDirectory.resolve(jkToml)).strings(MEMBERS);
    }

    /**
     * The nearest strict ancestor below any {@link SearchCeiling} whose {@code jk.toml} declares
     * workspace members, or empty.
     */
    public static Optional<Path> findEnclosingWorkspace(Path dir) {
        SearchCeiling ceiling = SearchCeiling.current();
        Path candidate = WorkingDirectory.resolve(dir);
        for (int depth = 0; depth < MAX_DEPTH; depth++) {
            Path parent = ceiling.above(candidate);
            if (parent == null) break;
            if (isWorkspaceRoot(parent)) return Optional.of(parent);
            candidate = parent;
        }
        return Optional.empty();
    }

    /**
     * The workspace root that owns {@code moduleDir}, or empty: the nearest ancestor whose {@code
     * jk.toml} lists it in {@code [workspace] members}, below any {@link SearchCeiling}. Mirrors {@link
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
        return Optional.empty();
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

    /** True when {@code dir/jk.toml} declares a non-empty {@code [workspace] members} list. */
    public static boolean isWorkspaceRoot(Path dir) {
        return !membersListed(dir.resolve(ManifestPaths.MANIFEST)).isEmpty();
    }
}
