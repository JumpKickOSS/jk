// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.engine.plugin.BuiltInPluginJars;
import cc.jumpkick.engine.plugin.PluginJar;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptorStore;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.util.Optional;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;

/**
 * The engine's write side of {@link PluginDescriptorStore}: extract each locked third-party plugin
 * jar's {@code jk-plugin.toml} out of the SHA-verified CAS into the module's manifest store, so the
 * parser (a plain-file reader) can validate the plugin's table on the next parse. Manifest
 * extraction is data, not code — it happens for untrusted plugins too; the trust gate sits in front
 * of plugin forks.
 */
public final class PluginDescriptorOps {

    private PluginDescriptorOps() {}

    /**
     * Extract {@code jar}'s root manifest into the store (atomic move over a temp file) once the
     * descriptor is shown to be the pinned artifact's own ({@link #requireOwnDescriptor}).
     *
     * @param pinnedCoordinate the lock's {@code group:artifact} for the jar, or a {@code path:<alias>} pin
     * @return the descriptor the jar carries, parsed without the {@code jk-compat} check
     * @throws IOException when the jar has no root descriptor: not a build plugin
     * @throws IllegalStateException when the descriptor belongs to another plugin; nothing is written
     */
    public static PluginDescriptor materialize(Path moduleDir, String sha256Hex, Path jar, String pinnedCoordinate)
            throws IOException {
        try (ZipFile zip = new ZipFile(jar.toFile())) {
            ZipEntry entry = zip.getEntry(ManifestPaths.PLUGIN_MANIFEST);
            if (entry == null) {
                throw new IOException(
                        jar + " is not a build plugin: no " + ManifestPaths.PLUGIN_MANIFEST + " at its root");
            }
            String text;
            try (InputStream in = zip.getInputStream(entry)) {
                text = new String(in.readAllBytes(), StandardCharsets.UTF_8);
            }
            PluginDescriptor descriptor =
                    PluginDescriptors.parse(text, jar + "!" + ManifestPaths.PLUGIN_MANIFEST, false);
            requireOwnDescriptor(descriptor, pinnedCoordinate, jar);
            Path target = PluginDescriptorStore.fileFor(moduleDir, sha256Hex);
            AtomicWrites.replace(target, text);
            return descriptor;
        }
    }

    /**
     * The descriptor a pinned jar carries must be that artifact's own. A plugin jar vendors its
     * siblings' class trees, and a merge that lets a sibling's root descriptor through would
     * register this pin as the owner of the sibling's table — silently, since the parser reads
     * whatever descriptor the jar carries. The claim checked is the worker the descriptor names:
     * {@code [code] worker} when set, and for a {@code cc.jumpkick} pin the first-party default
     * {@code jk-<id>}, must be the pinned artifact. A third-party descriptor without a worker key
     * is its own worker and makes no claim; a path pin has no artifact to compare against.
     *
     * @throws IllegalStateException naming the pin, the descriptor and the fix
     */
    static void requireOwnDescriptor(PluginDescriptor descriptor, String pinnedCoordinate, Path jar) {
        int colon = pinnedCoordinate.indexOf(':');
        if (colon <= 0) return;
        String group = pinnedCoordinate.substring(0, colon);
        if (group.equals("path")) return;
        String artifact = pinnedCoordinate.substring(colon + 1);
        String claimed;
        if (PluginJar.GROUP.equals(group)) {
            claimed = BuiltInPluginJars.describedWorker(descriptor);
        } else {
            PluginDescriptor.Code code = descriptor.code();
            claimed = code == null ? null : code.worker();
        }
        if (claimed == null || claimed.isBlank() || claimed.equals(artifact)) return;
        throw new IllegalStateException("plugin pin " + pinnedCoordinate + " (" + jar + "): its "
                + ManifestPaths.PLUGIN_MANIFEST + " describes plugin `" + descriptor.id() + "` (table ["
                + descriptor.path() + "], worker " + claimed + "), not " + artifact
                + "\npin the artifact it names, or publish " + artifact + " with its own "
                + ManifestPaths.PLUGIN_MANIFEST);
    }

    /** The declaration whose materialized manifest carries {@code pluginId}, or empty. */
    public static Optional<PluginDeclaration> declarationOf(Path moduleDir, JkBuild project, String pluginId) {
        for (PluginDeclaration decl : project.plugins()) {
            var manifest = PluginDescriptorStore.manifestFor(moduleDir, decl);
            if (manifest.isPresent() && manifest.get().id().equals(pluginId)) return Optional.of(decl);
        }
        return Optional.empty();
    }
}
