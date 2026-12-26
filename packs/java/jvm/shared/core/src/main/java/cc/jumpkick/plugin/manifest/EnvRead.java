// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.plugin.manifest;

import cc.jumpkick.model.EnvDecl;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import java.util.ArrayList;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;

/**
 * One way a module's manifest reads the caller's environment. {@link #of} lists every read a
 * manifest makes; what it lists is what a build ships and keys.
 */
public sealed interface EnvRead {

    /** An {@code [env]} entry: it reaches every worker the module forks, the test JVM included. */
    record Worker(EnvDecl decl) implements EnvRead {}

    /** {@code [env] inherit = true}: the caller's whole environment reaches every worker. */
    record WholeShell() implements EnvRead {}

    /** A {@code [test] env} entry: it reaches the test JVM alone. */
    record TestJvm(EnvDecl decl) implements EnvRead {}

    /**
     * {@code env:NAME} as a value in a plugin's table: resolved into the plugin's config (or its
     * secrets), which its steps and packager read.
     */
    record PluginValue(String name) implements EnvRead {}

    /** Every read {@code build} makes, in manifest order, each plugin variable once. */
    static List<EnvRead> of(JkBuild build) {
        List<EnvRead> out = new ArrayList<>();
        if (build.build().env().inherit()) out.add(new WholeShell());
        for (EnvDecl decl : build.build().env().decls()) out.add(new Worker(decl));
        for (EnvDecl decl : build.build().testEnv()) out.add(new TestJvm(decl));
        LinkedHashSet<String> plugin = new LinkedHashSet<>();
        for (PluginConfig config : build.pluginConfigs().values()) collectPluginRefs(config.values(), plugin);
        for (String name : plugin) out.add(new PluginValue(name));
        return List.copyOf(out);
    }

    /** The prefix that makes a plugin table's string value a variable's name. */
    String PLUGIN_PREFIX = "env:";

    /** The variable an {@code env:NAME} value names. */
    static String pluginName(String value) {
        return value.substring(PLUGIN_PREFIX.length()).trim();
    }

    private static void collectPluginRefs(Map<String, Object> values, LinkedHashSet<String> names) {
        for (Object v : values.values()) {
            if (v instanceof String s && s.startsWith(PLUGIN_PREFIX)) {
                names.add(pluginName(s));
            } else if (v instanceof Map<?, ?> m) {
                @SuppressWarnings("unchecked")
                Map<String, Object> nested = (Map<String, Object>) m;
                collectPluginRefs(nested, names);
            }
        }
    }
}
