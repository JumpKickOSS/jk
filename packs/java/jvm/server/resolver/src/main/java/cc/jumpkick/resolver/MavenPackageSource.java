// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.config.RunNotices;
import cc.jumpkick.host.Interned;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.Platform;
import cc.jumpkick.host.SafeUri;
import cc.jumpkick.http.InFlightRequests;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Coordinate;
import cc.jumpkick.model.MavenMetaversion;
import cc.jumpkick.model.MavenPackaging;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.PlatformPolicy;
import cc.jumpkick.model.PomRepositoriesPolicy;
import cc.jumpkick.model.RepositorySpec;
import cc.jumpkick.model.UnmappedPolicy;
import cc.jumpkick.repo.EffectivePom;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.GradleModuleMetadata;
import cc.jumpkick.repo.MavenRepo;
import cc.jumpkick.repo.Pom;
import cc.jumpkick.repo.PomInterpolation;
import cc.jumpkick.repo.PomParseException;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.PackageSource;
import cc.jumpkick.resolver.pubgrub.Term;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collection;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.CancellationException;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.Predicate;
import org.jspecify.annotations.Nullable;

/**
 * Maven-backed PubGrub {@link PackageSource}. Caches versions/deps per solve; prefetches transitive
 * metadata on a {@link PrefetchPool} when no preferred pin is known. Platform policy (default
 * {@link PlatformPolicy#ENFORCED}) controls BOM-map pins; without a BOM map, bare edges stay
 * floors and the highest floor an edge declares wins. BOM/lock prefs seed lazy singleton universes via {@link #preferredVersion}.
 * POM exclusions strip modules when expanding a package.
 */
public final class MavenPackageSource implements PackageSource {

    private static final Set<String> FOLLOWED_SCOPES = Set.of("compile", "runtime");

    private final RepoGroup repos;
    private final EffectivePomBuilder pomBuilder;
    private final Map<String, String> bomConstraints;
    private final PlatformPolicy platformPolicy;
    private final UnmappedPolicy unmappedPolicy;
    private final KmpRedirects kmp;

    /** Locked versions from a prior lock file — preferred but NOT hard-pinned. Mutable so one shared source can update prefs across main/test/processor solves. */
    private volatile Map<String, String> lockedVersionPrefs;

    /** Versions the lock a floating pass replaces held, keyed like {@link #lockedVersionPrefs}; see {@link #floorVersion}. */
    private volatile Map<String, String> floorVersions = Map.of();

    /** See {@link #setFloorManaged}. */
    private Set<String> floorManaged = Set.of();

    /** Per managed {@code group:artifact}, the BOM or {@code [java.managed-dependencies]} entry its pin came from. */
    private volatile PinOrigins pinOrigins = PinOrigins.NONE;

    /**
     * GA keys the manifest asked for with the {@code snapshot} selector — the one opt-in that wants
     * pre-releases. Mutable for the same reason as {@link #lockedVersionPrefs}.
     */
    private volatile Set<String> snapshotPackages = Set.of();

    /** The {@code group:artifact}s some POM edge asked for as {@code LATEST}, keyed like {@link #snapshotPackages}. */
    private final Set<String> latestEdges = ConcurrentHashMap.newKeySet();

    /**
     * {@code group:artifact} → the exact version the project declares for it. Together with {@link
     * #declaredVersions} these are the versions a repository walk must find before it stops, the way
     * Maven asks every repository for an exact version rather than the first catalog that answers.
     */
    private volatile Map<String, String> exactRoots = Map.of();

    /** pkg → its compact candidate window; see {@link #cachedCandidates}. */
    private final Map<String, Cached> versionCache = new ConcurrentHashMap<>();
    /** pkg → its full advertised history; see {@link #cachedCandidates}. */
    private final Map<String, Cached> expandedVersionCache = new ConcurrentHashMap<>();

    /**
     * The candidate read running now per cache and package; see {@link #cachedCandidates}. Holds
     * only reads in flight, each removed as it ends.
     */
    private final Map<String, CompletableFuture<Cached>> candidateReads = new ConcurrentHashMap<>();

    /**
     * Runs between a candidate read's look in its cache and its claim on the read: the window in
     * which another caller's read of the same package can finish and land. Package-visible so a
     * test can hold a caller there.
     */
    static volatile Runnable candidatesMissed = () -> {};

    /**
     * What a read asked: the versions something named, the repositories, and whether snapshots
     * counted. A grant or a {@code LATEST} edge changes the last two for a package read before it,
     * whose answer then no longer stands, however the read and the edge interleaved.
     */
    private record Asked(Set<String> wanted, RepoGroup repos, boolean snapshots) {
        boolean covers(Asked now) {
            return repos == now.repos && snapshots == now.snapshots && wanted.containsAll(now.wanted);
        }
    }

    /** A candidate list with what it was read for, stored as one entry so the two never disagree. */
    private record Cached(List<String> versions, Asked asked) {}

    /** Reads one candidate list from the repositories. */
    @FunctionalInterface
    private interface CandidateRead {
        List<String> read() throws IOException, InterruptedException;
    }

    /**
     * Raw POM edge cache keyed by {@code pkg@version} only. Exclusion filtering is applied
     * per-call so backtracking does not re-parse EffectivePoms under shifting exclusion keys.
     */
    private final Map<String, Expansion> rawDepsCache = new ConcurrentHashMap<>();

    /**
     * {@link #rawDepsCache} for the graphs that substitute no workspace coordinate (the processor
     * path, {@link #setWorkspaceSubstitution}): their edges onto a member's coordinate are the
     * published artifact's.
     */
    private final Map<String, Expansion> toolRawDepsCache = new ConcurrentHashMap<>();

    /** Whether the graph being solved has the workspace serve its members' coordinates. */
    private volatile boolean substituting = true;

    /**
     * One compile/runtime edge before inherited-exclusion filtering. {@code declaredVersion} is the
     * plain version the POM wrote, or {@code null} when it wrote a range or the edge is synthetic.
     * A {@code constraintOnly} edge is a Gradle metadata {@code dependencyConstraints} entry: it
     * bounds {@code depPkg} when something else brings it in and is silent otherwise. {@code latest}
     * marks one written as Maven's {@code LATEST}. {@code platforms} names the platforms an edge
     * whose classifier names the platform is for; null for an edge every platform takes.
     */
    private record RawEdge(
            String depPkg,
            VersionSet constraint,
            Set<String> edgeExclusions,
            @Nullable String declaredVersion,
            boolean constraintOnly,
            boolean latest,
            @Nullable Set<String> platforms) {

        RawEdge(String depPkg, VersionSet constraint, Set<String> edgeExclusions, @Nullable String declaredVersion) {
            this(depPkg, constraint, edgeExclusions, declaredVersion, false, false, null);
        }
    }

    /**
     * What one POM says, read without a trace in the graph: a warm-up reads POMs no path reaches and
     * the solver ones it backtracks from. {@link #dependencies} acts on it, {@link #settled} speaks
     * of it. {@code pom} is null where the edges come from no dependency list (a member, a relocation).
     */
    private record Expansion(List<RawEdge> edges, @Nullable EffectivePom pom, RepoGroup asked) {}

    /**
     * Package key → plain version an edge expanded in this solve declared for it → the {@code
     * parentPkg@parentVersion} coordinates whose POMs declared it.
     */
    private final ConcurrentHashMap<String, ConcurrentHashMap<String, Set<String>>> declaredVersions =
            new ConcurrentHashMap<>();

    /** The versions an earlier graph fixed on this graph's classpath (see {@link GoverningVersions}). */
    private final GoverningVersions governing = new GoverningVersions();

    /** The platforms an edge whose classifier names the platform is expanded for; see {@link #setLockPlatforms}. */
    private volatile List<Platform> lockPlatforms = Platform.ALL;

    /**
     * Package key → the platforms whose edges reached it, for every package an edge whose classifier
     * names the platform reached; see {@link #platformsOf}.
     */
    private final Map<String, Set<String>> platformReached = new ConcurrentHashMap<>();

    /** Package keys any other edge reached: such a package is every platform's. */
    private final Set<String> plainReached = ConcurrentHashMap.newKeySet();

    /** The repositories dependency POMs declare, granted per subtree; see {@link DeclaredRepositories}. */
    private final DeclaredRepositories declared;

    /** The exclusions in force per package, their origins, and the edges they pruned. */
    private final ExclusionLedger exclusions = new ExclusionLedger();

    /** {@code group:artifact} → pattern → the {@code jk.toml:<handle>} entries that exclude it under the module. */
    private Map<String, Map<String, Set<String>>> managedExclusions = Map.of();

    /** See {@link #setBomExclusions}. */
    private Map<String, PlatformConstraints.BomExclusions> bomExclusions = Map.of();

    /**
     * The {@code group:artifact} coordinates the workspace builds, each at the version its own
     * manifest declares; see {@link #setWorkspaceModules}.
     */
    private Map<String, String> workspaceModules = Map.of();

