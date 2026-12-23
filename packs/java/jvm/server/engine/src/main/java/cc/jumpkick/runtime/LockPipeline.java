// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import static java.util.Objects.requireNonNull;

import cc.jumpkick.androidsdk.AndroidSdk;
import cc.jumpkick.androidsdk.AndroidSdkInstaller;
import cc.jumpkick.builds.ProjectLocks;
import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.JkM2Config;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.WorkspaceLoader;
import cc.jumpkick.config.WorkspaceModules;
import cc.jumpkick.engine.plugin.BuiltInPluginJars;
import cc.jumpkick.groovy.GroovyResolver;
import cc.jumpkick.guard.rules.GuardPacks;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.Log;
import cc.jumpkick.http.Http;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkEnsure;
import cc.jumpkick.jdk.JdkRegistry;
import cc.jumpkick.jdk.ToolchainLockStamp;
import cc.jumpkick.kotlin.KotlinResolver;
import cc.jumpkick.layout.ModuleLayout;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.LockFreshness;
import cc.jumpkick.lock.LockManifestDigest;
import cc.jumpkick.lock.LockNativePin;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.LockRewriteGuard;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileModules;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.RepoSource;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.JkBuild.NativeConfig;
import cc.jumpkick.model.JkVersion;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PluginDeclaration;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.ToolchainSpec;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.model.WorkspaceMerge;
import cc.jumpkick.node.NodeCatalog;
import cc.jumpkick.node.NodePlatform;
import cc.jumpkick.node.NodeResolver;
import cc.jumpkick.node.PackageManagerResolver;
import cc.jumpkick.plugin.manifest.PluginContributions;
import cc.jumpkick.plugin.manifest.PluginDescriptor;
import cc.jumpkick.plugin.manifest.PluginDescriptors;
import cc.jumpkick.repo.ArtifactLocator;
import cc.jumpkick.repo.MavenLayout;
import cc.jumpkick.repo.MavenMetadataCache;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.RepoArtifactResolver;
import cc.jumpkick.repo.RepoArtifactStore;
import cc.jumpkick.repo.RepoCredentialResolver;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.repo.RepoMirrors;
import cc.jumpkick.resolve.ResolveProfile;
import cc.jumpkick.resolver.ConditionalDependencies;
import cc.jumpkick.resolver.LanguageRuntimeInject;
import cc.jumpkick.resolver.LockOrchestrator;
import cc.jumpkick.resolver.ResolveObserver;
import cc.jumpkick.resolver.ResolveProcessCacheControl;
import cc.jumpkick.resolver.VersionSelectors;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.run.TaskContext;
import cc.jumpkick.runtime.base.GuardSuiteLibrary;
import cc.jumpkick.runtime.base.LockMode;
import cc.jumpkick.runtime.base.PluginDescriptorOps;
import cc.jumpkick.runtime.base.ReachabilityMetadata;
import cc.jumpkick.runtime.base.SdkComponents;
import cc.jumpkick.runtime.schema.SchemaPins;
import cc.jumpkick.scala.ScalaResolver;
import cc.jumpkick.task.ToolchainPolicy;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.concurrent.Callable;
import org.jspecify.annotations.Nullable;

/**
 * The one "resolve {@code jk.toml} → write {@code jk-lock.toml}" pipeline. {@code jk lock}, {@code
 * jk update}, {@code jk sync}'s first lock, the pre-build workspace freshen and the stale-manifest
 * auto-lock all run these stages in this order, so no entry point can write a lockfile that another
 * one would not have written:
 *
 * <ol>
 *   <li>{@link #manifestsSha()} — captured <em>before</em> resolving, so a manifest edited
 *       mid-resolution leaves a lock that reads as stale rather than stamping itself fresh.
 *   <li>{@link #resolve} — offline gate, git/path materialization, solve, git provenance stamp,
 *       Kotlin/Scala compiler pins, the {@code [java.native]} reachability-metadata pin, and
 *       {@code [jdk]} / {@code [graal]} toolchain pins.
 *   <li>{@link #pinPlugins} — {@code [[plugin]]} rows and the {@code jk-min} floor.
 *   <li>{@link #pinSdk} — {@code [[sdk]]} rows.
 *   <li>{@link #pinTools} — {@code [[tool]]} rows.
 *   <li>{@link #write} — {@code [[module]]} identity stamp, then the file.
 * </ol>
 *
 * <p>Everything a mode changes lives in {@link LockMode}; the stages themselves do not branch on
 * the caller.
 */
public final class LockPipeline {

    /**
     * Label/tick sink for one pass. Plan steps adapt their {@link TaskContext} through {@link
     * #of(TaskContext)}; the callers that run outside a plan pass {@link #SILENT}.
     */
    public interface Progress {

        /**
         * Discards labels, ticks and notes — for the direct (non-plan) callers. A {@linkplain #warn
         * warning} is still said, as a run notice.
         */
        Progress SILENT = new Progress() {};

        /** Current sub-task label. */
        default void label(String text) {}

        /** Advance the bar by {@code units}. */
        default void tick(int units) {}

        /** Durable free-form line for the view. */
        default void note(String line) {}

        /**
         * A warning the pass has for the user — what a plugin said while the lock asked it for a
         * closure. Outside a plan step there is no report to carry it, so it is a run notice: said
         * once, on the client's stream and the run's verdict.
         */
        default void warn(String code, String message) {
            RunNotices.warnOnce("lock-warning:" + code + "\0" + message, () -> code + ": " + message);
        }
    }

    /** Route labels, ticks and notes to a running plan step. */
    public static Progress of(TaskContext ctx) {
        return new Progress() {
            @Override
            public void label(String text) {
                ctx.label(text);
            }

            @Override
            public void tick(int units) {
                ctx.progress(units);
            }

            @Override
            public void note(String line) {
                ctx.output(line);
            }

            @Override
            public void warn(String code, String message) {
                ctx.warn(code, message);
            }
        };
    }

    /** What an offline pass does with the lock already on disk. */
    private enum OfflineReuse {
        /** {@code jk lock -o}: the pinned graph verbatim, or a hard failure naming what is missing. */
        REQUIRED,
        /** A freshen: reuse the pinned graph when it is entirely local, else solve from the warm store. */
        PREFERRED,
        /** {@code jk update}: floating to latest is the whole point — never reuse. */
        NEVER
    }

