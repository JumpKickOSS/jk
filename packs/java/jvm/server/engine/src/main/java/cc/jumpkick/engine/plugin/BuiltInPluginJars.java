// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.plugin.manifest.PluginDescriptor;

/**
 * Loads first-party table plugins from self-describing worker jars ({@code jk-plugin.toml} at
 * the zip root). Compiler/tool workers without that entry are skipped.
 */
public final class BuiltInPluginJars {

    private BuiltInPluginJars() {}

    /** The worker artifact a descriptor says carries its code: {@code [code] worker}, else {@code jk-<id>}. */
    public static String describedWorker(PluginDescriptor descriptor) {
        PluginDescriptor.Code code = descriptor.code();
        String worker = code == null ? null : code.worker();
        return worker == null || worker.isBlank() ? "jk-" + descriptor.id() : worker;
    }
}
