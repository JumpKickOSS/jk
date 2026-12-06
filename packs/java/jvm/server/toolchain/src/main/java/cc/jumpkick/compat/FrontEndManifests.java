// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compat;

import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.NodeTable;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.mvn.FrontendFiles;
import cc.jumpkick.util.MinimalToml;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Collection;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Which pack builds an imported module's front end. jk's packs plan one member each: a module whose
 * node build is all it has is a front end the node pack builds ({@code pack = "node"}, {@link
 * JkBuildRenderer#renderFrontEnd}); a JVM module keeps a node build beside its sources ({@code
 * [java.node] dir}) only to carry its output, and that front end becomes a member of its own
 * ({@link #split}). Decided on the tree as the import leaves it, its front-end moves made.
 */
final class FrontEndManifests {

    private static final String PACKAGE_JSON = "package.json";

    private FrontEndManifests() {}

    /**
     * Whether {@code build}, the module at {@code dir}, is a front end: it sets a node build, is no
     * workspace root, and its directory holds a {@code package.json} and no JVM sources.
     */
    static boolean isFrontEnd(JkBuild build, Path dir, List<FrontendFiles.Move> moves) {
        if (!setsNode(build) || build.isWorkspaceRoot()) return false;
        return packageJson(dir, moves) && !NodeShape.jvmSources(dir);
    }

    /**
     * The front end a root JVM module builds beside its sources ({@code [java.node] dir} naming a
     * directory with a {@code package.json}), split off as a member of its own: its manifest and the
     * text the root's ends with to list itself and it. Null when the root is a workspace, sets no
     * such directory, has no JVM sources, or the directory already has (or gets) a manifest.
     */
    static @Nullable Split split(
            JkBuild root, Path rootDir, List<FrontendFiles.Move> moves, Collection<Path> manifests) {
        if (root.isWorkspaceRoot() || !setsNode(root)) return null;
        String rel = root.node().dir();
        if (rel == null) return null;
        rel = rel.replace('\\', '/');
        while (rel.startsWith("/")) rel = rel.substring(1);
        while (rel.endsWith("/")) rel = rel.substring(0, rel.length() - 1);
        if (rel.isEmpty() || rel.equals(".") || rel.equals("..") || rel.startsWith("../")) return null;
        if (!NodeShape.jvmSources(rootDir)) return null;
        Path dir = rootDir.resolve(rel).normalize();
        Path manifest = dir.resolve(ManifestPaths.MANIFEST);
        if (!packageJson(dir, moves) || Files.exists(manifest) || manifests.contains(manifest)) return null;
        String name = rel.substring(rel.lastIndexOf('/') + 1);
        StringBuilder b = new StringBuilder();
        b.append("# The front end ")
                .append(root.project().name())
                .append(" carries under static/ in its jar: a member of its own, built by the node\n")
                .append("# pack (npm ci, then the build script).\n");
        b.append("name = ").append(MinimalToml.quote(name)).append('\n');
        b.append("pack = ").append(MinimalToml.quote(JkBuildRenderer.NODE_PACK)).append('\n');
        ToolchainSpec spec = root.project().nodeSpec();
        if (!spec.isEmpty()) {
            String version = spec.requiredVersion().isEmpty() ? spec.suggestedVersion() : "=" + spec.requiredVersion();
            b.append("\n[")
                    .append(JkBuildRenderer.NODE_PACK)
                    .append("]\nversion = ")
                    .append(MinimalToml.quote(version))
                    .append('\n');
        }
        String members = "\n# The front end in " + rel + " is a member of its own (the node pack's); [java.node] dir"
                + " carries it.\n[workspace]\nmembers = [\".\", " + MinimalToml.quote(rel) + "]\n";
        return new Split(manifest, b.toString(), members);
    }

    /** A split-off front end: its manifest and text, and the member list the root's text ends with. */
    record Split(Path manifest, String text, String rootMembers) {}

    private static boolean setsNode(JkBuild build) {
        return !build.project().nodeSpec().isEmpty() || !build.node().equals(NodeTable.EMPTY);
    }

    /** Whether {@code dir} holds a {@code package.json} once {@code moves} are made. */
    private static boolean packageJson(Path dir, List<FrontendFiles.Move> moves) {
        Path file = dir.resolve(PACKAGE_JSON);
        for (FrontendFiles.Move m : moves) {
            if (file.startsWith(m.to()))
                return Files.isRegularFile(
                        m.from().resolve(m.to().relativize(file).toString()));
        }
        if (!Files.isRegularFile(file)) return false;
        for (FrontendFiles.Move m : moves) {
            if (file.startsWith(m.from())) return false;
        }
        return true;
    }
}