    /** Per workspace coordinate a POM edge asked for, the sentence naming the first such edge. */
    private final Map<String, String> workspaceSubstitutionNotes = new ConcurrentHashMap<>();

    /** One sentence per profile, or per POM, of a decided package whose modules the graph lacks; see {@link #leftOut()}. */
    private final Set<String> leftOut = ConcurrentHashMap.newKeySet();

    /** Package key → version → why it was left out: its POM does not read as one, or asks for what has no value. */
    private final Map<String, Map<String, String>> unreadablePoms = new ConcurrentHashMap<>();

    /** Catalog and POM reads completed, speculative ones included; see {@link #readsCompleted}. */
    private final AtomicLong readsCompleted = new AtomicLong();

    /** The speculative reads run ahead of the solver; each one that ran counts as a read. */
    private final PrefetchPool prefetches = new PrefetchPool(readsCompleted::incrementAndGet);

    /** Ensures {@link #warmUp} runs once per source instance (main/test/processor share one source). */
    private final AtomicBoolean warmedUp = new AtomicBoolean();

    public MavenPackageSource(MavenRepo repo, EffectivePomBuilder pomBuilder) {
        this(RepoGroup.of(repo), pomBuilder, Map.of());
    }

    public MavenPackageSource(RepoGroup repos, EffectivePomBuilder pomBuilder) {
        this(repos, pomBuilder, Map.of());
    }

    public MavenPackageSource(RepoGroup repos, EffectivePomBuilder pomBuilder, Map<String, String> bomConstraints) {
        this(repos, pomBuilder, bomConstraints, Map.of());
    }

    /**
     * Soft-prefer variant: {@code bomConstraints} and {@code lockedVersionPrefs} move their
     * preferred versions to the front of each package's candidate list (full metadata list still
     * available). PubGrub selects the prefer first; if a constraint rules it out, it backtracks to
     * the next candidate. When both apply, the lock preference is applied last so it sits at the
     * front (a locked pin beats the BOM recommendation).
     */
    public MavenPackageSource(
            RepoGroup repos,
            EffectivePomBuilder pomBuilder,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs) {
        this(repos, pomBuilder, bomConstraints, lockedVersionPrefs, KmpRedirects.NONE, PlatformPolicy.ENFORCED);
    }

    /** As above with {@link PlatformPolicy}; unmapped fills default to MEDIATE. */
    public MavenPackageSource(
            RepoGroup repos,
            EffectivePomBuilder pomBuilder,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs,
            KmpRedirects kmp,
            PlatformPolicy platformPolicy) {
        this(repos, pomBuilder, bomConstraints, lockedVersionPrefs, kmp, platformPolicy, null);
    }

    /** Full constructor with both platform policies. */
    public MavenPackageSource(
            RepoGroup repos,
            EffectivePomBuilder pomBuilder,
            Map<String, String> bomConstraints,
            Map<String, String> lockedVersionPrefs,
            KmpRedirects kmp,
            PlatformPolicy platformPolicy,
            @Nullable UnmappedPolicy unmappedPolicy) {
        this.repos = Objects.requireNonNull(repos, "repos");
        this.pomBuilder = Objects.requireNonNull(pomBuilder, "pomBuilder");
        this.bomConstraints = Map.copyOf(Objects.requireNonNull(bomConstraints, "bomConstraints"));
        this.lockedVersionPrefs = Map.copyOf(Objects.requireNonNull(lockedVersionPrefs, "lockedVersionPrefs"));
        this.kmp = Objects.requireNonNull(kmp, "kmp");
        this.platformPolicy = platformPolicy == null ? PlatformPolicy.ENFORCED : platformPolicy;
        this.unmappedPolicy = unmappedPolicy == null ? UnmappedPolicy.MEDIATE : unmappedPolicy;
        this.declared = new DeclaredRepositories(this.repos, this.pomBuilder);
    }

    /**
     * The group {@code pkg}'s artifact is fetched from: the project's repositories, followed by any
     * a dependency POM declared for the subtree {@code pkg} was reached through.
     */
    public RepoGroup reposFor(String pkg) {
        return declared.reposFor(pkg);
    }

    /** The POM builder over {@link #reposFor}. */
    public EffectivePomBuilder pomBuilderFor(String pkg) {
        return declared.builderFor(pkg);
    }

    /**
     * One sentence per repository a dependency POM declared that served a row of {@code rows},
     * naming the repository, its URL and the POM that introduced it, and one per repository refused.
     */
    public List<String> declaredRepositoryNotes(Collection<Lockfile.Artifact> rows) {
        return declared.notes(rows);
    }

    /** {@code [java.resolve] pom-repositories}: under {@link PomRepositoriesPolicy#IGNORE} no POM's repository is consulted. */
    public void setPomRepositories(PomRepositoriesPolicy policy) {
        if (policy == PomRepositoriesPolicy.IGNORE) declared.ignoreAll();
    }

    /** Every repository a dependency POM declared during the solves, by URL, with its releases/snapshots policy. */
    public Map<String, Pom.Repository> declaredRepositoriesByUrl() {
        return declared.byUrl();
    }

    /**
     * The exclusions the manifest's {@code [java.managed-dependencies]} entries declare, per {@code
     * group:artifact}, each pattern with the {@code jk.toml:<handle>} that wrote it. They join every
     * path's view of an edge onto the module, a root's and a POM's alike, so the module expands
     * without those children wherever it is reached, as under Maven's dependencyManagement.
     */
    public void setManagedExclusions(Map<String, Map<String, Set<String>>> byModule) {
        this.managedExclusions = Map.copyOf(Objects.requireNonNull(byModule, "byModule"));
    }

    /**
     * The exclusions the platform BOMs write on a module they manage. They join what a POM's edge onto
     * the module excludes itself, as under Maven; a declared root carries them in its own list, or
     * excludes something itself and has only that ({@link PlatformConstraints#apply}).
     */
    void setBomExclusions(Map<String, PlatformConstraints.BomExclusions> byModule) {
        this.bomExclusions = Map.copyOf(byModule);
    }

    /**
     * The {@code group:artifact} coordinates the workspace's own members publish under. A POM edge
     * onto one of them is served by the member, as Maven's reactor stands in for a published
     * artifact of the same coordinate: the edge is not followed, no row is locked for it, and the
     * member's output is what every classpath carries. Set before the first expansion; the raw
     * edge cache is built under it.
     *
     * @param memberVersions {@code group:artifact} → the version that member's manifest declares.
     *     That version, not the one a POM asked for, is the single one {@link #versions} serves:
     *     the member stands in whatever the edge wanted, so two POMs naming it at different
     *     versions must not read as two pins that cannot both hold.
     */
    public void setWorkspaceModules(Map<String, String> memberVersions) {
        this.workspaceModules = Map.copyOf(Objects.requireNonNull(memberVersions, "memberVersions"));
    }

    /** Coordinates this workspace builds, so a POM edge onto one is the member and not a row. */
    public Set<String> workspaceModules() {
        return workspaceModules.keySet();
    }

    /**
     * Whether the graphs solved next have the workspace serve its members' coordinates: on for the
     * main and test graphs; off for the processor path, which runs the published tool as Maven's
     * {@code annotationProcessorPaths} does apart from the reactor. Error Prone depends on Guava,
     * and Guava's own build compiles with it: served by the member it would hold no Guava at all.
     */
    public void setWorkspaceSubstitution(boolean on) {
        substituting = on;
    }

    /** The coordinates the graph being solved takes from the workspace: {@link #workspaceModules} or none. */
    public Set<String> substitutedModules() {
        return substituted().keySet();
    }

    private Map<String, String> substituted() {
        return substituting ? workspaceModules : Map.of();
    }

    /**
     * One sentence per workspace coordinate a dependency POM asked for, sorted: which package
     * asked first, and that the member stands in for the published artifact.
     */
    public List<String> workspaceSubstitutionNotes() {
        List<String> out = new ArrayList<>(workspaceSubstitutionNotes.values());
        out.sort(null);
        return List.copyOf(out);
    }

    /**
     * What the POMs of the decided packages depend on and the graph lacks, sorted: a sentence per
     * profile only some machines activate, and per POM that gives a dependency no version.
     */
    public List<String> leftOut() {
        return leftOut.stream().sorted().toList();
    }

    /** Refresh soft-prefer lock pins for a subsequent scope solve (does not clear version/deps caches). */
    public void setLockedVersionPrefs(Map<String, String> prefs) {
        this.lockedVersionPrefs = Map.copyOf(Objects.requireNonNull(prefs, "prefs"));
    }

    /** The {@code group:artifact}s whose platform pin is a floor whatever the policy: a workspace sibling's word. */
    void setFloorManaged(Set<String> modules) {
        this.floorManaged = Set.copyOf(modules);
    }

    private PlatformPolicy policyOn(String ga) {
        return floorManaged.contains(ga) ? PlatformPolicy.FLOOR : platformPolicy;
    }

    /** The prior lock's versions a floating pass must not go below, by package key and by {@code group:artifact}. */
    public void setFloorVersions(Map<String, String> floors) {
        this.floorVersions = Map.copyOf(Objects.requireNonNull(floors, "floors"));
    }

