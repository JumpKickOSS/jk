// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.ManifestTranslation;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.model.JkBuild;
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

    /** The flat tables a member inherits from the root ({@link ManifestTranslation#inheritedTables}). */
    static final Set<String> TABLES = Set.of("profiles", "test", "publish", "image", "env");

    /**
     * The root's inherited tables as jk's model of a module, for member {@code id} in {@code dir};
     * null for the root itself, a root without a manifest, or one that declares none of them.
     */
    static @Nullable JkBuild rootModel(String id, Path dir) throws IOException {
        if (id.equals(".")) return null;
        Path root = dir;
        for (int i = 0, n = Path.of(id).getNameCount(); i < n && root.getParent() != null; i++) root = root.getParent();
        Path toml = root.resolve(ManifestNames.MANIFEST);
        if (!Files.isRegularFile(toml)) return null;
        String text = ManifestTranslation.inheritedTables(Manifests.flatText(toml), TABLES);
        // jk's model reads a module, which has a name; only the tables above are taken from it.
        return text.isBlank() ? null : JkBuildParser.parseLocal("name = \"workspace-root\"\n" + text, toml);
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
