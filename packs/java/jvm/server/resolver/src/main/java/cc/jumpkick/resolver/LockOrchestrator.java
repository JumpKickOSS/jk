// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.cache.LockTimings;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.Platform;
import cc.jumpkick.http.CentralMirror;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolve.ResolveProfile;
import java.io.IOException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.EnumMap;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import java.util.function.Function;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * End-to-end lock: {@link JkBuild} → three independent scope solves (main / test / processor) →
 * downloads → {@link Lockfile}. Same module at different versions gets multiple artifact rows;
 * classpaths filter by scope.
 */
public final class LockOrchestrator {

    private final RepoGroup repos;
    private final @Nullable Resolver resolverOverride;
    private LockProgress.Timings timings = LockTimings::record;

    /**
     * {@code org.gradle.jvm.environment} for KMP variant selection ({@code "android"} for Android
     * projects, else standard-jvm). Set via {@link #withJvmEnvironment}.
     */
    private String jvmEnvironment = "standard-jvm";

    /** Consuming project directory — language-runtime inference reads its source trees. */
    private @Nullable Path projectDir;

    /** Cross-package features activated per library module, recorded on that library's row. */
    private Map<String, List<String>> activatedFeatures = Map.of();

    private LanguageRuntimeInject.ToolVersions toolVersions = LanguageRuntimeInject.ToolVersions.NONE;

    /** BOM pin policy; default {@link PlatformPolicy#ENFORCED}. */
    private PlatformPolicy platformPolicy = PlatformPolicy.ENFORCED;

    /** Unmapped-fill policy; default {@link cc.jumpkick.model.UnmappedPolicy#MEDIATE}. */
    private UnmappedPolicy unmappedPolicy = UnmappedPolicy.MEDIATE;

    private PomRepositoriesPolicy pomRepositories = PomRepositoriesPolicy.USE;

    /** The platforms the lock covers; see {@link #withLockPlatforms}. */
    private List<Platform> lockPlatforms = Platform.ALL;

    /** Whether each root's exact pin reads as a floor the graph may raise; see {@link #withPinsAsFloors}. */
    private boolean pinsAsFloors;

    /** The {@code group:artifact}s a standalone solve holds only through a sibling; see {@link #withCarriedFloors}. */
    private Set<String> carriedFloors = Set.of();

    /** The conditional dependencies the active plugins declare; see {@link #withConditionalDependencies}. */
    private List<ConditionalDependencies.Rule> conditionalRules = List.of();

    /** The workspace members behind a merged manifest, each with its own effective manifest. */
    private List<Member> members = List.of();

    /**
     * The {@code group:artifact}s whose version is the workspace's own: the root's declarations and
     * its {@code [workspace.java.dependencies]}. A member's exact pin on any other module is that member's.
     */
    private Set<String> workspaceVersions = Set.of();

    /** The {@code group:artifact} coordinates the workspace builds, each at its member's version. */
    private Map<String, String> workspaceModules = Map.of();

    /** Sibling members' coordinates a lone member's solve takes from the workspace; see {@link #withSiblingModules}. */
    private Map<String, String> siblingModules = Map.of();

    /** How a lock's member solves overlap; {@code null} sizes them from this JVM when the pass starts. */
    private @Nullable MemberSolves memberSolves;

    /** What the previous solve of a series left for this one to reuse; {@code null} for a lone lock. */
    private @Nullable Rounds rounds;

    /** The feature version of the JDK the modules build and run on, for a lock no module declares a {@code java} for. */
    private int jdkLevel = Runtime.version().feature();

    /** URL → the repository a dependency POM declared during {@link #lock}, with the policy the POM wrote. */
    private final Map<String, Pom.Repository> declaredRepositories = new ConcurrentHashMap<>();

    /**
     * One workspace member as the lock sees it: its {@code [[module]]} path and its manifest with
     * workspace placeholders resolved, sibling externals and platform tables folded in. {@code
     * carried} names the {@code group:artifact}s it holds only through a sibling: a pin on one is
     * the sibling's, so the member's own solve reads it as a floor.
     */
    public record Member(String path, JkBuild manifest, Set<String> carried) {
        public Member {
            Objects.requireNonNull(path, "path");
            Objects.requireNonNull(manifest, "manifest");
            carried = Set.copyOf(carried);
        }

        public Member(String path, JkBuild manifest) {
            this(path, manifest, Set.of());
        }
    }

    /**
     * The members of the workspace {@code project} merges; empty for a standalone project. A member
     * the merged answer cannot serve is solved on its own and its rows carry {@code members}.
     */
    public LockOrchestrator withMembers(List<Member> members) {
        this.members = members == null ? List.of() : List.copyOf(members);
        return this;
    }

    /**
     * The workspace members a lone member's solve reaches over its workspace dependencies (main and
     * test), as {@code group:artifact} → that member's own version: a POM edge onto one of them is
     * served by the sibling, as Maven's reactor and Gradle's project substitution serve it, in the
     * main and test graphs (not the processor path). guava-tests reaches the member guava through
     * guava-testlib, and Truth and Caliper ask for a published Guava: without this the published jar
     * sat on the test classpath behind the member's classes.
     */
    public LockOrchestrator withSiblingModules(Map<String, String> modules) {
        this.siblingModules = modules == null ? Map.of() : Map.copyOf(modules);
        return this;
    }

    /**
     * The modules whose version is the workspace's own rather than one member's: the root's
     * declarations and its {@code [workspace.java.dependencies]}, as {@code group:artifact}.
     */
    public LockOrchestrator withWorkspaceVersions(Set<String> modules) {
        this.workspaceVersions = modules == null ? Set.of() : Set.copyOf(modules);
        return this;
    }

