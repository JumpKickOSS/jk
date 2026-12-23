// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.task;

import cc.jumpkick.builds.ProjectIdCache;
import cc.jumpkick.host.Hashing;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Builds {@code SHA-256(action) → outputs} keys for the action cache.
 *
 * <p>The action key for a javac invocation is a stable hash of:
 *
 * <ul>
 * <li>the task identifier ({@link #qualifiedTaskId}: the base name plus a location-free tag)
 * <li>jk version
 * <li>{@code --release}, the pinned source encoding, and any extra javac options
 * <li>the compiling JDK's toolchain token: vendor, version and build, never its OS or path
 * <li>each source file's module-relative path and SHA-256 (so editing a file invalidates the key,
 *     and two checkouts of the same module compute the same key)
 * <li>a constant {@code mirrored:excluded-unless-rewritten} line, so a record that captured
 *     resource files copied into the same directory under an older rule is not a hit
 * <li>when processors run, the digest of the main resources the copy lays into the output
 *     directory before the compile ({@code resources:}): a processor reads them through the Filer
 * <li>each compile-classpath entry's JVM ABI ({@link ClasspathAbi}: {@code abi:<sha256>}) and each
 *     processor-path entry's content identity ({@code file:<sha256>} / directory tree hash)
 * </ul>
 */
public final class ActionKey {

    private ActionKey() {}

    /**
     * Qualify a base task id (e.g. {@code compile-main}) with a tag naming the output within its
     * project: the project's durable id ({@link ProjectIdCache}) and {@code outputDir}'s path relative
     * to the workspace root, hashed to 12 hex characters. Every checkout of one project spells the
     * same tag for the same output, so the {@code task:} line of a key and the action cache's
     * {@code tasks/<taskId>} pointer are shared across worktrees, while two modules or two projects
     * with identical inputs keep distinct pointers. No absolute path enters; a directory under no
     * project at all falls back to {@link #checkoutTag}.
     */
    public static String qualifiedTaskId(String base, @Nullable Path outputDir) {
        return base + "@" + taskTag(outputDir);
    }

    /**
     * The 12-hex-char tag {@link #qualifiedTaskId} appends after {@code @}. Exposed so cache
     * maintenance ({@code jk clean -F}) can recompute the tags for a project's output dirs and
     * match every {@code tasks/<base>@<tag>} pointer that belongs to it.
     */
    public static String taskTag(@Nullable Path outputDir) {
        Path p = (outputDir == null ? Path.of("") : outputDir).toAbsolutePath().normalize();
        Optional<Path> root = PortablePath.projectRoot(p);
        if (root.isEmpty()) return checkoutTag(p);
        String id = ProjectIdCache.idOf(root.get().toString());
        if (id == null) return checkoutTag(p);
        String rel = root.get().relativize(p).toString().replace('\\', '/');
        return Hashing.sha256Hex(id + "\n" + rel).substring(0, 12);
    }

    /**
     * A 12-hex-char tag of {@code dir}'s real absolute path: the one spelling in the cache that
     * names a checkout. It qualifies the incremental compiler state ({@link #stateDir}), which
     * follows that checkout's own compiles and hits; never a key or a pointer.
     */
    public static String checkoutTag(@Nullable Path dir) {
        Path p = (dir == null ? Path.of("") : dir).toAbsolutePath().normalize();
        Path probe = p;
        while (probe != null && !Files.exists(probe)) {
            probe = probe.getParent();
        }
        if (probe != null) {
            try {
                Path real = probe.toRealPath();
                p = real.resolve(probe.relativize(p));
            } catch (IOException ignored) {
                // output dir may not exist yet — keep the absolute path
            }
        }
        return Hashing.sha256Hex(p.toString()).substring(0, 12);
    }

    /**
     * The incremental compiler state dir for {@code base} writing {@code outputDir}, under {@code
     * incrementalRoot} ({@code ActionTree.INCREMENTAL_JAVA} or {@code INCREMENTAL_KOTLIN} under the
     * actions tree): {@code <base>@<checkoutTag>}. Per checkout, unlike the task pointer.
     */
    public static Path stateDir(Path incrementalRoot, String base, @Nullable Path outputDir) {
        return incrementalRoot.resolve(base + "@" + checkoutTag(outputDir));
    }
}
