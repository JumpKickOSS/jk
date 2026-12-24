// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.ProjectInherit;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.Set;
import org.jspecify.annotations.Nullable;

/**
 * What a member of a workspace in jkd's format takes from the workspace root besides the keys
 * {@link Members} writes in front of its text (version, group, the language versions) and the
 * root's catalog, BOMs and managed pins: the workspace facts the Java jk's members inherited
 * ({@code WorkspaceResolve}), by jk's own rules ({@link WorkspaceLoader}):
 *
 * <ul>
 *   <li>{@code [profiles.<name>]} (core {@code inherits} and {@code env}, the pack's {@code
 *       [profiles.<name>.java]}): a profile the root declares is a profile of every member, so
 *       {@code jk -P ci} (which jkd checks against the root) means the same in each; a member's
 *       profile of the same name merges ({@code env} and {@code jvm-args} add, the root's {@code
 *       javac} wins).
 *   <li>{@code [test.suites.<name>]}: a suite the root declares is a suite of every member; a
 *       member may add env, jvm-args, system properties or a timeout to it, not change which tests
 *       it claims.
 *   <li>{@code [publish]} with {@code [java.publish]}: the root's whole table for a member that
 *       writes none, its {@code skip} excepted.
 *   <li>{@code [java.image]}: the registry facts (registry, base, labels), never the image's name,
 *       entry point or ports.
 *   <li>{@code [env] scope}: the names a suite's environment is keyed on for a shared result, the
 *       root's for a member that names none. The Java jk's {@code [env] strict} went with the
 *       allow-list (tests get the caller's environment; jkd refuses the key), and the root's {@code
 *       require}, {@code optional} and {@code vars} stay the root's, as they did.
 * </ul>
 */
final class RootInheritance {

    private RootInheritance() {}

    /**
     * The project settings a member takes from its workspace root where it writes none: version,
     * group, the Java level and the other languages' compiler versions (a Kotlin workspace pins
     * kotlin once, at the root). The rest it states itself.
     */
    static final Set<ProjectInherit> PROJECT = Set.of(
            ProjectInherit.VERSION,
            ProjectInherit.GROUP,
            ProjectInherit.JAVA,
            ProjectInherit.KOTLIN,
            ProjectInherit.GROOVY,
            ProjectInherit.SCALA);

    /** What the workspace root gives member {@code id} in {@code dir}; null for the root itself and for {@link #shared}'s null. */
    static @Nullable JkBuild of(String id, Path dir) throws IOException {
        return SourceDeps.ownId(id).equals(".") ? null : shared(id, dir);
    }

    /**
     * The manifest of the workspace root of member {@code id} in {@code dir}, as its members read it
     * ({@link JkBuildParser#parseShared}); null when the root has none.
     */
    static @Nullable JkBuild shared(String id, Path dir) throws IOException {
        Path toml = rootDir(id, dir).resolve(ManifestNames.MANIFEST);
        return Files.isRegularFile(toml) ? JkBuildParser.parseShared(toml) : null;
    }

    /** The directory of the workspace root of member {@code id} in {@code dir}: an included member's is its own project's. */
    static Path rootDir(String id, Path dir) {
        String own = SourceDeps.ownId(id);
        Path root = dir;
        for (int i = 0, n = own.equals(".") ? 0 : Path.of(own).getNameCount(); i < n && root.getParent() != null; i++)
            root = root.getParent();
        return root;
    }

    /** {@code member} with what it inherits from {@code root} (null: nothing). */
    static JkBuild apply(JkBuild member, @Nullable JkBuild root, Path dir) {
        if (root == null) return member;
        JkBuild m = WorkspaceLoader.inheritProfiles(member, root);
        m = WorkspaceLoader.inheritSuites(m, root);
        m = WorkspaceLoader.inheritPublish(m, root);
        m = WorkspaceLoader.inheritTestEnvPolicy(m, root);
        return WorkspaceLoader.inheritImage(m, root, dir);
    }
}
