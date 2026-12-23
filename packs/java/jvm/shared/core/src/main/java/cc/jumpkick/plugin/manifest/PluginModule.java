// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import java.nio.file.Files;
import java.nio.file.Path;
import org.jspecify.annotations.Nullable;

/**
 * Detects a plugin-worker module from on-disk authoring files — not from {@code [java.application]}.
 * Presence of {@code jk-plugin.toml} (or the {@code Plugin} ServiceLoader registration) means the
 * process entry is {@link #WORKER_MAIN}; authors do not declare it.
 */
public final class PluginModule {

    /** Fixed worker host every plugin jar runs under. */
    public static final String WORKER_MAIN = "cc.jumpkick.plugin.process.PluginMain";

    private static final String SERVICE = "META-INF/services/cc.jumpkick.plugin.Plugin";

    private PluginModule() {}

    /**
     * True when {@code moduleDir} is a plugin worker: a {@code jk-plugin.toml} at the module root
     * or on the resource path, or a {@code Plugin} service registration (compiler / tool workers
     * that have no consumer table).
     */
    public static boolean isWorker(@Nullable Path moduleDir) {
        if (moduleDir == null) return false;
        return Files.isRegularFile(moduleDir.resolve(ManifestPaths.PLUGIN_MANIFEST))
                || Files.isRegularFile(resource(moduleDir, ManifestPaths.PLUGIN_MANIFEST))
                || Files.isRegularFile(resource(moduleDir, SERVICE));
    }

    /**
     * {@link #WORKER_MAIN} for a plugin worker; otherwise {@link JkBuild#mainClass()} (the
     * {@code [java.application]} main, or {@code null}).
     */
    public static @Nullable String mainClass(@Nullable Path moduleDir, @Nullable JkBuild build) {
        if (isWorker(moduleDir)) return WORKER_MAIN;
        return build == null ? null : build.mainClass();
    }

    /** Traditional ({@code src/main/resources}) then simple ({@code resources}) layout. */
    private static Path resource(Path moduleDir, String relative) {
        Path traditional =
                moduleDir.resolve("src").resolve("main").resolve("resources").resolve(relative);
        if (Files.isRegularFile(traditional)) return traditional;
        return moduleDir.resolve("resources").resolve(relative);
    }
}
