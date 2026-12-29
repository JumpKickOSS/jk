// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.RunNotices;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.Platform;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.Diagnostics;
import cc.jumpkick.resolver.pubgrub.PackageSource;
import cc.jumpkick.resolver.pubgrub.PubGrubSolver;
import cc.jumpkick.resolver.pubgrub.Term;
import cc.jumpkick.resolver.pubgrub.UnsatisfiableException;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.BiConsumer;
import org.jspecify.annotations.Nullable;

/** {@link Resolver} backed by {@link PubGrubSolver} — maps jk deps onto solver terms. */
public final class PubGrubResolver implements Resolver {

    private static final String ROOT_PKG = "<root>";
    private static final String ROOT_VERSION = "0.0.0";

    /** Rounds after the first in which the exclusions may settle: a graph still moving then is said to be. */
    static final int EXCLUSION_ROUNDS = 16;

    private final PackageSource source;

    /** {@code from->to} pairs already reported this resolve — one relocation line per lock. */
    private final Set<String> reportedRelocations = ConcurrentHashMap.newKeySet();

    private final @Nullable EffectivePomBuilder pomBuilder;
    private KmpRedirects kmp = KmpRedirects.NONE;
    /** Optional live graph progress (package key, version) during PubGrub decisions. */
    private @Nullable BiConsumer<String, String> onDecision;

    private Map<String, String> pinFloors = Map.of();

    private Map<String, Diagnostics.Origin> origins = Map.of();

    public PubGrubResolver(RepoGroup repos) {
        this(repos, Map.of());
    }

    /**
     * @param bomConstraints {@code group:artifact → recommended version} from the user's platform
     * BOMs (soft prefer — full candidate list, pin first; Gradle {@code platform} parity).
     * Empty map = no BOM preferences.
     */
    public PubGrubResolver(RepoGroup repos, Map<String, String> bomConstraints) {
        this(repos, bomConstraints, Map.of());
    }

    /**
     * Soft-prefer BOM and locked versions (front of candidate list; PubGrub backtracks if ruled
     * out).
     */
    public PubGrubResolver(
            RepoGroup repos, Map<String, String> bomConstraints, Map<String, String> lockedVersionPrefs) {
        this(repos, bomConstraints, lockedVersionPrefs, KmpRedirects.NONE);
    }

    /** As above with KMP root-module redirect resolution (see {@link KmpRedirects}). */
    public PubGrubResolver(
            RepoGroup repos,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs,
            KmpRedirects kmp) {
        this(repos, bomConstraints, lockedVersionPrefs, kmp, PlatformPolicy.ENFORCED);
    }

    /** As above with {@link PlatformPolicy}; unmapped fills default to MEDIATE. */
    public PubGrubResolver(
            RepoGroup repos,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs,
            KmpRedirects kmp,
            PlatformPolicy platformPolicy) {
        this(repos, bomConstraints, lockedVersionPrefs, kmp, platformPolicy, null);
    }

    /** Full constructor with both platform policies. */
    public PubGrubResolver(
            RepoGroup repos,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs,
            KmpRedirects kmp,
            PlatformPolicy platformPolicy,
            @Nullable UnmappedPolicy unmappedPolicy) {
        EffectivePomBuilder builder = new EffectivePomBuilder(repos);
        this.pomBuilder = builder;
        this.kmp = kmp;
        this.source = new MavenPackageSource(
                repos, builder, bomConstraints, lockedVersionPrefs, kmp, platformPolicy, unmappedPolicy);
    }

    /** Test seam: lets unit tests inject an in-memory {@link PackageSource}. */
    PubGrubResolver(PackageSource source, @Nullable EffectivePomBuilder pomBuilder) {
        this(source, pomBuilder, KmpRedirects.NONE);
    }

    /** Shared-source constructorreuse POM/version caches across scope groups. */
    public PubGrubResolver(PackageSource source, @Nullable EffectivePomBuilder pomBuilder, KmpRedirects kmp) {
        this.source = Objects.requireNonNull(source, "source");
        this.pomBuilder = pomBuilder;
        this.kmp = kmp == null ? KmpRedirects.NONE : kmp;
    }

    /** Roots' exact pins read as floors, by {@code group:artifact}; see {@link PubGrubSolver#withPinFloors}. */
    public PubGrubResolver withPinFloors(Map<String, String> gaToVersion) {
        this.pinFloors = Map.copyOf(gaToVersion);
        return this;
    }

