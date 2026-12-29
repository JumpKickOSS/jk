// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.repo.EffectivePomBuilder;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.resolver.pubgrub.VersionSet;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Deque;
import java.util.EnumMap;
import java.util.EnumSet;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * The rows a workspace member reads instead of the merged solve's. The merged manifest is solved
 * once and its rows are the workspace's answer; a member is solved on its own only when that
 * answer cannot be its answer: it declares an exact version the merged row does not carry, a
 * module in its graph sits at a version its own graph does not ask for — raised or lowered by
 * another member's pin or dependencies ({@link #ownGraphDisagrees}) — a BOM
 * of its own table that not every member holds manages a coordinate in its closure at a version
 * the merged row does not carry, or a coordinate in its closure was pinned by a BOM the member
 * does not hold at a version an edge of the member's own graph cannot take — its own platform
 * table manages the module at another version, or a dependency's POM declared one the pinned
 * version is below or past the compatible line of. A floating selector and a compatible lift are
 * floors the workspace's row satisfies. A member is also solved on its own when a BOM or entry of
 * its table that not every member holds, or an {@code exclude} list on a root of its own that the
 * merged root lacks, excludes an edge the merged rows carry under that root; its row is then the
 * merged version without that edge.
 * Where the member's solve disagrees with a merged row — its version, its scopes or the edges it
 * keeps — its row is added with {@code members = [path]}; where it agrees, nothing is added. A merged row a member's own table manages at the
 * merged version, through a BOM or entry the workspace's table never folded, carries that
 * provenance as {@code pinned-by}: the version is what the holder's BOM says, and the lock says so
 * for every member that reads the row. See {@code docs/user/workspaces.md}.
 */
final class MemberPartitions {

    /**
     * Solves one member's effective manifest ({@code member} is its workspace path) under the
     * requested features it declares, the given soft preferences and its own platform table, and
     * assembles its rows. {@code unshared} are the {@code group:artifact}s whose merged version is
     * not the member's, which no floor the workspace's rows set may hold up. The answer carries the
     * platform table the rows were solved under, as the solve left it: the fold reads that one.
     */
    interface MemberSolver {
        MemberSolve solve(
                String member,
                JkBuild manifest,
                Collection<String> features,
                Map<String, String> prefs,
                PlatformConstraints own,
                Set<String> unshared)
                throws IOException, InterruptedException;
    }

    /** One member's own rows and the platform table its solve left them pinned by. */
    record MemberSolve(Lockfile lockfile, PlatformConstraints own) {}

    /** How many partitioned coordinates one member's note names before counting the rest. */
    private static final int NOTE_COORDINATES = 6;

    private final LockOrchestrator.Solve union;
    private final RepoGroup repos;
    private final EffectivePomBuilder pomBuilder;
    private final PlatformConstraints.BomTables bomTables;
    private final Collection<String> featuresRequested;
    private final boolean withDefaults;

    /**
     * The {@code group:artifact}s whose version is the workspace's own, which a member that does
     * not declare them reads as it reads a BOM every member holds.
     */
    private final Set<String> workspaceVersions;

    /** package key → the merged solve's module, main graph first. */
    private final Map<String, Resolution.ResolvedModule> unionByKey = new LinkedHashMap<>();

    private final MemberSolves solves;

    MemberPartitions(
            LockOrchestrator.Solve union,
            RepoGroup repos,
            EffectivePomBuilder pomBuilder,
            PlatformConstraints.BomTables bomTables,
            Collection<String> featuresRequested,
            boolean withDefaults,
            Set<String> workspaceVersions,
            MemberSolves solves) {
        this.union = union;
        this.solves = solves;
        this.repos = repos;
        this.pomBuilder = pomBuilder;
        this.bomTables = bomTables;
        this.featuresRequested = featuresRequested;
        this.withDefaults = withDefaults;
        this.workspaceVersions = Set.copyOf(workspaceVersions);
        for (Resolution graph : List.of(
                union.solved().main(), union.solved().test(), union.solved().processor())) {
            for (Resolution.ResolvedModule mod : graph.modules().values()) unionByKey.putIfAbsent(mod.module(), mod);
        }
    }

