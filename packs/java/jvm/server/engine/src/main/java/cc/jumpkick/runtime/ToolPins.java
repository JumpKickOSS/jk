// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Platform;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.lock.ClosureJar;
import cc.jumpkick.lock.LockView;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.LockOrchestrator;
import java.io.IOException;
import java.nio.file.Path;
import java.time.Instant;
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

/** The {@code tool} rows {@code jk lock} writes: every tool the active plugins fetch, pinned by digest. */
public final class ToolPins {

    private ToolPins() {}

    /**
     * Pins each module's tools over the repositories {@code repositories} gives it (its build and
     * directory); their requests go through jkd. What {@code previous} pins for a tool is kept;
     * with {@code anew} (its rows are not the ones jk wrote) a closure is resolved again at the
     * versions its row names, never copied: a jar its list lost would be a jar the tool runs without.
     * Another platform's tool that is not there has no row, and {@code progress} is told ({@link
     * LockPipeline.Progress#leftOut}): it was asked for no earlier than {@code begun}.
     */
    public static Lockfile pin(
            Lockfile lock,
            @Nullable Lockfile previous,
            boolean anew,
            Path lockDir,
            Map<Path, JkBuild> modules,
            BiFunction<JkBuild, Path, RepoGroup> repositories,
            Instant begun,
            LockPipeline.Progress progress) {
        Cas cas = JkStores.storeCas();
        List<Platform> platforms = lock.lockPlatforms();
        // coordinate -> must exist (it is this host's); first module that asks owns the repositories
        Map<Coordinate, Boolean> wanted = new LinkedHashMap<>();
        Map<Coordinate, RepoGroup> reposFor = new LinkedHashMap<>();
        // url -> must be fetched (it is this host's)
        Map<String, Boolean> urls = new LinkedHashMap<>();
        List<ClosureAsk> closureAsks = new ArrayList<>();
        for (Map.Entry<Path, JkBuild> module : modules.entrySet()) {
            Path dir = module.getKey();
            JkBuild build = module.getValue();
            Lockfile view = lock.forMember(lockDir.relativize(dir).toString().replace('\\', '/'));
            RepoGroup repos = null;
            for (PluginContributions.LockedTool tool :
                    PluginContributions.lockedArtifacts(build, dir, view.versionPins(LockView.TEST))) {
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
            closureTools.addAll(PluginContributions.processorClosures(
                    build, dir, view.platformPins(), view.on(LockView.TEST).modules()));
            for (PluginContributions.StepDep tool : closureTools) {
                if (repos == null) repos = repositories.apply(build, dir);
                closureAsks.add(new ClosureAsk(tool, repos));
            }
        }
        // Every tool's closure at once, each its own solve from its POMs, taken in the order asked.
        List<Supplier<ToolEntry>> closureWork = new ArrayList<>(closureAsks.size());
        for (ClosureAsk ask : closureAsks) {
            closureWork.add(() -> closureRow(ask.tool(), previous, anew, platforms, ask.repos(), progress));
        }
        Set<ToolEntry> closures = new LinkedHashSet<>();
        Map<ClosureJar, RepoGroup> closureJars = new LinkedHashMap<>();
        List<Supplier<ToolEntry>> closureRows = each(closureWork);
        for (int i = 0; i < closureAsks.size(); i++) {
            ToolEntry row = closureRows.get(i).get();
            closures.add(row);
            for (ClosureJar jar : row.closureJars())
                closureJars.putIfAbsent(jar, closureAsks.get(i).repos());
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
            digestWork.add(() -> toolDigest(e.getKey(), e.getValue(), previous, repos, begun, progress));
        }
        List<Supplier<@Nullable String>> wantedDigests = each(digestWork);
        int at = 0;
        for (Map.Entry<Coordinate, Boolean> e : wanted.entrySet()) {
            Coordinate coord = e.getKey();
            String hex = wantedDigests.get(at++).get();
            if (hex == null) { // not published for that platform
                progress.leftOut(named(coord));
                continue;
            }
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
        // The lock before this one had this host's files of the same tools: another platform's URL it
        // lacks is one that was not there.
        boolean sameUrls = previous != null
                && urls.entrySet().stream()
                        .filter(Map.Entry::getValue)
                        .allMatch(url -> ToolEntry.urlSha256In(previous.tools(), url.getKey()) != null);
        List<Supplier<@Nullable String>> urlWork = new ArrayList<>(urls.size());
        for (Map.Entry<String, Boolean> url : urls.entrySet()) {
            urlWork.add(() -> urlDigest(url.getKey(), url.getValue(), previous, sameUrls, cas, progress));
        }
        List<Supplier<@Nullable String>> urlDigests = each(urlWork);
        at = 0;
        for (Map.Entry<String, Boolean> url : urls.entrySet()) {
            String hex = urlDigests.get(at++).get();
            if (hex != null) rows.add(ToolEntry.atUrl(url.getKey(), hex));
            else progress.leftOut(url.getKey());
        }
        rows.addAll(closures);
        // Each closure jar no row pins yet, its bytes fetched at once; taken in order, a jar a row
        // added meanwhile pins is skipped and its fetch's failure, if any, never thrown.
        List<ToolEntry> pinnedBefore = List.copyOf(rows);
        Platform host = Platform.host();
        List<Map.Entry<ClosureJar, RepoGroup>> jars = new ArrayList<>();
        for (Map.Entry<ClosureJar, RepoGroup> jar : closureJars.entrySet()) {
            if (pinnedBefore.stream().noneMatch(row -> row.pins(jar.getKey().jar()))) jars.add(jar);
        }
        List<Supplier<@Nullable String>> jarWork = new ArrayList<>(jars.size());
        for (Map.Entry<ClosureJar, RepoGroup> jar : jars) {
            boolean required = jar.getKey().on(host);
            jarWork.add(() -> toolDigest(jar.getKey().jar(), required, previous, jar.getValue(), begun, progress));
        }
        List<Supplier<@Nullable String>> jarDigests = each(jarWork);
        for (int i = 0; i < jars.size(); i++) {
            Coordinate coord = jars.get(i).getKey().jar();
            if (rows.stream().anyMatch(row -> row.pins(coord))) continue;
            String hex = jarDigests.get(i).get();
            if (hex != null) rows.add(ToolEntry.single(coord, hex));
            else progress.leftOut(named(coord)); // not published for that platform
        }
        return lock.withTools(rows);
    }

    /** A tool whose runtime closure is pinned, and the repositories of the module that asks. */
    private record ClosureAsk(PluginContributions.StepDep tool, RepoGroup repos) {}

    /**
     * Every part side by side ({@link ArtifactFanOut#concurrently}; a part may be a solve as well as its downloads),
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
            return ArtifactFanOut.concurrently(fetches);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IllegalStateException("pinning tools was interrupted", e);
        } catch (IOException e) {
            throw new IllegalStateException(e.getMessage(), e); // every part catches its own; unreachable
        }
    }

    /**
     * The closure row for {@code tool}: the previous lock's when a plain {@code jk lock} keeps one
     * for the same roots, else the closure resolved from the tool's POMs ({@code anew}: at the
     * versions that row names).
     */
    private static ToolEntry closureRow(
            PluginContributions.StepDep tool,
            @Nullable Lockfile previous,
            boolean anew,
            List<Platform> platforms,
            RepoGroup repos,
            LockPipeline.Progress progress) {
        String spec = Objects.requireNonNull(tool.coordinateSpec());
        ToolEntry kept = previous == null
                ? null
                : ToolEntry.closureIn(previous.tools(), spec, tool.with(), tool.managedBySpec());
        if (previous != null && kept != null && !anew && previous.closureServes(kept.closureJars(), platforms))
            return kept;
        progress.label("lock " + spec);
        try {
            ToolClosures.Resolved closure = ToolClosures.resolve(
                    kept == null ? tool : tool.at(kept), platforms, repos, line -> progress.warn(UNSERVED, line));
            return ToolEntry.closureOf(closure.root(), closure.with(), closure.managedBy(), closure.jars());
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new IllegalStateException("tool " + spec + ": " + e.getMessage(), e);
        }
    }

    /**
     * The sha256 hex of the file at {@code url}: the previous lock's pin when it has one, else the
     * download's. Null for another platform's URL that serves no file: a build on that platform then
     * fails naming the missing row. One that could not be asked is null, with a warning, only where the
     * previous lock left it out of the same tools ({@code sameUrls}). This host's URL is {@code
     * required}.
     */
    private static @Nullable String urlDigest(
            String url,
            boolean required,
            @Nullable Lockfile previous,
            boolean sameUrls,
            Cas cas,
            LockPipeline.Progress progress) {
        String kept = previous == null ? null : ToolEntry.urlSha256In(previous.tools(), url);
        if (kept != null) return kept;
        try {
            return Hashing.sha256Hex(UrlTools.download(url, cas));
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            if (!required && e instanceof UrlTools.NotServedException) return null;
            if (!required && sameUrls && SessionContext.current().offline()) {
                progress.warn(LEFT_OUT, leftOut(url));
                return null;
            }
            throw new IllegalStateException("tool " + SafeUri.forMessage(url) + ": " + e.getMessage(), e);
        }
    }

    /**
     * The {@link LockPipeline.Progress#warn} code of a floating tool version that passed over a
     * listed release no repository serves yet.
     */
    static final String UNSERVED = "version-unserved";

    /** The {@link LockPipeline.Progress#warn} code of a version chosen from what this machine holds. */
    static final String LOCAL_NEWEST = "version-local";

    /** That the versions of {@code chosen} ({@code <module> <version> for `<selector>`}) are an offline run's choice. */
    public static String localNewest(List<String> chosen) {
        return Errors.OFFLINE + "locks the newest on this machine, which may not be the newest there is: "
                + String.join(", ", chosen) + "; `jk update` online looks again";
    }

    /** The {@link LockPipeline.Progress#warn} code of another platform's tool left out again offline. */
    static final String LEFT_OUT = "tool-left-out";

    private static String named(Coordinate coord) {
        return coord.module() + " " + coord.version() + " (" + coord.classifier() + ")";
    }

    private static String leftOut(String tool) {
        return LockOrchestrator.NO_ROW + tool + ": it was not there when the lock before this one was written, and this"
                + " run is offline; an online `jk lock` asks again";
    }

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
            Coordinate chosen = PluginBuild.resolveCoordinate(repos, spec, line -> progress.warn(UNSERVED, line));
            if (repos.unasked(chosen))
                progress.warn(
                        LOCAL_NEWEST,
                        localNewest(
                                List.of(chosen.module() + " " + chosen.version() + " for `" + raw.version() + "`")));
            return chosen;
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            throw new IllegalStateException("tool " + spec + ": " + e.getMessage(), e);
        }
    }

