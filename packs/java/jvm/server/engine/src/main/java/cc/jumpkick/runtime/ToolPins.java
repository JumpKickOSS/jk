// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.plugin.manifest.Interpolation;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.JkThreads;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.function.BiFunction;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;

/** The {@code [[tool]]} rows {@code jk lock} writes: every tool the active plugins fetch, pinned by digest. */
public final class ToolPins {

    private ToolPins() {}

    /**
     * Pin every plugin tool the root or a member fetches as one Maven artifact — the step, command
     * and packager lanes — or as a file at a URL, by the sha256 of its bytes, and every tool it
     * fetches as a runtime closure — an annotation processor it contributes among them — by a
     * closure row naming each jar, each jar a row of its own. A
     * tool whose coordinate follows the host is pinned for each {@link Interpolation.Host#LOCKED} platform that publishes it, so a machine on
     * another OS verifies its own download against the lock; the running host's artifact must
     * exist. A plain {@code jk lock} keeps a floating tool's locked version and reuses the digests
     * the previous lock pins for the same artifact instead of downloading it again.
     */
    public static Lockfile pin(
            Lockfile lock,
            @Nullable Lockfile previous,
            Path lockDir,
            Map<Path, JkBuild> modules,
            @Nullable URI repoUrl,
            LockPipeline.Progress progress) {
        Cas cas = JkStores.storeCas();
        return pin(
                lock,
                previous,
                lockDir,
                modules,
                (build, dir) -> RepoGroupBuilder.buildFor(build, repoUrl, cas, BuildEnv.forModule(dir)),
                progress);
    }