    /**
     * {@code merged} plus one partition row per coordinate a member's own solve answers differently,
     * with one note per such member. {@code memberPrefs} are the versions the previous lock's
     * partition rows held for each member, kept like any other pin.
     */
    Lockfile apply(
            Lockfile merged,
            List<LockOrchestrator.Member> members,
            Map<String, Map<String, String>> memberPrefs,
            MemberSolver solver,
            ResolveObserver observer)
            throws IOException, InterruptedException {
        // name@version → the scope groups and edges the merged rows at that version carry.
        Map<String, UnionRow> unionRows = new HashMap<>();
        for (Lockfile.Artifact row : merged.artifacts()) {
            UnionRow union = unionRows.computeIfAbsent(
                    row.packageKey() + "@" + row.version(),
                    k -> new UnionRow(new HashSet<>(), new HashSet<>(), new HashSet<>()));
            union.pruned().addAll(prunedOf(row.excludedBy()));
            union.groups().addAll(readOn(row));
            union.depKeys().addAll(depKeys(row));
        }

        // name@version and row content → the partition row and the members that read it.
        Map<String, Lockfile.Artifact> partitions = new LinkedHashMap<>();
        Map<String, LinkedHashSet<String>> partitionMembers = new LinkedHashMap<>();
        Map<String, EnumMap<Scope, Boolean>> partitionScopes = new LinkedHashMap<>();
        // name@version → the provenance a holder's table lends a merged row it agrees with.
        Map<String, String> carried = new LinkedHashMap<>();
        List<Flagged> flaggedMembers = flaggedMembers(members, merged, carried);
        List<MemberSolve> solvedMembers = solveAll(flaggedMembers, memberPrefs, solver, observer);
        for (int i = 0; i < flaggedMembers.size(); i++) {
            Flagged flaggedMember = flaggedMembers.get(i);
            LockOrchestrator.Member member = flaggedMember.member();
            PlatformConstraints own = solvedMembers.get(i).own();
            Lockfile mine = solvedMembers.get(i).lockfile();
            Map<String, String> differing = new TreeMap<>();
            Map<String, Set<String>> pruned = new HashMap<>();
            // The BOM or entry of the member's own table that pins each differing row's version, by
            // row identity; a row its own table does not pin at that version has no entry.
            Map<String, String> ownPinned = new HashMap<>();
            // Every module the member's own solve carries: an edge onto one of these at another
            // version is moved, not pruned.
            Set<String> mineModules = new HashSet<>();
            for (Lockfile.Artifact row : mine.artifacts())
                mineModules.add(PackageId.parse(row.packageKey()).ga());
            for (Lockfile.Artifact solvedRow : mine.artifacts()) {
                Lockfile.Artifact row = flaggedMember.graphOnly() ? withoutProcessor(solvedRow) : solvedRow;
                if (row == null) continue;
                String key = row.packageKey() + "@" + row.version();
                UnionRow union = unionRows.get(key);
                Set<String> keys = depKeys(row);
                if (union != null
                        && union.groups().containsAll(groupsOf(row))
                        && keys.containsAll(union.depKeys())
                        && !regains(keys, union)) {
                    continue;
                }
                if (union != null) {
                    Set<String> lacking = new TreeSet<>();
                    for (String dep : union.depKeys()) {
                        String ga = PackageId.parse(dep).ga();
                        if (!keys.contains(dep) && !mineModules.contains(ga)) lacking.add(ga);
                    }
                    pruned.put(row.displayIdentity(), lacking);
                }
                // Members share a partition row only where the row says the same for each of them.
                String rowKey =
                        key + " " + row.deps() + " " + row.excludedBy() + " " + row.pinnedBy() + " " + row.addedBy();
                partitions.putIfAbsent(rowKey, row);
                partitionMembers
                        .computeIfAbsent(rowKey, k -> new LinkedHashSet<>())
                        .add(member.path());
                EnumMap<Scope, Boolean> scopes =
                        partitionScopes.computeIfAbsent(rowKey, k -> new EnumMap<>(Scope.class));
                for (Scope scope : row.scopes()) scopes.put(scope, Boolean.TRUE);
                differing.put(row.displayIdentity(), row.version());
                String pinner = own.pinnedBy(PackageId.parse(row.packageKey()).ga(), row.version());
                if (pinner != null) ownPinned.put(row.displayIdentity(), pinner);
            }
            if (!differing.isEmpty()) observer.onNote(note(member.path(), differing, pruned, ownPinned, merged));
        }
        if (partitions.isEmpty() && carried.isEmpty()) return merged;
        List<Lockfile.Artifact> rows = new ArrayList<>(merged.artifacts().size() + partitions.size());
        for (Lockfile.Artifact row : merged.artifacts()) {
            String by = carried.get(row.packageKey() + "@" + row.version());
            rows.add(by == null ? row : row.withPinnedBy(by));
        }
        for (Map.Entry<String, Lockfile.Artifact> e : partitions.entrySet()) {
            Lockfile.Artifact row = e.getValue()
                    .withScopes(new ArrayList<>(Objects.requireNonNull(partitionScopes.get(e.getKey()))
                            .keySet()))
                    .withMembers(new ArrayList<>(Objects.requireNonNull(partitionMembers.get(e.getKey()))));
            rows.add(row);
        }
        return merged.withArtifacts(rows);
    }