    /**
     * The sha256 hex of {@code coord}'s bytes: the previous lock's pin when it has one, else the
     * download's. Null for another platform's artifact no repository publishes: a build on that
     * platform then fails naming the missing row. One that could not be asked for is null, with a
     * warning, only where the previous lock pins the same version of the tool without it. This host's
     * artifact is {@code required}.
     */
    private static @Nullable String toolDigest(
            Coordinate coord,
            boolean required,
            @Nullable Lockfile previous,
            RepoGroup repos,
            Instant begun,
            LockPipeline.Progress progress) {
        ToolEntry kept = previous == null ? null : previous.toolRow(coord);
        if (kept != null) return kept.sha256Hex(coord.classifier());
        repos.forgetMiss(coord, begun);
        try {
            var fetched = repos.tryFetchArtifact(coord);
            if (fetched.isPresent()) return fetched.get().fetched().sha256();
            if (!required) return null;
            throw new IllegalStateException("tool " + coord + " not found in any repo");
        } catch (IOException | InterruptedException e) {
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
            if (!required
                    && SessionContext.current().offline()
                    && previous != null
                    && previous.tools().stream().anyMatch(row -> row.names(coord))) {
                progress.warn(LEFT_OUT, leftOut(named(coord)));
                return null;
            }
            throw new IllegalStateException("tool " + coord + ": " + e.getMessage(), e);
        }
    }
}