    /** Where the version of each root the project did not write came from, by package key; a conflict says it. */
    PubGrubResolver withOrigins(Map<String, Diagnostics.Origin> byPackage) {
        this.origins = Map.copyOf(byPackage);
        return this;
    }

    /** The platforms an edge whose classifier names the platform is followed for; every one by default. */
    public PubGrubResolver withLockPlatforms(List<Platform> platforms) {
        if (source instanceof MavenPackageSource maven) maven.setLockPlatforms(platforms);
        return this;
    }

    /** The platforms that take {@code pkg} of what was resolved; null for a package every platform takes. */
    public @Nullable List<String> platformsOf(String pkg) {
        return source instanceof MavenPackageSource maven ? maven.platformsOf(pkg) : null;
    }

    /**fire during each PubGrub decision so lock progress can advance mid-scope. */
    public PubGrubResolver withOnDecision(BiConsumer<String, String> onDecision) {
        this.onDecision = onDecision;
        return this;
    }

    @Override
    public Resolution resolve(List<Dependency> roots) throws IOException, InterruptedException {
        List<Term> rootTerms = new ArrayList<>(roots.size());
        Map<Term, String> written = new HashMap<>();
        for (Dependency dep : roots) {
            // Declared GAs → g:a:jar:; kind=tests → g:a:jar:tests.
            String pkg = dep.packageKey();
            Term term = Term.positive(pkg, VersionSelectors.toVersionSet(dep.version()));
            rootTerms.add(term);
            // A pin reads the same either way; a floating selector reads as the user wrote it.
            if (!(dep.version() instanceof VersionSelector.Exact)) {
                written.putIfAbsent(term, dep.version().raw().trim());
            }
        }
        if (source instanceof MavenPackageSource mps) {
            // A declared edge's exclusions govern its subtree the way a POM edge's do, and a
            // declared edge without any collapses the set for that package.
            for (Dependency dep : roots) {
                if (!dep.isWorkspace()) mps.registerRootExclusions(dep.packageKey(), dep.exclusions(), dep.library());
            }
        }

        Map<String, String> decisions;
        try {
            // Parallel-load BOM/lock pins and the roots before the first decide (warm disk, cold process).
            source.warmUp();
            if (source instanceof MavenPackageSource mps) mps.prefetchRoots(rootTerms);
            decisions = solveFor(rootTerms, written);
            // A package expands under the exclusions of the paths registered by then: a clean
            // path found later, or a path the solver backtracked away from, leaves its expansion
            // disagreeing with the set its live paths converge on. Re-solve against the decided
            // round while that is so; in practice one extra round, and only when it bit. A chain
            // of exclusions takes one round per link.
            if (source instanceof MavenPackageSource mps) {
                mps.decided(decisions);
                Set<String> stale = mps.staleExpansions();
                for (int round = 0; round < EXCLUSION_ROUNDS && !stale.isEmpty(); round++) {
                    decisions = solveFor(rootTerms, written);
                    mps.decided(decisions);
                    stale = mps.staleExpansions();
                }
                if (!stale.isEmpty()) warnUnsettled(stale);
                mps.settled(new TreeMap<>(decisions));
            }
        } finally {
            // Speculative prefetches run on threads of their own with no handle back here. Let them
            // finish before the caller moves on — otherwise a lock that has already returned is
            // still writing into the cache the caller may be about to read, delete, or replace.
            source.quiesce();
        }

        // Drop the synthetic root from the result and build the per-module dep lists.
        decisions = new TreeMap<>(decisions);
        decisions.remove(ROOT_PKG);

        // KMP global variant exclusion: a platform artifact's own POM can name
        // a non-selected SIBLING concretely (datastore-core-okio-jvm → datastore-core-jvm)
        // variant-aware in GMM space, a double-define at dex in POM space. When the selected
        // sibling made it into the resolution, the non-selected one leaves it; its dep edges
        // (built below) drop with it, and the selected artifact supplies the classes.
        for (var drop : kmp.droppedSiblings().entrySet()) {
            if (decisions.containsKey(drop.getValue())) {
                decisions.remove(drop.getKey());
            }
        }

        // An excluded-everywhere package never reaches `decisions`. One that another path brings does,
        // and the edge that every path to its parent excludes is still none: with it a class path that
        // has the parent and not the other path (main beside provided) would have the package.
        Map<String, List<String>> excludedUnder = new HashMap<>();
        Map<String, Set<String>> dependsOn = new HashMap<>();
        // Edge ref → the selector the POM wrote for it, so the lock can show what was asked for
        // beside what was picked. KMP and relocation edges are the resolver's own, not a POM's.
        Map<String, Map<String, String>> declaredOn = new HashMap<>();
        Map<String, List<Resolution.Valueless>> valueless = new HashMap<>();
        for (Map.Entry<String, String> e : decisions.entrySet()) {
            Set<String> deps = new LinkedHashSet<>();
            Map<String, String> declared = new LinkedHashMap<>();
            List<String> excluded =
                    source instanceof MavenPackageSource mps ? mps.prunedEdges(e.getKey(), e.getValue()) : List.of();
            excludedUnder.put(e.getKey(), excluded);
            Set<String> pruned = MemberPartitions.prunedOf(excluded);
            if (pomBuilder != null && !builtByWorkspace(e.getKey())) {
                // Mirror MavenPackageSource's KMP rewrite: the dep edges must show the
                // GMM-selected platform artifact, not the POM's platform fallback. A rewritten
                // edge is still a POM edge, so it follows the same rule as the loop below.
                var kmpSelection = kmp.selectionFor(e.getKey(), e.getValue());
                Set<String> kmpDropped = Set.of();
                if (kmpSelection.isPresent()) {
                    var target = kmpSelection.get().target();
                    String targetPkg = PackageId.ofGa(target.group() + ":" + target.module())
                            .key();
                    if (decisions.containsKey(targetPkg)) {
                        deps.add(targetPkg + "@" + decisions.get(targetPkg));
                    }
                    kmpDropped = kmpSelection.get().allTargets();
                }
                EffectivePom pom = builderFor(e.getKey(), pomBuilder).build(toCoord(e.getKey(), e.getValue()));
                // A relocation stub's one edge is the redirect. Without it the target would sit in
                // the lock unreachable from anything, and every consumer of the graph — tree,
                // explain, packaging closure — would treat it as orphaned.
                var moved = pom.relocation();
                if (moved != null && moved.redirects(toCoord(e.getKey(), e.getValue()))) {
                    var to = moved.applyTo(toCoord(e.getKey(), e.getValue()));
                    String toPkg = MavenPackageSource.relocatedPackage(e.getKey(), to);
                    if (decisions.containsKey(toPkg)) {
                        deps.add(toPkg + "@" + decisions.get(toPkg));
                    }
                    // The <message> is the mechanism's whole point for the user: upstream retired
                    // the coordinate and says what to do about it. Following the redirect silently
                    // leaves jk.toml naming a dead artifact forever. Once per lock.
                    if (reportedRelocations.add(e.getKey() + "->" + toPkg)) {
                        String msg = moved.message();
                        Log.warn("jk: " + e.getKey() + "@" + e.getValue() + " has been relocated to "
                                + to.group() + ":" + to.artifact()
                                + (msg == null || msg.isBlank() ? "" : " — " + msg.trim()));
                    }
                    dependsOn.put(e.getKey(), deps);
                    continue;
                }
                for (Pom.Dep d : pom.dependencies()) {
                    if (d.optional() || pruned.contains(d.module())) continue;
                    if (kmpDropped.contains(d.module())) continue;
                    String scope = d.scope();
                    if (scope != null && !scope.isEmpty() && !scope.equals("compile") && !scope.equals("runtime"))
                        continue;
                    if (d.version() == null || d.version().isBlank()) continue;
                    // An edge whose classifier names the platform is one edge per platform's artifact.
                    EffectivePom.PlatformClassifier spelled = pom.platformClassifier(d);
                    Collection<String> childPkgs = spelled == null
                            ? List.of(MavenPackageSource.packageKey(d))
                            : new TreeSet<>(spelled.byPlatform().values())
                                    .stream()
                                            .map(c -> MavenPackageSource.packageKey(d, c))
                                            .toList();
                    if (spelled != null && source instanceof MavenPackageSource mps) {
                        Resolution.Valueless none = mps.valueless(e.getKey(), d, spelled);
                        if (none != null)
                            valueless
                                    .computeIfAbsent(e.getKey(), k -> new ArrayList<>())
                                    .add(none);
                    }
                    for (String childPkg : childPkgs) {
                        if (!decisions.containsKey(childPkg)) continue;
                        String ref = childPkg + "@" + decisions.get(childPkg);
                        deps.add(ref);
                        declared.put(ref, d.version().trim());
                    }
                }
                // Mirror MavenPackageSource's test-fixtures edges, which the POM cannot spell.
                for (var f : kmp.fixturesFor(e.getKey(), e.getValue())) {
                    String fixturesPkg = PackageId.of(f.group(), f.module(), "jar", "test-fixtures")
                            .key();
                    if (decisions.containsKey(fixturesPkg)) deps.add(fixturesPkg + "@" + decisions.get(fixturesPkg));
                }
            }
            dependsOn.put(e.getKey(), deps);
            declaredOn.put(e.getKey(), declared);
        }

        Map<String, Resolution.ResolvedModule> out = new TreeMap<>();
        for (Map.Entry<String, String> e : decisions.entrySet()) {
            out.put(
                    e.getKey(),
                    new Resolution.ResolvedModule(
                            e.getKey(),
                            e.getValue(),
                            new ArrayList<>(dependsOn.getOrDefault(e.getKey(), Set.of())),
                            declaredOn.getOrDefault(e.getKey(), Map.of()),
                            excludedUnder.getOrDefault(e.getKey(), List.of()),
                            valueless.getOrDefault(e.getKey(), List.of())));
        }
        return new Resolution(out);
    }