    /**
     * The feature version of the JDK the modules build and run on: the {@code java} level Gradle
     * variants are chosen for when no module declares one. Unset, the engine's own JDK.
     */
    public LockOrchestrator withJdkLevel(int level) {
        if (level > 0) this.jdkLevel = level;
        return this;
    }

    /** The compiler versions this lock pins; the injected stdlibs follow them exactly. */
    public LockOrchestrator withToolVersions(LanguageRuntimeInject.ToolVersions tools) {
        this.toolVersions = tools == null ? LanguageRuntimeInject.ToolVersions.NONE : tools;
        return this;
    }

    /**
     * Follow the conditional dependencies {@code rules} name: each module whose jar declares one
     * brings it into the main or test graph when its condition holds there ({@link
     * ConditionalDependencies}).
     */
    public LockOrchestrator withConditionalDependencies(List<ConditionalDependencies.Rule> rules) {
        this.conditionalRules = rules == null ? List.of() : List.copyOf(rules);
        return this;
    }

    public LockOrchestrator withProjectDir(Path projectDir) {
        this.projectDir = projectDir;
        return this;
    }

    /** The features the consumer activated on each path library, keyed by the module its row carries. */
    /**
     * Solve as one of a series over the same workspace: a member whose solve inputs equal the
     * previous solve's reuses that answer, and the merged solve is reused when {@code rounds} says so.
     */
    public LockOrchestrator withRounds(Rounds rounds) {
        this.rounds = rounds;
        return this;
    }

    /**
     * What one series of solves over a workspace carries from a solve to the next: each member's
     * answer with the inputs it was solved from, and the merged solve. The solver is deterministic
     * and a series reads one repository state, so equal inputs give the answer a re-solve would.
     * The import's probe rounds are such a series; a lock is a series of one.
     */
    public static final class Rounds {
        private final boolean reuse;
        private final Map<String, Remembered> members = new ConcurrentHashMap<>();
        private @Nullable Merged merged;
        private boolean reuseMerged;
        private final AtomicInteger memberSolves = new AtomicInteger();
        private final AtomicInteger memberReuses = new AtomicInteger();
        private final AtomicInteger mergedSolves = new AtomicInteger();
        private final AtomicLong reads = new AtomicLong();

        private record Remembered(MemberInputs inputs, MemberPartitions.MemberSolve solve) {}

        public Rounds() {
            this(true);
        }

        private Rounds(boolean reuse) {
            this.reuse = reuse;
        }

        /** A series that counts its solves but reuses nothing: every solve runs in full. */
        public static Rounds solvingEverything() {
            return new Rounds(false);
        }

        /**
         * Whether the next solve reuses this one's merged solve: true only when the caller knows the
         * merged manifest's changes cannot move its graph.
         */
        public void reuseMergedNext(boolean reuse) {
            this.reuseMerged = reuse;
        }

        /** Member solves run since the last {@link #resetCounts}; a reused answer is not one. */
        public int memberSolves() {
            return memberSolves.get();
        }

        /** Member answers reused since the last {@link #resetCounts}. */
        public int memberReuses() {
            return memberReuses.get();
        }

        /** Merged solves run since the last {@link #resetCounts}. */
        public int mergedSolves() {
            return mergedSolves.get();
        }

        /** Catalog and POM reads the solves completed since the last {@link #resetCounts}, speculative ones included. */
        public long reads() {
            return reads.get();
        }

        public void resetCounts() {
            memberSolves.set(0);
            memberReuses.set(0);
            mergedSolves.set(0);
            reads.set(0);
        }

        void read(long count) {
            reads.addAndGet(count);
        }

        @Nullable
        Merged merged() {
            return reuse && reuseMerged ? merged : null;
        }

        void solvedMerged(Merged solved) {
            merged = solved;
            mergedSolves.incrementAndGet();
        }

        MemberPartitions.@Nullable MemberSolve prior(String member, MemberInputs inputs) {
            Remembered r = reuse ? members.get(member) : null;
            if (r == null || !r.inputs().equals(inputs)) return null;
            memberReuses.incrementAndGet();
            return r.solve();
        }

        void solvedMember(String member, MemberInputs inputs, MemberPartitions.MemberSolve solve) {
            members.put(member, new Remembered(inputs, solve));
            memberSolves.incrementAndGet();
        }
    }

    /** Everything one member's own solve reads besides the repositories and the merged answer. */
    record MemberInputs(
            JkBuild manifest,
            List<String> features,
            Map<String, String> prefs,
            Map<String, String> floors,
            Set<String> unshared,
            Set<String> carried,
            int javaLevel) {
        MemberInputs {
            features = List.copyOf(features);
            prefs = Map.copyOf(prefs);
            floors = Map.copyOf(floors);
            unshared = Set.copyOf(unshared);
            carried = Set.copyOf(carried);
        }
    }

    /** The merged manifest's solve and the rows assembled from it. */
    record Merged(Solve union, Lockfile lockfile) {}

    /** Member solves overlap as {@code solves} allows instead of as this JVM's heap does. */
    LockOrchestrator withMemberSolves(MemberSolves solves) {
        this.memberSolves = solves;
        return this;
    }

    public LockOrchestrator withActivatedFeatures(Map<String, List<String>> activatedFeatures) {
        this.activatedFeatures = activatedFeatures == null ? Map.of() : Map.copyOf(activatedFeatures);
        return this;
    }

    /** Platform BOM edge policy (see {@link PlatformPolicy}). */
    public LockOrchestrator withPlatformPolicy(PlatformPolicy policy) {
        if (policy != null) this.platformPolicy = policy;
        return this;
    }

