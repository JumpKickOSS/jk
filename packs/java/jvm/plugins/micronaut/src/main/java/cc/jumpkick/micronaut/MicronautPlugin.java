// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.micronaut;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import java.util.List;

/**
 * Micronaut build plugin. Its manifest declares all it contributes (the platform BOM, compiler and
 * native-image arguments) and its jar carries the templates; it adds no build step.
 */
public final class MicronautPlugin implements Plugin, BuildExtension {

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-micronaut", "##JKMN:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {}
}
