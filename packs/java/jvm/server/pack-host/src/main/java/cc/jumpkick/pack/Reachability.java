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

/**
 * A native image's reachability metadata, as jk's {@code PlannerNative} feeds it: the GraalVM
 * metadata repository release the lock pins ({@code [native] metadata-repository}), extracted
 * into the store on first use ({@link ReachabilityMetadata#configDirs}), matched against the
 * member's runtime packages, the matched directories handed to native-image by {@code
 * -H:ConfigurationFileDirectories} ahead of {@code [native] args} (so the user's flags win), and
 * keyed by their content. No pin, or a repository out of reach (offline), builds without it and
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
        List<Path> dirs;
        if (offline) {
            // Offline, only a release already extracted: never a fetch.
            dirs = ReachabilityMetadata.extractedConfigDirs(JkStores.store(), lock.nativeMetadata(), runtime)
                    .orElse(null);
            if (lock.nativeMetadata() == null) {
                said.add("building without reachability metadata: the lock has no [native] metadata-repository"
                        + " pin (resolved online)");
            } else if (dirs == null) {
                said.add("building without reachability metadata: release "
                        + lock.nativeMetadata().version() + " is not extracted yet, and the build is offline");
            }
            if (dirs == null) dirs = List.of();
        } else {
            dirs = ReachabilityMetadata.configDirs(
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
        if (dirs.isEmpty()) return new Planned(args, "");
        StringBuilder joined = new StringBuilder();
        StringBuilder digest = new StringBuilder();
        for (Path d : dirs) {
            if (joined.length() > 0) joined.append(',');
            joined.append(d.toAbsolutePath());
            digest.append(Plugins.toolDigest(d)).append(';');
        }
        List<String> out = new ArrayList<>();
        out.add("-H:+UnlockExperimentalVMOptions");
        out.add("-H:ConfigurationFileDirectories=" + joined);
        out.add("-H:-UnlockExperimentalVMOptions");
        out.addAll(args);
        return new Planned(out, digest.toString());
    }
}
