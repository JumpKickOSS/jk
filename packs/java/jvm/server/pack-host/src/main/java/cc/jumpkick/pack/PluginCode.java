// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.ActivePlugin;
import cc.jumpkick.runtime.PluginDeclarations;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import org.jspecify.annotations.Nullable;

/**
 * What forks for a plugin ({@link Plugins}): its classpath and the digest of that code, which keys
 * its describe answer and its steps. jk's own plugins are their directory beside the pack ({@link
 * #bundled}); a declared plugin is its verified jar in jk's store and the closure its
 * lock pins ({@link ThirdPartyPlugins}).
 */
record PluginCode(
        List<Path> classpath, String digest, @Nullable String trustKey) {

    /** Whether this is a declared plugin's code (its trust key set), not one of jk's own. */
    boolean declared() {
        return trustKey != null;
    }

    /**
     * The code of {@code a}. A declared plugin's only when its pin matches its jar and the user
     * trusts the jar: the planner's gate refused an untrusted one already, and nothing of one is
     * ever loaded.
     */
    static PluginCode of(ActivePlugin a, Resolutions.Resolved r, RepoGroup repos)
            throws IOException, InterruptedException {
        if (!ThirdPartyPlugins.declared(a)) return bundled(a.manifest().id());
        var d = Objects.requireNonNull(a.declaration(), "declaration");
        ThirdPartyPlugins.Checked c = ThirdPartyPlugins.check(a.moduleDir(), d, () -> repos);
        Path jar = c.jar();
        if (jar == null) throw new IOException(c.problem());
        String untrusted = ThirdPartyPlugins.untrusted(d);
        if (untrusted != null) throw new IOException(untrusted);
        List<Path> closure = ThirdPartyPlugins.closure(d, a.manifest(), r.lock(), repos);
        List<Path> cp = new ArrayList<>();
        cp.add(jar);
        cp.addAll(closure);
        return new PluginCode(
                List.copyOf(cp), ThirdPartyPlugins.codeDigest(jar, closure), ThirdPartyPlugins.trustKey(d));
    }

    /** The code of jk's own plugin {@code id}, laid down beside the pack. */
    static PluginCode bundled(String id) throws IOException {
        return new PluginCode(Plugins.classpath(id), Plugins.codeDigest(id), null);
    }

    /** A plugin's code and what it declares ({@code describe}). */
    record Described(PluginCode code, PluginDeclarations decls) {}

    /**
     * {@code a}'s code and declarations; null, with the reason in {@code errors}, for a declared
     * plugin that may not run (its pin, its trust, its describe), which leaves its steps unplanned.
     * What of a declared plugin's declarations the bridge does not run goes to {@code errors} and
     * {@code problems} ({@link ThirdPartyPlugins#shapeProblems}).
     */
    static @Nullable Described described(
            ActivePlugin a,
            JkBuild b,
            Resolutions.Resolved r,
            RepoGroup repos,
            List<String> errors,
            List<String> problems)
            throws IOException, InterruptedException {
        try {
            PluginCode code = of(a, r, repos);
            PluginDeclarations decls = Plugins.describe(a, b, code);
            if (code.declared()) ThirdPartyPlugins.shapeProblems(a, decls, errors, problems);
            return new Described(code, decls);
        } catch (IOException e) {
            if (!ThirdPartyPlugins.declared(a)) throw e;
            errors.add("[" + a.manifest().path() + "] " + e.getMessage());
            return null;
        }
    }

    /**
     * One run of this code on {@code spec} (describe), on this host's JDK: a declared plugin's
     * always a fork ({@link PluginFork#runDeclared}), jk's own as {@link PluginFork} runs it.
     */
    PluginFork.Result fork(String id, String prefix, Path spec) throws IOException, InterruptedException {
        String javaHome = System.getProperty("java.home");
        if (trustKey == null) return PluginFork.run(id, prefix, spec, javaHome, null, null);
        return PluginFork.runDeclared(
                id, classpath, trustKey, prefix, spec, javaHome, null, null, () -> false, null, Map.of());
    }

    /**
     * What a step's worker spec says of a declared plugin (null for jk's own, which lie beside the
     * pack): its fork classpath in jk's store and the trust key the worker checks again.
     */
    @Nullable
    Map<String, Object> spec() {
        if (trustKey == null) return null;
        List<Object> paths = new ArrayList<>();
        for (Path p : classpath) paths.add(p.toString());
        return J.obj("classpath", paths, "trustKey", trustKey);
    }
}
