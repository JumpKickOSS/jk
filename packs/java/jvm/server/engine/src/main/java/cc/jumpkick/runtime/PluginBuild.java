// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.ExplodedArchives;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.engine.plugin.PluginClient;
import cc.jumpkick.engine.plugin.PluginJar;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.engine.plugin.WorkerExit;
import cc.jumpkick.host.AtomicWrites;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Log;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PluginConfig;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.plugin.ProjectFacts;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginTableRegistry;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import cc.jumpkick.plugin.protocol.SpecWriter;
import cc.jumpkick.repo.ArtifactFanOut;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.PlatformBomVersions;
import cc.jumpkick.runtime.base.PluginDescriptorOps;
import cc.jumpkick.runtime.base.PluginLaunch;
import cc.jumpkick.runtime.base.SdkComponents;
import cc.jumpkick.runtime.schema.SchemaFiles;
import cc.jumpkick.task.ClasspathFingerprint;
import cc.jumpkick.task.KeyContract;
import cc.jumpkick.task.TransferBoard;
import cc.jumpkick.tool.TrustedPlugins;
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

    /**
     * The {@code [code]} table of a plugin that has one. Every caller here has already established
     * that: a code plugin is precisely a manifest with this table, and {@link ActivePlugins#of}
     * skips the ones without it.
     */
    static PluginDescriptor.Code code(ActivePlugin active) {
        return Objects.requireNonNull(active.manifest().code(), "plugin [code] table");
    }

    /** A step's scratch root — its declared output dirs resolve under this. */
    public static Path taskScratch(BuildLayout layout, @Nullable String stepName) {
        return layout.pluginStepScratch(Objects.requireNonNull(stepName, "step"));
    }

    /**
     * The module's classes as a launch from the classes dir runs them: a classes transform's output
     * (bytecode enhancement) once it exists, else the compiler's {@code target/classes}.
     */
    public static Path runClassesDir(JkBuild project, BuildLayout layout, Path cache)
            throws IOException, InterruptedException {
        Path out = transformOutput(project, layout, cache);
        return out != null && Files.isDirectory(out) ? out : layout.classesDir();
    }

    /**
     * Where the module's classes transform ({@code transformsClasses}) writes the classes it
     * replaces the compiler's with, whether or not a build has written it yet; null when no active
     * plugin declares one.
     */
    public static @Nullable Path transformOutput(JkBuild project, BuildLayout layout, Path cache)
            throws IOException, InterruptedException {
        ActivePlugins.Declared declared =
                ActivePlugins.declared(project, layout.moduleRoot(), cache, layout.moduleTargetDir());
        TaskDecl transform = declared == null ? null : PlannerPlugin.transformStep(declared.decls());
        if (transform == null) return null;
        return taskScratch(layout, transform.name()).resolve(Objects.requireNonNull(transform.transformsClasses()));
    }

    /** Every dir the declared steps contribute as classes/resources, in declaration order. */
    public static List<Path> contributedDirs(PluginDeclarations decls, BuildLayout layout) {
        List<Path> out = new ArrayList<>();
        for (TaskDecl step : decls.steps()) {
            Path scratch = taskScratch(layout, step.name());
            for (String rel : step.contributesClasses()) out.add(scratch.resolve(rel));
            for (String rel : step.contributesResources()) out.add(scratch.resolve(rel));
        }
        return out;
    }

    /**
     * Plugin {@code describe} declarations, file-cached under the module target so a fully-cached
     * rebuild forks nothing.
     */
    public static PluginDeclarations declarations(
            ActivePlugin active, JkBuild project, Path moduleDir, Path cache, Path layoutTarget)
            throws IOException, InterruptedException {
        String key = describeKey(active, project, locateWorkerJar(active, cache));
        Path cacheFile =
                layoutTarget.resolve("plugin").resolve(active.manifest().id() + "-describe-" + key + ".jsonl");
        List<String> lines;
        if (Files.isRegularFile(cacheFile)) {
            lines = Files.readAllLines(cacheFile, StandardCharsets.UTF_8);
        } else {
            Path spec = new SpecWriter()
                    .op(PluginProtocol.OP_DESCRIBE, null, active.manifest().id())
                    .configValues(active.config().values())
                    .project(facts(project, project.mainClass()))
                    .writeTempSpec();
            try {
                lines = runWorker(active, cache, spec, WorkerEnv.strict(), null);
            } finally {
                Files.deleteIfExists(spec);
            }
            StringBuilder text = new StringBuilder();
            for (String line : lines) text.append(line).append('\n');
            AtomicWrites.replace(cacheFile, text.toString());
        }

        return PluginDeclarations.decode(lines);
    }

    /**
     * What a describe reply depends on: the engine code that reads it ({@link KeyContract#ARTIFACT}), the plugin's own version and config, the
     * content of the worker jar that answers, and the project facts — through the same {@link
     * ProjectFacts#token()} the action keys use, so this cache and the step/packager keys cannot
     * disagree about which facts matter. The jar's content is what the manifest version stands
     * for; a rebuilt plugin without a version bump declares different steps under the same
     * version, and keying on the version alone kept serving its previous describe reply. Package-
     * visible so tests can pre-seed the describe cache without forking a worker.
     */
    static String describeKey(ActivePlugin active, JkBuild project, @Nullable Path workerJar) throws IOException {
        String key = KeyContract.ARTIFACT.keyVersion()
                + '|'
                + active.manifest().version()
                + '|'
                + configToken(active.config())
                + '|'
                + facts(project, project.mainClass()).token()
                + '|'
                + (workerJar == null ? "worker:absent" : ClasspathFingerprint.entry(workerJar));
        return Hashing.sha256Hex(key.getBytes(StandardCharsets.UTF_8)).substring(0, 16);
    }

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
     * The packager-dependency artifacts, fetched into the CAS as the lock at {@code lockFile} pins
     * them — a tool without a {@code [[tool]]} row, or other bytes, is refused. The lock also
     * supplies the platform versions a {@code ${config.<key>}} segment reads.
     */
    public static Map<String, Path> fetchPackagerDependencies(JkBuild project, Path moduleDir, Cas cas, Path lockFile)
            throws IOException, InterruptedException {
        return fetchPackagerDependencies(project, moduleDir, cas, lockFile, null);
    }

    /**
     * As {@link #fetchPackagerDependencies(JkBuild, Path, Cas, Path)} over {@code given} instead of
     * the project's own repositories (null: those): a caller that routes every request elsewhere
     * hands its own.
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
     * The whole {@code [[contribute.step-dependency]]} lane, fetched into the CAS — what a plugin
     * command receives beside its own lane. A build never calls this: its steps, packager and
     * compile classpath each take their slice through {@link StepTools}. {@code lenient} omits
     * failed provisions from the map (callers that need them fail themselves — e.g. {@code jk
     * android licenses} before any license is accepted). The lock at {@code lockFile}, when it
     * exists, supplies the sdk-component and platform pins.
     */
    public static Map<String, Path> fetchStepDependencies(
            JkBuild project, Path moduleDir, Cas cas, Path lockFile, boolean lenient)
            throws IOException, InterruptedException {
        List<PluginContributions.StepDep> lane =
                PluginContributions.stepDependencies(project, moduleDir, platformPins(moduleDir, lockFile));
        return fetchTools(lane, project, cas, lockOrNull(lockFile), lenient, true);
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
     * Every tool the lock pins for the module at {@code moduleDir} on this platform — the step,
     * command and packager lanes' Maven artifacts, closures and URL files, the contributed
     * annotation processors' closures, and the files of each
     * closure its plugins resolved for the lock ({@link LockClosures#stage}) — fetched into the CAS
     * and verified as a build fetches them; SDK components are left to their own provisioning.
     * What {@code jk sync} prefetches. Answers the tools' names.
     */
    public static List<String> prefetchTools(JkBuild project, Path moduleDir, Cas cas, Path lockFile)
            throws IOException, InterruptedException {
        Map<String, String> pins = platformPins(moduleDir, lockFile);
        List<PluginContributions.StepDep> lanes = new ArrayList<>();
        for (PluginContributions.StepDep dep : PluginContributions.stepDependencies(project, moduleDir, pins)) {
            if (dep.sdkComponent() == null) lanes.add(dep);
        }
        for (PluginContributions.StepDep dep : PluginContributions.commandDependencies(project, moduleDir, pins)) {
            if (dep.sdkComponent() == null) lanes.add(dep);
        }
        Lockfile lock = lockOrNull(lockFile);
        if (lock != null) {
            lanes.addAll(PluginContributions.processorClosures(
                    project, moduleDir, pins, memberLock(lockFile, moduleDir).classpathModules()));
        }
        List<String> out = new ArrayList<>(
                // Downloaded and verified, not unpacked: the archive is unpacked by the build that reads it.
                fetchTools(lanes, project, cas, lock, false, false).keySet());
        out.addAll(fetchPackagerDependencies(project, moduleDir, cas, lockFile).keySet());
        if (lock != null) {
            out.addAll(LockClosures.stage(
                    project, lockDir(lockFile), moduleDir, cas, lock, memberLock(lockFile, moduleDir)));
            out.addAll(SchemaFiles.prefetch(project, moduleDir, lockDir(lockFile), lock, cas));
        }
        return out;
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
     * Fetch {@code [[contribute.command-dependency]]} tools the same way — the command lane.
     * Only plugin commands read these: a build provisions the step lane alone, so a command-only
     * tool is never fetched by a step or packager and joins no action key.
     */
    public static Map<String, Path> fetchCommandDependencies(
            JkBuild project, Path moduleDir, Cas cas, Path lockFile, boolean lenient)
            throws IOException, InterruptedException {
        List<PluginContributions.StepDep> lane =
                PluginContributions.commandDependencies(project, moduleDir, platformPins(moduleDir, lockFile));
        return fetchTools(lane, project, cas, lockOrNull(lockFile), lenient, true);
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

    /** The {@code [[sdk]]} revision pins of {@code lockFile}, or empty (no lock / none recorded). */
    public static Map<String, String> sdkPins(Path lockFile) {
        return sdkPins(lockOrNull(lockFile));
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
     * Concrete version for a packager/step tool jar.
     *
     * <p><b>A bare version is exact.</b> A tool coordinate in a {@code jk-plugin.toml} is written
     * by the plugin author, not the project, and a literal like {@code 8.5.35} is a deliberate pin
     * — android's r8/aapt2/manifest-merger versions are chosen to match one AGP tools line. Only
     * an explicit {@code ^}/{@code ~} floats, and only then does this touch maven-metadata; an
     * exact spec costs no network at all. This is the opposite of the {@code jk.toml} dependency
     * convention on purpose.
     *
     * <p><b>A float lands on a served release.</b> The newest version the range admits that some
     * repository serves ({@link PlatformBomVersions#resolveServed}): a release Maven Central lists
     * hours before its mirror carries it, while Central refuses this network, is passed over for
     * the one before it, and {@code unserved} is told which and why. An exact version is never
     * replaced.
     */
    static String resolveToolVersion(RepoGroup repos, String module, String versionSpec, Consumer<String> unserved)
            throws IOException, InterruptedException {
        Floated floated = floatVersion(repos, module, versionSpec, pomServed(repos, module, Set.of()));
        if (floated == null)
            return PlatformBomVersions.resolve(repos, group(module), artifact(module), selector(versionSpec));
        if (!floated.served().unserved().isEmpty()) unserved.accept(floated.note());
        return floated.version();
    }

    /**
     * {@code group:artifact:version[:classifier]} where the version segment may float. Bare is
     * exact — see {@link #resolveToolVersion} for why, and for what {@code unserved} is told.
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
     * The production classpath a step sees ({@code In.runtimeClasspath()}): lockfile RUNTIME jars
     * + workspace sibling jars (and their transitive RUNTIME deps). The module's own classes dir
     * is NOT included — the plugin adds {@code exec.classesDir()} itself.
     *
     * <p>{@code cas} is the planner's artifact store, the one {@code resolve-deps} synced into.
     * Every checksummed row of the module's lock, and of each sibling's own lock, must be on disk
     * there; a missing one fails the step naming the row, as the compile classpaths do, so the
     * runtime closure a step or packager ships is never silently short of a jar.
     */
    public static List<Path> productionClasspath(Path projectDir, Cas cas, Path lockFile, JkBuild project)
            throws IOException {
        return closure(
                projectDir, cas, lockFile, project, ClasspathResolver.RUNTIME, WorkspaceClasspath.RUNTIME_SCOPES);
    }

    /**
     * The module's compile classpath as a step body sees it: the lock's COMPILE_MAIN closure
     * ({@code provided} included, runtime-only absent, the siblings' compile closures with it)
     * followed by the workspace siblings' jars, a provided sibling among them — {@link
     * #productionClasspath} over the other scope sets.
     */
    public static List<Path> compileClasspath(Path projectDir, Cas cas, Path lockFile, JkBuild project)
            throws IOException {
        return closure(
                projectDir, cas, lockFile, project, ClasspathResolver.COMPILE_MAIN, WorkspaceClasspath.COMPILE_SCOPES);
    }

    /**
     * The module's lock rows under {@code scopes} — its own and those its siblings pass on — then
     * the siblings' jars, deduplicated in order. The siblings are the edges {@code siblingScopes} names: the compile
     * view reads a provided sibling as Maven's compile classpath holds a {@code provided} jar,
     * the runtime view leaves it to the platform.
     */
    private static List<Path> closure(
            Path projectDir, Cas cas, Path lockFile, JkBuild project, Set<Scope> scopes, Set<Scope> siblingScopes)
            throws IOException {
        List<Path> classpath = new ArrayList<>();
        var resolver = new ClasspathResolver(cas);
        if (Files.exists(lockFile)) {
            classpath.addAll(
                    resolver.classpathFor(memberLock(lockFile, projectDir), scopes, true, project, projectDir));
        }
        WorkspaceClasspath.Result siblings = siblingsOrNone(projectDir, project, siblingScopes);
        for (Path jar : siblings.jars()) {
            if (!classpath.contains(jar)) classpath.add(jar);
        }
        return classpath;
    }

    /** The workspace siblings of {@code projectDir} under {@code scopes}; a module outside any workspace has none. */
    private static WorkspaceClasspath.Result siblingsOrNone(Path projectDir, JkBuild project, Set<Scope> scopes) {
        try {
            return WorkspaceClasspath.resolve(projectDir, project, scopes);
        } catch (IOException | RuntimeException e) {
            Log.debug("productionClasspath: no workspace", e);
            return new WorkspaceClasspath.Result(List.of(), List.of());
        }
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
            String version) {

        public ProdEntry(String fileName, @Nullable Path jar, boolean snapshot, @Nullable Path container) {
            this(fileName, jar, snapshot, container, "", "", "");
        }
    }

    /**
     * The production RUNTIME entries a step sees ({@code In.runtimeEntries()}): lock-ordered
     * artifacts (an AAR rides as its exploded container + classes.jar) followed by workspace
     * sibling artifacts (a sibling that also produced a container artifact — e.g. an [java.android]
     * library's AAR next to its conventional classes jar — rides with that container attached).
     * Lock rows resolve against {@code cas} as in {@link #productionClasspath}: a row that is not
     * on disk fails the step by name instead of leaving the packaged closure.
     */
    public static List<ProdEntry> productionEntries(Path projectDir, Cas cas, Path lockFile, JkBuild project)
            throws IOException {
        List<ProdEntry> out = new ArrayList<>();
        if (Files.exists(lockFile)) {
            var resolver = new ClasspathResolver(cas);
            for (var entry : resolver.entriesFor(
                    memberLock(lockFile, projectDir), ClasspathResolver.RUNTIME, true, project, projectDir)) {
                out.add(lockEntry(entry));
            }
        }
        try {
            var siblings = WorkspaceClasspath.resolve(projectDir, project, Set.of(Scope.EXPORT, Scope.MAIN));
            for (Path jar : siblings.jars()) out.add(siblingEntry(cas, jar));
        } catch (Exception e) {
            /* no workspace — fine */
            Log.debug("ProdEntry: no workspace", e);
        }
        return out;
    }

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

    /** A sibling's jar as an entry, with its AAR's exploded container when it packaged one beside the jar. */
    private static ProdEntry siblingEntry(Cas cas, Path jar) throws IOException {
        String name = jar.getFileName().toString();
        Path aar = jar.resolveSibling(name.substring(0, name.length() - ".jar".length()) + ".aar");
        if (!Files.isRegularFile(aar)) return new ProdEntry(name, Files.isRegularFile(jar) ? jar : null, true, null);
        return new ProdEntry(
                aar.getFileName().toString(),
                Files.isRegularFile(jar) ? jar : null,
                true,
                ExplodedArchives.explodeFile(cas, aar));
    }

    /**
     * The test runtime entries a step sees ({@code In.testRuntimeEntries()}): the lock's test
     * closure in lock order, then the workspace siblings the test scopes reach, an AAR as its
     * exploded container as in {@link #productionEntries}. What the forked
     * test JVM's classpath is made of, as entries with coordinates; the rows resolve against
     * {@code cas} as in {@link #productionEntries}, a row the store lacks left out.
     */
    public static List<ProdEntry> testRuntimeEntries(Path projectDir, Cas cas, Path lockFile, JkBuild project)
            throws IOException {
        List<ProdEntry> out = new ArrayList<>();
        if (Files.exists(lockFile)) {
            var resolver = new ClasspathResolver(cas);
            for (var entry :
                    resolver.testRuntimeEntriesFor(memberLock(lockFile, projectDir), false, project, projectDir)) {
                out.add(lockEntry(entry));
            }
        }
        try {
            var siblings = WorkspaceClasspath.resolve(
                    projectDir, project, Set.of(Scope.EXPORT, Scope.MAIN, Scope.TEST, Scope.TEST_DEV));
            for (Path jar : siblings.siblingClosureJars()) out.add(siblingEntry(cas, jar));
        } catch (Exception e) {
            /* no workspace — fine */
            Log.debug("testRuntimeEntries: no workspace", e);
        }
        return out;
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

    /**
     * The jar a plugin's code hooks fork: first-party plugins name a registered {@link PluginJar};
     * a third-party plugin IS its jar — the [java.plugins]-declared, lock-pinned, SHA-verified jar
     * from the CAS — and it forks only once its {@link #trustKey trust key} is trusted: the engine
     * refuses untrusted third-party code with the {@code jk trust plugin} remediation.
     */
    static Path workerJarFor(ActivePlugin active, Path cache) throws IOException {
        PluginDeclaration declaration = active.declaration();
        if (declaration != null && !"cc.jumpkick".equals(declaration.group())) {
            String stateOverride = System.getProperty("jk.trust.state.dir");
            Path stateDir = stateOverride != null ? Path.of(stateOverride) : JkDirs.state();
            TrustedPlugins trust;
            try {
                trust = TrustedPlugins.load(stateDir);
            } catch (IOException e) {
                trust = null;
            }
            if (trust == null || !trust.isTrusted(trustKey(declaration)))
                throw new IOException(trustRefusal(declaration));
        }
        return workerJarPath(active, cache);
    }

    /**
     * What {@code trusted-plugins.toml} must list for {@code declaration} to fork: the {@code
     * sha256:<hex>} of the jar its row pins, never a name, a group or the alias {@code path:<name>},
     * which would survive a swap of the jar behind it.
     */
    static String trustKey(PluginDeclaration declaration) {
        return "sha256:" + declaration.sha256();
    }

    /** The refusal a fork of an untrusted plugin fails with, naming the one command that trusts it. */
    static String trustRefusal(PluginDeclaration declaration) {
        String what = declaration.isPathPin()
                ? "plugin " + declaration.alias() + " (the jar pinned by path, sha256 " + declaration.sha256() + ")"
                : "plugin " + declaration.coordinateWithVersion();
        return what + " is not trusted to run build code on this machine.\n" + "Trust it first: jk trust plugin "
                + trustKey(declaration);
    }

    /**
     * The worker jar's location with no trust judgement, or {@code null} when it is nowhere on
     * this machine: the describe cache keys on the jar's content before anything forks, and a
     * plugin whose jar is missing simply keys as absent and fails at the fork with the message
     * that names the remedy.
     */
    static @Nullable Path locateWorkerJar(ActivePlugin active, Path cache) {
        try {
            return workerJarPath(active, cache);
        } catch (IOException | RuntimeException absent) {
            return null;
        }
    }

    private static Path workerJarPath(ActivePlugin active, Path cache) throws IOException {
        PluginDeclaration declaration = active.declaration();
        if (declaration != null) {
            return PluginDescriptorOps.jarFor(active.moduleDir(), declaration, cache)
                    .orElseThrow(() -> new IOException(
                            "plugin " + declaration.coordinateWithVersion() + " is not downloaded; run jk sync"));
        }
        // A built-in plugin is the running jk's own copy: the lock's row for it records which jk
        // built last (see FirstPartyPins), it does not choose the bytes.
        if (PluginTableRegistry.isBuiltIn(active.manifest().id())) {
            String worker = code(active).worker();
            PluginJar workerJar = PluginJar.byArtifactId(worker)
                    .orElseThrow(() -> new IllegalStateException(
                            "plugin " + active.manifest().id() + " names unregistered worker " + worker));
            return workerJar.locate(JkStores.storeCas());
        }
        throw new IOException("plugin " + active.manifest().id()
                + " is not declared under [java.plugins]; declare it, or run jk sync");
    }

    /**
     * The SDK floor a pinned third-party plugin forks with: the {@code [[artifact]]} rows its
     * consumer's lock carries under the plugin scope, resolved on this machine. Empty for a
     * first-party or workspace plugin, whose classpath its own POM or the workspace supplies.
     */
    static List<Path> sdkFloor(ActivePlugin active) throws IOException {
        PluginDeclaration declaration = active.declaration();
        if (declaration == null || !PluginSdkFloor.needsFloor(declaration)) return List.of();
        Path lockFile = LockPaths.lockFile(active.moduleDir());
        List<Path> floor = Files.isRegularFile(lockFile)
                ? PluginSdkFloor.classpath(memberLock(lockFile, active.moduleDir()), JkStores.storeCas())
                : List.of();
        if (floor.isEmpty()) {
            throw new IOException("plugin " + active.manifest().id() + ": "
                    + PluginSdkFloor.missing(declaration.coordinate(), PluginSdkFloor.version(active.manifest())));
        }
        return floor;
    }

    /** As {@link #runWorker(ActivePlugin, Path, Path, WorkerEnv, Consumer, Consumer)} with no diagnostic sink. */
    public static List<String> runWorker(
            ActivePlugin active, Path cache, Path spec, WorkerEnv env, @Nullable Consumer<String> onLabel)
            throws IOException, InterruptedException {
        return runWorker(active, cache, spec, env, onLabel, null);
    }

    /**
     * Fork the plugin on the spec and collect its protocol lines. Throws with the plugin's own
     * error message when it reports one (or exits non-zero without reporting). {@code onDiagnostic}
     * receives each {@code diagnostic} reply as it arrives — before the throw, so a failing step's
     * located findings still reach the report.
     */
    public static List<String> runWorker(
            ActivePlugin active,
            Path cache,
            Path spec,
            WorkerEnv env,
            @Nullable Consumer<String> onLabel,
            @Nullable Consumer<String> onDiagnostic)
            throws IOException, InterruptedException {
        List<String> collected = new ArrayList<>();
        @Nullable String[] error = new String[1];
        PluginClient client = new PluginClient(code(active).protocolPrefix())
                .on("label", line -> {
                    if (onLabel != null) onLabel.accept(Jsonl.str(line, "text"));
                })
                .on("error", line -> error[0] = Jsonl.str(line, "message"))
                .on(PluginProtocol.DIAGNOSTIC, line -> {
                    if (onDiagnostic != null) onDiagnostic.accept(line);
                    else collected.add(line);
                })
                .onOther(collected::add);
        WorkerExit exit = fork(active, cache, spec, client, env);
        if (error[0] != null) {
            throw new IOException(error[0]);
        }
        if (exit.code() != 0) {
            throw new IOException(failure(active, exit, client));
        }
        return collected;
    }

    /**
     * Fork the plugin's worker on {@code spec}, dispatching its replies to {@code client}: the
     * worker jar plus the SDK floor its consumer's lock carries ({@link #sdkFloor}), with the
     * worker's own downloads on the run's board. Every fork of a code plugin — describe, step,
     * command — goes through here, so they all launch on one classpath.
     */
    static WorkerExit fork(ActivePlugin active, Path cache, Path spec, PluginClient client, WorkerEnv env)
            throws IOException, InterruptedException {
        Path jar = workerJarFor(active, cache);
        List<String> command = PluginLaunch.javaCommand(jar, spec, code(active).protocolPrefix(), sdkFloor(active));
        try (PluginTransfers ignored = PluginTransfers.relay(client)) {
            return client.run(command, env);
        }
    }

    /**
     * The message for a worker that ended with a non-zero {@code exit} without a protocol error: its
     * fate, then the tail of its output — stderr is merged there, so a worker that died before it
     * spoke (a missing class, a crash in {@code main}) says why.
     */
    static String failure(ActivePlugin active, WorkerExit exit, PluginClient client) {
        List<String> tail = client.tail();
        String detail = tail.isEmpty() ? "" : "\n" + String.join("\n", tail);
        return "plugin worker " + active.manifest().id() + " " + exit.failure("failed (exit " + exit.code() + ")")
                + detail;
    }
}
