// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.regex.Pattern;

/**
 * A native image's reachability metadata, as jk's {@code PlannerNative} feeds it: the GraalVM
 * metadata repository release the lock pins ({@code [native] metadata-repository}), extracted
 * into the store on first use ({@link ReachabilityMetadata#configs}), matched against the
 * member's runtime packages, the matched directories handed to native-image by {@code
 * -H:ConfigurationFileDirectories} ahead of {@code [native] args} (so the user's flags win), and
 * keyed by their content. Where the repository's entry replaces what a jar carries itself, the
 * jar's is left out, as GraalVM's Gradle and Maven plugins leave it ({@link #excluded}). No pin, or a repository out of reach (offline), builds without it and
 * says so. Not carried: the trained metadata of {@code jk train} (the pack does not train).
 */
final class Reachability {

    private Reachability() {}

    /** The args and the key material for {@code c.m()}'s image; {@code diags} takes what is missing. */
    record Planned(List<String> args, String digest) {}

    static Planned plan(Shipping.Context c, List<String> args, boolean offline, List<Object> diags) throws IOException {
        Members.Member m = c.m();
        Lockfile lock = c.r().lock();
        List<Lockfile.Artifact> runtime = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.inAnyScope(ClasspathResolver.RUNTIME) && a.checksum() != null) runtime.add(a);
        }
        List<String> said = new ArrayList<>();
        List<ReachabilityMetadata.Config> configs;
        if (offline) {
            // Offline, only a release already extracted: never a fetch.
            configs = ReachabilityMetadata.extractedConfigs(JkStores.store(), lock.nativeMetadata(), runtime)
                    .orElse(null);
            if (lock.nativeMetadata() == null) {
                said.add("building without reachability metadata: the lock has no [native] metadata-repository"
                        + " pin (resolved online)");
            } else if (configs == null) {
                said.add("building without reachability metadata: release "
                        + lock.nativeMetadata().version() + " is not extracted yet, and the build is offline");
            }
            if (configs == null) configs = List.of();
        } else {
            configs = ReachabilityMetadata.configs(
                    JkStores.store(),
                    RepoGroupBuilder.buildFor(m.build(), null, JkStores.storeCas()),
                    lock.nativeMetadata(),
                    runtime,
                    said::add);
        }
        for (String s : said) {
            if (s.startsWith("building without")) {
                diags.add(J.obj(
                        "severity",
                        "warning",
                        "code",
                        "java:native-metadata",
                        "message",
                        m.name() + ": " + s,
                        "location",
                        J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString())));
            }
        }
        StringBuilder joined = new StringBuilder();
        StringBuilder digest = new StringBuilder();
        for (Path d : ReachabilityMetadata.dirs(configs)) {
            if (joined.length() > 0) joined.append(',');
            joined.append(d.toAbsolutePath());
            digest.append(Plugins.toolDigest(d)).append(';');
        }
        List<String> out = new ArrayList<>();
        if (joined.length() > 0) {
            out.add("-H:+UnlockExperimentalVMOptions");
            out.add("-H:ConfigurationFileDirectories=" + joined);
            out.add("-H:-UnlockExperimentalVMOptions");
        }
        out.addAll(excluded(configs, c.r().runtime()));
        out.addAll(args);
        return new Planned(out, digest.toString());
    }

    /**
     * {@code --exclude-config} for each runtime jar whose own {@code META-INF/native-image/} the
     * repository's entry overrides. The jar is named by its file name, under whatever directory jkd
     * lays it in; native-image searches both patterns in the jar's path and the entry's. On
     * Windows it finds each jar through the one the driver passes, which only lists them.
     */
    static List<String> excluded(List<ReachabilityMetadata.Config> configs, List<Resolutions.Pkg> runtime) {
        List<String> out = new ArrayList<>();
        for (ReachabilityMetadata.Config config : configs) {
            if (!config.override()) continue;
            String id = "maven:" + config.group() + ":" + config.artifact();
            for (Resolutions.Pkg p : runtime) {
                if (!p.id().equals(id) && !p.id().startsWith(id + ":")) continue;
                out.add("--exclude-config");
                out.add("[/\\\\]" + Pattern.quote(p.file()) + "$");
                out.add("/META-INF/native-image/");
            }
        }
        return out;
    }
}