    /**
     * The {@code group:artifact}s in this member's main and test closure whose merged row is not what
     * the member's own graph asks for — a version another member's pin, or the dependencies of
     * another member's graph, raised or lowered. A module asks for the version its own table manages
     * it at, else the highest plain version an edge from a parent it agrees on declares, every range
     * such an edge wrote holding it; a module only parents it disagrees on reach is unknown, and so
     * disagreed on too, until its own solve says. The member's own roots answer for themselves (an
     * exact pin is {@link #flagged}'s, a floating root asks the workspace), and a module whose
     * version the workspace owns ({@link #workspaceVersions}) or its compilers decide ({@link
     * LanguageRuntimeInject#followsCompiler}) is every member's. The processor path
     * keeps its own rules and is not walked.
     */
    private Set<String> ownGraphDisagrees(Reach reach, PlatformConstraints own) {
        LockRoots.Declared declared = reach.declared();
        List<Dependency> roots = new ArrayList<>(declared.main().values());
        roots.addAll(declared.test().values());
        Set<String> rootKeys = new HashSet<>();
        for (Dependency root : roots) rootKeys.add(root.packageKey());
        Set<String> closure = closure(roots);
        // child package key → the parents in the closure that edge onto its merged version.
        Map<String, List<Resolution.ResolvedModule>> parents = new HashMap<>();
        for (String key : closure) {
            Resolution.ResolvedModule parent = unionByKey.get(key);
            if (parent == null) continue;
            for (String ref : parent.deps()) {
                int at = ref.indexOf('@');
                String child = at > 0 ? ref.substring(0, at) : ref;
                Resolution.ResolvedModule merged = unionByKey.get(child);
                if (merged != null && merged.coord().equals(ref)) {
                    parents.computeIfAbsent(child, k -> new ArrayList<>()).add(parent);
                }
            }
        }
        Set<String> disagreed = new LinkedHashSet<>();
        boolean changed = true;
        while (changed) {
            changed = false;
            for (String key : closure) {
                if (disagreed.contains(key) || rootKeys.contains(key)) continue;
                Resolution.ResolvedModule merged = unionByKey.get(key);
                if (merged == null) continue;
                String ga = PackageId.parse(key).ga();
                if (workspaceVersions.contains(ga) || LanguageRuntimeInject.followsCompiler(ga)) continue;
                if (!asksFor(ga, merged, own, parents.getOrDefault(key, List.of()), disagreed)) {
                    disagreed.add(key);
                    changed = true;
                }
            }
        }
        Set<String> out = new LinkedHashSet<>();
        for (String key : disagreed) out.add(PackageId.parse(key).ga());
        return out;
    }

    /**
     * Whether a graph that reaches {@code merged} through {@code parents} asks for its version: the
     * member's own table manages {@code ga} at it, or, where the table manages nothing, the highest
     * plain version an agreed parent's edge declares is that version and every range such an edge
     * wrote holds it. A module no agreed parent reaches is not asked for at all.
     */
    private static boolean asksFor(
            String ga,
            Resolution.ResolvedModule merged,
            PlatformConstraints own,
            List<Resolution.ResolvedModule> parents,
            Set<String> disagreed) {
        String version = merged.version();
        String managed = own.collectedVersion(ga);
        if (managed != null) return Versions.compare(managed, version) == 0;
        String ref = merged.coord();
        String highest = null;
        boolean reached = false;
        for (Resolution.ResolvedModule parent : parents) {
            if (disagreed.contains(parent.module())) continue;
            reached = true;
            String declared = parent.declared().get(ref);
            if (declared == null) continue;
            if (VersionSelectors.looksLikeMavenRange(declared)) {
                if (!satisfies(declared, version)) return false;
            } else if (highest == null || Versions.compare(declared, highest) > 0) {
                highest = declared;
            }
        }
        if (!reached) return parents.isEmpty();
        return highest == null || Versions.compare(highest, version) == 0;
    }

    /**
     * {@code row} with its processor scopes dropped, or {@code null} when it has no other: a member
     * solved on its own for its main and test graphs alone keeps the workspace's processor rows.
     */
    private static Lockfile.@Nullable Artifact withoutProcessor(Lockfile.Artifact row) {
        List<Scope> kept = new ArrayList<>(row.scopes().size());
        for (Scope scope : row.scopes()) {
            if (LockRoots.graphGroup(scope) != LockRoots.GraphGroup.PROCESSOR) kept.add(scope);
        }
        if (kept.size() == row.scopes().size()) return row;
        return kept.isEmpty() ? null : row.withScopes(kept);
    }

    /**
     * A member whose own platform table or pins flag it for a solve of its own, with what the flagging
     * read. {@code graphOnly} is true when only {@link #ownGraphDisagrees} flagged it: such a member's
     * own rows are its main and test graphs', and its processor path reads the workspace's rows.
     */
    private record Flagged(
            LockOrchestrator.Member member,
            JkBuild manifest,
            PlatformConstraints own,
            Set<String> flagged,
            boolean graphOnly) {}