    /**
     * Where each platform pin came from, {@code group:artifact →} a BOM's {@code group:artifact:version}
     * or a managed entry's {@code jk.toml:<handle>}: what {@link #pinnedBy} names, after a
     * {@link GoverningVersions governing version}.
     */
    void setPinOrigins(Map<String, String> gaToOrigin) {
        this.pinOrigins = new PinOrigins(gaToOrigin);
    }

    @Override
    public @Nullable String pinnedBy(String pkg, VersionSet constraint) {
        String governed = governing.pinnedBy(pkg, constraint);
        if (governed != null) return governed;
        if (pinOrigins.byModule().isEmpty()) return null;
        String ga = PackageId.parse(pkg).ga();
        return pinOrigins.of(
                ga, firstNonBlank(bomConstraints.get(ga), bomConstraints.get(pkg)), policyOn(ga), constraint);
    }

    /**
     * Declare which packages were requested with {@code snapshot}, keyed by {@code group:artifact}.
     *
     * <p>Every other floating selector resolves to stable releases only, which is what the compact
     * candidate window enforces. {@code snapshot} is the sanctioned way out, so those packages skip
     * that narrowing and take the newest advertised version, pre-release or not.
     */
    public void setSnapshotPackages(Set<String> gaKeys) {
        this.snapshotPackages = Set.copyOf(Objects.requireNonNull(gaKeys, "gaKeys"));
        // Both lists differ for snapshot packages, so one cached under the previous policy would be
        // stale.
        versionCache.clear();
        expandedVersionCache.clear();
    }

    /**
     * Reset per-solve expansion state before another scope solve on this shared source. Exclusion
     * registrations (and the expansion records that drive the stale-expansion fixpoint) are facts
     * about the <em>current</em> graph's paths: with intersection semantics a clean main-scope path
     * collapses a child's exclusion set to empty, and carrying that into the test/processor solve
     * would over-include modules that every path in the new graph excludes.
     * Version and raw-POM-edge caches survive — raw edges are cached before exclusion filtering,
     * so they are graph-independent.
     */
    public void resetSolveScopedState() {
        exclusions.reset();
        declaredVersions.clear();
    }

    /** The view the solved graph settled on for each of its packages; see {@link ExclusionLedger#hold}. */
    Map<String, Map<String, Set<String>>> exclusionViews(Resolution solved) {
        return exclusions.views(solved.modules().keySet());
    }

    /** What each edge of the solved graph leaves out below its package; see {@link ExclusionLedger#onEdges}. */
    Map<String, Map<String, Set<String>>> exclusionsOnEdges(Resolution solved) {
        return exclusions.onEdges(solved.modules().keySet());
    }

    /** Hold main's packages to the views main's graph settled on, until the next reset. */
    void holdExclusions(Map<String, Map<String, Set<String>>> views) {
        exclusions.hold(views);
    }

    /** The versions an earlier graph fixed on the classpath of the graph about to be solved. */
    public void setGoverningVersions(Map<String, String> gaToVersion) {
        governing.set(gaToVersion);
    }

    /** Every root the project declares with an exact pin, {@code group:artifact → version}. */
    public void setExactRoots(Map<String, String> gaToVersion) {
        this.exactRoots = Map.copyOf(Objects.requireNonNull(gaToVersion, "gaToVersion"));
    }

    /**
     * The versions of {@code pkg} something has asked for by name: the project's exact pin, the
     * version a platform BOM manages it at, and every plain version a POM edge wrote. A repository
     * walk continues past the first catalog until it has seen them all — a BOM pin published only
     * to a later repository is otherwise refused as a version nothing advertises.
     */
    private Set<String> wantedVersions(String pkg) {
        LinkedHashSet<String> out = new LinkedHashSet<>(declaredVersions(pkg).keySet());
        String ga = PackageId.parse(pkg).ga();
        String root = firstNonBlank(exactRoots.get(pkg), exactRoots.get(ga));
        if (root != null) out.add(root);
        String bom = firstNonBlank(bomConstraints.get(ga), bomConstraints.get(pkg));
        if (bom != null) out.add(bom);
        return out;
    }

    /**
     * The cached candidate list of {@code pkg}, recomputed when a version was asked for after it
     * was computed: a later edge naming a version the first repository never listed is exactly
     * what must send the walk on to the next one. The read runs outside the map, since a
     * repository read can take seconds and a lock on the entry would stall every other package
     * in its bin; the result is installed only while no entry that {@linkplain Asked#covers
     * covers} it has landed, so no list is ever labelled with a question it does not answer.
     *
     * <p>One read per package and cache at a time: the warm-up and the solver's decide ask for the
     * same package, and a caller that finds a read running waits for it and takes its list when it
     * covers {@code wanted}. The caller that claims the read looks in the cache once more first,
     * since a read can end and land between its first look and its claim; without that second
     * look, a catalog no memo below vouches for (a loopback repository's) was asked for twice.
     * A leader's failure is not the waiter's: it looks again and reads itself.
     */
    private List<String> cachedCandidates(Map<String, Cached> cache, String pkg, Set<String> wanted, CandidateRead read)
            throws IOException, InterruptedException {
        Set<String> named = Set.copyOf(wanted);
        String flight = (cache == versionCache ? "window|" : "history|") + pkg;
        while (true) {
            Asked asked = new Asked(named, declared.reposFor(pkg), isSnapshotPackage(pkg));
            Cached current = cache.get(pkg);
            if (current != null && current.asked().covers(asked)) return current.versions();
            candidatesMissed.run();
            CompletableFuture<Cached> mine = new CompletableFuture<>();
            CompletableFuture<Cached> theirs = candidateReads.putIfAbsent(flight, mine);
            if (theirs != null) {
                Cached led;
                try {
                    led = theirs.get();
                } catch (ExecutionException | CancellationException leaderFailed) {
                    continue;
                }
                if (led.asked().covers(asked)) return led.versions();
                continue;
            }
            try {
                Cached landed = cache.get(pkg);
                Cached fresh = landed != null && landed.asked().covers(asked) ? landed : new Cached(read.read(), asked);
                Cached installed = cache.compute(
                        pkg, (k, cached) -> cached != null && cached.asked().covers(asked) ? cached : fresh);
                mine.complete(installed);
                return installed.versions();
            } catch (Throwable failure) {
                mine.completeExceptionally(failure);
                throw failure;
            } finally {
                candidateReads.remove(flight, mine);
            }
        }
    }

    @Override
    public boolean unasked(String pkg) {
        return declared.reposFor(pkg).unasked(withVersion(pkg, "any"));
    }

    @Override
    public List<String> refusalNotes(String pkg) {
        List<String> out = new ArrayList<>(new TreeMap<>(unreadablePoms.getOrDefault(pkg, Map.of())).values());
        RepoGroup group = declared.reposFor(pkg);
        for (RepositorySpec spec : group.blocked()) out.add(blockedNote(spec));
        for (MavenRepo repo : group.passedOver()) out.add(passedOverNote(repo));
        String display = PackageId.parse(pkg).display();
        String groupId = PackageId.parse(pkg).group();
        for (String outranked : group.outranked(groupId)) {
            out.add("repository `" + outranked + "` claims " + groupId + " too and was not asked: the claim of `"
                    + String.join("`, `", group.claimantNames(groupId)) + "` is stronger; have the workspace root"
                    + " claim the group for `" + outranked + "` as well");
        }
        // Offline no repository was asked, so none is told to lack it.
        for (String wanted : unasked(pkg) ? Set.<String>of() : wantedVersions(pkg)) {
            String note = LocalInstallNotes.of(group, withVersion(pkg, wanted), display);
            if (note != null) out.add(note);
        }
        return List.copyOf(out);
    }

    /**
     * The line a blocked repository earns when a package resolves nowhere: it was known and not
     * asked, with the way out — for a plaintext {@code http://} one, https or allow-insecure.
     */
    public static String blockedNote(RepositorySpec spec) {
        String where = "repositories." + spec.name();
        boolean plaintext = "http".equalsIgnoreCase(spec.url().getScheme())
                && !RepositorySpec.loopback(spec.url().getHost());
        return "repository `" + spec.name() + "` at " + SafeUri.forMessage(spec.url()) + " is blocked"
                + (plaintext
                        ? ": plain http; use https or set allow-insecure = true"
                        : "; remove blocked = true from [" + where + "] to use it");
    }

    /**
     * The line a passable repository nothing answered at, or that refused access, earns when a
     * package resolves nowhere: it was passed over, as a blocked one is, with what it met and the
     * ways out.
     */
    static String passedOverNote(MavenRepo repo) {
        return "repository `" + repo.name() + "` at " + SafeUri.forMessage(repo.baseUrl()) + " skipped ("
                + repo.unreachableFault() + "); fix its url or credentials, or remove it from [java.repositories]";
    }

    /** Every transitive constraint a governing version overrode so far, one rendered line each, sorted. */
    public List<String> governingOverrides() {
        return governing.renderedOverrides();
    }