    /**
     * The knobs one {@link LockMode} sets, derived by a single exhaustive switch so a mode added
     * later cannot silently inherit another's policy.
     */
    private record Policy(
            OfflineReuse offlineReuse,
            boolean keepPins,
            boolean pinGitRefsFromLock,
            boolean forceRevalidate,
            boolean sources,
            PlatformPolicy platform,
            /**
             * Whether {@code [jdk]} / {@code [graal]} keep the suggestion already on disk across a
             * change of major, and {@code [java.node]} keeps its suggestion at all. A suggestion records
             * what built the lock, so re-locking on a different machine must not quietly rewrite
             * it; without this, {@code jk update} still keeps a JDK suggestion on the major that
             * resolved. Distinct from {@link #keepPins}, which is about reusing the resolved graph.
             */
            boolean keepToolchainSuggestion,
            /** Whether each exact pin reads as a floor the graph may raise (see {@link LockMode.PinFloors}). */
            boolean pinsAsFloors) {}

    private final Path lockDir;
    private final JkBuild effective;
    private final Path cache;
    private final @Nullable URI repoUrl;
    private final List<String> features;
    private final boolean withDefaults;
    private final String jkVersion;
    private final Policy policy;

    /**
     * True once a freshen kept a stale lock as it was because the run is offline and its pins cover
     * the manifests from the local store: {@link #write} then leaves the file unstamped, so the
     * lock still reads stale and the next online build updates it, rather than stamping pins
     * jk.toml may no longer name as fresh.
     */
    private volatile boolean keptStaleOffline;

    /** What the last {@link #resolve} checked its downloads against; {@code NONE} until it ran. */
    private volatile RepoGroup.TrustSummary trust = RepoGroup.TrustSummary.NONE;

    /** The series this resolve belongs to, whose earlier answers it may reuse; {@code null} for a lone lock. */
    private LockOrchestrator.@Nullable Rounds rounds;

    /** Resolve as one of {@code rounds}: see {@link LockOrchestrator#withRounds}. */
    public LockPipeline withRounds(LockOrchestrator.Rounds rounds) {
        this.rounds = rounds;
        return this;
    }

    /**
     * @param lockDir the directory that owns the lockfile — a workspace root for a member, else the
     *     project itself (see {@link LockPlans#lockScope})
     * @param effective the workspace-merged manifest to resolve
     */
    public LockPipeline(
            Path lockDir,
            JkBuild effective,
            Path cache,
            @Nullable URI repoUrl,
            List<String> features,
            boolean withDefaults,
            LockMode mode) {
        this.lockDir = lockDir;
        this.effective = effective;
        this.cache = cache;
        this.repoUrl = repoUrl;
        this.features = List.copyOf(features);
        this.withDefaults = withDefaults;
        // There is exactly one right value; a parameter only let a caller pass the wrong one.
        this.jkVersion = JkVersion.VERSION;
        this.policy = policyFor(mode, effective);
    }

    private static Policy policyFor(LockMode mode, JkBuild effective) {
        return switch (mode) {
            case LockMode.Keep(boolean sources) ->
                new Policy(
                        OfflineReuse.REQUIRED,
                        true,
                        true,
                        false,
                        sources,
                        platformPolicy(effective, null),
                        true,
                        false);
            case LockMode.Latest(boolean sources) ->
                new Policy(
                        OfflineReuse.REQUIRED,
                        false,
                        true,
                        false,
                        sources,
                        platformPolicy(effective, null),
                        true,
                        false);
            case LockMode.Update(String platformOverride) ->
                new Policy(
                        OfflineReuse.NEVER,
                        false,
                        false,
                        true,
                        false,
                        platformPolicy(effective, platformOverride),
                        false,
                        false);
            case LockMode.Freshen ignored ->
                new Policy(
                        OfflineReuse.PREFERRED, true, true, false, false, platformPolicy(effective, null), true, false);
            case LockMode.PinFloors ignored ->
                new Policy(
                        OfflineReuse.NEVER, false, false, false, false, platformPolicy(effective, null), false, true);
        };
    }

    /** CLI {@code --platform} override wins; else {@code [java.resolve] platform} (default enforced). */
    static PlatformPolicy platformPolicy(JkBuild project, @Nullable String override) {
        if (override != null && !override.isBlank()) {
            return PlatformPolicy.parse(override.trim());
        }
        return project != null && project.build() != null ? project.build().platformPolicy() : PlatformPolicy.ENFORCED;
    }

    /** The file this pipeline writes. */
    public Path lockFile() {
        return LockPaths.lockFile(lockDir);
    }

    /** The lock currently on disk for {@code lockDir}, or null when absent or unreadable. */
    public static @Nullable Lockfile readIfPresent(Path lockDir) {
        Path file = LockPaths.lockFile(lockDir);
        if (!Files.exists(file)) return null;
        try {
            return LockfileReader.read(file);
        } catch (Exception unreadable) {
            return null; // resolve fresh
        }
    }

    /** SHA-256 of every {@code jk.toml} feeding this lock. Capture this <em>before</em> resolving. */
    public String manifestsSha() throws IOException {
        return LockManifestDigest.compute(lockDir);
    }

    // ---- stage 2: resolve ----------------------------------------------------

    /**
     * Solve the dependency graph and stamp the tool pins onto it. {@code existing} is the lock this
     * pass will replace (null when there is none); it seeds the keep-pins preferences, immutable git
     * SHAs and the offline gate.
     */
    public Lockfile resolve(@Nullable Lockfile existing, ResolveObserver observer, Progress progress) throws Exception {
        Cas cas = JkStores.storeCas();
        // --force / Session force: drop process resolve memos before any POM/metadata work.
        if (SessionContext.current().config().forceOr(false)) {
            ResolveProcessCacheControl.clearAll();
        }
        Optional<Lockfile> reused = offlineReuse(existing, cas);
        if (reused.isPresent()) {
            progress.tick(reused.get().artifacts().size());
            if (policy.offlineReuse() == OfflineReuse.PREFERRED && LockFreshness.isStale(lockDir, lockFile())) {
                keptStaleOffline = true;
                RunNotices.warnOnce(
                        "lock-stale-offline:" + lockDir,
                        () -> LockFreshness.STALE + ", and it was kept as it is: offline, its pins cover jk.toml's"
                                + " dependencies from the local store but were not checked against it. Run jk lock"
                                + " online to update it");
            }
            return reused.get();
        }

        boolean profile = ResolveProfile.on();
        if (profile) ResolveProfile.reset();
        // The report is logged from the finally: a lock that dies in the solve or the partition pass
        // says where its time went as much as one that finishes.
        ResolveProfile.Phases phases = ResolveProfile.phases();
        try {
            phases.begin(ResolveProfile::phasePrep);
            return resolvePhased(existing, observer, progress, cas, phases);
        } finally {
            phases.end();
            if (profile) Log.info("jk: " + ResolveProfile.report());
        }
    }