    /** Unmapped-fill policy under a platform (see {@link cc.jumpkick.model.UnmappedPolicy}). */
    public LockOrchestrator withUnmappedPolicy(UnmappedPolicy policy) {
        if (policy != null) this.unmappedPolicy = policy;
        return this;
    }

    /** Whether repositories a dependency's POM declares are consulted (see {@link PomRepositoriesPolicy}). */
    public LockOrchestrator withPomRepositories(PomRepositoriesPolicy policy) {
        if (policy != null) this.pomRepositories = policy;
        return this;
    }

    /**
     * The platforms the lock covers ({@link Platform#ALL} unless the manifest narrows them): a
     * dependency whose classifier a POM spells with a platform property locks one row per platform's
     * artifact, each marked with the platforms that take it.
     */
    public LockOrchestrator withLockPlatforms(List<Platform> platforms) {
        if (!platforms.isEmpty()) this.lockPlatforms = List.copyOf(platforms);
        return this;
    }

    /**
     * Read every root's exact pin as a floor: the graph raises a pin a parent needs higher to
     * the highest declared floor, and the lock records the raised version. The import's probe solve; a
     * project's own lock keeps its pins exact.
     */
    public LockOrchestrator withPinsAsFloors(boolean floors) {
        this.pinsAsFloors = floors;
        return this;
    }

    /**
     * Read the exact pins on {@code carried} as floors: a member solved on its own (jkd's
     * workspace, member by member) holds them only because a sibling declares them, and a pin a
     * sibling carries is the sibling's, an ordinary transitive version in this member's graph that
     * a higher edge raises, as the workspace's member solve reads {@link Member#carried} (and as
     * a published sibling's POM edge would be read).
     */
    public LockOrchestrator withCarriedFloors(Set<String> carried) {
        this.carriedFloors = Set.copyOf(carried);
        return this;
    }

    public PlatformPolicy platformPolicy() {
        return platformPolicy;
    }

    public LockOrchestrator(MavenRepo repo) {
        this(RepoGroup.of(repo));
    }

    public LockOrchestrator(RepoGroup repos) {
        this.repos = Objects.requireNonNull(repos, "repos");
        this.resolverOverride = null;
    }

    /** Test seam: lets tests inject a different resolver (e.g. NaiveResolver). */
    LockOrchestrator(RepoGroup repos, Resolver resolver) {
        this.repos = Objects.requireNonNull(repos, "repos");
        this.resolverOverride = Objects.requireNonNull(resolver, "resolver");
    }

    /** Test seam: where phase timings go instead of the user's state directory. */
    LockOrchestrator withTimings(LockProgress.Timings timings) {
        this.timings = Objects.requireNonNull(timings, "timings");
        return this;
    }

    /** Select KMP platform variants for {@code env} ({@code "android"} / {@code "standard-jvm"}). */
    public LockOrchestrator withJvmEnvironment(String env) {
        if (env != null && !env.isBlank()) this.jvmEnvironment = env;
        return this;
    }

    /** Told a solve's main rows ahead of its lock ({@link #withMainDecided}). */
    public interface MainRows {
        void accept(Lockfile mainRows);
    }

    private @Nullable MainRows mainDecided;

    /**
     * Hands {@code then} the main graph's rows, assembled (each jar fetched and its checksum
     * taken, ahead of the test and processor graphs' rows) as soon as the main graph is decided,
     * on the solving thread, while the rest of the lock goes on. Only a lock of one manifest (no
     * members) says it, once per lock; its rows are what the finished lock holds for main, since
     * the later graphs never move main's versions. What {@code then} throws is logged, not the
     * lock's failure.
     */
    public LockOrchestrator withMainDecided(@Nullable MainRows then) {
        this.mainDecided = then;
        return this;
    }

    /** Lock with the project's default feature selection. */
    public Lockfile lock(JkBuild project, String jkVersion) throws IOException, InterruptedException {
        return lock(project, jkVersion, List.of(), true, ResolveObserver.NOOP);
    }

    /**
     * Resolve the {@code -sources.jar} for every Maven package in {@code lock} and return a copy
     * with {@link Lockfile.Artifact#sourcesChecksum} populated where sources exist. Sources that
     * return 404 are silently skipped — not all packages publish sources. A row's repository outside
     * the project's set is rebuilt with the policy the POM that declared it wrote during this
     * orchestrator's {@link #lock}.
     */
    public Lockfile attachSources(Lockfile lock) throws InterruptedException {
        return new SourcesAttacher(repos, Map.copyOf(declaredRepositories)).attach(lock);
    }

    public Lockfile lock(JkBuild project, String jkVersion, Collection<String> featuresRequested, boolean withDefaults)
            throws IOException, InterruptedException {
        return lock(project, jkVersion, featuresRequested, withDefaults, ResolveObserver.NOOP);
    }

    /**
     * Lock with an explicit feature selection and a progress observer. {@link
     * ResolveObserver#onTotal} fires once after the solver returns the full decision map; {@link
     * ResolveObserver#onPackage} fires once per package as each artifact is fetched and recorded.
     */
    public Lockfile lock(
            JkBuild project,
            String jkVersion,
            Collection<String> featuresRequested,
            boolean withDefaults,
            ResolveObserver observer)
            throws IOException, InterruptedException {
        return lock(
                project, jkVersion, featuresRequested, withDefaults, observer, PriorVersions.NONE, PriorVersions.NONE);
    }