    /**
     * The platforms the lock covers: an edge whose classifier a POM spells with a platform property
     * ({@code ${javafx.platform}}, {@code ${os.detected.classifier}}) becomes one edge per classifier
     * those platforms value it to. Set before the solve; {@link Platform#ALL} by default.
     */
    public void setLockPlatforms(List<Platform> platforms) {
        this.lockPlatforms = List.copyOf(platforms);
    }

    /**
     * The platform words of {@code pkg}, a package only edges whose classifier names the platform
     * reached ({@code org.openjfx:javafx-graphics:jar:mac} → {@code darwin-amd64}), sorted; null for
     * a package every platform takes.
     */
    public @Nullable List<String> platformsOf(String pkg) {
        Set<String> reached = platformReached.get(pkg);
        if (reached == null || plainReached.contains(pkg)) return null;
        List<String> out = new ArrayList<>(reached);
        out.sort(null);
        return List.copyOf(out);
    }

    /**
     * {@code dep} of {@code pkg}, whose classifier names the platform, where {@code spelled} has no
     * value for some platform the lock covers (OpenJFX publishes nothing for Windows on arm64); null
     * when it has one for each, an exclusion prunes the edge, or the workspace builds the module.
     */
    Resolution.@Nullable Valueless valueless(String pkg, Pom.Dep dep, EffectivePom.PlatformClassifier spelled) {
        String version = dep.version();
        if (version == null || substituted().containsKey(dep.module())) return null;
        List<String> none = lockPlatforms.stream()
                .map(Platform::word)
                .filter(word -> !spelled.byPlatform().containsKey(word))
                .toList();
        String name = packageKey(dep, spelled.expression());
        if (none.isEmpty() || isExcluded(name, exclusions.exclusionsFor(pkg))) return null;
        return new Resolution.Valueless(name, version.trim(), none);
    }

    private VersionSet governedOrOwn(String parentPkg, String parentVersion, RawEdge edge) {
        return governing.constraintFor(
                parentPkg, parentVersion, edge.depPkg(), edge.constraint(), edge.declaredVersion());
    }

    @Override
    public Map<String, Set<String>> declaredVersions(String pkg) {
        Map<String, Set<String>> out = new LinkedHashMap<>();
        Map<String, Set<String>> declared = declaredVersions.get(pkg);
        if (declared != null) declared.forEach((version, parents) -> out.put(version, Set.copyOf(parents)));
        return out;
    }

    private void declare(String pkg, String version, String parentPkg, String parentVersion) {
        declaredVersions
                .computeIfAbsent(pkg, k -> new ConcurrentHashMap<>())
                .computeIfAbsent(version, k -> ConcurrentHashMap.newKeySet())
                .add(parentPkg + "@" + parentVersion);
    }

    /**
     * True when {@code pkg} was requested with the {@code snapshot} selector, or a POM edge onto it
     * wrote Maven's {@code LATEST}, which names the newest version of any kind.
     */
    private boolean isSnapshotPackage(String pkg) {
        if (snapshotPackages.isEmpty() && latestEdges.isEmpty()) return false;
        String ga = PackageId.parse(pkg).ga();
        return snapshotPackages.contains(pkg) || snapshotPackages.contains(ga) || latestEdges.contains(ga);
    }

    /**
     * The edge a POM writes as {@code LATEST} or {@code RELEASE}: a platform pin
     * on the module stands as it does for every edge; otherwise the edge admits every version and
     * the solver takes the newest candidate, the way Maven reads the repository's {@code <latest>}
     * or {@code <release>}. {@code LATEST} widens the module's candidate window to snapshots and
     * pre-releases where a repository serves them; {@code RELEASE} keeps the stable window.
     */
    private RawEdge metaversionEdge(
            String depPkg, String metaversion, Set<String> edgeExclusions, @Nullable Set<String> platforms) {
        String ga = PackageId.parse(depPkg).ga();
        String bomPin = firstNonBlank(bomConstraints.get(ga), bomConstraints.get(depPkg));
        if (bomPin != null) {
            VersionSet pinned = constraintForManagedEdge(depPkg, bomPin);
            return new RawEdge(depPkg, pinned, edgeExclusions, null, false, false, platforms);
        }
        boolean latest = MavenMetaversion.of(metaversion) == MavenMetaversion.LATEST;
        return new RawEdge(depPkg, VersionSet.ALL, edgeExclusions, null, false, latest, platforms);
    }

    /**
     * Lock pin wins over BOM pin (same order as {@link #versions} soft-prefer). Used by the solver to
     * seed a lazy singleton universe without maven-metadata.
     */
    @Override
    public Optional<String> preferredVersion(String pkg) {
        String ga = PackageId.parse(pkg).ga();
        if (isSnapshotPackage(pkg)) {
            // `snapshot` means "the newest thing published", so it outranks a lock pin — a re-lock is
            // precisely when it should move. Seeding a singleton universe here also keeps
            // AllowedSet#choosePreferred's stable preference from quietly handing back an older
            // release than the pre-release that was asked for.
            try {
                // The solver asks on every decision: the full history is read and sorted once per wanted set.
                String newest = CandidateWindow.highestOf(expandedVersions(pkg));
                if (newest != null) return Optional.of(newest);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            } catch (IOException e) {
                // The pin stands, and the lock says so: an outage does not read as nothing newer.
                String pin = firstNonBlank(lockedVersionPrefs.get(pkg), lockedVersionPrefs.get(ga));
                RunNotices.warnOnce(
                        "repo-snapshot-unread:" + ga,
                        () -> "jk: warning: " + ga + ": its newest snapshot is unknown, "
                                + (pin == null ? "" : "the lock's " + pin + " is kept: ") + e.getMessage());
            }
        }
        String lock = firstNonBlank(lockedVersionPrefs.get(pkg), lockedVersionPrefs.get(ga));
        if (lock != null) return Optional.of(lock);
        String bom = firstNonBlank(bomConstraints.get(ga), bomConstraints.get(pkg));
        if (bom != null) return Optional.of(bom);
        return Optional.empty();
    }

    @Override
    public Optional<String> floorVersion(String pkg) {
        return Optional.ofNullable(firstNonBlank(
                floorVersions.get(pkg), floorVersions.get(PackageId.parse(pkg).ga())));
    }

    private static @Nullable String firstNonBlank(@Nullable String a, @Nullable String b) {
        if (a != null && !a.isBlank()) return a;
        if (b != null && !b.isBlank()) return b;
        return null;
    }

    /**
     * FLOOR lower bound: the higher of the platform pin and the edge's own declared version
     * a floor must never clamp an edge below what its POM requires.
     */
    private static String floorOf(String bomPin, String edgeVersion) {
        if (edgeVersion == null || edgeVersion.isEmpty()) return bomPin;
        return Versions.compare(edgeVersion, bomPin) > 0 ? edgeVersion : bomPin;
    }

    @Override
    public List<String> versions(String pkg) throws IOException, InterruptedException {
        String memberVersion = substituted().get(PackageId.parse(pkg).ga());
        // One catalog entry, the member's own version: the edge onto it carries no constraint, so
        // this is what every POM that asked for the coordinate selects, in any order, every run.
        if (memberVersion != null) return List.of(memberVersion);
        Set<String> wanted = wantedVersions(pkg);
        return cachedCandidates(versionCache, pkg, wanted, () -> {
            // The pick is the soft-prefer pin, a version an edge declared, or one of the newest
            // releases when only a range is in play, so a short window suffices.
            // Full maven-metadata histories (80+ versions) made PubGrub thrash on Quarkus test graphs.
            List<String> ordered = orderedVersions(pkg, wanted);
            // `snapshot` asked for the bleeding edge explicitly, so leave its window unnarrowed.
            List<String> result = List.copyOf(
                    isSnapshotPackage(pkg) ? CandidateWindow.highest(ordered) : CandidateWindow.of(ordered));
            readsCompleted.incrementAndGet();
            return result;
        });
    }

    /**
     * Un-capped candidate list for the solver's widen-on-failure pathwhen every
     * compact candidate is ruled out (a Maven range below the top releases, backtracking past
     * the pin), the solver re-expands from the full advertised history instead of hard-failing
     * a satisfiable graph. The solver caps it outside its wide retry.
     */
    @Override
    public List<String> expandedVersions(String pkg) throws IOException, InterruptedException {
        // The member's version is its whole history: widening never reads a repository for it.
        String memberVersion = substituted().get(PackageId.parse(pkg).ga());
        if (memberVersion != null) return List.of(memberVersion);
        Set<String> wanted = wantedVersions(pkg);
        return cachedCandidates(expandedVersionCache, pkg, wanted, () -> {
            List<String> result = List.copyOf(orderedVersions(pkg, wanted));
            readsCompleted.incrementAndGet();
            return result;
        });
    }

    @Override
    public long readsCompleted() {
        return readsCompleted.get();
    }

    @Override
    public String waitingOn() {
        return InFlightRequests.waitingOn();
    }