    private Lockfile resolvePhased(
            @Nullable Lockfile existing,
            ResolveObserver observer,
            Progress progress,
            Cas cas,
            ResolveProfile.Phases phases)
            throws Exception {
        RepoGroup baseRepos = RepoGroupBuilder.buildFor(effective, repoUrl, cas, BuildEnv.forModule(lockDir));
        Map<String, String> lockedShas = policy.pinGitRefsFromLock() && existing != null
                ? GitSourceResolution.lockedImmutableShas(existing)
                : Map.of();
        // Git- and path-source deps: materialize each into a local file:// repo and rewrite them to
        // exact coordinate pins before the solver runs (git-source-deps.md).
        // One probe-chain registry serves both the JDK walk here and the toolchain
        // stamp below — no second filesystem scan per lock.
        JdkRegistry jdkRegistry = JdkEnsure.sharedRegistry(null, lockDir);
        Path javaHome = JavaHomes.resolveJavaHome(lockDir, jdkRegistry);
        GitSourceResolution.Prepared prep =
                GitSourceResolution.prepare(effective, baseRepos, cas, javaHome, jkVersion, lockedShas);
        PathSourceResolution.Prepared pathPrep =
                PathSourceResolution.prepare(prep.project(), prep.repos(), cas, lockDir, javaHome, jkVersion);

        // Deliberately no Diagnostics.Palette here — the engine emits plain text and the client themes it.
        LockPlans.LockMembers members = LockPlans.lockMembers(lockDir, effective);
        LockOrchestrator orchestrator = new LockOrchestrator(pathPrep.repos())
                .withProjectDir(lockDir)
                .withJdkLevel(ToolchainPolicy.level(0, javaHome))
                .withMembers(members.members())
                .withWorkspaceVersions(members.workspaceVersions())
                .withActivatedFeatures(pathPrep.activatedFeatures())
                .withJvmEnvironment(PluginContributions.jvmEnvironment(pathPrep.project(), lockDir))
                .withPlatformPolicy(policy.platform())
                .withUnmappedPolicy(pathPrep.project().build().unmappedPolicy())
                .withPomRepositories(pathPrep.project().build().pomRepositories())
                .withLockPlatforms(pathPrep.project().build().lockPlatforms())
                .withPinsAsFloors(policy.pinsAsFloors())
                .withConditionalDependencies(conditionalRules(pathPrep.project()));
        if (rounds != null) orchestrator.withRounds(rounds);

        boolean keepPins = policy.keepPins() && existing != null;
        // Compiler pins first: the solve injects each language's stdlib pinned to its compiler.
        LanguageRuntimeInject.ToolVersions tools =
                toolVersions(effective, keepPins ? existing : null, pathPrep.repos(), progress, observer);
        orchestrator.withToolVersions(tools);
        phases.begin(ResolveProfile::phaseResolve);
        Lockfile lock = solve(orchestrator, pathPrep.project(), existing, observer);

        phases.begin(ResolveProfile::phasePost);
        lock = GitSourceResolution.stamp(lock, prep.gitInfoByKey());
        if (tools.kotlin() != null) lock = lock.withKotlin(tools.kotlin());
        if (tools.scala() != null) lock = lock.withScala(tools.scala());
        lock = withNativePin(lock, keepPins ? existing : null, pathPrep.repos(), progress);
        lock = SchemaPins.pin(lock, keepPins ? existing : null, lockDir, modules(members), cas, progress::label);
        // graal() is non-null exactly when [java.native].graal is set or [java.native] turns native-image on,
        // which is what "the project asked for Graal" means.
        lock = Objects.requireNonNull(ToolchainLockStamp.apply(
                lock,
                existing,
                policy.keepToolchainSuggestion(),
                javaHome,
                jdkRegistry,
                pathPrep.project().project().jdkSpec(),
                pathPrep.project()
                        .nativeConfigOpt()
                        .map(NativeConfig::graalSpec)
                        .orElse(ToolchainSpec.NONE),
                pathPrep.project().graal() != null));
        lock = NodeLockStamp.apply(
                lock,
                policy.keepToolchainSuggestion() ? existing : null,
                NodeLockStamp.declared(modules(members)),
                new NodeResolver(new NodeCatalog()),
                new PackageManagerResolver(),
                NodePlatform.host());
        trust = pathPrep.repos().trust();
        return lock;
    }

    /** The conditional dependencies the plugins active in the project or any member declare, as the solve reads them. */
    private List<ConditionalDependencies.Rule> conditionalRules(JkBuild project) {
        List<ConditionalDependencies.Rule> out = new ArrayList<>();
        for (PluginDescriptor.ConditionalDependencies c :
                PluginContributions.conditionalDependencies(project, lockDir)) {
            out.add(new ConditionalDependencies.Rule(c.descriptor(), c.dependencies(), c.condition()));
        }
        return out;
    }

    /** The root and every member, each with inheritance applied. */
    private Map<Path, JkBuild> modules(LockPlans.LockMembers members) {
        Map<Path, JkBuild> out = new LinkedHashMap<>();
        out.put(lockDir, effective);
        for (LockOrchestrator.Member m : members.members()) {
            out.put(lockDir.resolve(m.path()).normalize(), m.manifest());
        }
        return out;
    }

    /** See {@link RepoGroup#trust()}: the verified / unverified-allowed counts and plaintext repositories of the last resolve. */
    public RepoGroup.TrustSummary trust() {
        return trust;
    }

    private Lockfile solve(
            LockOrchestrator orchestrator, JkBuild project, @Nullable Lockfile existing, ResolveObserver observer)
            throws Exception {
        Lockfile lock = resolveGraph(orchestrator, project, existing, observer);
        return policy.sources() ? orchestrator.attachSources(lock) : lock;
    }

    private Lockfile resolveGraph(
            LockOrchestrator orchestrator, JkBuild project, @Nullable Lockfile existing, ResolveObserver observer)
            throws Exception {
        if (policy.keepPins() && existing != null) {
            // Keep-pins pass: soft-prefer the existing pins; the metadata TTL is fine (pins win).
            return orchestrator.lockConservative(project, existing, jkVersion, features, withDefaults, observer);
        }
        // A float moves forward: the lock it replaces is a floor, never a preference.
        Callable<Lockfile> floating =
                () -> orchestrator.lockFloating(project, existing, jkVersion, features, withDefaults, observer);
        if (policy.forceRevalidate()) {
            // Float-to-latest needs current indexes; revalidate past the TTL (conditional GET).
            return MavenMetadataCache.withForceRevalidate(floating);
        }
        // Local maven-metadata within TTL first (default 24h) — do not force-revalidate every
        // lock (conditional GETs still 429 Central on large graphs). Fresh indexes: jk update,
        // or -F / --force (Session force → MavenMetadataCache).
        return floating.call();
    }

