// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Objects;

/**
 * What forks for a plugin ({@link Plugins}): its classpath and the digest of that code, which keys
 * its describe answer and its steps. jk's own plugins are their directory beside the pack ({@link
 * Plugins#bundledCode}); a declared plugin is its verified jar in jk's store and the SDK floor its
 * lock pins ({@link ThirdPartyPlugins}).
 */
record PluginCode(List<Path> classpath, String digest, boolean declared) {

    /**
     * The code of {@code a}. A declared plugin's only when its pin matches its jar and the user
     * trusts the jar: the planner's gate refused an untrusted one already, and nothing of one is
     * ever loaded.
     */
    static PluginCode of(ActivePlugin a, Resolutions.Resolved r, RepoGroup repos)
            throws IOException, InterruptedException {
        if (!ThirdPartyPlugins.declared(a)) return Plugins.bundledCode(a.manifest().id());
        var d = Objects.requireNonNull(a.declaration(), "declaration");
        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(a.moduleDir(), d);
        Path jar = c.jar();
        if (jar == null) throw new IOException(c.problem());
        if (!ThirdPartyPlugins.trusted(d)) throw new IOException(ThirdPartyPlugins.refusal(d));
        List<Path> floor = ThirdPartyPlugins.floor(d, a.manifest(), r.lock(), repos);
        List<Path> cp = new ArrayList<>();
        cp.add(jar);
        cp.addAll(floor);
        return new PluginCode(List.copyOf(cp), ThirdPartyPlugins.codeDigest(jar, floor), true);
    }

    /** The classpath as strings, for a worker spec. */
    List<Object> paths() {
        List<Object> out = new ArrayList<>();
        for (Path p : classpath) out.add(p.toString());
        return out;
    }
}