    /**
     * Conservative re-lock: same as {@link #lock} but seeds the solver with the exact versions from
     * {@code existing} as <em>soft preferences</em>. The solver selects each locked version first; if
     * a new or changed dep's constraint rules it out, the solver backtracks to the next candidate
     * automatically. Only versions that genuinely conflict with new constraints are bumped
     * everything else stays pinned. A member partition row seeds only the member it lists. A module
     * pinned below its locked version takes down what that version alone held ({@link LoweredPins}).
     */
    public Lockfile lockConservative(
            JkBuild project,
            Lockfile existing,
            String jkVersion,
            Collection<String> featuresRequested,
            boolean withDefaults,
            ResolveObserver observer)
            throws IOException, InterruptedException {
        return lock(
                project,
                jkVersion,
                featuresRequested,
                withDefaults,
                observer,
                PriorVersions.of(LoweredPins.held(existing, project)),
                PriorVersions.NONE);
    }

    /**
     * Floating re-lock: same as {@link #lock}, but no package resolves below the version {@code
     * existing} held for it unless a constraint rules that version out (an exact pin, a range's
     * ceiling, a platform BOM). A package the old lock did not carry resolves as in {@link #lock}, as
     * does what a module pinned below its locked version alone held ({@link LoweredPins}).
     */
    public Lockfile lockFloating(
            JkBuild project,
            @Nullable Lockfile existing,
            String jkVersion,
            Collection<String> featuresRequested,
            boolean withDefaults,
            ResolveObserver observer)
            throws IOException, InterruptedException {
        return lock(
                project,
                jkVersion,
                featuresRequested,
                withDefaults,
                observer,
                PriorVersions.NONE,
                existing == null ? PriorVersions.NONE : PriorVersions.of(LoweredPins.held(existing, project)));
    }

    /**
     * The versions a prior lock held: {@code shared} by package key and by {@code group:artifact},
     * a main-scoped row winning over a test- or processor-only one, and {@code members} from the
     * partition rows, per member path, by the same rule.
     */
    private record PriorVersions(Map<String, String> shared, Map<String, Map<String, String>> members) {
        static final PriorVersions NONE = new PriorVersions(Map.of(), Map.of());

        static PriorVersions of(Lockfile lock) {
            Map<String, String> shared = new HashMap<>();
            Map<String, Map<String, String>> members = new HashMap<>();
            for (Lockfile.Artifact pkg : lock.artifacts()) {
                String key = pkg.packageKey();
                String ga = PackageId.isMavenPackageKey(pkg.name())
                        ? PackageId.parse(pkg.name()).ga()
                        : pkg.name();
                boolean specializedOnly = pkg.scopes().stream()
                                .allMatch(s -> s == Scope.PROCESSOR
                                        || s == Scope.TEST_PROCESSOR
                                        || s == Scope.TEST
                                        || s == Scope.TEST_DEV)
                        && pkg.scopes().stream().noneMatch(LockRoots.MAIN_SCOPES::contains);
                if (pkg.isPartition()) {
                    for (String member : pkg.members()) {
                        prefer(members.computeIfAbsent(member, k -> new HashMap<>()), key, ga, pkg, specializedOnly);
                    }
                } else {
                    prefer(shared, key, ga, pkg, specializedOnly);
                }
            }
            return new PriorVersions(shared, members);
        }

        /** Record {@code pkg}'s version under both keys; a test or processor dual never displaces a main row's. */
        private static void prefer(
                Map<String, String> into, String key, String ga, Lockfile.Artifact pkg, boolean specializedOnly) {
            if (specializedOnly) {
                into.putIfAbsent(key, pkg.version());
                into.putIfAbsent(ga, pkg.version());
            } else {
                into.put(key, pkg.version());
                into.put(ga, pkg.version());
            }
        }

        /** What one member's own solve reads: the shared versions under that member's partition rows. */
        Map<String, String> forMember(String member) {
            Map<String, String> mine = members.get(member);
            if (mine == null) return shared;
            Map<String, String> out = new HashMap<>(shared);
            out.putAll(mine);
            return out;
        }
    }

