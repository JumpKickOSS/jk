// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.plugin.manifest.PluginContributions;
import java.util.ArrayList;
import java.util.List;

/**
 * The source and resource roots a member's carried plugins add to its layout ({@code
 * [[contribute.source-roots]]}: Grails's {@code grails-app/controllers}, {@code grails-app/views},
 * …), member-relative, in manifest order. A source root joins the main compiles' roots as {@code
 * src/main/<language>} does (every language's sources under it, the Java ones javac's); a resource
 * root joins the main resource roots, copied into the classes. A member without a plugin table
 * reads no plugin manifest here.
 */
final class PluginRoots {

    private PluginRoots() {}

    /** The member's plugin-contributed main source roots ({@code resource} false) or resource roots. */
    static List<String> of(Members.Member m, boolean resource) {
        // The common case first: a member with no plugin table pays one map read, on every root lookup.
        if (m.build().pluginConfigs().isEmpty() || !Plugins.anyActive(m.build(), m.dir())) return List.of();
        return select(PluginContributions.sourceRoots(m.build(), m.dir()), resource);
    }

    /** The source roots the member's plugins generate, relative to its directory. */
    static List<String> generated(Members.Member m) {
        if (m.build().pluginConfigs().isEmpty() || !Plugins.anyActive(m.build(), m.dir())) return List.of();
        List<String> out = new ArrayList<>();
        for (PluginContributions.SourceRoot root : PluginContributions.sourceRoots(m.build(), m.dir())) {
            if (root.generated()) out.add(root.dir());
        }
        return out;
    }

    /**
     * Of {@code roots}, the source ({@code resource} false) or resource directories, slashed, once
     * each, in order; a root the plugin generates is a step's output, not a layout root.
     */
    static List<String> select(List<PluginContributions.SourceRoot> roots, boolean resource) {
        List<String> out = new ArrayList<>();
        for (PluginContributions.SourceRoot root : roots) {
            if (root.resource() != resource || root.generated()) continue;
            String dir = root.dir().replace('\\', '/');
            while (dir.endsWith("/")) dir = dir.substring(0, dir.length() - 1);
            if (!dir.isEmpty() && !out.contains(dir)) out.add(dir);
        }
        return out;
    }
}