    /**
     * Advertised versions, highest-first, BOM/lock soft-prefers front-loaded. Snapshots are
     * candidates only for a {@code snapshot} package or when a wanted version is one.
     */
    private List<String> orderedVersions(String pkg, Set<String> wanted) throws IOException, InterruptedException {
        boolean snapshots = isSnapshotPackage(pkg) || wanted.stream().anyMatch(Versions::isSnapshot);
        List<String> available = declared.reposFor(pkg).availableVersions(withVersion(pkg, "any"), wanted, snapshots);
        List<String> sorted = new ArrayList<>(available);
        sorted.sort((a, b) -> Versions.compare(b, a));

        // BOM + lock soft-prefer are GA-scoped (one pin applies to every classifier of the GA).
        // Later calls win the front — mirror preferredVersion's precedence exactly
        // (lock pkg > lock ga > bom ga > bom pkg) or classifier duals pick divergent
        // versions between the lazy-seed and expanded paths.
        String ga = PackageId.parse(pkg).ga();
        preferBom(sorted, bomConstraints.get(pkg));
        preferBom(sorted, bomConstraints.get(ga));
        preferFirst(sorted, lockedVersionPrefs.get(ga));
        preferFirst(sorted, lockedVersionPrefs.get(pkg));
        return sorted;
    }

    /**
     * BOM soft-prefer: move {@code pin} to front when it is already in the metadata list. Does
     * <em>not</em> invent a missing pininserting unreleased/stale pins that sit below
     * transitive floors made PubGrub thrash on Quarkus-sized graphs.
     */
    static void preferBom(List<String> versions, @Nullable String pin) {
        if (pin == null || pin.isBlank()) return;
        if (versions.isEmpty()) {
            // Empty metadata: keep pin as the only candidate (versionless platform roots).
            versions.add(pin);
            return;
        }
        if (versions.remove(pin)) {
            versions.add(0, pin);
        }
    }

    /**
     * Move {@code preferred} to index 0 when it is already in {@code versions}. No-op when {@code
     * preferred} is null or absent (lock prefs never invent versions).
     */
    static void preferFirst(List<String> versions, @Nullable String preferred) {
        if (preferred == null || preferred.isBlank()) return;
        if (versions.isEmpty()) return;
        if (versions.getFirst().equals(preferred)) return;
        if (versions.remove(preferred)) {
            versions.add(0, preferred);
        }
    }

    @Override
    public List<Term> dependencies(String pkg, String version) throws IOException, InterruptedException {
        if (substituted().containsKey(PackageId.parse(pkg).ga())) return List.of();
        Map<String, Set<String>> view = exclusions.viewFor(pkg);
        Set<String> excl = view.keySet();
        Expansion read = rawEdges(pkg, version);
        List<RawEdge> raw = read.edges();
        refuseUnvalued(pkg, version, raw, excl);
        for (RawEdge edge : raw) {
            if (edge.latest()) latestEdges.add(gaOf(edge.depPkg()));
        }
        if (read.pom() != null) {
            List<String> children = raw.stream().map(RawEdge::depPkg).toList();
            declared.propagate(pkg, read.pom(), children);
        }
        List<Term> out = new ArrayList<>(raw.size());
        Set<String> kept = new LinkedHashSet<>();
        Set<String> filtered = new LinkedHashSet<>();
        for (RawEdge edge : raw) {
            if (edge.constraintOnly()) {
                // Not a path to the module, so it neither obeys nor registers exclusions. The
                // solver reads the negative term as "absent or within": the module stays out
                // unless an edge brings it in, and then sits within the constraint.
                if (edge.declaredVersion() != null) declare(edge.depPkg(), edge.declaredVersion(), pkg, version);
                out.add(Term.negative(
                        edge.depPkg(), governedOrOwn(pkg, version, edge).complement()));
                continue;
            }
            if (isExcluded(edge.depPkg(), excl)) {
                filtered.add(edge.depPkg());
                continue;
            }
            // Cascade parent exclusions + edge exclusions onto the child, under this coordinate as
            // the origin. Registered even when empty: an unencumbered path is exactly what has to
            // collapse the child's set to nothing.
            kept.add(edge.depPkg());
            Map<String, Set<String>> onEdge = new LinkedHashMap<>();
            if (!edge.edgeExclusions().isEmpty()) {
                Set<String> origin = Set.of(ExclusionLedger.gaOf(pkg) + "@" + version);
                for (String pattern : edge.edgeExclusions()) exclude(onEdge, pattern, origin);
            }
            addManagedExclusions(onEdge, edge.depPkg());
            addBomExclusions(onEdge, edge.depPkg());
            Map<String, Set<String>> child = new LinkedHashMap<>(view);
            onEdge.forEach((pattern, from) -> exclude(child, pattern, from));
            exclusions.register(edge.depPkg(), pkg + "@" + version, child);
            exclusions.edge(edge.depPkg(), pkg + "@" + version, onEdge.keySet());
            if (edge.declaredVersion() != null && PomInterpolation.unvalued(edge.declaredVersion()) == null) {
                declare(edge.depPkg(), edge.declaredVersion(), pkg, version);
            }
            out.add(Term.positive(edge.depPkg(), allowed(pkg, version, edge)));
        }
        // What this expansion kept and dropped, so the resolver can tell once the round has
        // decided whether the converged set disagrees with either.
        exclusions.recordExpansion(pkg, version, kept, filtered);
        List<Term> immutable = List.copyOf(out);
        prefetchTransitiveAsync(immutable);
        return immutable;
    }

    /**
     * Refuses {@code pkg@version} where its POM asks for a package by a property nothing gives a value,
     * in the coordinate or the version. One an exclusion leaves out, or whose version a BOM or a
     * declared dependency gives, is no fault.
     */
    private void refuseUnvalued(String pkg, String version, List<RawEdge> raw, Set<String> excl)
            throws VersionUnavailableException {
        for (RawEdge edge : raw) {
            String property = PomInterpolation.unvalued(edge.depPkg());
            if (property == null && allowed(pkg, version, edge) == edge.constraint()) {
                property = PomInterpolation.unvalued(edge.declaredVersion());
            }
            if (property == null || edge.constraintOnly() || isExcluded(edge.depPkg(), excl)) continue;
            String asked = PackageId.parse(edge.depPkg()).display();
            String why = "the POM of " + gaOf(pkg) + ":" + version + " depends on " + asked
                    + (edge.declaredVersion() == null ? "" : ":" + edge.declaredVersion())
                    + ", and nothing gives " + property + " a value; exclude " + gaOf(edge.depPkg())
                    + (asked.contains("${") ? "" : ", or declare it with a version");
            unreadable(pkg, version, why);
            throw VersionUnavailableException.unreadable(why, new PomParseException(why));
        }
    }

    /**
     * {@link #governedOrOwn}, and any version where the POM's own names a property without a value and
     * the project declares the package.
     */
    private VersionSet allowed(String pkg, String version, RawEdge edge) {
        VersionSet governed = governedOrOwn(pkg, version, edge);
        return governed == edge.constraint()
                        && exactRoots.containsKey(gaOf(edge.depPkg()))
                        && PomInterpolation.unvalued(edge.declaredVersion()) != null
                ? VersionSet.ALL
                : governed;
    }

    private void unreadable(String pkg, String version, String why) {
        unreadablePoms.computeIfAbsent(pkg, k -> new ConcurrentHashMap<>()).put(version, why);
    }