    /**
     * The Kotlin, Scala and Groovy compiler pins, resolved before the dependency solve so the
     * injected runtimes can follow them exactly. A freshen carries the pin the lock already holds —
     * bumping the compiler is {@code jk lock}'s job — and otherwise every path resolves it, since a
     * lock written without it loses compiler provisioning. A compiler below its language's floor is
     * pinned at the version jk drives for it, and the lock's notes say so. Groovy has no lock field
     * of its own: its pin is the locked {@code org.apache.groovy:groovy} runtime, so an unpinned
     * Groovy module ({@code null} here) keeps following its platform. jkd's Java pack calls this
     * before its own solve of {@code effective}.
     */
    public static LanguageRuntimeInject.ToolVersions toolVersions(
            JkBuild effective, @Nullable Lockfile pins, RepoGroup repos, Progress progress, ResolveObserver observer) {
        String kotlin = pins != null && pins.kotlin() != null ? pins.kotlin() : resolveKotlinVersion(effective, repos);
        if (kotlin != null && KotlinResolver.belowFloor(kotlin)) {
            observer.onNote(KotlinResolver.floorNote(kotlin));
            kotlin = KotlinResolver.FLOOR_VERSION;
        }
        if (kotlin != null) progress.label("resolved kotlin " + kotlin);
        String scala = pins != null && pins.scala() != null ? pins.scala() : resolveScalaVersion(effective, repos);
        if (scala != null && ScalaResolver.belowFloor(scala)) {
            observer.onNote(ScalaResolver.floorNote(scala));
            scala = ScalaResolver.DEFAULT_VERSION;
        }
        if (scala != null) progress.label("resolved scala " + scala);
        String groovy = resolveGroovyVersion(effective, repos);
        if (groovy != null && GroovyResolver.belowFloor(groovy)) {
            observer.onNote(GroovyResolver.floorNote(groovy));
            groovy = GroovyResolver.DEFAULT_VERSION;
        }
        if (groovy != null) progress.label("resolved groovy " + groovy);
        return new LanguageRuntimeInject.ToolVersions(kotlin, scala, groovy);
    }

    /**
     * The {@code [java.native] metadata-repository} pin: the GraalVM reachability-metadata repository
     * release {@code jk native} will extract.
     *
     * <p>Locked for the same reason a dependency is. The repository decides which third-party
     * reflection, resource and proxy config the image keeps, so a floating selector resolved at
     * build time makes the binary depend on the day it was built. A freshen carries the pin the
     * lock already holds; bumping it is {@code jk lock}'s job.
     *
     * <p>Nothing under the lock owner building a native image means no pin and no fetch — the
     * repository zip is 3.3 MB on the wire and 27 MB unpacked, and a project that never runs
     * {@code native-image} must not pay for either. {@link LockNativePin} owns that question.
     */
    private Lockfile withNativePin(Lockfile lock, @Nullable Lockfile pins, RepoGroup repos, Progress progress) {
        return withNativePin(lockDir, lock, pins, repos, progress);
    }

    /**
     * {@code lock} with the {@code [java.native] metadata-repository} pin for the manifests under {@code
     * lockDir}: {@code pins}' when it holds one, else resolved over {@code repos} when a module
     * there builds a native image; {@code lock} as it is otherwise. jkd's Java pack calls this
     * after its own solve.
     */
    public static Lockfile withNativePin(
            Path lockDir, Lockfile lock, @Nullable Lockfile pins, RepoGroup repos, Progress progress) {
        if (pins != null && pins.nativeMetadata() != null) {
            return lock.withNativeMetadata(pins.nativeMetadata());
        }
        Optional<VersionSelector> declared;
        try {
            declared = LockNativePin.selector(lockDir);
        } catch (IOException e) {
            return lock; // unreadable manifest: the solve above already reported it
        }
        if (declared.isEmpty()) return lock;
        Lockfile.NativeMetadata pin = nativeMetadata(declared.get(), repos);
        if (pin == null) {
            throw new IllegalStateException(
                    "[java.native] metadata-repository `" + declared.get().raw()
                            + "` matches no released version of org.graalvm.buildtools:graalvm-reachability-metadata");
        }
        progress.label("resolved reachability metadata " + pin.version());
        return lock.withNativeMetadata(pin);
    }

    /**
     * The reachability-metadata repository release {@code wanted} takes from {@code repos}, with
     * its digest; null when none can be looked up. What a lock pins, and what an image of a
     * program whose lock pins none is built with.
     */
    public static Lockfile.@Nullable NativeMetadata nativeMetadata(VersionSelector wanted, RepoGroup repos) {
        String version = highestMatch(wanted, repos, ReachabilityMetadata.coordinate("0"));
        return version == null ? null : new Lockfile.NativeMetadata(version, metadataChecksum(repos, version));
    }

    /**
     * SHA-256 of the repository zip, or null when it cannot be fetched. Null is not a failure: the
     * version alone already decides what a build extracts, and refusing to record the pin because
     * the bytes were momentarily out of reach would cost the next native build its metadata
     * entirely — a worse answer than a pin that is verified on the next fetch instead of this one.
     */
    private static @Nullable String metadataChecksum(RepoGroup repos, String version) {
        try {
            Coordinate coord = ReachabilityMetadata.coordinate(version);
            var found = repos.tryFetchArtifact(coord);
            if (found.isEmpty()) return null;
            return "sha256:" + Hashing.sha256Hex(found.get().fetched().cachePath());
        } catch (IOException e) {
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return null;
        }
    }

    // ---- stage 3: [[plugin]] rows -------------------------------------------