    private Lockfile lock(
            JkBuild project,
            String jkVersion,
            Collection<String> featuresRequested,
            boolean withDefaults,
            ResolveObserver observer,
            PriorVersions prefs,
            PriorVersions floors)
            throws IOException, InterruptedException {
        LockProgress progress = new LockProgress(observer, timings);
        workspaceModules = workspaceModules(project);
        // one POM builder for BOM load + all scope solves + toArtifact packaging probes.
        EffectivePomBuilder pomBuilder = new EffectivePomBuilder(repos);
        // ... and one table per BOM, shared by the merged manifest's platform table and every member's.
        PlatformConstraints.BomTables bomTables = new PlatformConstraints.BomTables();
        Merged merged = rounds != null ? rounds.merged() : null;
        if (merged == null) {
            merged = solveMerged(
                    project,
                    jkVersion,
                    featuresRequested,
                    withDefaults,
                    observer,
                    prefs,
                    floors,
                    progress,
                    pomBuilder,
                    bomTables);
            if (rounds != null) rounds.solvedMerged(merged);
        }
        Solve union = merged.union();
        Lockfile lockfile = merged.lockfile();
        AtomicReference<GradleModuleMetadata.Levels> levels =
                new AtomicReference<>(union.kmp().levels());
        if (!members.isEmpty()) {
            Map<String, Set<String>> carriedBy = new HashMap<>();
            for (Member m : members) carriedBy.put(m.path(), m.carried());
            MemberPartitions.MemberSolver solver = (member, manifest, features, memberPrefs, own, unshared) -> {
                // A pin the member holds only through a sibling is the sibling's: a floor here.
                Set<String> carried = carriedBy.getOrDefault(member, Set.of());
                Map<String, String> memberFloors = without(floors.forMember(member), unshared);
                MemberInputs inputs = new MemberInputs(
                        manifest,
                        List.copyOf(features),
                        memberPrefs,
                        memberFloors,
                        unshared,
                        carried,
                        javaLevel(manifest));
                if (rounds != null) {
                    MemberPartitions.MemberSolve prior = rounds.prior(member, inputs);
                    if (prior != null) {
                        Lockfile.VariantJdk held = prior.lockfile().variants();
                        if (held != null) {
                            levels.accumulateAndGet(
                                    new GradleModuleMetadata.Levels(held.lowest(), held.highest()),
                                    GradleModuleMetadata.Levels::and);
                        }
                        return prior;
                    }
                }
                // A member solved on its own: its rows, assembled against its own platform table.
                LockProgress silent = new LockProgress(ResolveObserver.NOOP, (a, b, c, d, e) -> {});
                ResolveProfile.Phases steps = ResolveProfile.phases();
                steps.begin(ResolveProfile::memberSolve);
                try {
                    // The member's own source trees say which language runtimes its graph carries.
                    Solve solve = solveManifest(
                            projectDir == null ? null : projectDir.resolve(member),
                            manifest,
                            features,
                            withDefaults,
                            memberPrefs,
                            memberFloors,
                            silent,
                            ResolveObserver.NOOP,
                            pomBuilder,
                            own,
                            ga -> pinsAsFloors || carried.contains(ga),
                            null);
                    steps.begin(ResolveProfile::memberAssemble);
                    silent.materializePhase(0);
                    Lockfile assembled = assemble(solve, manifest, jkVersion, silent, pomBuilder);
                    GradleModuleMetadata.Levels held = solve.kmp().levels();
                    levels.accumulateAndGet(held, GradleModuleMetadata.Levels::and);
                    MemberPartitions.MemberSolve solved =
                            new MemberPartitions.MemberSolve(assembled.withVariants(variants(held)), own);
                    if (rounds != null) rounds.solvedMember(member, inputs, solved);
                    return solved;
                } finally {
                    steps.end();
                }
            };
            MemberPartitions partitions = new MemberPartitions(
                    union,
                    repos,
                    pomBuilder,
                    bomTables,
                    featuresRequested,
                    withDefaults,
                    workspaceVersions,
                    memberSolves != null ? memberSolves : MemberSolves.forRuntime());
            ResolveProfile.Phases pass = ResolveProfile.phases();
            pass.begin(ResolveProfile::phasePartition);
            try {
                lockfile = partitions.apply(lockfile, members, prefs.members(), solver, observer);
                for (Member member : members) {
                    if (JupiterLine.declaredJupiter(member.manifest()) == null
                            && !TestEngines.declaredTestKeys(member.manifest())
                                    .contains(TestEngines.LAUNCHER.packageKey())) {
                        continue;
                    }
                    JupiterAlignment.check(lockfile.forMember(member.path()), member.path());
                }
            } finally {
                pass.end();
            }
            // Said on the rows each member reads once the partitions are in: a family a member's
            // own platform table would have aligned, mixed on the plain rows it has instead.
            for (String line : FamilyLines.warnings(lockfile, members)) observer.onNote(line);
        }
        // Said after every leg has run: a refusal Central gives during materialize opens the window
        // as much as one during the solve, and the results name it either way.
        CentralMirror.standard().note().ifPresent(observer::onNote);
        progress.finished(lockfile.artifacts().size());
        return lockfile.withVariants(declaresJava(project) ? null : variants(levels.get()));
    }

    /**
     * The build JDK the variants were chosen for, with the JDKs from {@code held} that choose them
     * alike; null when no module publishes a variant per JVM, so no JDK reads them differently.
     */
    private Lockfile.@Nullable VariantJdk variants(GradleModuleMetadata.Levels held) {
        return held.all() ? null : new Lockfile.VariantJdk(jdkLevel, held.lowest(), held.highest());
    }

    /** {@code versions} without the entries on {@code modules}, keyed by package or {@code group:artifact}. */
    private static Map<String, String> without(Map<String, String> versions, Set<String> modules) {
        if (versions.isEmpty() || modules.isEmpty()) return versions;
        Map<String, String> out = new HashMap<>(versions);
        out.keySet()
                .removeIf(key -> modules.contains(
                        PackageId.isMavenPackageKey(key) ? PackageId.parse(key).ga() : key));
        return out;
    }

    /**
     * The requested feature names the merged manifest itself declares. A name only a member
     * declares is that member's to activate ({@link MemberPartitions}) and is left out here; a
     * name neither {@code project} nor any member declares is refused as unknown, as a standalone
     * project's {@code Features.activate} refuses it.
     */
    private Collection<String> declaredFeatures(JkBuild project, Collection<String> featuresRequested) {
        List<String> own = new ArrayList<>();
        for (String name : featuresRequested) {
            if (project.features().byName().containsKey(name)) {
                own.add(name);
            } else if (members.stream()
                    .noneMatch(m -> m.manifest().features().byName().containsKey(name))) {
                throw new IllegalArgumentException("unknown feature: " + name);
            }
        }
        return own;
    }

    /**
     * The manifest whose platform table the merged solve runs under: {@code project} with its
     * {@code [java.platform-dependencies]} cut to the BOMs every member's table holds — the root's, which
     * each member folds first, and one every member declares or depends into — and its
     * {@code [java.managed-dependencies]} cut to the entries every member holds alike: the same module at
     * the same version with the same {@code exclude} list. A BOM or entry only some members hold
     * constrains those members' own solves ({@link MemberPartitions}) and never the workspace's
     * rows. A standalone project's table is its own.
     */
    private JkBuild sharedPlatform(JkBuild project) {
        if (members.isEmpty()) return project;
        List<Dependency> boms = project.dependencies().of(Scope.PLATFORM);
        List<Dependency> managed = project.dependencies().of(Scope.MANAGED);
        List<Dependency> sharedBoms = heldByEveryMember(boms, Scope.PLATFORM, Dependency::module);
        List<Dependency> sharedManaged = heldByEveryMember(managed, Scope.MANAGED, LockOrchestrator::managedEntryKey);
        if (sharedBoms.size() == boms.size() && sharedManaged.size() == managed.size()) return project;
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        byScope.putAll(project.dependencies().byScope());
        replace(byScope, Scope.PLATFORM, sharedBoms);
        replace(byScope, Scope.MANAGED, sharedManaged);
        return project.withDependencyScopes(byScope);
    }