    /**
     * The members that need a solve of their own, in workspace order — counted before the first solve
     * runs; each holder's provenance is carried onto the merged rows it agrees with on the way.
     */
    private List<Flagged> flaggedMembers(
            List<LockOrchestrator.Member> members, Lockfile merged, Map<String, String> carried)
            throws IOException, InterruptedException {
        List<Flagged> out = new ArrayList<>();
        for (LockOrchestrator.Member member : members) {
            JkBuild manifest = solvable(member.manifest());
            PlatformConstraints own = PlatformConstraints.collect(manifest, repos, pomBuilder, bomTables);
            Reach reach = reach(manifest);
            carryProvenance(reach, own, merged, carried);
            Set<String> flagged = flagged(reach, own);
            boolean prunes = prunes(reach, own) || testsExcludeOtherwise(reach);
            boolean graphOnly = flagged.isEmpty() && !prunes;
            flagged.addAll(ownGraphDisagrees(reach, own));
            // jk adds Jupiter to a module with no test framework. The merged manifest folds every
            // member's, so once a sibling brings one the workspace's solve adds none, and a member
            // reading the merged rows lost its Jupiter: it reads its own.
            if (reach.declared().test().containsKey(TestEngines.JUPITER.packageKey())
                    && !unionCarries(TestEngines.JUPITER.module())) {
                flagged.add(TestEngines.JUPITER.module());
            }
            // The engine of a TestNG that comes with a library likewise: the workspace's
            // solve adds none where a sibling brings a Jupiter.
            for (TestEngines.Row row : TestEngines.ROWS) {
                if (reach.declared().test().containsKey(row.engine().packageKey())
                        && !unionCarries(row.engine().module())) {
                    flagged.add(row.engine().module());
                }
            }
            if (flagged.isEmpty() && !prunes && !joinsUnmet(reach.declared())) continue;
            out.add(new Flagged(member, manifest, own, flagged, graphOnly));
        }
        return out;
    }

    /** Whether the merged solve resolved {@code ga} in any graph. */
    private boolean unionCarries(String ga) {
        for (String key : unionByKey.keySet()) {
            if (key.equals(ga) || key.startsWith(ga + ":")) return true;
        }
        return false;
    }

    /**
     * Every flagged member's own solve, in workspace order. The solves overlap under {@link
     * #solves}; each is charged by the size of its graph in the merged solve, and the phase label
     * of each is said as it starts.
     */
    private List<MemberSolve> solveAll(
            List<Flagged> flaggedMembers,
            Map<String, Map<String, String>> memberPrefs,
            MemberSolver solver,
            ResolveObserver observer)
            throws IOException, InterruptedException {
        List<MemberSolves.Job<MemberSolve>> jobs = new ArrayList<>(flaggedMembers.size());
        for (Flagged flaggedMember : flaggedMembers) {
            LockOrchestrator.Member member = flaggedMember.member();
            JkBuild manifest = flaggedMember.manifest();
            Set<String> closure = reach(manifest).closure();
            Map<String, String> prefs =
                    prefsFor(closure, flaggedMember.flagged(), memberPrefs.getOrDefault(member.path(), Map.of()));
            Collection<String> features = featuresFor(manifest);
            long bytes = MemberSolves.BYTES_PER_MODULE * Math.max(1, closure.size());
            // Each flagged member costs a solve of its own; on a cold large reactor that is where the
            // lock's time goes, so the label says which member and how many there are.
            String label = passLabel(member.path(), jobs.size() + 1, flaggedMembers.size());
            jobs.add(new MemberSolves.Job<>(bytes, () -> observer.onPhase(label), () -> {
                // The table read to flag the member is the table its solve runs under.
                return solver.solve(
                        member.path(), manifest, features, prefs, flaggedMember.own(), flaggedMember.flagged());
            }));
        }
        return solves.runAll(jobs);
    }

    /** The phase label of one member's solve: {@code Solving members on their own… 2 of 7: services/api}. */
    static String passLabel(String memberPath, int index, int total) {
        return "Solving members on their own… " + index + " of " + total + ": " + memberPath;
    }

    /**
     * What one member's graph is in the merged solve: its declared roots per graph, every root, and
     * every package key the merged solve's edges reach from them.
     */
    private record Reach(LockRoots.Declared declared, List<Dependency> roots, Set<String> closure) {}

    /** The merged main graph's version of {@code ga} where the member's own main reaches it, else null. */
    private @Nullable String heldByMain(JkBuild manifest, String ga) {
        String version = JUnitTrain.held(union.solved().main(), ga);
        if (version == null) return null;
        String key = new Dependency(ga, VersionSelector.parse("latest")).packageKey();
        return reached(TestEngines.declaredClasspathKeys(manifest)).contains(key) ? version : null;
    }

    private Reach reach(JkBuild manifest) {
        LockRoots.Declared declared = LockRoots.partition(manifest, featuresFor(manifest), withDefaults);
        Set<String> own = TestEngines.declaredTestKeys(manifest);
        own.addAll(TestEngines.declaredClasspathKeys(manifest));
        if (TestEngines.addsJupiter(manifest, own, this::reached)) {
            declared.test().putIfAbsent(TestEngines.JUPITER.packageKey(), TestEngines.JUPITER);
        }
        for (Dependency engine :
                TestEngines.reachedEngines(manifest, own, this::reached, ga -> heldByMain(manifest, ga))) {
            declared.test().putIfAbsent(engine.packageKey(), engine);
        }
        List<Dependency> roots = new ArrayList<>();
        roots.addAll(declared.main().values());
        roots.addAll(declared.test().values());
        roots.addAll(declared.processor().values());
        return new Reach(declared, roots, closure(roots));
    }