    /**
     * Pin every declared plugin jar by sha256 and raise {@code jk-min} to the highest floor the
     * project's configured table plugins demand. Throws when a declared plugin cannot be fetched or
     * its bytes disagree with the declared checksum.
     */
    public Lockfile pinPlugins(Lockfile lock, Progress progress) {
        progress.label("lock plugins");
        Cas cas = JkStores.storeCas();
        RepoGroup repos = RepoGroupBuilder.buildFor(effective, repoUrl, cas, BuildEnv.forModule(lockDir));
        List<Lockfile.PluginEntry> entries = new ArrayList<>();
        List<Lockfile.Artifact> sdkRows = new ArrayList<>();
        for (PluginDeclaration pd : effective.plugins()) {
            progress.label("lock " + pd.coordinate());
            Pinned pinned = pinDeclared(pd, repos, progress);
            entries.add(pinned.entry());
            // A third-party plugin forks with the SDK it compiled against; the floor rides in this
            // lock as [[artifact]] rows the consumer's repositories resolve, like any dependency.
            if (PluginSdkFloor.needsFloor(pd)) {
                try {
                    sdkRows.addAll(PluginSdkFloor.rows(repos, pd, pinned.descriptor(), progress::note));
                } catch (IOException | InterruptedException e) {
                    if (e instanceof InterruptedException)
                        Thread.currentThread().interrupt();
                    throw new IllegalStateException(pd.coordinate() + ": " + e.getMessage(), e);
                }
            }
            progress.tick(1);
        }
        lock = PluginSdkFloor.withRows(lock, sdkRows);
        Set<String> seen = new HashSet<>();
        for (Lockfile.PluginEntry e : entries) seen.add(e.coordinate() + ":" + e.version());
        String floor = lock.jkMin();
        for (BuiltInPluginJars.Located located : BuiltInPluginJars.locatedTablePlugins()) {
            PluginDescriptor d;
            try {
                d = BuiltInPluginJars.describe(located, false);
            } catch (RuntimeException unusable) {
                continue; // garbled, or another plugin's descriptor: engine install skipped it loudly
            }
            // Pin only plugins this project configures. Pinning every located plugin churned each
            // project's lock on every jk version bump and ping-ponged between developers on
            // different jk versions, for plugins the project never forks.
            if (effective.pluginConfig(d.id()).isEmpty()) continue;
            String coord = "cc.jumpkick:" + located.plugin().artifactId();
            if (!seen.add(coord + ":" + JkVersion.VERSION)) continue;
            try {
                entries.add(FirstPartyPins.running(located.plugin(), located.path()));
            } catch (IOException unreadable) {
                continue;
            }
            floor = PluginDescriptors.maxFloor(floor, PluginDescriptors.jkCompatFloor(d.jkCompat()));
        }
        // A guard suite anywhere in the workspace pins the provisioned jk-guards-junit like a built-in
        // plugin: same version, same store. A workspace that builds the library itself pins the module.
        if (hasGuardSuite()) {
            try {
                Lockfile.PluginEntry library = GuardSuiteLibrary.pin(lockDir, cas);
                if (library != null && seen.add(library.coordinate() + ":" + library.version())) {
                    entries.add(library);
                }
            } catch (IOException unreadable) {
                progress.note("note: " + GuardSuiteLibrary.COORDINATE + " could not be hashed; not pinned");
            }
        }
        // Rule packs pin like any fetched artifact: the root jk-guards.toml names them, the lock
        // records the bytes and where they came from, and the loader verifies the bytes on use.
        List<String> packs;
        try {
            packs = GuardPacks.declared(lockDir);
        } catch (IOException e) {
            throw new IllegalStateException(
                    "cannot read " + GuardsPresence.RULES_FILE + " for [guards] extends: " + e.getMessage(), e);
        }
        for (String declared : packs) {
            GuardPacks.Coordinate c = GuardPacks.Coordinate.parse(declared);
            if (c == null) {
                throw new IllegalStateException(
                        "[guards] extends: `" + declared + "` must be an exact group:artifact:version");
            }
            if (!seen.add(c.ga() + ":" + c.version())) continue;
            progress.label("lock pack " + c.gav());
            try {
                PackJar jar = locatePack(c, cas, repos);
                entries.add(Lockfile.PluginEntry.fetched(c.ga(), c.version(), "sha256:" + jar.sha256(), jar.source()));
                // The lock materializes the pack where the loader reads it, so a build after the lock
                // needs neither the repository nor the store to find its rules.
                GuardPacks.unpack(jar.path(), GuardPacks.unpackedDir(lockDir, c), jar.sha256());
            } catch (IOException | InterruptedException e) {
                if (e instanceof InterruptedException) Thread.currentThread().interrupt();
                throw new IllegalStateException("rule pack " + c.gav() + ": " + e.getMessage(), e);
            }
        }
        pinKotlinPlugins(lock, repos, seen, entries, progress);
        return lock.withPlugins(entries).withJkMin(floor);
    }

    /** A rule pack's jar, its digest and the lock {@code source} of the repository it came from. */
    private record PackJar(Path path, String sha256, String source) {}

    /**
     * A rule pack's jar: a first-party pack staged on a first-party shelf (a checkout's {@code
     * jk-local} install, or the official repository's or Central's store) is taken from there;
     * anything else resolves through the project's repositories. A pack no repository serves is
     * refused with what was asked and, for a first-party pack, which version this jk ships with.
     */
    private PackJar locatePack(GuardPacks.Coordinate c, Cas cas, RepoGroup repos)
            throws IOException, InterruptedException {
        String rel = c.group().replace('.', '/') + "/" + c.artifact() + "/" + c.version() + "/" + c.artifact() + "-"
                + c.version() + ".jar";
        if (c.isFirstParty()) {
            for (RepoArtifactStore shelf : RepoArtifactStore.firstParty(cas.root())) {
                Optional<Path> hit = shelf.locate(rel);
                String source = shelf.lockSource();
                if (hit.isPresent() && source != null) {
                    return new PackJar(hit.get(), Hashing.sha256Hex(hit.get()), source);
                }
            }
        }
        RepoGroup.RepoFetched fetched = repos.tryFetchArtifact(Coordinate.of(c.group(), c.artifact(), c.version()))
                .orElseThrow(() -> new IllegalStateException(GuardPacks.unresolvable(c, JkVersion.VERSION)));
        return new PackJar(fetched.fetched().cachePath(), fetched.fetched().sha256(), sourceOf(fetched));
    }

    /** The lock {@code source} of the repository that served {@code hit}: {@code <name>+<url>}. */
    static String sourceOf(RepoGroup.RepoFetched hit) {
        return hit.repo().name() + "+" + hit.repo().baseUrl();
    }