    private static void replace(EnumMap<Scope, List<Dependency>> byScope, Scope scope, List<Dependency> entries) {
        if (entries.isEmpty()) {
            byScope.remove(scope);
        } else {
            byScope.put(scope, entries);
        }
    }

    /** The entries of {@code declared} whose {@code key} every member's {@code scope} table carries. */
    private List<Dependency> heldByEveryMember(
            List<Dependency> declared, Scope scope, Function<Dependency, String> key) {
        if (declared.isEmpty()) return declared;
        Set<String> shared = null;
        for (Member member : members) {
            Set<String> held = new HashSet<>();
            for (Dependency entry : member.manifest().dependencies().of(scope)) held.add(key.apply(entry));
            if (shared == null) {
                shared = held;
            } else {
                shared.retainAll(held);
            }
        }
        List<Dependency> kept = new ArrayList<>(declared.size());
        for (Dependency entry : declared) {
            if (Objects.requireNonNull(shared).contains(key.apply(entry))) kept.add(entry);
        }
        return kept;
    }

    /** What one {@code [java.managed-dependencies]} entry says: its module, version selector and exclusions. */
    private static String managedEntryKey(Dependency entry) {
        List<String> exclusions = new ArrayList<>(entry.exclusions());
        exclusions.sort(null);
        return entry.module() + "@" + entry.version().raw() + " " + exclusions;
    }

    /**
     * A versionless root of the merged manifest that only some members' BOMs manage takes their
     * version in the merged solve, as the exact pin the declaring member could have written would:
     * the shared table adopts that module's say from the first member, in workspace order, whose own
     * table manages it. Each member's table folds that member's BOMs alone, as the member pass folds
     * them, so two members holding BOMs that disagree on a module are each their own answer — the
     * later one reads a row of its own — and no conflict is raised where no member sees both BOMs.
     * The members' tables are collected only when such a root exists.
     */
    private void adoptVersionlessRoots(
            JkBuild project,
            PlatformConstraints shared,
            EffectivePomBuilder pomBuilder,
            PlatformConstraints.BomTables bomTables)
            throws IOException, InterruptedException {
        if (members.isEmpty()) return;
        List<PlatformConstraints> memberTables = null;
        for (Map.Entry<Scope, List<Dependency>> scope :
                project.dependencies().byScope().entrySet()) {
            if (scope.getKey() == Scope.PLATFORM || scope.getKey() == Scope.MANAGED) continue;
            for (Dependency root : scope.getValue()) {
                if (!root.isPlatformManaged() || shared.versions().containsKey(root.module())) continue;
                if (memberTables == null) memberTables = memberTables(pomBuilder, bomTables);
                for (PlatformConstraints table : memberTables) {
                    if (table.versions().containsKey(root.module())) {
                        shared.adopt(root.module(), table);
                        break;
                    }
                }
            }
        }
    }

    /** Every member's own platform table, in workspace order, each folding that member's BOMs alone. */
    private List<PlatformConstraints> memberTables(
            EffectivePomBuilder pomBuilder, PlatformConstraints.BomTables bomTables)
            throws IOException, InterruptedException {
        List<PlatformConstraints> tables = new ArrayList<>(members.size());
        for (Member member : members) {
            tables.add(PlatformConstraints.collect(
                    MemberPartitions.solvable(member.manifest()), repos, pomBuilder, bomTables));
        }
        return tables;
    }

    /**
     * One manifest's platform table, roots and three solved graphs.
     *
     * @param source the package source the graphs were solved over; {@code null} under a test's
     *     resolver override
     */
    /** The merged manifest solved under the workspace's platform table and its rows assembled. */
    private Merged solveMerged(
            JkBuild project,
            String jkVersion,
            Collection<String> featuresRequested,
            boolean withDefaults,
            ResolveObserver observer,
            PriorVersions prefs,
            PriorVersions floors,
            LockProgress progress,
            EffectivePomBuilder pomBuilder,
            PlatformConstraints.BomTables bomTables)
            throws IOException, InterruptedException {
        PlatformConstraints constraints =
                PlatformConstraints.collect(sharedPlatform(project), repos, pomBuilder, bomTables);
        adoptVersionlessRoots(project, constraints, pomBuilder, bomTables);
        Solve union = solveManifest(
                projectDir,
                project,
                declaredFeatures(project, featuresRequested),
                withDefaults,
                prefs.shared(),
                floors.shared(),
                progress,
                observer,
                pomBuilder,
                constraints,
                unionFloorPins(),
                members.isEmpty() && mainDecided != null
                        ? main -> mainRows(main, project, jkVersion, pomBuilder)
                        : null);
        for (String line : repos.checksumNotes()) observer.onNote(line);
        for (String line : repos.mirrorNotes()) observer.onNote(line);
        // A launcher and a Jupiter engine on different Platform lines run nothing and report success.
        // A workspace's merged test graph mixes its members' lines; each member is judged on its own rows below.
        if (members.isEmpty()) JupiterAlignment.check(union.solved().test());

        progress.materializePhase(
                progress.graphPackages() + union.roots().fileDeps().size());
        Lockfile lockfile;
        try {
            lockfile = assemble(union, project, jkVersion, progress, pomBuilder);
        } catch (IOException | RuntimeException e) {
            noteDeclaredRepositoriesNotUsed(union.source(), observer);
            throw e;
        }
        // Which POM-declared repositories served a row is known once the rows are assembled.
        if (union.source() != null) {
            for (String line : union.source().declaredRepositoryNotes(lockfile.artifacts())) observer.onNote(line);
        }
        return new Merged(union, lockfile);
    }