    /** POM edges for {@code pkg@version}, cached without inherited exclusions; a read, with no say in the graph. */
    private Expansion rawEdges(String pkg, String version) throws IOException, InterruptedException {
        // One read of the graph's mode: the edges onto members differ with it, so each mode has a cache.
        boolean substitute = substituting;
        Map<String, String> members = substitute ? workspaceModules : Map.of();
        Map<String, Expansion> cache = substitute ? rawDepsCache : toolRawDepsCache;
        RepoGroup asked = declared.reposFor(pkg);
        // The member stands in for this coordinate, and no repository publishes it at the
        // member's own version. It contributes no edges, so there is no POM to read.
        if (members.containsKey(PackageId.parse(pkg).ga())) return new Expansion(List.of(), null, asked);
        // GA@ver: jar/aar (and classifiers) share one POM; BOM warm seeds the default jar: key.
        String key = rawEdgesCacheKey(pkg, version);
        Expansion hit = cache.get(key);
        if (hit != null && hit.asked() == asked) return hit;
        // A relocation's one edge keeps the asking package's type and classifier, so it is cached
        // per package rather than per POM.
        String packageKey = Interned.of(pkg + "@" + version);
        hit = cache.get(packageKey);
        if (hit != null && hit.asked() == asked) return hit;

        Coordinate coord = withVersion(pkg, version);
        EffectivePom pom;
        try {
            pom = declared.builderFor(pkg).build(coord);
        } catch (MavenRepo.ArtifactNotFoundException e) {
            throw new VersionUnavailableException(e.getMessage());
        } catch (PomParseException e) {
            String why = "the POM of " + coord.toGav() + " does not read as one: " + e.getMessage();
            unreadable(pkg, version, why);
            throw VersionUnavailableException.unreadable(why, e);
        } finally {
            readsCompleted.incrementAndGet();
        }
        // <distributionManagement><relocation>: this coordinate moved. The stub has no classes and
        // no dependencies of its own, so its one edge is to the target — which is how Maven and
        // Gradle render it too. Chains terminate because each hop is a normal package expansion.
        // The edge carries the target's version the way a POM dependency carries its own: a floor
        // that a higher floor on another edge onto the target may raise, so a stub whose line ended
        // at one version does not pin the target below what the rest of the graph needs.
        Pom.Relocation moved = pom.relocation();
        if (moved != null && moved.redirects(coord)) {
            Coordinate to = moved.applyTo(coord);
            String toPkg = relocatedPackage(pkg, to);
            VersionSet target = constraintForManagedEdge(toPkg, to.version());
            Expansion redirect =
                    new Expansion(List.of(new RawEdge(toPkg, target, Set.of(), to.version())), null, asked);
            cache.put(packageKey, redirect);
            return redirect;
        }

        List<RawEdge> out = new ArrayList<>();
        var kmpSelection = kmp.selectionFor(pkg, version);
        Set<String> kmpDropped = Set.of();
        if (kmpSelection.isPresent()) {
            var target = kmpSelection.get().target();
            String targetPkg =
                    PackageId.ofGa(target.group() + ":" + target.module()).key();
            out.add(new RawEdge(targetPkg, VersionSet.exact(target.version()), Set.of(), null));
            kmpDropped = kmpSelection.get().allTargets();
        }
        // Gradle metadata constraints: how androidx keeps a family on one version (core-ktx
        // constrains core to its own version and back). Each participates in conflict resolution
        // for a module already in the graph without adding it — Gradle's semantics.
        for (GradleModuleMetadata.Constraint c : kmp.constraintsFor(pkg, version)) {
            String depPkg = PackageId.ofGa(c.group() + ":" + c.module()).key();
            String spec = c.version().trim();
            String declared =
                    spec.isEmpty() || c.strictly() || VersionSelectors.looksLikeMavenRange(spec) ? null : spec;
            out.add(new RawEdge(depPkg, constraintForGmmConstraint(depPkg, c), Set.of(), declared, true, false, null));
        }
        // A Gradle module's runtime dependency on another module's test fixtures: its POM names only
        // the plain module, so the fixtures jar (classifier test-fixtures) is an edge of its own.
        for (GradleModuleMetadata.FixtureDependency f : kmp.fixturesFor(pkg, version)) {
            String fixturesPkg =
                    PackageId.of(f.group(), f.module(), "jar", "test-fixtures").key();
            out.add(new RawEdge(
                    fixturesPkg, constraintForManagedEdge(fixturesPkg, f.version()), Set.of(), f.version()));
        }
        for (Pom.Dep dep : pom.dependencies()) {
            if (kmpDropped.contains(dep.module())) continue;
            if (!followed(dep)) continue;
            // Said once the package is decided (settled).
            if (dep.version() == null || dep.version().isBlank()) continue;
            String memberVersion = members.get(dep.module());
            if (memberVersion != null) {
                // Unconstrained on purpose. The member answers the edge whatever version it named,
                // so two POMs asking for different versions are not a conflict to report about a
                // coordinate that never reaches the lock.
                out.add(new RawEdge(packageKey(dep), VersionSet.ALL, Set.of(), memberVersion));
                continue;
            }
            Set<String> edgeExcl = modulesOf(dep.exclusions());
            String edgeVersion = dep.version().trim();
            EffectivePom.PlatformClassifier spelled = pom.platformClassifier(dep);
            Map<String, Set<String>> depPkgs = spelled == null ? Map.of() : platformPackages(dep, spelled);
            for (String depPkg : spelled == null ? List.of(packageKey(dep)) : depPkgs.keySet()) {
                Set<String> platforms = depPkgs.get(depPkg);
                if (MavenMetaversion.of(edgeVersion) != null) {
                    out.add(metaversionEdge(depPkg, edgeVersion, edgeExcl, platforms));
                    continue;
                }
                VersionSet constraint = constraintForManagedEdge(depPkg, edgeVersion);
                boolean bare = !VersionSelectors.looksLikeMavenRange(edgeVersion)
                        && (PomInterpolation.unvalued(edgeVersion) == null || !managedByBom(depPkg));
                String declared = bare ? edgeVersion : null;
                out.add(new RawEdge(depPkg, constraint, edgeExcl, declared, false, false, platforms));
            }
        }
        Expansion read = new Expansion(List.copyOf(out), pom, asked);
        cache.put(key, read);
        return read;
    }

    private boolean managedByBom(String depPkg) {
        return firstNonBlank(bomConstraints.get(gaOf(depPkg)), bomConstraints.get(depPkg)) != null;
    }

    /** Whether a consumer of the POM takes {@code dep}, by its scope and as no optional one. */
    private static boolean followed(Pom.Dep dep) {
        String scope = dep.scope();
        return !dep.optional() && (scope == null || scope.isEmpty() || FOLLOWED_SCOPES.contains(scope));
    }

    /** The modules {@code pom}, of {@code pkg}, depends on with no version from it or what manages it, less those its platform's variant replaces. */
    private List<String> versionless(String pkg, String version, EffectivePom pom)
            throws IOException, InterruptedException {
        List<String> out = pom.dependencies().stream()
                .filter(dep ->
                        followed(dep) && (dep.version() == null || dep.version().isBlank()))
                .map(Pom.Dep::module)
                .distinct()
                .toList();
        if (out.isEmpty()) return out;
        Set<String> replaced =
                kmp.selectionFor(pkg, version).map(s -> s.allTargets()).orElse(Set.of());
        return out.stream().filter(ga -> !replaced.contains(ga)).toList();
    }

    /**
     * Say what the POMs of a solved graph say: which platforms reached a package, which edges a
     * member of the workspace serves, and which dependencies were left out. Read off the packages the
     * solve ended with, so a POM that was only read, ahead of the solver or on a path it took back,
     * says nothing.
     */
    void settled(Map<String, String> decisions) throws IOException, InterruptedException {
        Set<String> held = new HashSet<>();
        for (String pkg : decisions.keySet()) held.add(gaOf(pkg));
        for (Map.Entry<String, String> decision : decisions.entrySet()) {
            String pkg = decision.getKey();
            if (substituted().containsKey(gaOf(pkg)) || !PackageId.isMavenPackageKey(pkg)) continue;
            Expansion read = rawEdges(pkg, decision.getValue());
            passedOver(pkg, decision.getValue());
            Set<String> excluded = exclusions.exclusionsFor(pkg);
            Set<String> dropped = new HashSet<>(excluded);
            PlatformConstraints.BomExclusions managed = bomExclusions.get(gaOf(pkg));
            if (managed != null) dropped.addAll(managed.patterns());
            if (read.pom() != null) {
                // What the graph holds by another edge, or an exclusion keeps off it, is not missing.
                Predicate<String> missing = ga ->
                        !held.contains(ga) && !isExcluded(PackageId.ofGa(ga).key(), dropped);
                for (Pom.UnreadProfile profile : read.pom().unreadProfiles()) {
                    List<String> left =
                            profile.modules().stream().filter(missing).toList();
                    if (!left.isEmpty()) leftOut.add(profile.leavesOut(left));
                }
                List<String> bare = versionless(pkg, decision.getValue(), read.pom()).stream()
                        .filter(missing)
                        .toList();
                if (!bare.isEmpty())
                    leftOut.add("the POM of " + gaOf(pkg) + ":" + decision.getValue() + " depends on "
                            + String.join(", ", bare)
                            + " and gives no version; the lock leaves it out: declare it if you need it");
            }
            for (RawEdge edge : read.edges()) {
                String depPkg = edge.depPkg();
                if (edge.constraintOnly() || isExcluded(depPkg, excluded)) continue;
                if (edge.platforms() == null) plainReached.add(depPkg);
                else
                    platformReached
                            .computeIfAbsent(depPkg, k -> ConcurrentHashMap.newKeySet())
                            .addAll(edge.platforms());
                String module = gaOf(depPkg);
                if (substituted().containsKey(module)) {
                    workspaceSubstitutionNotes.putIfAbsent(
                            module,
                            gaOf(pkg) + " " + decision.getValue() + " depends on " + module
                                    + ", which this workspace builds; the module is used and not locked");
                }
            }
        }
    }

    /** Says which version a POM asks for of {@code pkg} the lock passed over, since its own POM is no use. */
    private void passedOver(String pkg, String taken) {
        Map<String, String> why = unreadablePoms.getOrDefault(pkg, Map.of());
        for (String wanted : new TreeSet<>(why.keySet())) {
            if (!wantedVersions(pkg).contains(wanted) || Versions.compare(wanted, taken) >= 0) continue;
            leftOut.add(why.get(wanted) + "; the lock takes " + gaOf(pkg) + " " + taken + " in its place");
        }
    }