    /**
     * A {@code [[plugin]]} row for every Kotlin compiler plugin jar the root or a member compiles
     * with — declared under {@code [[java.kotlin-plugins]]} or contributed by an installed plugin —
     * pinned by digest like a declared plugin. A coordinate without a version takes the compiler
     * version this lock resolved.
     */
    private void pinKotlinPlugins(
            Lockfile lock, RepoGroup repos, Set<String> seen, List<Lockfile.PluginEntry> entries, Progress progress) {
        for (Map.Entry<Path, JkBuild> module :
                modules(LockPlans.lockMembers(lockDir, effective)).entrySet()) {
            Path dir = module.getKey();
            Lockfile view = dir.equals(lockDir)
                    ? lock
                    : lock.forMember(lockDir.relativize(dir).toString().replace('\\', '/'));
            List<Coordinate> compilerPlugins =
                    new ArrayList<>(PlannerLang.declaredKotlinPlugins(module.getValue(), lock));
            compilerPlugins.addAll(PlannerLang.contributedKotlinPlugins(module.getValue(), dir, view));
            for (Coordinate coord : compilerPlugins) {
                if (!seen.add(coord.module() + ":" + coord.version())) continue;
                progress.label("lock " + coord.toGav());
                try {
                    var fetched = repos.tryFetchArtifact(coord)
                            .orElseThrow(() -> new IllegalStateException("not found in any repo"));
                    entries.add(Lockfile.PluginEntry.fetched(
                            coord.module(),
                            coord.version(),
                            "sha256:" + fetched.fetched().sha256(),
                            sourceOf(fetched)));
                } catch (IOException | InterruptedException | RuntimeException e) {
                    if (e instanceof InterruptedException)
                        Thread.currentThread().interrupt();
                    throw new IllegalStateException(
                            "Kotlin compiler plugin " + coord.toGav() + ": " + e.getMessage(), e);
                }
            }
        }
    }

    private boolean hasGuardSuite() {
        List<Path> dirs = new ArrayList<>();
        dirs.add(lockDir);
        dirs.addAll(WorkspaceModules.memberDirs(lockDir, effective));
        for (Path d : dirs) {
            if (Files.isDirectory(d) && TestSuites.hasGuardSuite(d, ModuleLayout.isCompact(d))) return true;
        }
        return false;
    }

    /** A declared plugin's lock row and the descriptor its jar carries (null: not a build plugin). */
    private record Pinned(
            Lockfile.PluginEntry entry, @Nullable PluginDescriptor descriptor) {}

    private Pinned pinDeclared(PluginDeclaration pd, RepoGroup repos, Progress progress) {
        String hex;
        Path jarPath;
        String source = null;
        try {
            if (pd.isPathPin()) {
                jarPath = resolvePluginPath(pd.path());
                if (!Files.isRegularFile(jarPath)) {
                    throw new IllegalStateException("java.plugins." + pd.alias() + " path `" + pd.path()
                            + "` is not a readable file (" + jarPath + ")");
                }
                // A path pin has no repository to sync from: the lock has the file in hand, so its
                // bytes enter the store here, where the worker fork reads them
                // (PluginDescriptorOps.jarFor), and the hash checked is the one they are stored
                // under; `jk sync` copies them again from the declared path.
                hex = JkStores.storeCas().putFile(jarPath).sha256();
                requireSha(pd, hex, "file is", jarPath.toString());
            } else {
                Coordinate coord = Coordinate.of(pd.group(), pd.name(), pd.version());
                var fetched = repos.tryFetchArtifact(coord)
                        .orElseThrow(
                                () -> new IllegalStateException(pd.coordinateWithVersion() + " not found in any repo"));
                hex = fetched.fetched().sha256();
                requireSha(pd, hex, "resolved jar is", pd.coordinateWithVersion());
                jarPath = fetched.fetched().cachePath();
                source = sourceOf(fetched);
                // Sibling POM for worker classpath reconstruction.
                repos.tryFetchArtifact(new Coordinate(coord.group(), coord.artifact(), coord.version(), null, "pom"));
            }
        } catch (Exception e) {
            throw new IllegalStateException(pd.coordinate() + ": " + e.getMessage(), e);
        }
        PluginDescriptor descriptor = null;
        try {
            descriptor = PluginDescriptorOps.materialize(lockDir, hex, jarPath, pd.coordinate());
        } catch (IOException noDescriptor) {
            progress.note("note: " + pd.coordinate() + " has no jk-plugin.toml, so it owns no jk.toml table");
        }
        return new Pinned(
                new Lockfile.PluginEntry(pd.coordinate(), pd.version(), "sha256:" + hex, null, source), descriptor);
    }

    private static void requireSha(PluginDeclaration pd, String hex, String subject, String where) {
        if (!hex.equals(pd.sha256())) {
            throw new IllegalStateException("java.plugins." + pd.alias() + " sha256 mismatch: declared " + pd.sha256()
                    + " but " + subject + " " + hex + " (" + where + ")");
        }
    }

    /** Resolve a plugin path relative to the lock directory (or absolute). */
    private Path resolvePluginPath(@Nullable String raw) {
        Path p = Path.of(raw);
        return p.isAbsolute() ? p.normalize() : lockDir.resolve(p).normalize();
    }

    // ---- stage 4: [[sdk]] rows ----------------------------------------------

    /**
     * Pin every sdk-component a plugin contributes — the step lane and the command lane alike, an
     * offline command needs its pin exactly like a step does: the installed on-disk revision, else
     * the feed's stable revision when it is reachable. Unreachable components are left unpinned
     * rather than guessed.
     */
    public Lockfile pinSdk(Lockfile lock, Progress progress) {
        LinkedHashSet<String> components = new LinkedHashSet<>();
        try {
            Map<String, String> platformPins = lock.platformPins();
            for (var lane : List.of(
                    PluginContributions.stepDependencies(effective, lockDir, platformPins),
                    PluginContributions.commandDependencies(effective, lockDir, platformPins))) {
                for (var sd : lane) {
                    if (sd.sdkComponent() != null && !"root".equals(sd.sdkComponent())) {
                        components.add(sd.sdkComponent());
                    }
                }
            }
        } catch (RuntimeException e) {
            // no plugin tables / no contributions — nothing to pin
            Log.debug("pinSdk: no plugin tables / no contributions", e);
        }
        if (components.isEmpty()) return lock;
        progress.label("pin sdk components");
        List<Lockfile.SdkEntry> entries = new ArrayList<>();
        for (String component : components) {
            String revision = SdkComponents.installedRevision(component);
            if (revision == null) revision = feedRevision(component);
            if (revision != null) entries.add(new Lockfile.SdkEntry(component, revision));
        }
        return lock.withSdk(entries);
    }

    // ---- stage 4b: [[tool]] rows ---------------------------------------------