    /**
     * On a failed lock, the repositories dependency POMs declared that were refused or ignored: a
     * package that only such a repository serves fails as not found, and these say where it was.
     */
    private static void noteDeclaredRepositoriesNotUsed(@Nullable MavenPackageSource source, ResolveObserver observer) {
        if (source == null) return;
        for (String line : source.declaredRepositoryNotes(List.of())) observer.onNote(line);
    }

    record Solve(
            PlatformConstraints constraints,
            LockRoots.Roots roots,
            ScopeSolves.Solved solved,
            @Nullable MavenPackageSource source,
            KmpRedirects kmp) {}

    /**
     * The {@code java} level Gradle variants are chosen for: the lowest any module this lock serves
     * declares, since one lock serves every workspace member; the JDK they build on when none
     * declares one.
     */
    private int javaLevel(JkBuild project) {
        int lowest = declaredJava(project);
        return lowest > 0 ? lowest : jdkLevel;
    }

    /** True when a module this lock serves declares a {@code java}, so the build JDK chooses no variant. */
    private boolean declaresJava(JkBuild project) {
        return declaredJava(project) > 0;
    }

    /** The lowest {@code java} a module this lock serves declares; 0 when none does. */
    private int declaredJava(JkBuild project) {
        int lowest = project.project().javaRelease();
        for (Member m : members) {
            int level = m.manifest().project().javaRelease();
            if (level > 0 && (lowest <= 0 || level < lowest)) lowest = level;
        }
        return Math.max(lowest, 0);
    }

    /**
     * @param sourceDir the directory whose source trees say which language runtimes the manifest's
     *     graph carries: the project's, or a workspace member's own
     * @param constraints the manifest's platform table, collected by the caller; the solve edits it
     *     (exact roots strip their BOM say, the runtime inject and the test-framework pins add to it)
     */
    private Solve solveManifest(
            @Nullable Path sourceDir,
            JkBuild project,
            Collection<String> featuresRequested,
            boolean withDefaults,
            Map<String, String> prefs,
            Map<String, String> floors,
            LockProgress progress,
            ResolveObserver observer,
            EffectivePomBuilder pomBuilder,
            PlatformConstraints constraints,
            Predicate<String> floorPin,
            @Nullable MainSolve mainDecided)
            throws IOException, InterruptedException {
        LockRoots.Declared declared = LockRoots.partition(project, featuresRequested, withDefaults);
        Map<String, String> bomConstraints = constraints.versions();

        // Language runtimes must be lock deps so package-jar / boot-jar nest them.
        // Engine classpath injection alone is not enough for standalone `java -jar`.
        // Runs AFTER BOM collection: a platform that manages the runtime (grails-bom's groovy)
        // owns its version — the inject must not smuggle the scaffold default past it.
        LanguageRuntimeInject.Injected injected =
                LanguageRuntimeInject.inject(project, sourceDir, bomConstraints, declared.main(), toolVersions);
        for (String note : injected.notes()) observer.onNote(note);

        LockRoots.Roots roots = constraints.apply(declared.split(), injected.runtimes());
        for (String line : constraints.renderedOverrides()) observer.onOverride(line);
        // The framework a suite declares is the framework it runs on: an injected engine's own edge
        // onto it takes the declared pin, as a transitive takes a direct dependency's in Maven. A
        // platform-managed framework runs at the version the table supplies, judged here against
        // its engine's floor.
        TestEngines.checkManagedFloors(project, bomConstraints);
        bomConstraints.putAll(TestEngines.declaredTriggerPins(project));
        // The declared (or managed) Jupiter decides the JUnit train: a prior lock's pin from another
        // line is no preference and no floor, or keep-pins leaves Platform 6 beside Jupiter 5.
        String jupiterTrain = JupiterLine.trainVersion(project, bomConstraints);
        if (jupiterTrain != null) {
            prefs = JupiterLine.onTrain(prefs, jupiterTrain);
            floors = JupiterLine.onTrain(floors, jupiterTrain);
        }

        KmpRedirects kmp = new KmpRedirects(repos, jvmEnvironment, javaLevel(project));
        // Shared package source across main/test/processor so version/deps caches survive scope splits.
        MavenPackageSource sharedSource = resolverOverride != null
                ? null
                : new MavenPackageSource(repos, pomBuilder, bomConstraints, prefs, kmp, platformPolicy, unmappedPolicy);
        if (sharedSource != null) {
            sharedSource.setManagedExclusions(constraints.managedExclusions());
            sharedSource.setWorkspaceModules(workspaceModules);
            sharedSource.setFloorVersions(floors);
            sharedSource.setPinOrigins(constraints.pinOrigins());
            sharedSource.setPomRepositories(pomRepositories);
            sharedSource.setLockPlatforms(lockPlatforms);
        }

        progress.graphPhase(roots.declaredCount());
        ConditionalDependencies conditionals = conditionalRules.isEmpty()
                ? null
                : new ConditionalDependencies(
                        conditionalRules, sharedSource != null ? sharedSource::reposFor : pkg -> repos, bomConstraints);
        ScopeSolves scopeSolves = new ScopeSolves(
                resolverOverride, sharedSource, pomBuilder, kmp, floorPin, conditionals, testRoots(project));
        if (mainDecided != null) {
            // The main graph alone, as a solve whose test and processor graphs hold nothing.
            Resolution none = new Resolution(Map.of());
            scopeSolves.onMainDecided(main -> mainDecided.accept(new Solve(
                    constraints,
                    roots,
                    new ScopeSolves.Solved(main, none, none, roots.test(), List.of()),
                    sharedSource,
                    kmp)));
        }
        ScopeSolves.Solved solved;
        try {
            solved = scopeSolves.solve(roots, prefs, progress);
        } catch (IOException | RuntimeException e) {
            noteDeclaredRepositoriesNotUsed(sharedSource, observer);
            throw e;
        }
        if (rounds != null && sharedSource != null) rounds.read(sharedSource.readsCompleted());
        for (String line : scopeSolves.overrides()) observer.onOverride(line);
        if (sharedSource != null) {
            for (String line : sharedSource.governingOverrides()) observer.onOverride(line);
            for (String line : sharedSource.platformNotes()) observer.onNote(line);
            for (String line : sharedSource.workspaceSubstitutionNotes()) observer.onNote(line);
            declaredRepositories.putAll(sharedSource.declaredRepositoriesByUrl());
        }
        return new Solve(constraints, roots.withTest(solved.testRoots()), solved, sharedSource, kmp);
    }

