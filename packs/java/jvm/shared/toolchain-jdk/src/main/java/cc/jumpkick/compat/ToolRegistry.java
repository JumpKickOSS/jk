// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.host.PathUtil;
import cc.jumpkick.util.ToolUse;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.InvalidPathException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.List;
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

    /**
     * The {@code jk mvn} / {@code jk gradle} option that installs an archive no checksum vouches
     * for and records its digest ({@link #acceptedDigest}); here, on the client-safe leaf, because
     * the CLI parses it and the engine's installer honours it.
     */
    public static final String ACCEPT_FLAG = "--accept-unverified-tool";

    /** The environment spelling of {@link #ACCEPT_FLAG}, for a CI step that cannot edit the command. */
    public static final String ACCEPT_ENV = "JK_ACCEPT_UNVERIFIED_TOOL";

    /** Prefix of the tree an install unpacks into beside its version dir; never an installed version. */
    public static final String STAGE_PREFIX = "jk-tool-stage-";

    private final Path toolsRoot;

    public ToolRegistry(Path toolsRoot) {
        this.toolsRoot = Objects.requireNonNull(toolsRoot, "toolsRoot");
    }

    public Path toolsRoot() {
        return toolsRoot;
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
     * Where the digest of an archive accepted without a publisher's checksum is recorded: {@code
     * <toolsRoot>/<slug>/<version>.accepted.sha256}, beside the install directory it vouches for,
     * so it survives a purge of that directory and the next download is verified against it.
     */
    public Path acceptedDigest(BuildTool tool, String version) {
        return toolsRoot.resolve(tool.slug()).resolve(requireVersion(version) + ".accepted.sha256");
    }

    /**
     * The family directory of distributions whose URL a repository chose: {@code <slug>-wrapper},
     * beside {@code <slug>}, so {@link #list} of a tool never shows them as versions.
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

    /** {@link #acceptedDigest(BuildTool, String)} beside {@link #installDir(ToolDistribution)}. */
    public Path acceptedDigest(ToolDistribution dist) {
        Path dir = installDir(dist);
        return dir.resolveSibling(dir.getFileName() + ".accepted.sha256");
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
        ToolUse.record(toolsRoot, wrapperFamily(dist.tool()), dir);
        return Optional.of(new InstalledTool(dist.tool(), dist.version(), dir));
    }

    /** The install of {@code tool} at {@code version}, recorded as in use ({@link ToolUse}). */
    public Optional<InstalledTool> find(BuildTool tool, String version) {
        Path dir = installDir(tool, version);
        if (!Files.isDirectory(dir)) return Optional.empty();
        ToolUse.record(toolsRoot, tool.slug(), dir);
        return Optional.of(new InstalledTool(tool, version, dir));
    }

    /** Record that a build is using {@code tool}, an install this registry listed rather than found. */
    public InstalledTool used(InstalledTool tool) {
        ToolUse.record(toolsRoot, tool.tool().slug(), tool.home());
        return tool;
    }

    /** Usable installs of {@code tool}: a broken link is not one, so it is not listed. */
    public List<InstalledTool> list(BuildTool tool) throws IOException {
        return list(tool, false);
    }

    /**
     * As {@link #list}, but {@code includeBrokenLinks} also returns entries whose symlink target is
     * gone.
     *
     * <p>Both answers live here because both are questions about this layout. {@code jk doctor}
     * wants the broken ones — it exists to prune them — and had its own copy of the
     * {@code <slug>/<version>} walk to get them, which is one layout with two readers and one
     * rename away from disagreeing.
     */
    public List<InstalledTool> list(BuildTool tool, boolean includeBrokenLinks) throws IOException {
        Path slugDir = toolsRoot.resolve(tool.slug());
        if (!Files.exists(slugDir)) return List.of();
        List<InstalledTool> result = new ArrayList<>();
        List<Path> installs = new ArrayList<>();
        PathUtil.forEachChild(slugDir, (p, attrs) -> {
            if (p.getFileName().toString().startsWith(STAGE_PREFIX)) return true;
            if (attrs.isDirectory()
                    || !attrs.isRegularFile() && Files.isDirectory(p)
                    || includeBrokenLinks && attrs.isSymbolicLink()) installs.add(p);
            return true;
        });
        installs.stream()
                .sorted(Comparator.comparing(Path::getFileName))
                .forEach(p -> result.add(new InstalledTool(tool, p.getFileName().toString(), p)));
        return result;
    }
}