    /**
     * As {@link #pin(Lockfile, Lockfile, Path, Map, URI, LockPipeline.Progress)} over the
     * repositories {@code repositories} gives a module (its build and directory): a caller that routes
     * every request elsewhere (jkd's Java pack sends them through jkd) hands its own.
     */
    public static Lockfile pin(
            Lockfile lock,
            @Nullable Lockfile previous,
            Path lockDir,
            Map<Path, JkBuild> modules,
            BiFunction<JkBuild, Path, RepoGroup> repositories,
            LockPipeline.Progress progress) {
        Cas cas = JkStores.storeCas();
        // coordinate -> must exist (it is this host's); first module that asks owns the repositories
        Map<Coordinate, Boolean> wanted = new LinkedHashMap<>();
        Map<Coordinate, RepoGroup> reposFor = new LinkedHashMap<>();
        // url -> must be fetched (it is this host's)
        Map<String, Boolean> urls = new LinkedHashMap<>();
        List<ClosureAsk> closureAsks = new ArrayList<>();
        for (Map.Entry<Path, JkBuild> module : modules.entrySet()) {
            Path dir = module.getKey();
            JkBuild build = module.getValue();
            Lockfile view = dir.equals(lockDir)
                    ? lock
                    : lock.forMember(lockDir.relativize(dir).toString().replace('\\', '/'));
            RepoGroup repos = null;
            for (PluginContributions.LockedTool tool :
                    PluginContributions.lockedArtifacts(build, dir, view.platformPins())) {
                if (repos == null) repos = repositories.apply(build, dir);
                Coordinate coord = toolCoordinate(tool.id(), previous, repos, progress);
                wanted.merge(coord, tool.host(), Boolean::logicalOr);
                reposFor.putIfAbsent(coord, repos);
            }
            for (PluginContributions.LockedTool url : PluginContributions.lockedUrls(build, dir, view.platformPins())) {
                urls.merge(url.id(), url.host(), Boolean::logicalOr);
            }
            List<PluginContributions.StepDep> closureTools =
                    new ArrayList<>(PluginContributions.closureTools(build, dir, view.platformPins()));
            closureTools.addAll(
                    PluginContributions.processorClosures(build, dir, view.platformPins(), view.classpathModules()));
            for (PluginContributions.StepDep tool : closureTools) {
                if (repos == null) repos = repositories.apply(build, dir);
                closureAsks.add(new ClosureAsk(tool, repos));
            }
        }
        // Every tool's closure at once, each its own solve from its POMs, taken in the order asked.
        List<Supplier<ToolEntry>> closureWork = new ArrayList<>(closureAsks.size());
        for (ClosureAsk ask : closureAsks) {
            closureWork.add(() -> closureRow(ask.tool(), previous, ask.repos(), progress));
        }
        Set<ToolEntry> closures = new LinkedHashSet<>();
        Map<Coordinate, RepoGroup> closureJars = new LinkedHashMap<>();
        List<Supplier<ToolEntry>> closureRows = each(closureWork);
        for (int i = 0; i < closureAsks.size(); i++) {
            ToolEntry row = closureRows.get(i).get();
            closures.add(row);
            for (String jar : row.closure())
                closureJars.putIfAbsent(
                        Coordinate.parse(jar), closureAsks.get(i).repos());
        }
        if (wanted.isEmpty() && urls.isEmpty() && closures.isEmpty()) return lock.withTools(List.of());
        progress.label("lock tools");
        // group:artifact:version!type -> classifier -> hex
        Map<String, Map<@Nullable String, String>> digests = new LinkedHashMap<>();
        Map<String, Coordinate> groupHead = new LinkedHashMap<>();
        // Every tool's bytes at once; a digest that fails is thrown in the order asked.
        List<Supplier<@Nullable String>> digestWork = new ArrayList<>(wanted.size());
        for (Map.Entry<Coordinate, Boolean> e : wanted.entrySet()) {
            RepoGroup repos = Objects.requireNonNull(reposFor.get(e.getKey()));
            digestWork.add(() -> toolDigest(e.getKey(), e.getValue(), previous, repos));
        }
        List<Supplier<@Nullable String>> wantedDigests = each(digestWork);
        int at = 0;
        for (Map.Entry<Coordinate, Boolean> e : wanted.entrySet()) {
            Coordinate coord = e.getKey();
            String hex = wantedDigests.get(at++).get();
            if (hex == null) continue; // not published for that platform
            String group = coord.toGav() + "!" + coord.type();
            groupHead.putIfAbsent(group, coord);
            digests.computeIfAbsent(group, k -> new LinkedHashMap<>()).put(coord.classifier(), hex);
        }
        List<ToolEntry> rows = new ArrayList<>();
        for (Map.Entry<String, Map<@Nullable String, String>> g : digests.entrySet()) {
            Coordinate head = Objects.requireNonNull(groupHead.get(g.getKey()));
            Map<String, String> perPlatform = new LinkedHashMap<>();
            for (Map.Entry<@Nullable String, String> d : g.getValue().entrySet()) {
                String classifier = d.getKey();
                Coordinate one = new Coordinate(head.group(), head.artifact(), head.version(), classifier, head.type());
                if (classifier == null || g.getValue().size() == 1) {
                    rows.add(ToolEntry.single(one, d.getValue()));
                } else {
                    perPlatform.put(classifier, d.getValue());
                }
            }
            if (!perPlatform.isEmpty()) {
                rows.add(new ToolEntry(head.module(), head.version(), head.type(), null, null, perPlatform));
            }
        }
        List<Supplier<@Nullable String>> urlWork = new ArrayList<>(urls.size());
        for (Map.Entry<String, Boolean> url : urls.entrySet()) {
            urlWork.add(() -> urlDigest(url.getKey(), url.getValue(), previous, cas));
        }
        List<Supplier<@Nullable String>> urlDigests = each(urlWork);
        at = 0;
        for (Map.Entry<String, Boolean> url : urls.entrySet()) {
            String hex = urlDigests.get(at++).get();
            if (hex != null) rows.add(ToolEntry.atUrl(url.getKey(), hex));
        }
        rows.addAll(closures);
        // Each closure jar no row pins yet, its bytes fetched at once; taken in order, a jar a row
        // added meanwhile pins is skipped and its fetch's failure, if any, never thrown.
        List<ToolEntry> pinnedBefore = List.copyOf(rows);
        List<Map.Entry<Coordinate, RepoGroup>> jars = new ArrayList<>();
        for (Map.Entry<Coordinate, RepoGroup> jar : closureJars.entrySet()) {
            if (pinnedBefore.stream().noneMatch(row -> row.pins(jar.getKey()))) jars.add(jar);
        }
        List<Supplier<@Nullable String>> jarWork = new ArrayList<>(jars.size());
        for (Map.Entry<Coordinate, RepoGroup> jar : jars) {
            jarWork.add(() -> toolDigest(jar.getKey(), true, previous, jar.getValue()));
        }
        List<Supplier<@Nullable String>> jarDigests = each(jarWork);
        for (int i = 0; i < jars.size(); i++) {
            Coordinate coord = jars.get(i).getKey();
            if (rows.stream().anyMatch(row -> row.pins(coord))) continue;
            rows.add(ToolEntry.single(
                    coord, Objects.requireNonNull(jarDigests.get(i).get())));
        }
        return lock.withTools(rows);
    }

    /** A tool whose runtime closure is pinned, and the repositories of the module that asks. */
    private record ClosureAsk(PluginContributions.StepDep tool, RepoGroup repos) {}

    /**
     * Every part at once, on platform threads (a part may be a solve as well as its downloads),
     * each kept in the order asked as a supplier of its answer, or of the exception it threw: what
     * one part after another gave, a failure thrown only when its answer is taken. A set of one
     * runs on the caller.
     */
    private static <T extends @Nullable Object> List<Supplier<T>> each(List<Supplier<T>> parts) {
        List<ArtifactFanOut.Fetch<Supplier<T>>> fetches = new ArrayList<>(parts.size());
        for (Supplier<T> part : parts) {
            fetches.add(() -> {
                try {
                    T answer = part.get();
                    return () -> answer;
                } catch (RuntimeException e) {
                    return () -> {
                        throw e;
                    };
                }
            });
        }
        try {
            if (fetches.size() <= 1) {
                List<Supplier<T>> one = new ArrayList<>(1);
                for (ArtifactFanOut.Fetch<Supplier<T>> f : fetches) one.add(f.fetch());
                return one;
            }
            return ArtifactFanOut.concurrently(JkThreads.platform(), fetches);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException("pinning tools was interrupted", e);
        } catch (IOException e) {
            throw new IllegalStateException(e.getMessage(), e); // every part catches its own; unreachable
        }
    }

