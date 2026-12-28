// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.transform;

import cc.jumpkick.plugin.Plugin;
import cc.jumpkick.plugin.PluginManifest;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.plugin.build.BuildContext;
import cc.jumpkick.plugin.build.BuildExtension;
import cc.jumpkick.plugin.build.BuildPluginHarness;
import java.util.List;

/** The transformer plugin's code layer: one step per {@code [java.transform.<name>]} entry, in the order written. */
public final class Transformers implements Plugin, BuildExtension {

    @Override
    public PluginManifest manifest() {
        return new PluginManifest("jk-transformer", "##JKTRF:");
    }

    @Override
    public int run(List<String> args, ProtocolWriter out) throws Exception {
        return BuildPluginHarness.run(this, args, out);
    }

    @Override
    public void build(BuildContext ctx) {
        ctx.config()
                .entries()
                .forEach((name, values) ->
                        ctx.task(TransformEntry.fromConfig(name, values).task()));
    }
}