    /**
     * Lend a merged row in the member's reach the provenance of the member's own table where that
     * table manages the row's module at the row's version and the row carries none: the workspace's
     * solve ran without the member's BOM, yet the version is what the BOM says. The first member in
     * workspace order to say so is the one the row names. A module the member pins exactly is the
     * pin's, as it is in the member's own solve, and lends nothing.
     */
    private static void carryProvenance(
            Reach reach, PlatformConstraints own, Lockfile merged, Map<String, String> carried) {
        Set<String> pinnedExactly = new HashSet<>();
        for (Dependency root : reach.roots()) {
            if (!root.isPlatformManaged() && root.version() instanceof VersionSelector.Exact) {
                pinnedExactly.add(PackageId.parse(root.packageKey()).ga());
            }
        }
        for (Lockfile.Artifact row : merged.artifacts()) {
            if (row.isPartition() || !reach.closure().contains(row.packageKey())) continue;
            if (row.pinnedBy() != null && !row.pinnedBy().startsWith("features:")) continue;
            String ga = PackageId.parse(row.packageKey()).ga();
            if (pinnedExactly.contains(ga)) continue;
            String by = own.pinnedBy(ga, row.version());
            if (by != null) carried.putIfAbsent(row.packageKey() + "@" + row.version(), by);
        }
    }

    /**
     * What the merged rows at one {@code name@version} carry: their scope groups, the packages they
     * edge onto and the {@code group:artifact}s an exclusion pruned from them.
     */
    private record UnionRow(Set<LockRoots.GraphGroup> groups, Set<String> depKeys, Set<String> pruned) {}

    /** The {@code group:artifact}s of a row's {@code excluded-by} lines. */
    static Set<String> prunedOf(List<String> excludedBy) {
        Set<String> out = new HashSet<>();
        for (String line : excludedBy) {
            int from = line.indexOf(Lockfile.EXCLUSION_ORIGIN_SEPARATOR);
            out.add(from < 0 ? line : line.substring(0, from));
        }
        return out;
    }

    /** Whether a member's row, edging onto {@code keys}, has an edge back that another member's exclusion pruned. */
    private static boolean regains(Set<String> keys, UnionRow union) {
        for (String key : keys) {
            if (!union.depKeys().contains(key)
                    && union.pruned().contains(PackageId.parse(key).ga())) return true;
        }
        return false;
    }

    /**
     * Whether the merged answer to what an exclusion of main's prunes may not be this member's tests':
     * main's exclusion of one member holds for the tests of all in the merged graph, though a member
     * whose tests alone reach the package excludes nothing; and a package some member's tests declare
     * has its edges back for all, though this one's main excludes them.
     */
    private boolean testsExcludeOtherwise(Reach reach) {
        Set<String> mains = null;
        for (String key : reach.closure()) {
            Resolution.ResolvedModule main = union.solved().main().modules().get(key);
            if (main == null || main.excluded().isEmpty()) continue;
            Resolution.ResolvedModule test = union.solved().test().modules().get(key);
            if (test != null && !main.deps().containsAll(test.deps())) return true;
            if (mains == null) {
                mains = closure(new ArrayList<>(reach.declared().main().values()));
            }
            if (!mains.contains(key)) return true;
        }
        return false;
    }

    /** The package keys a row edges onto, whatever version each edge names. */
    private static Set<String> depKeys(Lockfile.Artifact row) {
        Set<String> keys = new HashSet<>();
        for (String ref : row.deps()) {
            int at = ref.indexOf('@');
            keys.add(at > 0 ? ref.substring(0, at) : ref);
        }
        return keys;
    }

    /**
     * True when the member excludes an edge the merged solve kept in the member's reach, and the
     * merged solve did not: a root the member declares carries an {@code exclude} list the merged
     * root of that package lacks — the first declaration of a package is the merged manifest's, a
     * later member's list never reaches it — or a BOM of the member's table writes exclusions on a
     * root the member declares without a list of its own or on any other module in the closure, or a
     * {@code [java.managed-dependencies]} entry of the table writes them on a module in the closure, and
     * the workspace's table — solved under what every member holds — does not write the same pattern. An exclusion prunes the whole
     * subtree under the edge that carries it, as Maven's does, so the merged rows are walked from
     * that root or module down.
     */
    private boolean prunes(Reach reach, PlatformConstraints own) {
        PlatformConstraints shared = union.constraints();
        Map<String, Dependency> mergedRoots = mergedRootsByKey();
        for (Dependency root : reach.roots()) {
            if (root.isWorkspace() || root.isGit() || root.isPath()) continue;
            Set<String> patterns = new LinkedHashSet<>();
            if (root.exclusions().isEmpty()) {
                patterns.addAll(bomPatterns(own, root.module()));
                patterns.removeAll(bomPatterns(shared, root.module()));
            } else {
                patterns.addAll(root.exclusions());
                Dependency merged = mergedRoots.get(root.packageKey());
                if (merged != null) merged.exclusions().forEach(patterns::remove);
            }
            if (!patterns.isEmpty() && keepsExcludedEdgeUnder(root.packageKey(), patterns)) return true;
        }
        Set<String> rootKeys = new HashSet<>();
        for (Dependency root : reach.roots()) rootKeys.add(root.packageKey());
        for (String key : reach.closure()) {
            String ga = PackageId.parse(key).ga();
            Set<String> patterns = new LinkedHashSet<>(managedPatterns(own, ga));
            // A root's say on the BOM's exclusions is above.
            if (!rootKeys.contains(key)) patterns.addAll(bomPatterns(own, ga));
            if (patterns.isEmpty()) continue;
            patterns.removeAll(managedPatterns(shared, ga));
            patterns.removeAll(bomPatterns(shared, ga));
            if (!patterns.isEmpty() && keepsExcludedEdgeUnder(key, patterns)) return true;
        }
        return false;
    }