    /** The graph's exclusions do not settle: what the lock holds under {@code stale} may be more or less than Maven's. */
    static void warnUnsettled(Set<String> stale) {
        String names = String.join(
                ", ", new TreeSet<>(stale).stream().map(ExclusionLedger::gaOf).toList());
        RunNotices.warnOnce(
                "exclusions-unsettled:" + names,
                () -> "jk: warning: the exclusions on " + names + " do not settle after " + EXCLUSION_ROUNDS
                        + " rounds; a dependency of theirs may be missing from the lock or locked without need");
    }

    /** Run the solver, retrying once with full candidate histories, and render diagnostics on unsat. */
    private Map<String, String> solveFor(List<Term> rootTerms, Map<Term, String> written)
            throws IOException, InterruptedException {
        Map<String, String> decisions;
        try {
            PubGrubSolver solver =
                    new PubGrubSolver(source).withPinFloors(pinFloors).withWrittenRoots(written);
            if (onDecision != null) solver.withOnDecision(onDecision);
            try {
                decisions = solver.solve(ROOT_PKG, ROOT_VERSION, rootTerms);
            } catch (UnsatisfiableException first) {
                // Bounded retry with full historiescompact candidate lists
                // can make a satisfiable graph LOOK unsat when conflict resolution never
                // revisits the starved package. Source caches make the retry cheap; a real
                // unsat fails again and its (better-informed) diagnostics win.
                if (!solver.maybeIncomplete()) throw first;
                PubGrubSolver wide = new PubGrubSolver(source)
                        .withPinFloors(pinFloors)
                        .withWrittenRoots(written)
                        .withWideUniverses();
                if (onDecision != null) wide.withOnDecision(onDecision);
                decisions = wide.solve(ROOT_PKG, ROOT_VERSION, rootTerms);
            }
        } catch (UnsatisfiableException e) {
            boolean ansi =
                    System.console() != null && !"dumb".equals(BuildEnv.get("TERM")) && !EnvValues.isCi(BuildEnv::get);
            // DEFAULT hard-codes the same values as JkDarkTheme, so the CLI and the engine agree.
            Diagnostics.Palette palette = ansi ? Diagnostics.Palette.DEFAULT : Diagnostics.Palette.PLAIN;
            throw new UnsatisfiableException(Diagnostics.render(e.rootCause(), palette, origins), e.rootCause());
        }

        return decisions;
    }

    private static Coordinate toCoord(String packageKey, String version) {
        return PackageId.parse(packageKey).withVersion(version);
    }

    /**
     * The POM builder for {@code pkg}: the source's, when it scopes repositories a dependency POM
     * declared to the subtree {@code pkg} was reached through, else {@code fallback}.
     */
    private EffectivePomBuilder builderFor(String pkg, EffectivePomBuilder fallback) {
        return source instanceof MavenPackageSource maven ? maven.pomBuilderFor(pkg) : fallback;
    }

    /**
     * Whether the workspace builds {@code pkg}. Such a package sits in the decisions at the
     * member's own version so parents can name it, but no repository publishes that coordinate:
     * reading its POM for edges would ask for a file that does not exist.
     */
    private boolean builtByWorkspace(String pkg) {
        if (!(source instanceof MavenPackageSource maven)) return false;
        return maven.substitutedModules().contains(PackageId.parse(pkg).ga());
    }
}
