// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.host.WorkingDirectory;
import cc.jumpkick.lock.ManifestPaths;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.Optional;

/**
 * Client-side twin of {@link WorkspaceLocator} using {@link TomlScan} instead of a full parse.
 * Exotic TOML for {@code workspace.modules} reads as "not a workspace", never wrong membership.
 *
 * <p>A directory built from its {@code pom.xml} (no {@code jk.toml}) is a workspace root when the
 * POM lists modules and no outer reactor lists it; its members are what {@link PomReactorScan}
 * reads from the raw POMs. The shadow manifest the engine renders for such a root carries the same
 * list as {@code [workspace] modules}.
 */
public final class WorkspaceScan {

    private static final int MAX_DEPTH = 8192;

    private static final String WORKSPACE_MODULES = "workspace.modules";

    /** Manifests are few per engine; a test run's temp projects are many, so the memo is capped. */
    private static final StampedMemo<Path, FileStamp, List<String>> SCANNED = StampedMemo.bounded(1024);

    /** {@link #modulesListed} of an overlay's text, by the file and stamped with that text. */
    private static final StampedMemo<Path, String, List<String>> OVERLAID = StampedMemo.bounded(256);

    private WorkspaceScan() {}

    /**
     * The {@code [workspace] modules} entries of {@code jkToml}, as written; empty when it is
     * absent, unreadable or lists none. Remembered against the file's stat, once it has settled:
     * catalog-root and workspace-root discovery ask for every module of every parse, and on jk's
     * own 54-module workspace the rescans of its root manifest were most of a {@code jk status}.
     */
    public static List<String> modulesListed(Path jkToml) {
        // An overlay's text is not the file's: the memo, keyed on the file's stat, neither answers
        // for it nor keeps what it says (ManifestOverlay: no fact from disk leaks in, none out).
        // The overlay's own text is remembered by that text, which is all the answer reads: a
        // guard over jkd's manifests asked this of the root manifest for every rule and class.
        if (ManifestOverlay.active()) {
            String text = ManifestOverlay.text(jkToml);
            if (text == null)
                return List.copyOf(TomlScan.scan(jkToml, WORKSPACE_MODULES).stringArray(WORKSPACE_MODULES));
            return OVERLAID.get(
                    WorkingDirectory.resolve(jkToml),
                    text,
                    () -> List.copyOf(TomlScan.scan(jkToml, WORKSPACE_MODULES).stringArray(WORKSPACE_MODULES)));
        }
        FileStamp stamp = FileStamp.of(jkToml);
        if (stamp == null) return List.of();
        return SCANNED.get(
                WorkingDirectory.resolve(jkToml),
                stamp,
                () -> List.copyOf(TomlScan.scan(jkToml, WORKSPACE_MODULES).stringArray(WORKSPACE_MODULES)));
    }

    /**
     * The nearest strict ancestor below any {@link SearchCeiling} whose {@code jk.toml} declares
     * workspace modules, or empty.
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
            if (declaresTomlModules(parent)) return Optional.of(parent);
            candidate = parent;
        }
        return Optional.empty();
    }

    /**
     * The workspace root that owns {@code moduleDir}, or empty: the nearest ancestor whose {@code
     * jk.toml} lists it in {@code workspace.modules}, else the outermost POM-built ancestor whose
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
                if (WorkspaceModules.lists(parent, modulesListed(rootJkToml), relative)) {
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
     * not one of its own {@code workspace.modules}, so {@code findRoot} answers empty there.
     */
    public static Optional<Path> owningRoot(Path dir) {
        Path normalized = WorkingDirectory.resolve(dir);
        return isWorkspaceRoot(normalized) ? Optional.of(normalized) : findRoot(normalized);
    }

    /**
     * True when {@code dir/jk.toml} declares a non-empty {@code [workspace] modules} list, or when
     * {@code dir} is built from a {@code pom.xml} that lists modules and no outer reactor lists
     * {@code dir} itself (a nested aggregator belongs to the reactor above it).
     */
    public static boolean isWorkspaceRoot(Path dir) {
        if (Files.exists(dir.resolve(ManifestPaths.MANIFEST))) return declaresTomlModules(dir);
        return ManifestPaths.isShadowed(dir)
                && PomReactorScan.declaresModules(dir.resolve(ManifestPaths.POM))
                && PomReactorScan.reactorRootOf(dir).isEmpty();
    }

    private static boolean declaresTomlModules(Path dir) {
        return !modulesListed(dir.resolve(ManifestPaths.MANIFEST)).isEmpty();
    }
}
