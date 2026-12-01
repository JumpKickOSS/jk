// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.WorkspaceLocator;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;
import org.tomlj.Toml;
import org.tomlj.TomlArray;
import org.tomlj.TomlParseResult;

/**
 * A jk (Java) workspace around a member: a workspace root holding a {@code jk-lock.toml} in jk's
 * own format (jk's tree, and any workspace the Java jk locked). {@link Manifests} reads such a
 * root's {@code [workspace] members} as jk's {@code modules}, so jk's own locator finds it, and the
 * pack reads each member the way jk's engine does: jk's model with root inheritance ({@code
 * JkBuildParser.parse}), siblings through jk's {@code WorkspaceClasspath}, and the workspace's own
 * {@code jk-lock.toml}, read and never written, as the source of every classpath row. A workspace
 * without one (jkd's lock carries this pack's section) is read member by member instead.
 */
final class JavaWorkspace {

    private JavaWorkspace() {}

    private static final Map<Path, Optional<Path>> ROOTS = new ConcurrentHashMap<>();

    /** The roots whose first-party plugin descriptors are registered. */
    private static final Map<Path, Boolean> REGISTERED = new ConcurrentHashMap<>();

    /** The jk workspace root owning {@code dir}, or null when there is none (no jk-format lock, a lone project). */
    static @Nullable Path rootOf(Path dir) {
        Path key = dir.toAbsolutePath().normalize();
        Optional<Path> root = ROOTS.computeIfAbsent(key, JavaWorkspace::locate);
        if (root.isPresent() && lockFile(root.get()) == null) {
            // jk lock wrote jkd's lock over the Java jk's (a migration): no longer a jk workspace.
            ROOTS.remove(key);
            root = ROOTS.computeIfAbsent(key, JavaWorkspace::locate);
        }
        return root.orElse(null);
    }

    private static Optional<Path> locate(Path dir) {
        try {
            Optional<Path> root = WorkspaceLocator.findRoot(dir);
            if (root.isEmpty() || !Files.isRegularFile(root.get().resolve(ManifestNames.MANIFEST)))
                return Optional.empty();
            Path r = root.get().toAbsolutePath().normalize();
            if (lockFile(r) == null || listsItself(r)) return Optional.empty();
            // Once per root, not once per member directory asked about (33 descriptors parsed for
            // each of jk's 65 members was a quarter of a cold plan).
            REGISTERED.computeIfAbsent(r, at -> {
                registerFirstPartyPlugins(at);
                return Boolean.TRUE;
            });
            return Optional.of(r);
        } catch (IOException | RuntimeException e) {
            return Optional.empty();
        }
    }

    /**
     * jk's built-in plugins as jk's own checkout declares them ({@code plugins/<id>/jk-plugin.toml}),
     * registered so jk's model accepts the tables they own ({@code [intellij]}) when it reads the
     * workspace. jk's engine registers them from the plugin jars it ships; this host ships none, so a
     * workspace that is jk's own tree is the one place it finds them. Elsewhere a built-in table
     * stays unowned and jk's model refuses it.
     */
    static void registerFirstPartyPlugins(Path root) {
        for (String id : PluginTableRegistry.builtInTables().keySet()) {
            Path toml = root.resolve("plugins").resolve(id).resolve(ManifestNames.PLUGIN_MANIFEST);
            if (!Files.isRegularFile(toml)) continue;
            try {
                PluginDescriptor d =
                        PluginDescriptors.parse(Files.readString(toml, StandardCharsets.UTF_8), toml.toString());
                if (PluginTableRegistry.byTable(d.table()).isEmpty()) PluginTableRegistry.putBuiltIn(d, null);
            } catch (IOException | RuntimeException e) {
                Log.warn("pack-host: plugin descriptor " + toml + " not registered: " + e.getMessage());
            }
        }
    }

    /** The workspace's jk-lock.toml in jk's format, or null when there is none or it is not jk's. */
    /**
     * Whether the root lists itself ("." in {@code [workspace] members}): a shape only jkd has (a
     * JVM module whose front end jk-manifest-rewrite split off), which jk's own model reads as a
     * nested workspace. Such a workspace is read member by member, as one without a jk lock.
     */
    static boolean listsItself(Path root) {
        try {
            TomlParseResult doc = Toml.parse(Files.readString(root.resolve(ManifestNames.MANIFEST)));
            TomlArray members = doc.getArray("workspace.members");
            if (members == null) return false;
            for (int i = 0; i < members.size(); i++) {
                if (members.get(i) instanceof String s && (s.equals(".") || s.equals("./"))) return true;
            }
            return false;
        } catch (IOException | RuntimeException e) {
            return false;
        }
    }

    static @Nullable Path lockFile(Path root) {
        Path f = root.resolve(ManifestNames.LOCK);
        if (!Files.isRegularFile(f)) return null;
        try {
            LockfileReader.read(f);
            return f;
        } catch (IOException | RuntimeException e) {
            return null;
        }
    }

    /**
     * What a member's classpaths from the workspace lock are derived from, as a cheap stamp: the
     * lock's and every member's jk.toml size and mtime, and the root's. A resolution kept under an
     * equal stamp still holds.
     */
    static String fingerprint(Path lockFile, Collection<Members.Member> members) {
        StringBuilder b = new StringBuilder();
        stamp(b, lockFile);
        Path root = lockFile.getParent();
        if (root != null) stamp(b, root.resolve(ManifestNames.MANIFEST));
        List<Path> tomls = new ArrayList<>();
        for (Members.Member m : members) tomls.add(m.dir().resolve(ManifestNames.MANIFEST));
        tomls.sort(null);
        for (Path t : tomls) stamp(b, t);
        return b.toString();
    }

    private static void stamp(StringBuilder b, Path f) {
        try {
            b.append(f)
                    .append(' ')
                    .append(Files.size(f))
                    .append(' ')
                    .append(Files.getLastModifiedTime(f).toMillis())
                    .append('\n');
        } catch (IOException e) {
            b.append(f).append(" -\n");
        }
    }

    /** The member at {@code dir}'s view of the workspace lock (its partition rows, else the plain rows). */
    static Lockfile memberView(Path lockFile, Path dir) throws IOException {
        return MemberRows.view(LockfileReader.read(lockFile), lockFile, dir);
    }
}
