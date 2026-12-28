// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.JkStores;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.runtime.LockPipeline;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * A native image's reachability metadata: the GraalVM
 * metadata repository release the lock pins ({@code [java.native] metadata-repository}), extracted
 * into the store on first use ({@link ReachabilityMetadata#configs}), matched against the
 * member's runtime packages, the matched directories handed to native-image by {@code
 * -H:ConfigurationFileDirectories} ahead of {@code [java.native] args} (so the user's flags win), and
 * keyed by their content. Where the repository's entry replaces what a jar carries itself, the
 * jar's is left out, as GraalVM's Gradle and Maven plugins leave it ({@link #excluded}). A lock pins
 * a release for a member with a {@code [java.native]} table; without a pin the newest one is read,
 * and said. A repository out of reach (offline) builds without it and says so.
 */
final class Reachability {

    private Reachability() {}

    /** The args and the key material for {@code c.m()}'s image; {@code diags} takes what is missing. */
    record Planned(List<String> args, String digest) {}

    static Planned plan(Shipping.Context c, List<String> args, RepoGroup asked, boolean offline, List<Object> diags)
            throws IOException {
        Members.Member m = c.m();
        Lockfile lock = c.r().lock();
        List<Resolutions.Pkg> packages = c.packages();
        List<Lockfile.Artifact> runtime = own(lock, packages);
        // A program of its own classes alone has nothing in the repository, which is 3.3 MB to fetch.
        if (runtime.isEmpty()) return new Planned(args, "");
        List<String> said = new ArrayList<>();
        Lockfile.NativeMetadata pin = lock.nativeMetadata();
        RepoGroup repos = offline ? null : asked;
        if (pin == null && repos != null) {
            pin = LockPipeline.nativeMetadata(
                    m.build()
                            .nativeConfigOpt()
                            .map(JkBuild.NativeConfig::metadataRepository)
                            .orElse(JkBuild.NativeConfig.METADATA_REPOSITORY_DEFAULT),
                    repos);
            if (pin != null)
                diags.add(said(
                        m,
                        "info",
                        "the newest reachability metadata, " + pin.version() + ", is read for the native image; a"
                                + " [java.native] table has jk lock pin it"));
        }
        List<ReachabilityMetadata.Config> configs;
        if (pin == null) {
            said.add("building without reachability metadata: the lock pins no release of it and "
                    + (offline ? "jk is offline: " + Errors.ONLINE_ONCE : "none can be looked up"));
            configs = List.of();
        } else if (repos == null) {
            // Offline, only a release already extracted: never a fetch.
            configs = ReachabilityMetadata.extractedConfigs(JkStores.store(), pin, runtime)
                    .orElse(null);
            if (configs == null) {
                said.add("building without reachability metadata: release " + pin.version()
                        + " is not on this machine and jk is offline: " + Errors.ONLINE_ONCE);
                configs = List.of();
            }
        } else {
            configs = ReachabilityMetadata.configs(JkStores.store(), repos, pin, runtime, said::add);
        }
        for (String s : said) {
            if (s.startsWith("building without")) diags.add(said(m, "warning", s));
        }
        StringBuilder joined = new StringBuilder();
        StringBuilder digest = new StringBuilder();
        // Built without metadata only for want of the extracted release: once it is there, plan again.
        if (pin != null) {
            c.picked()
                    .readFiles
                    .add(ReachabilityMetadata.repositoryRoot(JkStores.store(), pin)
                            .resolve(".complete")
                            .toString());
        }
        Path releases = ReachabilityMetadata.releases(JkStores.store());
        for (Path d : ReachabilityMetadata.dirs(configs)) {
            if (joined.length() > 0) joined.append(',');
            joined.append(d.toAbsolutePath());
            c.picked().readToolDirectory(d);
            // By its place below the releases, each of which is named by its digest: the directory's
            // own name and its files' sizes may be another release's too.
            digest.append(releases.relativize(d)).append(';');
        }
        List<String> out = new ArrayList<>();
        if (joined.length() > 0) {
            out.add("-H:+UnlockExperimentalVMOptions");
            out.add("-H:ConfigurationFileDirectories=" + joined);
            out.add("-H:-UnlockExperimentalVMOptions");
        }
        out.addAll(excluded(configs, packages));
        out.addAll(args);
        return new Planned(out, digest.toString());
    }

    /** The rows of {@code lock}, the workspace's, that {@code packages} are the files of. */
    static List<Lockfile.Artifact> own(Lockfile lock, List<Resolutions.Pkg> packages) {
        Set<String> digests = new HashSet<>();
        for (Resolutions.Pkg p : packages) digests.add(p.digest());
        List<Lockfile.Artifact> out = new ArrayList<>();
        for (Lockfile.Artifact a : lock.artifacts()) {
            if (a.checksum() != null && digests.contains("sha256:" + a.checksumHex())) out.add(a);
        }
        return out;
    }

    private static Map<String, Object> said(Members.Member m, String severity, String message) {
        return J.obj(
                "severity",
                severity,
                "code",
                "java:native-metadata",
                "message",
                m.name() + ": " + message,
                "location",
                J.obj("file", m.dir().resolve(ManifestNames.MANIFEST).toString()));
    }

    /**
     * {@code --exclude-config} for each runtime jar whose own {@code META-INF/native-image/} the
     * repository's entry overrides. The jar is named by its file name, under whatever directory jkd
     * lays it in; native-image searches both patterns in the jar's path and the entry's.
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
