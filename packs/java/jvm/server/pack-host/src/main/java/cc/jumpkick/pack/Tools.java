// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.Session;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.ToolCoordSpec;
import cc.jumpkick.repo.HttpTransport;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.tool.ToolEnv;
import cc.jumpkick.tool.ToolResolver;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.Map;
import org.jspecify.annotations.Nullable;

/**
 * {@code tool/resolve}: a tool by the coordinate the user wrote ({@code jkx g:a[:v]}, {@code g:a@sel},
 * {@code jk tool run|install}), resolved with jk's own {@link ToolResolver} (the POM walk, the jars
 * into jk's store, Main-Class from the manifest or {@code --main}; a published native binary for
 * this platform first) to a program: this host's JDK running the closure, or the binary. A spec
 * that is not a coordinate (a URL, a path, a catalog name) is not this pack's yet: it answers with
 * no argv, and jkd says no pack knows it.
 */
final class Tools {

    private Tools() {}

    static Map<String, Object> resolve(Map<String, Object> p, JkdFetch.@Nullable Caller through) throws Exception {
        Map<String, Object> program = ToolPrograms.resolve(p, through);
        if (program != null) return program;
        String spec = J.str(p, "spec", "").strip();
        if (!isCoordinate(spec)) return J.obj();
        boolean offline = J.bool(p, "offline");
        if (offline && !SessionContext.current().config().offlineOr(false)) {
            Session s = SessionContext.current();
            return SessionContext.where(s.withConfig(s.config().withOffline(true)), () -> resolveNow(p, spec, through));
        }
        return resolveNow(p, spec, through);
    }

    /** A Maven coordinate as jk tool takes one: {@code g:a}, {@code g:a@selector}, {@code g:a:v…}. */
    static boolean isCoordinate(String spec) {
        if (spec.isEmpty() || spec.contains("://") || spec.contains("/") || spec.contains("\\")) return false;
        return spec.indexOf(':') > 0;
    }

    private static Map<String, Object> resolveNow(Map<String, Object> p, String spec, JkdFetch.@Nullable Caller through)
            throws Exception {
        ToolCoordSpec primary;
        List<ToolCoordSpec> with = new ArrayList<>();
        try {
            primary = ToolCoordSpec.parse(spec);
            for (String w : J.strs(p, "with")) with.add(ToolCoordSpec.parse(w));
        } catch (IllegalArgumentException bad) {
            return error("java:tool", bad.getMessage());
        }
        String main = J.str(p, "main");
        if (main != null && main.isBlank()) main = null;
        String artifact = primary.module().substring(primary.module().indexOf(':') + 1);
        ToolEnv env;
        try {
            env = new ToolResolver(repositories(through)).resolve(primary, artifact, main, with);
        } catch (Exception e) {
            return error("java:tool", spec + ": " + e.getMessage());
        }
        List<Object> argv = new ArrayList<>();
        if (env.isNativeBinary()) {
            argv.add(env.classpath().get(0).toAbsolutePath().toString());
        } else {
            argv.add(JdkFingerprint.java(Path.of(System.getProperty("java.home")))
                    .toString());
            argv.add("-cp");
            List<Path> cp = new ArrayList<>();
            for (Path j : env.classpath()) cp.add(j.toAbsolutePath());
            argv.add(Classpaths.join(cp));
            argv.add(env.mainClass());
        }
        return J.obj("name", env.binName(), "identity", "maven:" + env.primary(), "argv", argv);
    }

    private static Map<String, Object> error(String code, @Nullable String message) {
        return J.obj(
                "diagnostics", J.list(J.obj("severity", "error", "code", code, "message", String.valueOf(message))));
    }

    /**
     * The repositories a tool resolves from, with no member in hand: jk's default (the user's over
     * the public baseline), each remote one asked through jkd when jkd serves fetch/get (as the
     * worker's {@code defaultRepositories}).
     */
    static RepoGroup repositories(JkdFetch.@Nullable Caller through) {
        Cas cas = JkStores.storeCas();
        if (through == null) return RepoGroupBuilder.buildDefault(cas);
        JkBuild none = JkBuildParser.parseLocal(
                "name = \"tools\"\nversion = \"0.0.0\"\n", JkDirs.tmp().resolve(ManifestNames.MANIFEST));
        return RepoGroupBuilder.buildWithoutCredentials(
                none,
                cas,
                BuildEnv.ambient(),
                (id, own) -> own instanceof HttpTransport
                        ? new JkdFetch(through, id, own, cas.root().resolve("metadata"))
                        : own);
    }
}