    /**
     * {@code [[tool]]} rows for every plugin tool the root or a member fetches ({@link
     * ToolPins#pin}), then for every closure an active plugin resolves for the lock ({@link
     * LockClosures#pin}), which reads the tools it runs on from the rows just pinned.
     */
    public Lockfile pinTools(Lockfile lock, Progress progress) {
        Lockfile previous = policy.keepPins() ? readIfPresent(lockDir) : null;
        Map<Path, JkBuild> modules = modules(LockPlans.lockMembers(lockDir, effective));
        Lockfile tools = ToolPins.pin(lock, previous, lockDir, modules, repoUrl, progress);
        return LockClosures.pin(tools, previous, lockDir, modules, repoUrl, cache, progress);
    }

    private static @Nullable String feedRevision(String component) {
        try {
            var feedComponent =
                    new AndroidSdkInstaller(AndroidSdk.resolve()).feed().find(component);
            return feedComponent != null ? feedComponent.revision() : null;
        } catch (Exception offline) {
            return null; // feed unreachable — leave unpinned rather than guess
        }
    }

    // ---- stage 5: write ------------------------------------------------------

    /**
     * Refuse when the lock on disk was written by a newer jk than this one, unless the session is
     * forced ({@code jk lock -F}). Plans call it before the resolve so the refusal costs
     * nothing; {@link #write} calls it again as the choke point every entry shares.
     */
    public void refuseOlderWriter() {
        LockRewriteGuard.refuseUnlessForced(lockFile(), SessionContext.current().force());
    }

    /**
     * Freeze resolved first-party project identity, then write. Returns the lock as written, including
     * the project id the file records — the in-memory lock a resolve just built does not carry it, and
     * the missing-package hint keys the previous lock by that id.
     */
    public Lockfile write(Lockfile lock, String manifestsSha) throws IOException {
        if (keptStaleOffline) return lock;
        refuseOlderWriter();
        Lockfile stamped = LockfileModules.stamp(lock, lockDir);
        Path file = lockFile();
        if (Files.isRegularFile(file)) {
            try {
                Lockfile disk = LockfileReader.read(file);
                if ((stamped.projectId() == null || stamped.projectId().isBlank())
                        && disk.projectId() != null
                        && !disk.projectId().isBlank()) {
                    stamped = stamped.withProjectId(disk.projectId());
                }
                LockHistory.keep(lockDir, disk, stamped);
            } catch (Exception unreadable) {
                Log.debug("write: previous lock", unreadable);
            }
        }
        return ProjectLocks.write(stamped, file, manifestsSha);
    }

    /** Every stage, for the callers that do not split the pipeline across plan steps. */
    public Lockfile run(@Nullable Lockfile existing, ResolveObserver observer, Progress progress) throws Exception {
        refuseOlderWriter();
        String manifestsSha = manifestsSha();
        Lockfile lock = resolve(existing, observer, progress);
        lock = pinPlugins(lock, progress);
        lock = pinSdk(lock, progress);
        lock = pinTools(lock, progress);
        return write(lock, manifestsSha);
    }

    // ---- offline gate --------------------------------------------------------

    private Optional<Lockfile> offlineReuse(@Nullable Lockfile existing, Cas cas) {
        if (existing == null || !SessionContext.current().offline()) return Optional.empty();
        return switch (policy.offlineReuse()) {
            case NEVER -> Optional.empty();
            case REQUIRED -> {
                requireOfflineSatisfiable(existing, cas);
                yield Optional.of(existing);
            }
            case PREFERRED -> {
                try {
                    requireOfflineSatisfiable(existing, cas);
                    yield Optional.of(existing);
                } catch (RuntimeException notFullyLocal) {
                    yield Optional.empty(); // solve from the warm store instead
                }
            }
        };
    }

    /** Throw if {@code lock} can't be honored entirely from the local store while offline. */
    private void requireOfflineSatisfiable(Lockfile lock, Cas cas) {
        Set<String> locked = new HashSet<>();
        for (Lockfile.Artifact pkg : lock.artifacts()) {
            // Index package key and GA — declared deps use GA; lock rows use g:a:type:classifier.
            locked.add(pkg.name());
            locked.add(pkg.packageKey());
            try {
                if (PackageId.isMavenPackageKey(pkg.name())) {
                    locked.add(PackageId.parse(pkg.name()).ga());
                }
            } catch (RuntimeException e) {
                // non-Maven lock name
                Log.debug("requireOfflineSatisfiable: non-Maven lock name", e);
            }
        }
        for (var entry : effective.dependencies().byScope().entrySet()) {
            if (entry.getKey() == Scope.PLATFORM || entry.getKey() == Scope.MANAGED) continue;
            for (var dep : entry.getValue()) {
                if (!locked.contains(dep.module())) {
                    throw new IllegalStateException(
                            "offline: " + dep.module() + " is not in jk-lock.toml; run jk lock online first");
                }
            }
        }
        ArtifactLocator locator = offlineLocator(lock, cas);
        LocalRepositories local = new LocalRepositories(cas);
        for (Lockfile.Artifact pkg : lock.artifacts()) {
            String checksum = pkg.checksum();
            if (checksum == null) {
                // Nothing to materialize for a row without a file by design. A checksum-less row
                // that names no such file pins a jar nobody fetched; the compile classpath fails
                // on it by name, so here it is only noted.
                if (!pkg.pomOnly()) {
                    Log.info("jk: note: lock row " + pkg.name() + "@" + pkg.version()
                            + " pins no checksum and names no POM-only file — offline check skipped it");
                }
                continue;
            }
            String hex = checksum.startsWith("sha256:") ? checksum.substring("sha256:".length()) : checksum;
            if (locator.locate(pkg).isEmpty() && !local.serve(pkg, hex)) {
                throw new IllegalStateException("offline: " + pkg.name() + ":" + pkg.version()
                        + " is not downloaded; run jk sync online first"
                        + mirrorMismatchHint(cas, pkg, hex));
            }
        }
    }

    /** The repository set used by the workspace lock, in declaration order. */
    public static RepoGroup repositoriesForLock(JkBuild project, Path dir, @Nullable URI overrideUrl, Cas cas)
            throws IOException {
        if (overrideUrl == null && project.isWorkspaceRoot()) {
            project = project.withRepositories(WorkspaceMerge.joinRepositories(
                    project, WorkspaceLoader.loadModules(dir, project).values()));
        }
        return RepoGroupBuilder.buildFor(project, overrideUrl, cas, BuildEnv.forModule(dir));
    }