    private static Set<String> managedPatterns(PlatformConstraints table, String ga) {
        return table.managedExclusions().getOrDefault(ga, Map.of()).keySet();
    }

    private static List<String> bomPatterns(PlatformConstraints table, String ga) {
        PlatformConstraints.BomExclusions managed = table.bomExclusions(ga);
        return managed == null ? List.of() : managed.patterns();
    }

    /** The merged manifest's roots as the merged solve read them, by package key. */
    private Map<String, Dependency> mergedRootsByKey() {
        Map<String, Dependency> byKey = new HashMap<>();
        LockRoots.Roots roots = union.roots();
        for (List<Dependency> graph : List.of(roots.main(), roots.test(), roots.processor())) {
            for (Dependency root : graph) byKey.putIfAbsent(root.packageKey(), root);
        }
        return byKey;
    }

    /**
     * True when a merged module at or below {@code key} edges onto a package one of {@code
     * patterns} covers — the edge the member's own solve prunes under that key.
     */
    private boolean keepsExcludedEdgeUnder(String key, Set<String> patterns) {
        Set<String> visited = new HashSet<>();
        Deque<String> queue = new ArrayDeque<>();
        queue.add(key);
        while (!queue.isEmpty()) {
            String next = queue.poll();
            if (!visited.add(next)) continue;
            Resolution.ResolvedModule merged = unionByKey.get(next);
            if (merged == null) continue;
            for (String ref : merged.deps()) {
                int at = ref.indexOf('@');
                String dep = at > 0 ? ref.substring(0, at) : ref;
                if (ExclusionLedger.isExcluded(dep, patterns)) return true;
                queue.add(dep);
            }
        }
        return false;
    }

    /**
     * The graphs a row's scopes belong to. A member row agrees with the workspace only where a merged
     * row at that version is read on each of them ({@link #readOn}): a version the workspace holds
     * as a test-only dual is not on a member's main classpath, so a member whose main graph wants it
     * reads a row of its own.
     */
    private static Set<LockRoots.GraphGroup> groupsOf(Lockfile.Artifact row) {
        Set<LockRoots.GraphGroup> groups = EnumSet.noneOf(LockRoots.GraphGroup.class);
        for (Scope scope : row.scopes()) groups.add(LockRoots.graphGroup(scope));
        return groups;
    }

    /**
     * The graphs whose classpaths read a merged row: its own, and the test graph's as well when it is
     * a main row, since the test classpath is the main classpath plus the test rows and a main row
     * wins there over a test row of the same module. A member whose test graph alone wants the
     * version a merged main row carries reads that row.
     */
    private static Set<LockRoots.GraphGroup> readOn(Lockfile.Artifact row) {
        Set<LockRoots.GraphGroup> groups = groupsOf(row);
        if (groups.contains(LockRoots.GraphGroup.MAIN)) groups.add(LockRoots.GraphGroup.TEST);
        return groups;
    }

    /**
     * The {@code group:artifact}s on which the merged answer cannot be this member's: an exact pin of
     * the member the merged version does not equal, a module the member's own table manages through
     * a BOM the workspace's table never folded at a version the merged row does not carry, or a
     * merged version a BOM the member does not hold pinned while the member's own platform table
     * manages the module at another version or an edge in the member's closure declared a version
     * the pinned one cannot stand in for. A root the
     * member asks for with a floating selector takes the merged row whatever it is, and so does a
     * test-scope exact pin on a module the member's main graph reaches: main's version is the one
     * on its test classpath, and a solve of its own would say the same. Empty means the member
     * reads the merged rows as they are.
     */
    private Set<String> flagged(Reach reach, PlatformConstraints own) {
        Set<String> flagged = new LinkedHashSet<>();
        LockRoots.Declared declared = reach.declared();
        Set<String> mainClosure = closure(new ArrayList<>(declared.main().values()));
        for (Dependency root : reach.roots()) {
            Resolution.ResolvedModule merged = unionByKey.get(root.packageKey());
            if (merged == null || root.isPlatformManaged()) continue;
            if (declared.test().containsKey(root.packageKey())
                    && !declared.main().containsKey(root.packageKey())
                    && mainClosure.contains(root.packageKey())) {
                continue;
            }
            if (root.version() instanceof VersionSelector.Exact exact
                    && !exact.version().equals(merged.version())) {
                flagged.add(PackageId.parse(root.packageKey()).ga());
            }
        }
        Set<String> closure = reach.closure();
        for (String key : closure) {
            Resolution.ResolvedModule merged = unionByKey.get(key);
            if (merged == null) continue;
            String ga = PackageId.parse(key).ga();
            String ownManaged = own.versions().get(ga);
            if (merged.version().equals(ownManaged)) continue;
            if (union.constraints().pinnedBy(ga, merged.version()) != null) {
                // A BOM the member does not hold pinned the merged version.
                if (ownManaged != null || edgeDeclaresOutside(key, merged.version(), closure)) flagged.add(ga);
            } else if (ownManaged != null
                    && !ownManaged.equals(union.constraints().collectedVersion(ga))) {
                // A BOM the workspace's table never folded — the member's own, or a sibling's it depends
                // on — manages the module at a version the merged row does not carry.
                flagged.add(ga);
            }
        }
        return flagged;
    }

