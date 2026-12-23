// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.runtime.base.PluginDescriptorOps;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;

/**
 * The code plugins a module runs, and their declarations merged into one plan view. Every
 * installed manifest with a {@code [code]} layer whose table the module declares is active; each
 * forks its own worker. Capabilities decide how many of a kind a module may hold: any number of
 * step contributors and generators, at most one packager that replaces the main artifact, plus
 * packagers that write beside it ({@code main-artifact = false}).
 */
public final class ActivePlugins {

    private ActivePlugins() {}

    /**
     * The module's active code plugins in registry order. Two plugins that both package the main
     * artifact are refused by name: the module would have two jars claiming to be its one output.
     */
    public static List<ActivePlugin> of(JkBuild project, Path moduleDir) {
        List<ActivePlugin> out = new ArrayList<>();
        ActivePlugin packager = null;
        for (PluginDescriptor m : PluginTableRegistry.manifestsFor(moduleDir, project.plugins())) {
            if (m.code() == null) continue;
            Optional<PluginConfig> config = project.pluginConfig(m.id());
            if (config.isEmpty()) continue;
            PluginDeclaration declaration = PluginDescriptorOps.declarationOf(moduleDir, project, m.id())
                    .orElse(null);
            ActivePlugin active = new ActivePlugin(m, config.get(), moduleDir, declaration);
            if (packagesMainArtifact(active)) {
                if (packager != null) {
                    throw new IllegalStateException(
                            "[" + m.path() + "] and [" + packager.manifest().path()
                                    + "] both package this module's main artifact; keep one, or split the module");
                }
                packager = active;
            }
            out.add(active);
        }
        return List.copyOf(out);
    }

    /** The active plugin whose packager replaces the module's main artifact, or empty. */
    public static Optional<ActivePlugin> packager(JkBuild project, Path moduleDir) {
        return packager(of(project, moduleDir));
    }

    /** As {@link #packager(JkBuild, Path)} over an already selected set. */
    public static Optional<ActivePlugin> packager(List<ActivePlugin> plugins) {
        for (ActivePlugin a : plugins) {
            if (packagesMainArtifact(a)) return Optional.of(a);
        }
        return Optional.empty();
    }

    /**
     * The plugin that packages beside the module's main artifact (the minifier): the one with a
     * {@code [packaging]} table that does not replace that artifact.
     */
    public static Optional<ActivePlugin> besideMainArtifact(JkBuild project, Path moduleDir) {
        return of(project, moduleDir).stream()
                .filter(a -> a.manifest().packaging() != null && !packagesMainArtifact(a))
                .findFirst();
    }

    /** True when the plugin's {@code [packaging]} replaces the main artifact rather than writing beside it. */
    public static boolean packagesMainArtifact(ActivePlugin active) {
        var packaging = active.manifest().packaging();
        return packaging != null && packaging.resolve(active.config()).mainArtifact();
    }
}