    /**
     * The closure row for {@code tool}: the previous lock's when a plain {@code jk lock} keeps one
     * for the same roots, else the closure resolved from the tool's POMs.
     */
    private static ToolEntry closureRow(
            PluginContributions.StepDep tool,
            @Nullable Lockfile previous,
            RepoGroup repos,
            LockPipeline.Progress progress) {
        String spec = Objects.requireNonNull(tool.coordinateSpec());
        ToolEntry kept = previous == null
                ? null
                : ToolEntry.closureIn(previous.tools(), spec, tool.with(), tool.managedBySpec());
        if (kept != null) return kept;
        progress.label("lock " + spec);
        try {
            ToolClosures.Resolved closure = ToolClosures.resolve(tool, repos, line -> progress.warn(UNSERVED, line));
            return ToolEntry.closureOf(closure.root(), closure.with(), closure.managedBy(), closure.jars());
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new IllegalStateException("tool " + spec + ": " + e.getMessage(), e);
        }
    }

    /**
     * The sha256 hex of the file at {@code url}: the previous lock's pin when it has one, else the
     * download's. Null for another platform's URL that does not answer: a build on that platform
     * then fails naming the missing row. This host's URL is {@code required}.
     */
    private static @Nullable String urlDigest(String url, boolean required, @Nullable Lockfile previous, Cas cas) {
        String kept = previous == null ? null : ToolEntry.urlSha256In(previous.tools(), url);
        if (kept != null) return kept;
        try {
            return Hashing.sha256Hex(UrlTools.download(url, cas));
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            if (!required && e instanceof IOException) {
                Log.debug("urlDigest: " + url + " not pinned", e);
                return null;
            }
            throw new IllegalStateException("tool " + url + ": " + e.getMessage(), e);
        }
    }

    /**
     * The {@link LockPipeline.Progress#warn} code of a floating tool version that passed over a
     * listed release no repository serves yet ({@link PluginBuild#resolveToolVersion}).
     */
    static final String UNSERVED = "version-unserved";

    /**
     * {@code spec} as a concrete coordinate: a bare version is exact; a floating one keeps the version
     * the previous lock pins for the tool, else resolves to the newest release it admits that a
     * repository serves, warning through {@code progress} when it passed a newer one over.
     */
    private static Coordinate toolCoordinate(
            String spec, @Nullable Lockfile previous, RepoGroup repos, LockPipeline.Progress progress) {
        Coordinate raw = Coordinate.parse(spec);
        if (VersionSelector.parse(raw.version()) instanceof VersionSelector.Exact exact) {
            return new Coordinate(raw.group(), raw.artifact(), exact.version(), raw.classifier(), raw.type());
        }
        if (previous != null) {
            for (ToolEntry row : previous.tools()) {
                if (raw.module().equals(row.coordinate()) && row.type().equals(raw.type())) {
                    return new Coordinate(
                            raw.group(),
                            raw.artifact(),
                            Objects.requireNonNull(row.version()),
                            raw.classifier(),
                            raw.type());
                }
            }
        }
        try {
            return PluginBuild.resolveCoordinate(repos, spec, line -> progress.warn(UNSERVED, line));
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new IllegalStateException("tool " + spec + ": " + e.getMessage(), e);
        }
    }

    /**
     * The sha256 hex of {@code coord}'s bytes: the previous lock's pin when it has one, else the
     * download's. Null for another platform's artifact the repositories do not serve (unpublished,
     * or out of reach offline): a build on that platform then fails naming the missing row. This
     * host's artifact is {@code required}.
     */
    private static @Nullable String toolDigest(
            Coordinate coord, boolean required, @Nullable Lockfile previous, RepoGroup repos) {
        ToolEntry kept = previous == null ? null : previous.toolRow(coord);
        if (kept != null) return kept.sha256Hex(coord.classifier());
        try {
            var fetched = repos.tryFetchArtifact(coord);
            if (fetched.isPresent()) return fetched.get().fetched().sha256();
            if (!required) return null;
            throw new IllegalStateException("tool " + coord + " not found in any repo");
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            if (!required && e instanceof IOException) {
                Log.debug("toolDigest: " + coord + " not pinned", e);
                return null;
            }
            throw new IllegalStateException("tool " + coord + ": " + e.getMessage(), e);
        }
    }
}