    /**
     * The requested features {@code manifest} declares. A name the root has and a member lacks is not
     * the member's to activate, so it stays out of that member's own solve.
     */
    private Collection<String> featuresFor(JkBuild manifest) {
        List<String> mine = new ArrayList<>();
        for (String name : featuresRequested) {
            if (manifest.features().byName().containsKey(name)) mine.add(name);
        }
        return mine;
    }

    /**
     * True when an edge inside the member's closure declares {@code key} at something {@code version}
     * cannot stand in for: a range it is outside, or a plain version it is below or past the
     * compatible line of. A lift within the line is a floor the pinned version satisfies, as a
     * sibling's higher edge is.
     */
    private boolean edgeDeclaresOutside(String key, String version, Set<String> closure) {
        String ref = key + "@" + version;
        for (String parentKey : closure) {
            Resolution.ResolvedModule parent = unionByKey.get(parentKey);
            if (parent == null || !parent.deps().contains(ref)) continue;
            String declared = parent.declared().get(ref);
            if (declared != null && !satisfies(declared, version)) return true;
        }
        return false;
    }

    /**
     * Whether {@code version} satisfies a POM edge's {@code declared} version: a range as it reads,
     * a plain version as the floor of its compatible line ({@code ^declared}). A declaration the
     * grammar cannot read is satisfied by itself alone.
     */
    private static boolean satisfies(String declared, String version) {
        if (declared.equals(version)) return true;
        try {
            VersionSet accepted = VersionSelectors.looksLikeMavenRange(declared)
                    ? VersionSelectors.parseRange(declared)
                    : VersionSelectors.caretRange(declared);
            return accepted.contains(version);
        } catch (IllegalArgumentException e) {
            return false;
        }
    }

    /** Every package key the member reaches through the merged solve's edges. */
    private Set<String> closure(List<Dependency> roots) {
        List<String> keys = new ArrayList<>(roots.size());
        for (Dependency root : roots) keys.add(root.packageKey());
        return reached(keys);
    }

    private Set<String> reached(Collection<String> keys) {
        Set<String> visited = new LinkedHashSet<>();
        walk(keys, Set.of(), visited);
        return visited;
    }

    /**
     * Add to {@code visited} every package key the merged solve's edges reach from {@code keys},
     * passing over the edges {@code skipped} names ({@code parent child}, package keys).
     */
    private void walk(Collection<String> keys, Set<String> skipped, Set<String> visited) {
        Deque<String> queue = new ArrayDeque<>(keys);
        while (!queue.isEmpty()) {
            String key = queue.poll();
            if (!visited.add(key)) continue;
            Resolution.ResolvedModule mod = unionByKey.get(key);
            if (mod == null) continue;
            for (String ref : mod.deps()) {
                int at = ref.indexOf('@');
                String child = at > 0 ? ref.substring(0, at) : ref;
                if (!skipped.contains(key + " " + child)) queue.add(child);
            }
        }
    }

    /**
     * True when a conditional dependency the merged solve joined reaches this member through its
     * declarer while the member's own graph does not meet its condition: the workspace's condition
     * held across every member's graph, so a sibling's dependency may have met it. The member's
     * main graph is judged against the main graph's joins, and its main and test graphs together
     * against every join, as its own solve judges them: its closure without the conditional edges,
     * grown by each join whose declarer it holds and whose condition it meets, to a fixed point. A
     * declarer left with its joined dependency outside that closure means the member's rows are
     * not the workspace's, so the member is solved on its own and its declaring row carries no
     * such edge.
     */
    private boolean joinsUnmet(LockRoots.Declared declared) {
        List<ScopeSolves.Joined> joined = union.solved().joined();
        if (joined.isEmpty()) return false;
        Set<String> conditionalEdges = new HashSet<>();
        List<ScopeSolves.Joined> mainJoins = new ArrayList<>();
        for (ScopeSolves.Joined j : joined) {
            conditionalEdges.add(j.declarerKey() + " " + j.dependencyKey());
            if (j.graph() == LockRoots.GraphGroup.MAIN) mainJoins.add(j);
        }
        List<String> main = new ArrayList<>();
        for (Dependency root : declared.main().values()) main.add(root.packageKey());
        List<String> both = new ArrayList<>(main);
        for (Dependency root : declared.test().values()) both.add(root.packageKey());
        return unmet(main, mainJoins, conditionalEdges) || unmet(both, joined, conditionalEdges);
    }