    /**
     * The roots jk adds to {@code project}'s test graph, read off the solved main and test graphs as
     * Surefire reads the resolved test classpath ({@link TestEngines#injectedRoots(JkBuild,
     * Function, Function)}); main's version of a module is the one that classpath holds.
     */
    private static ScopeSolves.TestRoots testRoots(JkBuild project) {
        return (main, test) ->
                TestEngines.injectedRoots(project, keys -> LockfileAssembler.reachableFrom(keys, main, test), ga -> {
                    String held = versionOf(main, ga);
                    return held != null ? held : versionOf(test, ga);
                });
    }

    /** The version {@code graph} resolved for {@code group:artifact}'s jar, or null. */
    private static @Nullable String versionOf(Resolution graph, String ga) {
        Resolution.ResolvedModule held =
                graph.modules().get(new Dependency(ga, VersionSelector.parse("latest")).packageKey());
        return held == null ? null : held.version();
    }

    /**
     * Which exact pins the workspace's merged solve reads as floors: every pin under {@link
     * #withPinsAsFloors}; otherwise a member's pin on a module whose version is not the workspace's.
     * That pin is the member's alone: it holds in the member's own solve, and in the merged one it is
     * a floor a sibling's graph may raise, so one member's pin never fails another member's graph.
     */
    private Predicate<String> unionFloorPins() {
        if (pinsAsFloors) return ga -> true;
        if (members.isEmpty()) {
            Set<String> carried = carriedFloors;
            return carried::contains;
        }
        return ga -> !workspaceVersions.contains(ga);
    }

    /**
     * The coordinates a POM edge onto which the workspace itself serves: every member's {@code
     * group:name} and, for a workspace root, the root's own. A standalone project builds one
     * coordinate, its own, and a lone member's solve adds the siblings it reaches ({@link
     * #withSiblingModules}).
     */
    private Map<String, String> workspaceModules(JkBuild project) {
        Map<String, String> out = new LinkedHashMap<>();
        for (Member member : members) out.put(coordinateOf(member.manifest()), versionOf(member.manifest()));
        if (project.isWorkspaceRoot() || members.isEmpty()) {
            out.putIfAbsent(coordinateOf(project), versionOf(project));
        }
        siblingModules.forEach(out::putIfAbsent);
        return Map.copyOf(out);
    }

    /** The member's own version, which is what stands in for whatever a POM edge asked for. */
    private static String versionOf(JkBuild manifest) {
        String version = manifest.project().version();
        return version == null || version.isBlank() ? "0.0.0" : version;
    }

    private static String coordinateOf(JkBuild manifest) {
        return manifest.project().group() + ":" + manifest.project().name();
    }

    /** A solve's main graph, told once it is decided ({@link #withMainDecided}). */
    private interface MainSolve {
        void accept(Solve main) throws IOException, InterruptedException;
    }

    /** {@code main}'s rows, assembled quietly and handed to {@link #mainDecided}. */
    private void mainRows(Solve main, JkBuild project, String jkVersion, EffectivePomBuilder pomBuilder)
            throws InterruptedException {
        MainRows then = mainDecided;
        if (then == null) return;
        try {
            LockProgress quiet = new LockProgress(ResolveObserver.NOOP, (a, b, c, d, e) -> {});
            quiet.materializePhase(main.solved().main().modules().size());
            then.accept(assemble(main, project, jkVersion, quiet, pomBuilder));
        } catch (IOException | RuntimeException e) {
            // The lock goes on: it assembles these rows again, and says what went wrong then.
            Log.debug("the main rows were not handed on ahead of the lock", e);
        }
    }

    private Lockfile assemble(
            Solve solve, JkBuild project, String jkVersion, LockProgress progress, EffectivePomBuilder pomBuilder)
            throws IOException, InterruptedException {
        Function<String, RepoGroup> reposFor = solve.source() != null ? solve.source()::reposFor : pkg -> repos;
        Function<String, EffectivePomBuilder> pomBuilderFor =
                solve.source() != null ? solve.source()::pomBuilderFor : pkg -> pomBuilder;
        LockfileAssembler assembler = new LockfileAssembler(
                repos, reposFor, solve.kmp(), pomBuilderFor, solve.constraints(), activatedFeatures);
        if (solve.source() != null) {
            assembler.workspaceModules(solve.source().workspaceModules());
            assembler.platforms(solve.source()::platformsOf);
        }
        return assembler.assemble(project, solve.solved(), solve.roots().fileDeps(), jkVersion, progress);
    }
}