    private static String gaOf(String pkg) {
        return PackageId.isMavenPackageKey(pkg) ? PackageId.parse(pkg).ga() : pkg;
    }

    /**
     * Register the view a manifest edge applies to its root: {@code patterns} pruned from the
     * subtree of {@code pkg}, each attributed to the declaring {@code handle}. A root that excludes
     * nothing registers an empty view, so a transitive path's exclusions never reach a package the
     * manifest declares directly.
     */
    void registerRootExclusions(String pkg, List<String> patterns, String handle) {
        String origin = ExclusionLedger.MANIFEST_ORIGIN + handle;
        Map<String, Set<String>> view = ExclusionLedger.view(new LinkedHashSet<>(patterns), origin);
        addManagedExclusions(view, pkg);
        exclusions.register(pkg, origin, view);
        exclusions.edge(pkg, origin, view.keySet());
    }

    /** {@code view} plus the managed exclusions on {@code pkg}'s module, origins merged per pattern. */
    private void addManagedExclusions(Map<String, Set<String>> view, String pkg) {
        Map<String, Set<String>> managed = managedExclusions.get(gaOf(pkg));
        if (managed == null) return;
        managed.forEach((pattern, from) -> exclude(view, pattern, from));
    }

    /** {@code view} plus what the BOM managing {@code pkg}'s module excludes under it, that BOM the origin. */
    private void addBomExclusions(Map<String, Set<String>> view, String pkg) {
        PlatformConstraints.BomExclusions managed = bomExclusions.get(gaOf(pkg));
        if (managed == null) return;
        Set<String> origin = Set.of(managed.bom());
        for (String pattern : managed.patterns()) exclude(view, pattern, origin);
    }

    /** Adds {@code pattern} to {@code view}, its origins joined to the ones it has there. */
    private static void exclude(Map<String, Set<String>> view, String pattern, Set<String> from) {
        view.merge(pattern, from, (a, b) -> {
            Set<String> both = new LinkedHashSet<>(a);
            both.addAll(b);
            return both;
        });
    }

    /** Read the exclusion sets against a solved round from now on; see {@link ExclusionLedger#decided}. */
    void decided(Map<String, String> decisions) {
        exclusions.decided(decisions);
    }

    /** The decided packages whose expansion disagrees with its converged set; see {@link ExclusionLedger#staleExpansions}. */
    Set<String> staleExpansions() {
        return exclusions.staleExpansions();
    }

    /** The edges {@code pkg@version} pruned, as lock {@code excluded-by} lines; see {@link ExclusionLedger#prunedEdges}. */
    List<String> prunedEdges(String pkg, String version) {
        return exclusions.prunedEdges(pkg, version);
    }

    /** Whether {@code packageKey} is covered by any exclusion entry; see {@link ExclusionLedger#isExcluded}. */
    static boolean isExcluded(String packageKey, Set<String> exclusions) {
        return ExclusionLedger.isExcluded(packageKey, exclusions);
    }

    /**
     * Solver package key for a POM dependency ({@code g:a:type:classifier}). The type names the
     * artifact's packaging, not a different library: an edge that says {@code aar} and one that
     * says nothing are the same package, so both converge on one version. The assembler recovers
     * the packaging from the POM when it materialises the artifact. A {@code test-jar} edge keys as
     * the jar under the {@code tests} classifier, the same package a manifest {@code kind = "tests"}
     * root names ({@link PackageId}).
     */
    static String packageKey(Pom.Dep dep) {
        String classifier = dep.classifier();
        return packageKey(
                dep, classifier == null || classifier.isEmpty() ? MavenPackaging.classifierOf(dep.type()) : classifier);
    }

    /** {@link #packageKey(Pom.Dep)} with {@code classifier} in place of the one the dependency holds. */
    static String packageKey(Pom.Dep dep, String classifier) {
        String type = solverType(dep.type());
        return Interned.of(
                PackageId.of(dep.groupId(), dep.artifactId(), type, classifier).key());
    }

    /**
     * The packages an edge onto {@code dep}, whose classifier names the platform, stands for: one per
     * classifier the lock's platforms value it to, each with the platforms that take it. {@link
     * #valueless} says which it has no value for.
     */
    private Map<String, Set<String>> platformPackages(Pom.Dep dep, EffectivePom.PlatformClassifier spelled) {
        Map<String, Set<String>> out = new LinkedHashMap<>();
        for (Platform platform : lockPlatforms) {
            String classifier = spelled.byPlatform().get(platform.word());
            if (classifier == null) continue;
            out.computeIfAbsent(packageKey(dep, classifier), k -> new LinkedHashSet<>())
                    .add(platform.word());
        }
        return out;
    }

    /**
     * The type an edge that names {@code declared} keys as: the default one where the artifact is a jar
     * ({@code bundle}, {@code maven-plugin}, {@code orbit}, …) or an archive of one ({@code aar}).
     */
    static String solverType(@Nullable String declared) {
        String extension = MavenPackaging.extensionOf(declared);
        return extension.equals("aar") ? PackageId.DEFAULT_TYPE : extension;
    }

    static Set<String> modulesOf(List<Pom.Dep.Exclusion> exclusions) {
        if (exclusions == null || exclusions.isEmpty()) return Set.of();
        Set<String> out = new LinkedHashSet<>();
        for (Pom.Dep.Exclusion e : exclusions) {
            String g = e.groupId() == null || e.groupId().isBlank() ? "*" : e.groupId();
            String a = e.artifactId() == null || e.artifactId().isBlank() ? "*" : e.artifactId();
            out.add(g + ":" + a);
        }
        return out;
    }

    /**
     * PubGrub constraint for one POM edge.
     *
     * <p>Maven treats a bare version (after {@link EffectivePom} fills dependencyManagement) as the
     * chosen version; jk reads it as a floor ({@code atLeast}), and the highest floor any edge
     * declares wins. That must <em>not</em> apply to a pin a platform BOM fills: lifting a filled pin (parent or import depMgmt) silently breaks the BOM contract
     * (e.g. {@code named-locks} 2.x next to {@code maven-resolver-api} 1.9).
     *
     * <ul>
     * <li><b>No platform BOM</b> ({@code bomConstraints} empty): bare → {@code atLeast}
     * (the highest declared floor wins). Explicit user ranges / open selectors still use their VersionSet.
     * <li><b>Platform BOM present + {@link PlatformPolicy#ENFORCED}</b> (default): BOM-map GAs
     * use {@code exact(bomPin)}; unmapped bare fills follow {@link
     * cc.jumpkick.model.UnmappedPolicy} — highest-floor mediation by default, {@code exact} under
     * {@code strict}.
     * <li><b>Platform BOM + {@link PlatformPolicy#FLOOR}</b>: BOM-map GAs use {@code
     * atLeast(max(bomPin, edge))} (may lift, never clamps below the edge's declared
     * version —; unmapped bare fills follow {@link cc.jumpkick.model.UnmappedPolicy}.
     * </ul>
     *
     * <p>A classified edge ({@code netty-transport-native-epoll:linux-x86_64}) follows the same
     * rules as the plain one: two POMs naming it at different versions mediate to the highest
     * declared, as Maven does, rather than standing as two exact pins that cannot both hold. The
     * pick stays among the versions edges declared, so a classifier only some releases publish is
     * not chased to a release without it.
     */
    VersionSet constraintForManagedEdge(String depPkg, String version) {
        String trimmed = version.trim();
        String ga = PackageId.parse(depPkg).ga();
        String bomPin = firstNonBlank(bomConstraints.get(ga), bomConstraints.get(depPkg));
        if (bomPin != null && PomInterpolation.unvalued(trimmed) != null) trimmed = bomPin;

        // Maven bracket ranges in POMs (AndroidX loves `[1.4.0]` exact / floor-as-bracket).
        // Platform ENFORCED must still win for managed GAs — otherwise compose-bom pins lose to
        // every `[x.y.z]` edge and PubGrub cannot align adaptive/suite (NIA). FLOOR keeps the
        // range as a floor at max(bomPin, range).
        if (VersionSelectors.looksLikeMavenRange(trimmed)) {
            VersionSet range = VersionSelectors.constraintFromPomVersion(trimmed);
            if (bomPin != null) {
                if (policyOn(ga) == PlatformPolicy.FLOOR) {
                    // The pin lifts the range; it does not replace it. A pin inside or below the
                    // range leaves the range's own ceiling in force. A pin above that ceiling
                    // lifts past it, as it does for a bare edge: FLOOR never clamps.
                    VersionSet lifted = range.intersect(VersionSet.atLeast(bomPin, true));
                    return lifted.isEmpty() ? VersionSet.atLeast(bomPin, true) : lifted;
                }
                return VersionSet.exact(bomPin);
            }
            return range;
        }

        // Platform map entry.
        if (bomPin != null) {
            if (policyOn(ga) == PlatformPolicy.FLOOR) {
                // Opt-in soft platform: pin is a floor; preferBom still front-loads the pin.
                return VersionSet.atLeast(floorOf(bomPin, trimmed), true);
            }
            return VersionSet.exact(bomPin);
        }
        if (!bomConstraints.isEmpty() && unmappedPolicy == UnmappedPolicy.STRICT) {
            // [java.resolve] unmapped = "strict": exact fills for unmanaged GAs — every diamond on
            // them is a hard error (maximum reproducibility). Default is MEDIATE
            // fall through to highest-floor mediation; the named-locks hazard class
            // is covered by family-align MAPPING those GAs into the BOM constraints.
            return VersionSet.exact(trimmed);
        }
        // No platform, or unmapped-mediate: a bare version is a floor. Lock prefs only reorder candidates.
        return VersionSelectors.constraintFromPomVersion(trimmed);
    }

