// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.PubGrubResolver;
import cc.jumpkick.resolver.Resolution;
import cc.jumpkick.util.ToolUse;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Resolve and CAS-cache the jar closure of a compiler toolchain, for every language that forks one.
 *
 * <p>{@link KotlinBtaResolver} and {@link GroovyToolResolver} each carried this routine verbatim:
 * the same PubGrub resolve from a single root coordinate, the same POM-only skip, the same
 * hash-list cache file under {@code <cas>/tools/<tool>/<version>/closure.shas}, and the same
 * eviction rule (any missing blob invalidates the whole closure — a partial closure is unusable).
 * What is genuinely per language is the root coordinate, the supported-version floor and the
 * single extra jar each puts on the <em>compilation</em> classpath, and those stay in the two
 * resolvers.
 */
final class ToolClosure {

    private ToolClosure() {}

    /**
     * Resolve and fetch {@code module:version}'s closure, returning the local (CAS) jar paths.
     *
     * @param tool the cache directory name under {@code tools/}, e.g. {@code kotlin-bta}
     * @param label the human name in the empty-closure error, e.g. {@code Kotlin Build Tools}
     */
    static List<Path> resolve(RepoGroup repos, Cas cas, String tool, String label, String module, String version)
            throws IOException, InterruptedException {
        String entry = entry(version, repos);
        Path cacheFile = cacheFile(cas, tool, entry);
        boolean refresh = SessionContext.current().config().forceOr(false);
        if (!refresh) {
            List<Path> cached = readCachedClosure(cacheFile, cas);
            if (cached != null) {
                stamp(cas, tool, entry);
                return cached;
            }
        }

        Dependency root = new Dependency(module, VersionSelector.parse("=" + version));
        Resolution resolution = new PubGrubResolver(repos).resolve(List.of(root));

        List<Path> jars = new ArrayList<>();
        List<String> shas = new ArrayList<>();
        List<Coordinate> coords = new ArrayList<>();
        for (Resolution.ResolvedModule mod : resolution.modules().values()) coords.add(mod.coordinate());
        // The closure's jars at once, in resolution order: a compiler's closure is dozens of jars.
        for (var hit : ArtifactFanOut.artifacts(repos, coords)) {
            // POM-only modules (BOMs/parents) carry no jar, and are omitted from the classpath; a
            // jar that could not be asked for (offline) was thrown, not empty.
            if (hit.isEmpty()) continue;
            jars.add(hit.get().fetched().cachePath());
            shas.add(hit.get().fetched().sha256());
        }
        if (jars.isEmpty()) {
            throw new IOException(label + " " + version + " resolved to no jars; check that a repository has " + module
                    + ":" + version);
        }
        writeCachedClosure(cacheFile, shas);
        stamp(cas, tool, entry);
        return jars;
    }

    /**
     * The directory under {@code tools/<tool>/} that keeps {@code version}'s closure as {@code repos}
     * answer it: the version's, and under claims one for those claims ({@link RepoGroup#claimsName}),
     * so a compiler another project took from a repository that may not serve it here is never run.
     */
    static String entry(String version, RepoGroup repos) {
        String claims = repos.claimsName();
        return claims == null ? version : version + CLAIMED + claims;
    }

    /** What parts a version from the name of the claims it was resolved under. */
    static final String CLAIMED = "-claims-";

    /** Record a use of {@code tool}'s {@code version} so the tools collector can age it by use. */
    static void stamp(Cas cas, String tool, String version) {
        Path toolsRoot = cas.root().resolve("tools");
        ToolUse.record(toolsRoot, tool, toolsRoot.resolve(tool).resolve(version));
    }

    /**
     * Fetch one exact artifact into the CAS and return its path. Already in the CAS after
     * {@link #resolve} (both callers name a jar the closure roots or contains), so this is a cache
     * hit, not a download.
     */
    static Path single(RepoGroup repos, Coordinate coord) throws IOException, InterruptedException {
        var hit = repos.tryFetchArtifact(coord);
        if (hit.isEmpty()) {
            throw new IOException(coord.group() + ":" + coord.artifact() + ":" + coord.version()
                    + " not found in the configured repositories");
        }
        return hit.get().fetched().cachePath();
    }

    private static Path cacheFile(Cas cas, String tool, String version) {
        return cas.root().resolve("tools").resolve(tool).resolve(version).resolve("closure.shas");
    }

    /**
     * Reconstruct a previously resolved closure from its recorded hashes, or {@code null} if there's
     * no record or any blob has been evicted from the CAS (forcing a fresh resolve).
     */
    static @Nullable List<Path> readCachedClosure(Path cacheFile, Cas cas) throws IOException {
        if (!Files.isRegularFile(cacheFile)) return null;
        List<Path> jars = new ArrayList<>();
        for (String line : Files.readAllLines(cacheFile, StandardCharsets.UTF_8)) {
            String sha = line.strip();
            if (sha.isEmpty()) continue;
            if (!cas.contains(sha)) return null; // evicted → re-resolve
            jars.add(cas.pathFor(sha));
        }
        return jars.isEmpty() ? null : jars;
    }

    /** Record the closure's content hashes for a future warm build. */
    /**
     * Records the closure whole: a record cut at a line's end reads as a shorter classpath, and another
     * daemon on this store may read while this one writes.
     */
    static void writeCachedClosure(Path cacheFile, List<String> shas) throws IOException {
        AtomicWrites.replace(cacheFile, String.join("\n", shas) + "\n");
    }
}