    /** Fetch a named lock source with the module's repository settings and store policy. */
    public static Optional<RepoGroup.RepoFetched> fetchLocked(
            RepoGroup repos,
            Coordinate coord,
            String sha256,
            @Nullable String source,
            Cas cas,
            boolean m2integration,
            Path dir)
            throws IOException, InterruptedException {
        if (source == null || RepoSource.parse(source).name() == null) return repos.tryFetchArtifact(coord, sha256);
        MavenRepo origin = RepoMirrors.lockedSource(
                source,
                repos.repos(),
                new Http(),
                cas,
                RepoCredentialResolver.withEnv(BuildEnv.forModule(dir)),
                m2integration);
        return repos.tryFetchPinned(coord, sha256, origin, () -> false);
    }

    /**
     * The project's repositories that offline still reads, those on this machine's disk ({@link
     * MavenRepo#local}): a locked artifact the store lacks is fetched from one of them, under its
     * pin, before the offline gate calls it missing. The group is built on the first miss only.
     */
    private final class LocalRepositories {
        private final Cas cas;
        private @Nullable RepoGroup group;
        private boolean any = true;

        LocalRepositories(Cas cas) {
            this.cas = cas;
        }

        /** True once {@code pkg}'s pinned bytes are in the store, fetched from a local repository. */
        boolean serve(Lockfile.Artifact pkg, String sha256Hex) {
            if (!any || pkg.name().indexOf(':') < 0) return false;
            try {
                RepoGroup repos = group;
                if (repos == null) {
                    repos = RepoGroupBuilder.buildFor(effective, repoUrl, cas, BuildEnv.forModule(lockDir));
                    group = repos;
                    RepoGroup built = repos;
                    any = repos.repos().stream().anyMatch(r -> r.local() && !built.isLocalInstall(r));
                    if (!any) return false;
                }
                return fetchLocked(
                                repos,
                                pkg.coordinate(),
                                sha256Hex,
                                pkg.source(),
                                cas,
                                effective.project().m2integration(),
                                lockDir)
                        .isPresent();
            } catch (IOException | RuntimeException e) {
                Log.debug("offline gate: no local repository serves " + pkg.name() + ":" + pkg.version(), e);
                return false;
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return false;
            }
        }
    }

    /**
     * The locator the compile classpath itself will use: {@code repos/<origin>/}, fed from the
     * Maven local repository when integration is on and no locked module opted out. The offline
     * gate has to answer the question the build will ask, and a dependency jar is never a CAS blob.
     */
    private static ArtifactLocator offlineLocator(Lockfile lock, Cas cas) {
        boolean m2 = JkM2Config.resolve().integration()
                && lock.modules().stream().noneMatch(m -> Boolean.FALSE.equals(m.m2integration()));
        return new ArtifactLocator(cas.root(), m2);
    }

    /**
     * Extra diagnosis for the offline miss above: when the mirror <em>does</em> hold this coordinate
     * but under different bytes than the lock pins, "isn't cached" is misleading — the artifact is
     * right there, it simply is not the one the lockfile named. Say so and name the escape hatch,
     * since `jk sync` alone will not resolve a first-write-wins mirror entry.
     *
     * @return a clause to append to the message, or "" when the mirror has nothing to say
     */
    private static String mirrorMismatchHint(Cas cas, Lockfile.Artifact pkg, String lockedHex) {
        try {
            if (pkg.name().indexOf(':') < 0) return "";
            String repoName = RepoArtifactResolver.repoName(pkg.source());
            if (repoName == null || !RepoArtifactResolver.isNamedRemote(repoName)) return "";
            String m2Path = MavenLayout.artifactPath(pkg.coordinate());
            String stored = RepoArtifactStore.forSource(cas.root(), pkg.source())
                    .storedSha256(m2Path)
                    .orElse(null);
            if (stored == null || stored.equalsIgnoreCase(lockedHex)) return "";
            return "\n  the " + repoName + " copy is sha256 " + shortSha(stored) + ", the lock pins "
                    + shortSha(lockedHex) + "; online, jk repo refresh " + pkg.coordinate() + " drops it";
        } catch (RuntimeException e) {
            return ""; // diagnosis is a nicety — never let it replace the real error
        }
    }

    private static String shortSha(String hex) {
        return hex == null || hex.length() <= 12 ? String.valueOf(hex) : hex.substring(0, 12);
    }

    // ---- tool pins -----------------------------------------------------------

    /**
     * Resolve the project's {@code kotlin} version selector to a concrete Kotlin compiler release.
     * Returns null for a Java project or when resolution can't complete.
     */
    static @Nullable String resolveKotlinVersion(JkBuild effective, RepoGroup repos) {
        VersionSelector kotlin = effective.project().kotlin();
        if (kotlin == null) return null;
        return highestMatch(kotlin, repos, Coordinate.of("org.jetbrains.kotlin", "kotlin-compiler-embeddable", "any"));
    }

    /**
     * Resolve the project's {@code groovy} version selector to a concrete Groovy release. Returns
     * null for a project that declares none — its runtime follows the platform or the default line
     * — or when resolution can't complete.
     */
    static @Nullable String resolveGroovyVersion(JkBuild effective, RepoGroup repos) {
        VersionSelector groovy = effective.project().groovy();
        if (groovy == null) return null;
        return highestMatch(groovy, repos, Coordinate.of("org.apache.groovy", "groovy", "any"));
    }

    /**
     * Resolve the project's {@code scala} version selector to a concrete Scala 3 compiler release.
     * Returns null for a non-Scala project or when resolution can't complete.
     */
    public static @Nullable String resolveScalaVersion(JkBuild effective, @Nullable RepoGroup repos) {
        VersionSelector scala = effective.project().scala();
        if (scala == null) return null;
        return highestMatch(scala, repos, Coordinate.of("org.scala-lang", "scala3-compiler_3", "any"));
    }

    private static @Nullable String highestMatch(
            VersionSelector selector, @Nullable RepoGroup repos, Coordinate coord) {
        if (selector instanceof VersionSelector.Exact exact) {
            return exact.version();
        }
        requireNonNull(repos, () -> "a floating selector needs the catalog: " + selector);
        List<String> available;
        try {
            available = repos.availableVersions(coord);
        } catch (IOException e) {
            return null;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return null;
        }
        return pickVersion(VersionSelectors.toVersionSet(selector), available);
    }

    /** Highest stable match in {@code available}; falls back to any matching version. */
    public static @Nullable String pickVersion(VersionSet set, List<String> available) {
        return available.stream()
                .filter(set::contains)
                .filter(Versions::isStable)
                .max(Versions::compare)
                .or(() -> available.stream().filter(set::contains).max(Versions::compare))
                .orElse(null);
    }
}
