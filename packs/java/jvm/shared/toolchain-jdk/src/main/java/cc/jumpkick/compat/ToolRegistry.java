// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.util.PoolUse;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.Objects;
import java.util.Optional;
import org.jspecify.annotations.Nullable;

/**
 * Catalog of the build-tool distributions installed under {@code $JK_STORE_DIR/tools/}. Layout:
 * {@code <toolsRoot>/<slug>/<version>/}, where {@code <slug>} comes from {@link BuildTool} and
 * {@code <version>} is the upstream distribution version ({@code 3.9.9}, {@code 9.8.0}, {@code
 * 2.4.0}).
 *
 * <p>On the <strong>client-safe</strong> leaf rather than in the engine, because both sides ask:
 * the engine provisions into this layout and {@code jk tool list} / {@code jk tool uninstall} /
 * {@code jk doctor} read it. While it was engine-only the client could not reach it and
 * {@code jk doctor} grew its own copy of the {@code <slug>/<version>} walk — one layout, two
 * spellings, which is exactly the drift a rename half-lands in.
 */
public final class ToolRegistry {

    /** Prefix of the tree an install unpacks into beside its version dir; never an installed version. */
    public static final String STAGE_PREFIX = "jk-tool-stage-";

    private final Path toolsRoot;

    public ToolRegistry(Path toolsRoot) {
        this.toolsRoot = Objects.requireNonNull(toolsRoot, "toolsRoot");
    }

    /**
     * Why {@code version} cannot name a directory under the tools root, or null when it is one
     * path segment ({@code 3.9.16}, {@code wrapper}). A version is never a relative path.
     */
    public static @Nullable String invalidVersion(@Nullable String version) {
        if (version == null || version.isBlank()) return "tool version is empty";
        String v = version.trim();
        if (v.equals(".") || v.equals("..") || v.indexOf('/') >= 0 || v.indexOf('\\') >= 0 || v.indexOf(':') >= 0) {
            return "tool version is not a single directory name: " + version;
        }
        try {
            Path p = Path.of(v);
            if (p.isAbsolute() || p.getNameCount() != 1) {
                return "tool version is not a single directory name: " + version;
            }
        } catch (InvalidPathException e) {
            return "tool version is not a single directory name: " + version;
        }
        return null;
    }

    /** {@link #invalidVersion} as an exception, for callers that are about to resolve a path. */
    public static String requireVersion(String version) {
        String why = invalidVersion(version);
        if (why != null) throw new IllegalArgumentException(why);
        return version.trim();
    }

    /** Installation directory for a given tool+version, whether or not it exists. */
    public Path installDir(BuildTool tool, String version) {
        return toolsRoot.resolve(tool.slug()).resolve(requireVersion(version));
    }

    /**
     * The family directory of distributions whose URL a repository chose: {@code <slug>-wrapper},
     * beside {@code <slug>}, never among the tool's own versions.
     */
    public static String wrapperFamily(BuildTool tool) {
        return tool.slug() + "-wrapper";
    }

    /**
     * Where {@code dist} is installed: {@code <slug>/<version>} for a distribution jk chose, {@code
     * <slug>-wrapper/<install key>} for one whose URL a repository chose ({@link
     * ToolDistribution#installKey}), so that one is never found by a project asking for the version.
     */
    public Path installDir(ToolDistribution dist) {
        String key = dist.installKey();
        if (key == null) return installDir(dist.tool(), dist.version());
        return toolsRoot.resolve(wrapperFamily(dist.tool())).resolve(requireVersion(key));
    }

    /**
     * Where the SHA-256 of the archive an install was made from is recorded ({@code <install
     * dir>.sha256}, one {@code <hex>  <archive name>} line), so a wrapper that later pins a digest
     * for the same official archive can be held to it without a download.
     */
    public Path installedDigest(ToolDistribution dist) {
        Path dir = installDir(dist);
        return dir.resolveSibling(dir.getFileName() + ".sha256");
    }

    /** The install of {@code dist} ({@link #installDir(ToolDistribution)}), recorded as in use. */
    public Optional<InstalledTool> find(ToolDistribution dist) {
        if (dist.installKey() == null) return find(dist.tool(), dist.version());
        Path dir = installDir(dist);
        if (!Files.isDirectory(dir)) return Optional.empty();
        PoolUse.touch(toolsRoot.resolve(wrapperFamily(dist.tool())), dir);
        return Optional.of(new InstalledTool(dist.tool(), dist.version(), dir));
    }

    /** The install of {@code tool} at {@code version}, recorded as in use ({@link PoolUse}). */
    public Optional<InstalledTool> find(BuildTool tool, String version) {
        Path dir = installDir(tool, version);
        if (!Files.isDirectory(dir)) return Optional.empty();
        PoolUse.touch(toolsRoot.resolve(tool.slug()), dir);
        return Optional.of(new InstalledTool(tool, version, dir));
    }
}
