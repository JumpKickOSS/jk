// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.PlatformBomVersions;
import cc.jumpkick.runtime.base.SdkComponents;
import cc.jumpkick.task.TransferBoard;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Engine build-plugin code layer: describe-protocol discovery (file-cached), execution specs, and
 * per-step forks — never classloads plugin code. Static packaging shape is manifest-only
 * ({@link #shape}).
 */
public final class PluginBuild {

    private PluginBuild() {}

    /** The active packager's static artifact descriptor, or empty — manifest data, no fork. */
    public static Optional<PluginDescriptor.Packaging> shape(JkBuild project, Path moduleDir) {
        return PluginTableRegistry.packaging(project, moduleDir);
    }

    // ---- declarations (describe, file-cached) -------------------------------------------------

    /** A stable render of the validated config — the token action keys carry for In.config(). */
    public static String configToken(PluginConfig config) {
        StringBuilder b = new StringBuilder(config.id());
        appendToken(b, config.values());
        return Hashing.sha256Hex(b.toString().getBytes(StandardCharsets.UTF_8)).substring(0, 16);
    }

    @SuppressWarnings("unchecked")
    private static void appendToken(StringBuilder b, Map<String, Object> values) {
        for (Map.Entry<String, Object> e : new TreeMap<>(values).entrySet()) {
            if (e.getValue() instanceof Map<?, ?> m) {
                b.append('|').append(e.getKey()).append("={");
                appendToken(b, (Map<String, Object>) m);
                b.append('}');
            } else {
                b.append('|').append(e.getKey()).append('=').append(e.getValue());
            }
        }
    }

    // ---- execution -----------------------------------------------------------------------------

    /**
     * The packager's dependencies, fetched over {@code given} (null: the project's own
     * repositories).
     */
    public static Map<String, Path> fetchPackagerDependencies(
            JkBuild project, Path moduleDir, Cas cas, Path lockFile, @Nullable RepoGroup given)
            throws IOException, InterruptedException {
        Map<String, Path> out = new LinkedHashMap<>();
        List<PluginContributions.PackagerDep> deps =
                PluginContributions.packagerDependencies(project, moduleDir, platformPins(moduleDir, lockFile));
        if (deps.isEmpty()) return out;
        Lockfile lock = lockOrNull(lockFile);
        RepoGroup repos = given != null ? given : RepoGroupBuilder.buildFor(project, null, cas);
        for (PluginContributions.PackagerDep dep : deps) {
            out.put(
                    dep.artifact(),
                    fetchPinned(repos, lockedCoordinate(dep.module() + ":" + dep.version(), lock), lock));
        }
        return out;
    }

    /**
     * The module's step lane fetched as {@code lock} pins it — a lock still being written, whose
     * {@code [[tool]]} rows are already in place — read with {@code view}'s platform pins: what a
     * plugin answering a lock closure receives as a step would.
     */
    static Map<String, Path> stepTools(JkBuild project, Path moduleDir, Cas cas, Lockfile lock, Lockfile view)
            throws IOException, InterruptedException {
        List<PluginContributions.StepDep> lane =
                PluginContributions.stepDependencies(project, moduleDir, view.platformPins());
        return fetchTools(lane, project, cas, lock, false, true);
    }

    /**
     * One module build's step-lane tools: the declared lane, derived once, partitioned by the
     * step or packager that reads each tool ({@code for-step}), plus every path fetched so far.
     * A step body, the packager and the compile classpath share one instance, so a tool two of
     * them read resolves once and a tool none of them read is never touched.
     */
    public static final class StepTools {
        private @Nullable List<PluginContributions.StepDep> lane;
        private final Map<String, Path> fetched = new ConcurrentHashMap<>();
        private final Map<String, List<LockClosures.Repo>> closures = new ConcurrentHashMap<>();

        /**
         * The closures plugin {@code pluginId} resolved for the lock that the step or packager
         * {@code consumer} reads, planned once per module build and built only when a step runs
         * ({@link LockClosures.Repo}). Empty when the plugin declares none.
         */
        public List<LockClosures.Repo> lockClosures(
                JkBuild project, Path moduleDir, Cas cas, Path lockFile, String pluginId, String consumer)
                throws IOException {
            List<LockClosures.Repo> all = closures.get(pluginId);
            if (all == null) {
                all = planLockClosures(project, moduleDir, cas, lockFile, pluginId);
                List<LockClosures.Repo> raced = closures.putIfAbsent(pluginId, all);
                if (raced != null) all = raced;
            }
            List<LockClosures.Repo> out = new ArrayList<>();
            for (LockClosures.Repo repo : all) {
                if (repo.reaches(consumer)) out.add(repo);
            }
            return out;
        }

        private synchronized List<PluginContributions.StepDep> lane(JkBuild project, Path moduleDir, Path lockFile) {
            List<PluginContributions.StepDep> l = lane;
            if (l == null) {
                l = PluginContributions.stepDependencies(project, moduleDir, platformPins(moduleDir, lockFile));
                lane = l;
            }
            return l;
        }

        /**
         * The tools {@code consumer} — a step or packager name — reads: every unscoped tool plus
         * the ones whose {@code for-step} names it, in declaration order.
         */
        public List<PluginContributions.StepDep> forConsumer(
                JkBuild project, Path moduleDir, Path lockFile, String consumer) {
            List<PluginContributions.StepDep> out = new ArrayList<>();
            for (PluginContributions.StepDep dep : lane(project, moduleDir, lockFile)) {
                if (dep.reaches(consumer)) out.add(dep);
            }
            return out;
        }

        /**
         * The declared tools under {@code names}, whatever their scope — a consumer that names its
         * tools itself ({@code [[contribute.provided-classpath]]}). Unknown names are left out.
         */
        public List<PluginContributions.StepDep> named(
                JkBuild project, Path moduleDir, Path lockFile, Collection<String> names) {
            List<PluginContributions.StepDep> out = new ArrayList<>();
            for (PluginContributions.StepDep dep : lane(project, moduleDir, lockFile)) {
                if (names.contains(dep.artifact())) out.add(dep);
            }
            return out;
        }

        /**
         * Fetch {@code deps} into the CAS, strictly, as the lock at {@code lockFile} pins them:
         * artifact name to path, in {@code deps} order. A tool this build fetched earlier is handed
         * back without a second resolve.
         */
        public Map<String, Path> fetch(List<PluginContributions.StepDep> deps, JkBuild project, Cas cas, Path lockFile)
                throws IOException, InterruptedException {
            return fetch(deps, project, cas, lockFile, null);
        }

        /**
         * As {@link #fetch(List, JkBuild, Cas, Path)} over {@code repos} instead of the project's
         * own repositories (null: those): a caller that routes every request elsewhere hands its own.
         */
        public Map<String, Path> fetch(
                List<PluginContributions.StepDep> deps,
                JkBuild project,
                Cas cas,
                Path lockFile,
                @Nullable RepoGroup repos)
                throws IOException, InterruptedException {
            List<PluginContributions.StepDep> missing = new ArrayList<>();
            for (PluginContributions.StepDep dep : deps) {
                if (!fetched.containsKey(dep.artifact())) missing.add(dep);
            }
            if (!missing.isEmpty())
                fetched.putAll(fetchTools(missing, project, cas, lockOrNull(lockFile), false, true, repos));
            Map<String, Path> out = new LinkedHashMap<>();
            for (PluginContributions.StepDep dep : deps) {
                out.put(dep.artifact(), Objects.requireNonNull(fetched.get(dep.artifact()), dep.artifact()));
            }
            return out;
        }
    }

    /**
     * Provision {@code deps}: an SDK component at the lock's {@code [[sdk]]} revision, or a closure,
     * a URL file or one Maven artifact fetched as the lock's {@code [[tool]]} rows pin it — a tool
     * the lock has no row for is refused, and so are bytes other than the pinned ones.
     */
    private static Map<String, Path> fetchTools(
            List<PluginContributions.StepDep> deps,
            JkBuild project,
            Cas cas,
            @Nullable Lockfile lock,
            boolean lenient,
            boolean unpackArchives)
            throws IOException, InterruptedException {
        return fetchTools(deps, project, cas, lock, lenient, unpackArchives, null);
    }

    private static Map<String, Path> fetchTools(
            List<PluginContributions.StepDep> deps,
            JkBuild project,
            Cas cas,
            @Nullable Lockfile lock,
            boolean lenient,
            boolean unpackArchives,
            @Nullable RepoGroup given)
            throws IOException, InterruptedException {
        Map<String, Path> out = new LinkedHashMap<>();
        if (deps.isEmpty()) return out;
        Map<String, String> sdkPins = sdkPins(lock);
        RepoGroup repos = given;
        if (deps.stream().anyMatch(d -> d.sdkComponent() == null && d.url() == null)) {
            try {
                if (repos == null) repos = RepoGroupBuilder.buildFor(project, null, cas);
                prefetch(deps, repos, cas, lock);
            } catch (RuntimeException e) {
                if (!lenient) throw e;
            }
        }
        for (PluginContributions.StepDep dep : deps) {
            try {
                if (dep.sdkComponent() != null) {
                    out.put(
                            dep.artifact(),
                            SdkComponents.resolve(dep.sdkComponent(), dep.sdkPath(), sdkPins.get(dep.sdkComponent())));
                    continue;
                }
                Path fetched;
                if (dep.url() != null) {
                    fetched = UrlTools.fetch(dep.url(), cas, lockedUrlSha256(dep.url(), lock));
                } else {
                    if (repos == null) repos = RepoGroupBuilder.buildFor(project, null, cas);
                    if (dep.transitive()) {
                        out.put(dep.artifact(), ToolClosures.materialize(dep, repos, cas, lock));
                        continue;
                    }
                    fetched = fetchPinned(
                            repos, lockedCoordinate(Objects.requireNonNull(dep.coordinateSpec()), lock), lock);
                }
                out.put(
                        dep.artifact(),
                        dep.unpack() && unpackArchives ? ToolArchives.unpack(fetched, dep.unpackInclude()) : fetched);
            } catch (IOException | RuntimeException e) {
                if (!lenient) throw e;
                // Best-effort: the command that needs this tool reports the miss itself.
            }
        }
        return out;
    }

    /**
     * Every pinned tool and every jar of a closure not yet materialized, fetched into the CAS at once
     * as one declared set, before {@link #fetchTools} takes them one tool at a time from the store.
     * One by one, jk's IntelliJ plugin fetched its 645 MB IDE zip alone, then its closure's 254 jars:
     * the zip was no declared set, so the sync stage and its estimate saw one body streaming and
     * nothing after it. A fetch that fails here is left to the loop, which reports it as
     * it always has.
     */
    private static void prefetch(
            List<PluginContributions.StepDep> deps, RepoGroup repos, Cas cas, @Nullable Lockfile lock)
            throws InterruptedException {
        Set<Coordinate> coords = new LinkedHashSet<>();
        for (PluginContributions.StepDep dep : deps) {
            if (dep.sdkComponent() != null || dep.url() != null) continue;
            try {
                if (dep.transitive()) coords.addAll(ToolClosures.missingJars(dep, cas, lock));
                else coords.add(lockedCoordinate(Objects.requireNonNull(dep.coordinateSpec()), lock));
            } catch (IOException | RuntimeException drift) {
                // lock drift: the loop refuses it with its own message
            }
        }
        if (coords.size() < 2) return;
        TransferBoard board = SessionContext.current().io().transfers();
        List<ArtifactFanOut.Fetch<Boolean>> fetches = new ArrayList<>(coords.size());
        for (Coordinate coord : coords) {
            fetches.add(() -> {
                try {
                    fetchPinned(repos, coord, lock);
                    return board.claimLanding(coord.toString());
                } catch (IOException | RuntimeException e) {
                    return false;
                }
            });
        }
        try {
            ArtifactFanOut.all(fetches, Boolean::booleanValue);
        } catch (IOException e) {
            Log.debug("plugin tools: prefetch failed, fetched one by one", e);
        }
    }

    /** {@code coord}'s bytes as the lock's {@code [[tool]]} row pins them, fetched into the CAS. */
    static Path fetchPinned(RepoGroup repos, Coordinate coord, @Nullable Lockfile lock)
            throws IOException, InterruptedException {
        String sha256 = lockedSha256(coord, lock);
        return repos.tryFetchArtifact(coord, sha256)
                .orElseThrow(() -> new IOException("cannot fetch plugin tool " + coord + " from any repository"))
                .fetched()
                .cachePath();
    }

    /**
     * {@code spec}'s coordinate as the lock pins it: a bare version is exact; a floating one takes
     * the version of the lock's row for that tool.
     */
    static Coordinate lockedCoordinate(String spec, @Nullable Lockfile lock) throws IOException {
        Coordinate raw = Coordinate.parse(spec);
        if (VersionSelector.parse(raw.version()) instanceof VersionSelector.Exact exact) {
            return new Coordinate(raw.group(), raw.artifact(), exact.version(), raw.classifier(), raw.type());
        }
        if (lock != null) {
            for (ToolEntry row : lock.tools()) {
                String version = row.version();
                if (version == null) continue;
                Coordinate at = new Coordinate(raw.group(), raw.artifact(), version, raw.classifier(), raw.type());
                if (row.pins(at)) return at;
            }
        }
        throw unpinned(spec);
    }

    /** The sha256 hex the lock pins for {@code coord}; a tool without a row is lock drift, refused. */
    static String lockedSha256(Coordinate coord, @Nullable Lockfile lock) throws IOException {
        ToolEntry row = lock == null ? null : lock.toolRow(coord);
        if (row == null) throw unpinned(coord.toString());
        return Objects.requireNonNull(row.sha256Hex(coord.classifier()), "pinned digest");
    }

    /** The sha256 hex the lock pins for the file at {@code url}; a URL without a row is lock drift, refused. */
    static String lockedUrlSha256(String url, @Nullable Lockfile lock) throws IOException {
        String sha256 = lock == null ? null : ToolEntry.urlSha256In(lock.tools(), url);
        if (sha256 == null) throw unpinned(url);
        return sha256;
    }

    private static IOException unpinned(String coordinate) {
        return new IOException("jk-lock.toml has no [[tool]] row for " + coordinate + " on this platform; run jk lock");
    }

    private static Map<String, String> sdkPins(@Nullable Lockfile lock) {
        if (lock == null) return Map.of();
        Map<String, String> pins = new LinkedHashMap<>();
        for (var e : lock.sdk()) {
            pins.put(e.component(), e.revision());
        }
        return pins;
    }

    /**
     * {@link Lockfile#platformPins()} of {@code lockFile} as the module at {@code moduleDir} reads
     * it — a member's own partition rows before the workspace's — or empty (no lock / nothing
     * managed).
     */
    public static Map<String, String> platformPins(Path moduleDir, Path lockFile) {
        Lockfile lock = lockOrNull(lockFile);
        return lock == null
                ? Map.of()
                : MemberRows.view(lock, lockFile, moduleDir).platformPins();
    }

    /** {@link LockClosures#planned} for the lock at {@code lockFile}; empty when the plugin declares no closure. */
    private static List<LockClosures.Repo> planLockClosures(
            JkBuild project, Path moduleDir, Cas cas, Path lockFile, String pluginId) throws IOException {
        if (PluginContributions.lockClosures(project, moduleDir).isEmpty()) return List.of();
        if (!Files.isRegularFile(lockFile)) {
            throw new IOException("plugin " + pluginId + " needs a jk-lock.toml; run jk lock");
        }
        // Read, not lockOrNull: a lock that does not parse says why, rather than "run jk lock".
        Lockfile lock = LockfileReader.read(lockFile);
        return LockClosures.planned(
                project, lockDir(lockFile), moduleDir, pluginId, cas, lock, memberLock(lockFile, moduleDir));
    }

    /** The directory of the lock at {@code lockFile}: the workspace root its module paths are under. */
    private static Path lockDir(Path lockFile) {
        return Objects.requireNonNull(lockFile.toAbsolutePath().normalize().getParent(), "lock directory");
    }

    /**
     * The lock at {@code lockFile} as the module at {@code moduleDir} reads it: a workspace member's
     * partition rows in place of the workspace's for the coordinates it disagrees on, so a step's
     * classpaths carry the jars the member's compile does ({@link MemberRows#view}).
     */
    private static Lockfile memberLock(Path lockFile, Path moduleDir) throws IOException {
        return MemberRows.view(LockfileReader.read(lockFile), lockFile, moduleDir);
    }

    /** The lock at {@code lockFile}, or null when there is none readable — a pin lookup before the first lock. */
    private static @Nullable Lockfile lockOrNull(Path lockFile) {
        if (!Files.isRegularFile(lockFile)) return null;
        try {
            return LockfileReader.read(lockFile);
        } catch (Exception e) {
            return null;
        }
    }

    /**
     * {@code group:artifact:version[:classifier]} where the version segment may float. Bare is
     * exact; {@code unserved} is told each release a floating version passed over because no
     * repository serves it yet.
     */
    static Coordinate resolveCoordinate(RepoGroup repos, @Nullable String gav, Consumer<String> unserved)
            throws IOException, InterruptedException {
        return resolveCoordinate(repos, gav, Set.of(), f -> {
            if (!f.served().unserved().isEmpty()) unserved.accept(f.note());
        });
    }

    /**
     * {@link #resolveCoordinate(RepoGroup, String, Consumer)} for a caller that retreats on its own:
     * a floating version lands on no version in {@code passedOver}, as on none a repository does
     * not serve, and {@code floated} is told how every floating coordinate settled, passed over or
     * not.
     */
    static Coordinate resolveCoordinate(
            RepoGroup repos, @Nullable String gav, Set<String> passedOver, Consumer<Floated> floated)
            throws IOException, InterruptedException {
        Coordinate raw = Coordinate.parse(Objects.requireNonNull(gav, "coordinate"));
        Floated f = floatVersion(repos, raw.module(), raw.version(), pomServed(repos, raw.module(), passedOver));
        String resolved;
        if (f == null) {
            resolved = PlatformBomVersions.resolve(repos, raw.group(), raw.artifact(), selector(raw.version()));
        } else {
            floated.accept(f);
            resolved = f.version();
        }
        if (resolved.equals(raw.version())) return raw;
        return new Coordinate(raw.group(), raw.artifact(), resolved, raw.classifier(), raw.type());
    }

    /** Whether a repository serves {@code module}'s POM at a version {@code passedOver} does not hold. */
    private static PlatformBomVersions.Probe pomServed(RepoGroup repos, String module, Set<String> passedOver) {
        return v -> !passedOver.contains(v)
                && repos.tryFetchPom(Coordinate.of(group(module), artifact(module), v))
                        .isPresent();
    }

    /** A floating tool coordinate as it settled: the module, the selector written, and what it landed on. */
    record Floated(String module, String selector, PlatformBomVersions.Served served) {
        String version() {
            return served.version();
        }

        String note() {
            return served.note(module, selector);
        }
    }

    /**
     * How {@code versionSpec} of {@code module} floats: the newest version it admits that {@code
     * served} finds served; null for an exact version, which is asked of nothing.
     */
    private static @Nullable Floated floatVersion(
            RepoGroup repos, String module, String versionSpec, PlatformBomVersions.Probe served)
            throws IOException, InterruptedException {
        VersionSelector selector = selector(versionSpec);
        String group = group(module);
        if (selector instanceof VersionSelector.Exact) return null;
        String artifact = artifact(module);
        return new Floated(
                module, versionSpec, PlatformBomVersions.resolveServed(repos, group, artifact, selector, served));
    }

    private static VersionSelector selector(@Nullable String versionSpec) {
        if (versionSpec == null || versionSpec.isBlank()) {
            throw new IllegalArgumentException("tool version is blank");
        }
        return VersionSelector.parse(versionSpec);
    }

    private static String group(String module) {
        int colon = module.indexOf(':');
        if (colon <= 0 || colon != module.lastIndexOf(':')) {
            throw new IllegalArgumentException("tool module must be group:artifact, not " + module);
        }
        return module.substring(0, colon);
    }

    private static String artifact(String module) {
        return module.substring(module.indexOf(':') + 1);
    }

    /**
     * One production runtime entry the engine hands a step/packager (container-aware).
     *
     * <p>{@code group}/{@code artifact}/{@code version} come from the lock; they are empty for a
     * workspace sibling. Steps need them because the jar path points into the content-addressed
     * store, where nothing about the coordinate survives.
     */
    public record ProdEntry(
            String fileName,
            @Nullable Path jar,
            boolean snapshot,
            @Nullable Path container,
            String group,
            String artifact,
            String version) {}

    /**
     * {@code view}'s rows as a step's entries — the production runtime closure, or the test runtime
     * closure when {@code test} — without the workspace siblings, which no lock has built: what a
     * lock closure is resolved from. A row the store lacks is left out.
     */
    static List<ProdEntry> lockedEntries(Cas cas, Lockfile view, JkBuild project, Path moduleDir, boolean test) {
        var resolver = new ClasspathResolver(cas);
        List<ProdEntry> out = new ArrayList<>();
        for (var entry : test
                ? resolver.testRuntimeEntriesFor(view, false, project, moduleDir)
                : resolver.entriesFor(view, ClasspathResolver.RUNTIME, false, project, moduleDir)) {
            out.add(lockEntry(entry));
        }
        return out;
    }

    /** A lock row as an entry: an AAR rides as its exploded container, named {@code .aar}. */
    private static ProdEntry lockEntry(ClasspathResolver.Entry entry) {
        var a = entry.artifact();
        String ext = entry.container() != null ? ".aar" : ".jar";
        return new ProdEntry(
                a.moduleArtifact() + "-" + a.version() + ext,
                entry.jar(),
                a.version().contains("SNAPSHOT"),
                entry.container(),
                a.moduleGroup(),
                a.moduleArtifact(),
                a.version());
    }

    /** The fact set a plugin body sees; {@link ProjectFacts#token()} is the same set as a key. */
    public static ProjectFacts facts(JkBuild project, @Nullable String resolvedMain) {
        return new ProjectFacts(
                project.project().group(),
                project.project().name(),
                project.project().version(),
                project.project().javaRelease(),
                resolvedMain,
                project.nativeImage(),
                project.project().isKotlin(),
                project.manifest());
    }
}