    /** True when a join of {@code joined} has its declarer and not its dependency in the closure of {@code roots}. */
    private boolean unmet(List<String> roots, List<ScopeSolves.Joined> joined, Set<String> conditionalEdges) {
        Set<String> closure = new LinkedHashSet<>();
        walk(roots, conditionalEdges, closure);
        Set<String> present = new HashSet<>();
        for (String key : closure) present.addAll(ConditionalDependencies.identities(key));
        boolean grew = true;
        while (grew) {
            grew = false;
            for (ScopeSolves.Joined j : joined) {
                if (!closure.contains(j.declarerKey()) || closure.contains(j.dependencyKey())) continue;
                if (!present.containsAll(j.active().condition())) continue;
                Set<String> added = new LinkedHashSet<>();
                walk(List.of(j.dependencyKey()), conditionalEdges, added);
                added.removeAll(closure);
                closure.addAll(added);
                for (String key : added) present.addAll(ConditionalDependencies.identities(key));
                grew = true;
            }
        }
        for (ScopeSolves.Joined j : joined) {
            if (closure.contains(j.declarerKey()) && !closure.contains(j.dependencyKey())) return true;
        }
        return false;
    }

    /**
     * The merged solve's decisions in the member's closure as soft preferences for its own solve,
     * minus the flagged coordinates, under the versions the previous lock's partition rows held for
     * this member. A merged decision outside the closure is another member's and no preference here:
     * a preferred version above what the member's graph declares would win the member's solve.
     */
    private Map<String, String> prefsFor(Set<String> closure, Set<String> flagged, Map<String, String> previous) {
        Map<String, String> prefs = new HashMap<>();
        for (String key : closure) {
            Resolution.ResolvedModule mod = unionByKey.get(key);
            if (mod == null) continue;
            String ga = PackageId.parse(mod.module()).ga();
            if (flagged.contains(ga)) continue;
            prefs.putIfAbsent(mod.module(), mod.version());
            prefs.putIfAbsent(ga, mod.version());
        }
        prefs.putAll(previous);
        return prefs;
    }

    /** A member's manifest without the roots a member solve cannot resolve: git and path sources. */
    static JkBuild solvable(JkBuild manifest) {
        EnumMap<Scope, List<Dependency>> byScope = new EnumMap<>(Scope.class);
        boolean dropped = false;
        for (Map.Entry<Scope, List<Dependency>> e :
                manifest.dependencies().byScope().entrySet()) {
            List<Dependency> kept = new ArrayList<>();
            for (Dependency d : e.getValue()) {
                if (d.isGit() || d.isPath() || d.isWorkspace()) {
                    dropped = true;
                    continue;
                }
                kept.add(d);
            }
            if (!kept.isEmpty()) byScope.put(e.getKey(), kept);
        }
        return dropped ? manifest.withDependencyScopes(byScope) : manifest;
    }

    /**
     * One line per member: which coordinates it reads its own rows for, and what the workspace has —
     * its version, or, at the same version, the edges the member's row lacks or has at versions of
     * its own. A member whose own rows are every one pinned by a BOM or entry of its own table — the
     * shape a member-held BOM documents, its versions and its exclusions alike — is one sentence
     * naming the count and the pinning tables, since the rows say what its table says and name
     * nothing to act on.
     */
    private static String note(
            String path,
            Map<String, String> differing,
            Map<String, Set<String>> pruned,
            Map<String, String> ownPinned,
            Lockfile merged) {
        Map<String, String> mergedVersions = new HashMap<>();
        for (Lockfile.Artifact row : merged.artifacts())
            mergedVersions.putIfAbsent(row.displayIdentity(), row.version());
        if (ownPinned.keySet().containsAll(differing.keySet())) {
            // A BOM is named once: the provenance of a family it aligns carries the family in
            // parentheses after the BOM, and the sentence names the BOM.
            Set<String> pinners = new LinkedHashSet<>();
            for (String pinner : ownPinned.values()) pinners.add(pinner.replaceFirst(" \\(.*\\)$", ""));
            int n = differing.size();
            return path + " locks its own versions of " + n + (n == 1 ? " dependency " : " dependencies ")
                    + String.join(", ", pinners) + (pinners.size() == 1 ? " manages" : " manage");
        }
        StringBuilder out = new StringBuilder(path)
                .append(" locks its own versions of ")
                .append(differing.size())
                .append(differing.size() == 1 ? " dependency: " : " dependencies: ");
        int named = 0;
        for (Map.Entry<String, String> e : differing.entrySet()) {
            if (named == NOTE_COORDINATES) {
                out.append(", +").append(differing.size() - named).append(" more");
                break;
            }
            if (named > 0) out.append(", ");
            out.append(e.getKey()).append(' ').append(e.getValue());
            String workspace = mergedVersions.get(e.getKey());
            Set<String> lacking = pruned.get(e.getKey());
            if (workspace == null) {
                out.append(" (only here)");
            } else if (workspace.equals(e.getValue()) && lacking != null && !lacking.isEmpty()) {
                out.append(" (as the workspace, without ")
                        .append(String.join(", ", lacking))
                        .append(')');
            } else if (workspace.equals(e.getValue())) {
                out.append(" (as the workspace, with this module's dependency versions)");
            } else {
                out.append(" (workspace ").append(workspace).append(')');
            }
            named++;
        }
        return out.toString();
    }
}