    /**
     * PubGrub constraint for a Gradle metadata {@code dependencyConstraints} entry. A {@code
     * requires} is a POM-style version — a floor under conflict resolution when bare, a range when
     * bracketed — and follows the platform rules of {@link #constraintForManagedEdge}. A {@code
     * strictly} pins, unless a platform BOM manages the module, in which case the BOM's say stands
     * as it does for every edge. Each {@code rejects} entry, a version or a range, is subtracted from
     * the result, so a fenced-off release is never picked; an entry that only rejects allows every
     * other version.
     */
    VersionSet constraintForGmmConstraint(String depPkg, GradleModuleMetadata.Constraint c) {
        return withoutRejected(baseForGmmConstraint(depPkg, c), c.rejects());
    }

    private VersionSet baseForGmmConstraint(String depPkg, GradleModuleMetadata.Constraint c) {
        String spec = c.version().trim();
        if (spec.isEmpty()) return VersionSet.ALL;
        if (c.strictly() && !VersionSelectors.looksLikeMavenRange(spec)) {
            String ga = PackageId.parse(depPkg).ga();
            if (firstNonBlank(bomConstraints.get(ga), bomConstraints.get(depPkg)) == null) {
                return VersionSet.exact(spec);
            }
        }
        return constraintForManagedEdge(depPkg, spec);
    }

    /** {@code set} less every rejected version (bare) or range (bracketed or comparator). */
    static VersionSet withoutRejected(VersionSet set, List<String> rejects) {
        VersionSet out = set;
        for (String r : rejects) {
            VersionSet rejected =
                    VersionSelectors.looksLikeMavenRange(r) ? VersionSelectors.parseRange(r) : VersionSet.exact(r);
            out = out.intersect(rejected.complement());
        }
        return out;
    }

    /**
     * Fire-and-forget parallel warm of BOM/lock pins: fill KMP + effective-POM process caches (and
     * {@link #rawDepsCache} via {@link #rawEdges}) so PubGrub's first decides race a hot frontier.
     * Does not block the solver — a full drain made first-in-process worse than racing.
     */
    @Override
    public void warmUp() {
        if (!warmedUp.compareAndSet(false, true)) return;
        if (bomConstraints.isEmpty() && lockedVersionPrefs.isEmpty()) return;

        // The previous lock's pins first: they are the graph the solve will walk. A BOM's managed
        // entries come after, in sorted order, as the cap allows; the map they arrive in is
        // unordered, and taking its first entries prefetched an arbitrary slice of a large BOM
        // while the real graph waited.
        Map<String, String> pins = new LinkedHashMap<>();
        for (var e : lockedVersionPrefs.entrySet()) {
            if (e.getValue() == null || e.getValue().isBlank()) continue;
            try {
                String key = e.getKey();
                String pkg = PackageId.isMavenPackageKey(key)
                        ? PackageId.parse(key).key()
                        : PackageId.ofGa(key).key();
                pins.putIfAbsent(pkg, e.getValue());
            } catch (RuntimeException badKey) {
                // skip
                Log.debug("warmUp: skip", badKey);
            }
        }
        for (var e : new TreeMap<>(bomConstraints).entrySet()) {
            if (e.getValue() == null || e.getValue().isBlank()) continue;
            try {
                pins.putIfAbsent(PackageId.ofGa(e.getKey()).key(), e.getValue());
            } catch (RuntimeException badKey) {
                // skip
                Log.debug("warmUp: skip", badKey);
            }
        }
        int n = 0;
        // Modest fan-out: huge BOM blasts thrash under load and made cold times noisier than a
        // smaller head-start + frontier prefetch during expand.
        final int cap = bomConstraints.size() > 200 ? 160 : 64;
        for (var e : pins.entrySet()) {
            if (n++ >= cap) break;
            String pkg = e.getKey();
            String pin = e.getValue();
            prefetches.submit(() -> rawEdges(pkg, pin));
        }
    }

    /**
     * Speculative I/O for the children of a just-expanded package — the next PubGrub decides. Each
     * positive edge warms what the solver will ask for it: an exact edge or one with a lock/BOM
     * preference goes straight to the KMP {@code .module} redirect and the effective POM (parents
     * and imports included) of that version; a floating edge first reads its version catalog, then
     * warms the version the solver takes unless a constraint rules it out — the highest plain
     * version the edges declared for it, else the front of its candidate window. Bounded per
     * expansion so a wide POM cannot flood the queue; a large platform BOM keeps a wider window so
     * Android/Compose graphs stay ahead of the solver.
     */
    private void prefetchTransitiveAsync(List<Term> deps) {
        prefetch(deps, bomConstraints.size() > 200 ? 64 : 32);
    }

    /**
     * Warm every root before the first decide. The roots are the whole first frontier, so every one
     * is queued: on a cold multi-repository reactor lock the solver would otherwise pay each root's
     * catalog, {@code .module} probe and POM chain in sequence.
     */
    public void prefetchRoots(List<Term> roots) {
        prefetch(roots, Integer.MAX_VALUE);
    }

    @Override
    public void warmExpandedVersions(List<String> pkgs) {
        CountDownLatch done = new CountDownLatch(pkgs.size());
        for (String pkg : pkgs) {
            prefetches.submit(new PrefetchPool.Work() {
                @Override
                public void run() throws Exception {
                    try {
                        expandedVersions(pkg);
                    } finally {
                        done.countDown();
                    }
                }

                @Override
                public void dropped() {
                    done.countDown(); // the pass reads this catalog itself
                }
            });
        }
        try {
            if (!done.await(PrefetchPool.WAIT_MS, TimeUnit.MILLISECONDS)) {
                Log.debug(
                        "warmExpandedVersions: still reading catalogs after the bound; the pass reads the rest itself");
            }
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    private void prefetch(List<Term> deps, int budget) {
        for (Term dep : deps) {
            if (budget <= 0) return;
            // A constraint brings nothing in; there is no next decide to warm for it.
            if (!dep.positive()) continue;
            String pkg = dep.pkg();
            // The workspace answers this coordinate; no repository publishes the member's version.
            if (substituted().containsKey(PackageId.parse(pkg).ga())) continue;
            Optional<String> exact = dep.versions().asExactSingleton();
            budget--;
            prefetches.submit(() -> {
                String pick = exact.or(() -> preferredVersion(pkg)).orElse(null);
                if (pick == null) {
                    List<String> candidates = versions(pkg);
                    // Plain versions the edges wrote, and a pin read as a floor, steer the solver
                    // to the highest of them.
                    pick = CandidateWindow.highestOf(new ArrayList<>(wantedVersions(pkg)));
                    if (pick == null && !candidates.isEmpty()) pick = candidates.getFirst();
                    if (pick == null) return;
                }
                kmp.selectionFor(pkg, pick);
                declared.builderFor(pkg).build(withVersion(pkg, pick));
            });
        }
    }

    /** Workers draining the warm queue right now; package-visible for tests. */
    int prefetchWorkersRunning() {
        return prefetches.workersRunning();
    }

    /**
     * Drop the speculative work not yet started, cancel what is running and block until nothing is
     * in flight. What has not started by the time a solve ends is fetched on demand if the next solve
     * needs it, and no read may run beside the downloads that follow or past the moment a caller
     * deletes the store it was writing into; see {@link PrefetchPool#quiesce}.
     */
    @Override
    public void quiesce() {
        prefetches.quiesce();
    }

    /**
     * The package a relocation of {@code pkg} leads to: {@code to}'s group and artifact with {@code
     * pkg}'s own type and classifier, which Maven carries over a relocation.
     */
    static String relocatedPackage(String pkg, Coordinate to) {
        PackageId from = PackageId.parse(pkg);
        return PackageId.of(to.group(), to.artifact(), from.type(), from.classifier())
                .key();
    }

    private static Coordinate withVersion(String pkg, String version) {
        return PackageId.parse(pkg).withVersion(version);
    }

    /** Cache key for POM edge lists — type/classifier-independent (one POM per GAV). */
    static String rawEdgesCacheKey(String pkg, String version) {
        try {
            if (PackageId.isMavenPackageKey(pkg)) {
                return Interned.of(PackageId.parse(pkg).ga() + "@" + version);
            }
        } catch (RuntimeException e) {
            // fall through
            Log.debug("rawEdgesCacheKey: fall through", e);
        }
        return Interned.of(pkg + "@" + version);
    }
}
