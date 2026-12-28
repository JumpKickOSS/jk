// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver.pubgrub;

import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.resolver.stall.StallWatch;
import cc.jumpkick.version.Versions;
import java.io.IOException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.IdentityHashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.Optional;
import java.util.Set;
import java.util.function.BiConsumer;
import org.jspecify.annotations.Nullable;

/**
 * PubGrub version solver: root deps + {@link PackageSource} → package → version map. Constraints
 * intern onto {@link VersionUniverse}/{@link AllowedSet} bitsets. Work is budgeted by decisions
 * and steps ({@code JK_RESOLVE_MAX_DECISIONS}); time only by progress — a solve is stopped when
 * nothing advanced for a {@link StallWatch} window ({@code JK_RESOLVE_TIMEOUT_MS}), never for
 * being long.
 *
 * <p>When the positive constraint is an exact singleton, or the source has a soft-prefer pin that
 * already satisfies the constraint, seed a singleton {@link VersionUniverse} without calling {@link
 * PackageSource#versions}. Expand to the full advertised list only when that seed cannot produce a
 * viable candidate.
 *
 * <p><strong>Universe growth:</strong> a universe grows during a solve, when it widens or when a
 * POM read names a version the catalog omits. A learned clause holds only for the universes it was
 * judged over where it took a range to hold no version ({@link Incompatibility.Cause.NoVersions},
 * or a residual resolution dropped as vacuous). When a universe grows into such a range, the solve
 * restarts from the root with its dependency and unavailability facts and the grown universes,
 * and learns again. Universes only grow, so restarts are bounded.
 *
 * <p>A version a POM names joins the universe only once that POM is read, so a range found empty
 * early can fail the root before the POM naming a version in it is reached. A solve that would end
 * unsatisfiable after taking a range to be empty restarts once more, and from then on a package with
 * no candidate waits while any other can be decided. Only then, because waiting puts off conflicts
 * PubGrub learns early, which multiplies the decisions of a solve that succeeds. When none can, the
 * retry reads ahead, once, the POM of every version the root reaches before it learns that a package
 * has no version: the POM naming one can hang under a version picked only after a backjump, or under
 * a package only another branch requires. A retry that fails too reports the first solve's failure.
 *
 * <p><strong>Anti-loop:</strong> large AndroidX/BOM graphs can still thrash (broken POM floors,
 * prefer-pin churn). Every budget check counts a <em>step</em>, propagation storms included, so
 * that fails closed instead of spinning for minutes.
 */
public class PubGrubSolver {

    /** Default max {@link PartialSolution#decide} calls per solve (env {@code JK_RESOLVE_MAX_DECISIONS}). */
    public static final int DEFAULT_MAX_DECISIONS = 100_000;

    /**
     * Multiplier on {@code maxDecisions} for total solver steps (outer loops, propagation rounds,
     * conflict-resolution iterations). Propagation-only storms never increment {@code
     * decisionCount} — steps close that hole.
     */
    public static final int STEPS_PER_DECISION = 16;

    private static final int AVAILABLE_SAMPLE = 12;

    protected final PackageSource source;

    /** Cached discrete version lists per package for the duration of one {@link #solve}. */
    private final Map<String, VersionUniverse> universes = new HashMap<>();

    /**
     * Packages whose universe was seeded from an exact constraint or soft-prefer pin without a full
     * {@link PackageSource#versions} load. Expanded once if the seed has no viable candidate.
     */
    private final Set<String> lazyUniverses = new HashSet<>();

    /** Packages whose universe is the compact {@code versions()} list — widenable. */
    private final Set<String> cappedUniverses = new HashSet<>();

    /**
     * Root dependencies declared with anything but an exact version. The manifest asked for the
     * newest release its selector admits, so versions transitive POMs declare do not steer these.
     */
    private final Set<String> floatingRoots = new HashSet<>();

    protected final PartialSolution solution;
    protected final List<Incompatibility> incompatibilities = new ArrayList<>();

    /**
     * The clauses in {@link #incompatibilities}, by identity. Conflict resolution records the clause
     * it backjumps on, and when that is the very dependency clause that fired, the list already
     * holds it: a second copy derives nothing the first does not, and every propagation round on
     * its packages would evaluate both.
     */
    private final Set<Incompatibility> recorded = Collections.newSetFromMap(new IdentityHashMap<>());

    /** The last backjump's clause, target level and how many clauses were recorded after it. */
    private @Nullable Incompatibility lastBackjump;

    private int lastBackjumpLevel;
    private int lastBackjumpRecorded;

    /**
     * {@code pkg@version} pairs whose dependency clauses are already recorded. A package version
     * decided again after a backjump has the same dependencies, and its clauses are still in the
     * list; recording them again would make each propagation round over that package evaluate one
     * more identical clause per replay.
     */
    private final Set<String> dependenciesRecorded = new HashSet<>();

    /**
     * Propagation watch index: every incompatibility keyed by each package its terms mention.
     * Without this, each propagation round rescans the full list (quadratic on large BOM graphs).
     */
    private final Map<String, List<Incompatibility>> incompatibilitiesByPackage = new LinkedHashMap<>();

    /**
     * Per package, the union of the version ranges learned clauses took to hold no version of it. A
     * universe that grows into it restarts the solve; see the class comment.
     */
    private final Map<String, VersionSet> assumedEmpty = new HashMap<>();

    /** Whether a package with no candidate waits while another can be decided; see the class comment. */
    private boolean deferEmpty;

    /** Whether this solve has read ahead every POM its root reaches; see {@link #readAhead}. */
    private boolean readAhead;

    /** The root's dependencies, where {@link #readAhead} starts. */
    private List<Term> rootDeps = List.of();

    protected @Nullable String rootPkg;

    private final int maxDecisions;
    private final int maxSteps;

    /** Stall window in ms; {@code 0} never stops a solve for standing still. */
    private final long stallWindowMs;

    /** Read by the stall watch's thread as well as this one. */
    private volatile int decisionCount;

    private int stepCount;

    /** The watch over the running {@link #solve}; null between solves. */
    private @Nullable StallWatch watch;

    /**
     * Optional progress hook fired after each successful non-root {@link PartialSolution#decide}.
     * Listener must be cheap/thread-safe if shared.
     */
    private @Nullable BiConsumer<String, String> onDecision;

    public PubGrubSolver(PackageSource source) {
        this(source, envMaxDecisions(), StallWatch.envWindowMs());
    }

    /**
     * Test / tuning seam with explicit budgets. {@code stallWindowMs} is how long the solve may
     * stand still — no decision, catalog read or POM read — before it is stopped; {@code <= 0}
     * never stops it.
     */
    public PubGrubSolver(PackageSource source, int maxDecisions, long stallWindowMs) {
        this.source = Objects.requireNonNull(source, "source");
        this.solution = new PartialSolution(universes);
        if (maxDecisions <= 0) {
            throw new IllegalArgumentException("maxDecisions must be positive: " + maxDecisions);
        }
        this.maxDecisions = maxDecisions;
        // Saturate on overflow for huge maxDecisions test seams.
        long steps = (long) maxDecisions * STEPS_PER_DECISION;
        this.maxSteps = steps > Integer.MAX_VALUE ? Integer.MAX_VALUE : (int) steps;
        this.stallWindowMs = Math.max(0L, stallWindowMs);
    }

    /**
     * Wide mode loads full advertised histories up front instead of compact lists and lazy
     * preferred-singleton seeds. Used for the one bounded retry after an unsat verdict that involved
     * potentially-incomplete universes — conflict resolution can derive root-level unsat from capped
     * candidate lists without ever revisiting a decision, so the decision-time widen hooks alone
     * cannot recover those graphs.
     */
    private boolean wideUniverses;

    /**
     * What the solver is doing right now, in words a user can act on ({@code "choosing a version
     * for g:a:jar:"}); an unexpected exception is rethrown carrying it, so a bare {@code
     * NoSuchElementException} never reaches the results file without the package it happened on.
     * The stall watch reads it from its own thread when it names what stood still.
     */
    private volatile String phase = "seeding the root";

    /**
     * Packages whose universe holds only versions POM edges declared, because no repository
     * advertises any. Their failures read as a package that was not found, not as a half-published
     * release.
     */
    private final Set<String> declaredOnlyUniverses = new HashSet<>();

    /** True when any universe was seeded from a compact list or preferred singleton. */
    private boolean usedCompactUniverse;

    /**
     * The versions roots' exact pins named before they were read as floors, by {@code
     * group:artifact}: such a root resolves to the higher of its pin and the highest version a
     * parent declares, not to the newest release.
     */
    private Map<String, String> pinFloors = Map.of();

    public PubGrubSolver withPinFloors(Map<String, String> gaToVersion) {
        this.pinFloors = Map.copyOf(gaToVersion);
        return this;
    }

    /** The selector the project wrote for each root term ({@code ^1.5}), for diagnostics to print. */
    private Map<Term, String> writtenRoots = Map.of();

    public PubGrubSolver withWrittenRoots(Map<Term, String> written) {
        this.writtenRoots = Map.copyOf(written);
        return this;
    }

    public PubGrubSolver withWideUniverses() {
        this.wideUniverses = true;
        return this;
    }

    /** An unsat verdict from this solver might be a cap artifact — worth one wide retry. */
    public boolean maybeIncomplete() {
        return usedCompactUniverse;
    }

    /** The root package {@link #solve} named; every learned clause about it is spelled against this. */
    private String root() {
        return Objects.requireNonNull(rootPkg, "solve() names the root before anything reads it");
    }

    /** Progress hook for live graph ticks during solve. */
    public PubGrubSolver withOnDecision(BiConsumer<String, String> onDecision) {
        this.onDecision = onDecision;
        return this;
    }

    private static int envMaxDecisions() {
        String v = ProcessEnv.get("JK_RESOLVE_MAX_DECISIONS");
        if (v == null || v.isBlank()) return DEFAULT_MAX_DECISIONS;
        try {
            int n = Integer.parseInt(v.trim());
            return n > 0 ? n : DEFAULT_MAX_DECISIONS;
        } catch (NumberFormatException e) {
            return DEFAULT_MAX_DECISIONS;
        }
    }

    /**
     * @param rootPkg name of the root project (e.g. {@code com.example:widget})
     * @param rootVersion version of the root project
     * @param rootDeps positive {@link Term}s — the user-declared dependencies
     */
    public Map<String, String> solve(String rootPkg, String rootVersion, List<Term> rootDeps)
            throws IOException, InterruptedException {
        this.rootPkg = rootPkg;
        this.decisionCount = 0;
        this.stepCount = 0;
        this.lastBackjump = null;
        Term rootTerm = Term.positive(rootPkg, VersionSet.exact(rootVersion));

        floatingRoots.clear();
        dependenciesRecorded.clear();
        declaredOnlyUniverses.clear();
        assumedEmpty.clear();
        deferEmpty = false;
        readAhead = false;
        this.rootDeps = List.copyOf(rootDeps);
        for (Term dep : rootDeps) {
            addIncompatibility(new Incompatibility(
                    List.of(rootTerm, dep.invert()),
                    new Incompatibility.Cause.Dependency(rootTerm, dep, pinnedBy(dep), writtenRoots.get(dep))));
            if (dep.versions().asExactSingleton().isEmpty()) floatingRoots.add(dep.pkg());
        }

        // Root is not fetched from the package source — seed a singleton universe for bit space.
        universes.put(rootPkg, VersionUniverse.of(rootPkg, List.of(rootVersion)));
        decideRoot(rootVersion);

        String next = rootPkg;
        @Nullable UnsatisfiableException firstUnsat = null;
        StallWatch stalls = new StallWatch(
                Clock.SYSTEM,
                stallWindowMs,
                StallWatch.SOLVER_ADVANCES,
                () -> decisionCount + source.readsCompleted(),
                () -> phase,
                source::waitingOn);
        this.watch = stalls;
        stalls.start(Thread.currentThread());
        try {
            while (next != null) {
                try {
                    checkBudget();
                    propagate(next);
                    next = makeDecision();
                } catch (UniverseGrew grew) {
                    restart(rootVersion);
                    next = rootPkg;
                } catch (UnsatisfiableException unsat) {
                    if (firstUnsat != null) throw firstUnsat;
                    if (assumedEmpty.isEmpty()
                            || unsat.rootCause().cause() instanceof Incompatibility.Cause.BudgetExceeded) {
                        throw unsat;
                    }
                    firstUnsat = unsat;
                    deferEmpty = true;
                    restart(rootVersion);
                    next = rootPkg;
                }
            }
        } catch (UnsatisfiableException e) {
            throw e;
        } catch (IOException | InterruptedException e) {
            // The watch interrupts a solver parked in a read; the read surfaces that as either.
            if (stalls.tripped()) throwBudget(stalls.stall());
            throw e;
        } catch (RuntimeException e) {
            if (stalls.tripped()) throwBudget(stalls.stall());
            throw new IllegalStateException("dependency resolution failed while " + phase + ": " + e, e);
        } finally {
            stalls.stop();
            this.watch = null;
        }
        return solution.decisions();
    }

    private void decideRoot(String rootVersion) {
        solution.bindUniverse(root());
        solution.decide(root(), rootVersion);
        decisionCount++;
    }

    /**
     * Start over from the root, keeping the clauses that state facts about the packages (their
     * dependencies, versions found unavailable) and every universe as it has grown. Budgets carry on.
     */
    private void restart(String rootVersion) {
        solution.backtrack(0);
        List<Incompatibility> facts = new ArrayList<>();
        for (Incompatibility inco : incompatibilities) {
            if (inco.cause() instanceof Incompatibility.Cause.Dependency
                    || inco.cause() instanceof Incompatibility.Cause.Unavailable) {
                facts.add(inco);
            }
        }
        incompatibilities.clear();
        recorded.clear();
        incompatibilitiesByPackage.clear();
        for (Incompatibility fact : facts) addIncompatibility(fact);
        assumedEmpty.clear();
        lastBackjump = null;
        decideRoot(rootVersion);
    }

    /** Thrown when a universe grows into a range a learned clause assumed empty. */
    private static final class UniverseGrew extends RuntimeException {
        UniverseGrew() {
            super(null, null, false, false);
        }
    }

    private void assumeEmpty(String pkg, VersionSet versions) {
        if (!versions.isEmpty()) assumedEmpty.merge(pkg, versions, VersionSet::union);
    }

    /** Restart when {@code pkg}'s universe, grown from {@code before}, now holds a version assumed absent. */
    private void checkGrowth(String pkg, @Nullable VersionUniverse before) {
        VersionSet assumed = assumedEmpty.get(pkg);
        if (assumed == null) return;
        for (String v : Objects.requireNonNull(universes.get(pkg)).versions()) {
            if (before != null && before.indexOf(v) >= 0) continue;
            if (assumed.contains(v)) throw new UniverseGrew();
        }
    }

    private void checkBudget() throws InterruptedException {
        // Count every entry: unit-prop rounds and conflict-resolution steps, not only decides.
        stepCount++;
        if (stepCount > maxSteps) {
            throwBudget("solver step limit " + maxSteps + " reached; raise it with JK_RESOLVE_MAX_DECISIONS");
        }
        if (decisionCount > maxDecisions) {
            throwBudget("decision limit " + maxDecisions + " reached; raise it with JK_RESOLVE_MAX_DECISIONS");
        }
        StallWatch stalls = watch;
        if (stalls != null && stalls.tripped()) throwBudget(stalls.stall());
        // A cancelled solve ends here too, not only in its reads.
        if (Thread.interrupted()) throw new InterruptedException("cancelled while " + phase);
    }

    private void throwBudget(String reason) {
        Incompatibility inco = new Incompatibility(
                List.of(Term.positive(root(), VersionSet.EMPTY)), new Incompatibility.Cause.BudgetExceeded(reason));
        throw new UnsatisfiableException(inco);
    }

    // --- unit propagation --------------------------------------------------

    protected void propagate(String changedPackage) throws IOException, InterruptedException {
        phase = "propagating the constraints on " + changedPackage;
        Set<String> changed = new LinkedHashSet<>();
        changed.add(changedPackage);

        while (!changed.isEmpty()) {
            checkBudget();
            String pkg = removeFirst(changed);
            List<Incompatibility> clauses = incompatibilitiesByPackage.getOrDefault(pkg, List.of());
            // The list only grows, and a clause learned mid-round lands past this size; its
            // packages join the queue, so it is read on their round rather than this one.
            int known = clauses.size();
            for (int i = 0; i < known; i++) {
                Incompatibility inco = clauses.get(i);
                PartialSolution.Relation rel = solution.relationTo(inco);
                switch (rel.kind()) {
                    case SATISFIED -> {
                        // Paper §6: the learned incompatibility is almost satisfied by the
                        // backtracked solution, so its packages join the propagation queue — the
                        // queue this loop was draining never named the package whose version the
                        // conflict just ruled out, and the next decision would pick it again.
                        Incompatibility learned = handleConflict(inco);
                        for (Term term : (learned == null ? inco : learned).terms()) changed.add(term.pkg());
                    }
                    case ALMOST_SATISFIED -> {
                        Term derived = Objects.requireNonNull(rel.unsatisfied(), "ALMOST_SATISFIED names its term")
                                .invert();
                        // satisfies() itself requires a positive commitment for positive terms
                        // , so a derivation that would first mark presence never skips.
                        if (solution.satisfies(derived)) continue;
                        solution.derive(derived, inco);
                        changed.add(derived.pkg());
                    }
                    case INCONCLUSIVE -> {
                        // nothing
                    }
                }
            }
        }
    }

    /**
     * Conflict resolution + backtracking, per PubGrub paper §6. Returns the incompatibility learned
     * and recorded at the backtrack point, so the caller can resume propagation on its packages.
     */
    protected @Nullable Incompatibility handleConflict(Incompatibility inco) throws IOException, InterruptedException {
        // A conflict is judged over the packages' universes, and a lazy singleton or capped list is
        // an incomplete one: seeded by a constraint the stack may since have dropped, or by a window
        // that never held every version, it narrows a package past what the assignments say and
        // lets a clause that should have derived read as satisfied. Resolution then walks stack
        // prefixes against the same universe and names the wrong satisfier. Complete every universe
        // first; a conflict that does not survive that was an artifact, and there is nothing to learn.
        if (widenIncompleteUniverses()
                && solution.relationTo(inco).kind() != PartialSolution.IncompatibilityRelation.SATISFIED) {
            return null;
        }
        Incompatibility current = inco;
        while (true) {
            checkBudget();
            if (isFailure(current)) {
                throw new UnsatisfiableException(current);
            }

            ResolutionStep step = computeResolutionStep(current);

            if (step.mostRecent instanceof PartialSolution.Assignment.Decision
                    || step.previousLevel < step.mostRecent.decisionLevel()) {
                // The same backjump as the last one, with nothing learned since: the last one
                // left a state whose propagation brought this conflict straight back, so taking it
                // again loops until the decision limit. That happens when the clause was not
                // almost satisfied at the target level after all (a term judged by the universe on
                // a shorter prefix and by the sets on the full one can satisfy the first and not
                // the second), as integ gate 46's PubGrubSolverPropertyTest universe showed.
                // Resolving against the most recent derivation's cause is always sound, and walks
                // the clause back toward a decision.
                if (step.mostRecent instanceof PartialSolution.Assignment.Derivation derivation
                        && current == lastBackjump
                        && step.previousLevel == lastBackjumpLevel
                        && recorded.size() == lastBackjumpRecorded) {
                    current = resolveIncompatibilities(
                            current, derivation.cause(), step.mostRecentTerm, derivation.term());
                    continue;
                }
                solution.backtrack(step.previousLevel);
                addIncompatibility(current);
                lastBackjump = current;
                lastBackjumpLevel = step.previousLevel;
                lastBackjumpRecorded = recorded.size();
                return current;
            }

            Incompatibility prior = ((PartialSolution.Assignment.Derivation) step.mostRecent).cause();
            current = resolveIncompatibilities(current, prior, step.mostRecentTerm, step.mostRecent.term());
        }
    }

    private record ResolutionStep(Term mostRecentTerm, PartialSolution.Assignment mostRecent, int previousLevel) {}

    private ResolutionStep computeResolutionStep(Incompatibility inco) {
        PartialSolution.Assignment mostRecent = null;
        Term mostRecentTerm = null;
        int previousLevel = 1;
        for (Term term : inco.terms()) {
            PartialSolution.Assignment satisfier = findSatisfier(term);
            if (mostRecent == null || satisfier.globalIndex() > mostRecent.globalIndex()) {
                if (mostRecent != null) {
                    previousLevel = Math.max(previousLevel, mostRecent.decisionLevel());
                }
                mostRecent = satisfier;
                mostRecentTerm = term;
            } else {
                // Paper §6: the previous satisfier's level, whatever it is. Skipping a satisfier at
                // the most recent one's own level left previousLevel at the root, so the solver
                // backtracked to level 1 with the unresolved incompatibility instead of resolving
                // it against the prior cause — and relearned the same clause every round.
                previousLevel = Math.max(previousLevel, satisfier.decisionLevel());
            }
        }
        // The previous satisfier may live in the pivot's own package: when the satisfier's term
        // covers the pivot only together with earlier assignments of that package (`p *` narrowed
        // by two `¬p {v}` derivations, say), the last of those is what the paper's definition
        // names, and its level decides between resolving and backjumping. Ignoring it backjumped
        // to the root with the unresolved clause and relearned it every round.
        // an incompatibility has at least one term, so the loop above found a satisfier
        Term pivotTerm = Objects.requireNonNull(mostRecentTerm);
        PartialSolution.Assignment pivot = Objects.requireNonNull(mostRecent);
        PartialSolution.Assignment previous = satisfierGiven(pivotTerm, pivot);
        if (previous != null) previousLevel = Math.max(previousLevel, previous.decisionLevel());
        return new ResolutionStep(pivotTerm, pivot, previousLevel);
    }

    private PartialSolution.Assignment findSatisfier(Term term) {
        PartialSolution.Assignment satisfier = satisfierGiven(term, null);
        if (satisfier == null) {
            throw new IllegalStateException("term not actually satisfied: " + term + " by "
                    + solution.assignments().size() + " assignments");
        }
        return satisfier;
    }

    /**
     * The earliest assignment of the term's package whose prefix — together with {@code given}
     * when present — satisfies {@code term}; null when none does. With {@code given} null this is
     * the paper's satisfier; with the satisfier itself as {@code given} it is the previous
     * satisfier, the assignment the satisfier needed alongside it (null when it needed none).
     *
     * <p>A POSITIVE term needs a positive assignment in the prefix before it can be satisfied —
     * raw set intersection loses positivity, and the reference algorithm's term intersection
     * (negative ∩ positive = positive) never lets negative-only narrowing satisfy a positive term.
     * Without this the satisfier could land on an earlier negative assignment and compute a
     * too-shallow backjump level.
     */
    private PartialSolution.@Nullable Assignment satisfierGiven(Term term, PartialSolution.@Nullable Assignment given) {
        boolean sawPositive = given != null && given.term().positive();
        int before = given == null ? Integer.MAX_VALUE : given.globalIndex();
        VersionUniverse u = universes.get(term.pkg());
        if (u != null) {
            // Judged as PartialSolution#satisfies judges it: over the universe while the prefix
            // leaves some advertised version, over the sets once it leaves none. Judging an empty
            // projection by the universe alone found a satisfier propagation never agreed with,
            // backjumped to a level where the learned clause derived nothing, and re-decided the
            // same version until the budget ran out. Each assignment carries its package's sets as
            // of itself, so the fallback costs one intersection.
            AllowedSet target = u.project(term.effectiveVersions());
            AllowedSet accumulated =
                    given == null ? u.all() : u.project(given.term().effectiveVersions());
            if (given != null && (!term.positive() || sawPositive)) {
                if (covers(accumulated, given.term().effectiveVersions(), target, term)) return null;
            }
            for (PartialSolution.Assignment a : solution.assignmentsFor(term.pkg())) {
                if (a.globalIndex() >= before) break; // the package's list is in stack order
                sawPositive |= a.term().positive();
                accumulated = accumulated.intersect(u.project(a.term().effectiveVersions()));
                if (!term.positive() || sawPositive) {
                    if (!accumulated.isEmpty()) {
                        if (accumulated.subsetOf(target)) return a;
                    } else {
                        VersionSet through = given == null
                                ? a.through()
                                : given.term().effectiveVersions().intersect(a.through());
                        if (through.subsetOf(term.effectiveVersions())) return a;
                    }
                }
            }
            return null;
        }

        VersionSet accumulated = given == null ? VersionSet.ALL : given.term().effectiveVersions();
        if (given != null && (!term.positive() || sawPositive) && accumulated.subsetOf(term.effectiveVersions())) {
            return null;
        }
        for (PartialSolution.Assignment a : solution.assignmentsFor(term.pkg())) {
            if (a.globalIndex() >= before) break;
            sawPositive |= a.term().positive();
            accumulated = accumulated.intersect(a.term().effectiveVersions());
            if ((!term.positive() || sawPositive) && accumulated.subsetOf(term.effectiveVersions())) return a;
        }
        return null;
    }

    /** Whether a prefix's versions all satisfy {@code term}: see {@link PartialSolution#satisfies}. */
    private static boolean covers(AllowedSet accumulated, VersionSet continuous, AllowedSet target, Term term) {
        return accumulated.isEmpty() ? continuous.subsetOf(term.effectiveVersions()) : accumulated.subsetOf(target);
    }

    /**
     * Paper §6 resolution: the union of both incompatibilities' terms minus the pivot package —
     * plus, when the satisfying assignment only partially satisfies the pivot term, the residual
     * {@code ¬(satisfier ∩ ¬pivot)}. Dropping the pivot outright there learns a clause that holds
     * only under the versions the satisfier ruled out, and the solver then excludes candidates the
     * conflict never touched.
     *
     * <p>Only a term that always holds is dropped. {@code ¬p *} has no versions, but it says {@code p}
     * is absent, and dropping it would claim the other terms conflict on their own.
     */
    private Incompatibility resolveIncompatibilities(Incompatibility a, Incompatibility b, Term pivot, Term satisfier) {
        LinkedHashMap<String, Term> merged = new LinkedHashMap<>();
        for (Incompatibility source : List.of(a, b)) {
            for (Term term : source.terms()) {
                if (term.pkg().equals(pivot.pkg())) continue;
                merged.merge(term.pkg(), term, Term::intersect);
            }
        }
        if (!coversInUniverse(satisfier, pivot)) {
            Term residual = satisfier.intersect(pivot.invert()).invert();
            merged.merge(pivot.pkg(), residual, Term::intersect);
        } else {
            // Dropped because the universe holds none of these versions; only true while it does not.
            assumeEmpty(
                    pivot.pkg(),
                    satisfier
                            .effectiveVersions()
                            .intersect(pivot.effectiveVersions().complement()));
        }
        List<Term> survivors = new ArrayList<>();
        for (Term t : merged.values()) {
            if (!t.alwaysHolds()) survivors.add(t);
        }
        if (survivors.isEmpty()) {
            survivors = List.of(Term.positive(root(), VersionSet.EMPTY));
        }
        return new Incompatibility(survivors, new Incompatibility.Cause.Derived(a, b));
    }

    /**
     * Whether {@code satisfier} alone satisfies {@code pivot} — judged over the package's bound
     * universe when there is one, so a range that names no advertised version does not count as a
     * difference and spawn a vacuous residual that resolution could never discharge. A negative
     * satisfier never covers a positive pivot: the pivot also asserts the package is selected, which
     * only a positive assignment can supply, so the residual must keep that presence in the learned
     * clause — dropping it learned "p0 = 1.0 or p2 = 1.0" from two clauses that only bound p3.
     */
    private boolean coversInUniverse(Term satisfier, Term pivot) {
        // The universe projection compares version sets, which cannot say the package is present.
        if (pivot.positive() && !satisfier.positive()) return false;
        VersionUniverse u = universes.get(pivot.pkg());
        if (u != null) {
            return u.project(satisfier.effectiveVersions()).subsetOf(u.project(pivot.effectiveVersions()));
        }
        return satisfier.relation(pivot) == Term.Relation.SATISFIES;
    }

    private boolean isFailure(Incompatibility inco) {
        if (inco.terms().isEmpty()) return true;
        return inco.terms().size() == 1 && inco.terms().getFirst().pkg().equals(root());
    }

    // --- decisions ---------------------------------------------------------

    protected @Nullable String makeDecision() throws IOException, InterruptedException {
        // The partial solution keeps the undecided-but-required packages indexed by first
        // mention, so the next package to decide is a lookup rather than a scan of the stack —
        // which grew quadratic over a solve on large BOM graphs.
        String pkg = solution.nextUndecidedPositive();
        if (pkg == null) return null;
        if (deferEmpty) {
            String decided = decideFirstPickable(pkg);
            if (decided == null && !readAhead) {
                readAhead();
                decided = decideFirstPickable(pkg);
            }
            if (decided != null) return decided;
        } else {
            if (!pinFloors.isEmpty()) pkg = deferExhaustedPins(pkg);
            String pick = pick(pkg);
            if (pick != null) return decide(pkg, pick);
        }
        return noVersions(pkg);
    }

    /** Decide the first undecided package from {@code first} on that has a candidate; null when none has. */
    private @Nullable String decideFirstPickable(String first) throws IOException, InterruptedException {
        for (String next = first; next != null; next = solution.nextUndecidedPositiveAfter(next)) {
            String pick = pick(next);
            if (pick != null) return decide(next, pick);
        }
        return null;
    }

    /**
     * Read the POM of every version the root's dependencies reach, through every edge each allows,
     * whether or not the solve has got to it. Waiting decides only what the current branch requires,
     * so a POM under a version picked after a backjump, or under a package only another branch
     * requires, would still be unread when a package is found to have no version; every version such
     * a POM names is a candidate from here on. It walks each package's compact window, or a floored
     * pin alone, and the versions POMs name, not its full history, so it costs a few reads per
     * package it reaches. A POM read after a package was walked can name a new version of it with
     * no edge that walks it again (a constraint brings none), so once no edge is left each walked
     * package is looked at again under every range that reached it, until no POM names a new one.
     * Once per solve.
     */
    private void readAhead() throws IOException, InterruptedException {
        readAhead = true;
        Set<String> read = new HashSet<>();
        Map<String, Set<VersionSet>> reached = new LinkedHashMap<>();
        List<Term> edges = new ArrayList<>(rootDeps);
        while (!edges.isEmpty()) {
            while (!edges.isEmpty()) {
                Term edge = edges.removeLast();
                if (!edge.positive()) continue;
                Set<VersionSet> ranges = reached.computeIfAbsent(edge.pkg(), k -> new LinkedHashSet<>());
                if (ranges.add(edge.versions())) readAheadOf(edge.pkg(), Set.of(edge.versions()), read, edges);
            }
            for (Map.Entry<String, Set<VersionSet>> pkg : reached.entrySet()) {
                readAheadOf(pkg.getKey(), pkg.getValue(), read, edges);
            }
        }
    }

    /** Read the POM of each of {@code pkg}'s versions some range allows, once, adding its edges. */
    private void readAheadOf(String pkg, Set<VersionSet> ranges, Set<String> read, List<Term> edges)
            throws IOException, InterruptedException {
        phase = "reading ahead the dependencies of " + pkg;
        // A floored pin's candidates are the pin and the versions edges name; see pinCandidates.
        Optional<String> pin = pinFloor(pkg);
        Set<String> versions = new LinkedHashSet<>(pin.isPresent() ? Set.of(pin.get()) : source.versions(pkg));
        versions.addAll(source.declaredVersions(pkg).keySet());
        for (VersionSet range : ranges) range.asExactSingleton().ifPresent(versions::add);
        for (String version : versions) {
            if (ranges.stream().noneMatch(range -> range.contains(version)) || !read.add(pkg + "@" + version)) continue;
            checkBudget();
            try {
                edges.addAll(source.dependencies(pkg, version));
            } catch (PackageSource.VersionUnavailableException e) {
                // Deciding it reports it; reading ahead only looks for the versions POMs name.
            }
        }
    }

    /** The version to decide for {@code pkg}, or {@code null} when none of its candidates is left. */
    private @Nullable String pick(String pkg) throws IOException, InterruptedException {
        phase = "choosing a version for " + pkg;
        ensureUniverse(pkg);
        // Lazy singleton may project empty (pref outside constraint) or after Unavailable.
        if (solution.hasNoCandidates(pkg) && widenable(pkg)) {
            expandUniverse(pkg);
        }
        // A version an edge named is a candidate whatever the catalogs list, in every mode: a
        // release the catalog omits is what an edge naming it outright is for.
        if (!lazyUniverses.contains(pkg)) admitDeclared(pkg, candidatesNamedFor(pkg));
        if (solution.hasNoCandidates(pkg) && !widenable(pkg)) return null;
        Set<String> declared = steeringDeclarations(pkg);

        Optional<Set<String>> asked = pinCandidates(pkg);
        String pick = choose(pkg, declared, asked);
        if (pick == null && asked.isPresent() && widenable(pkg)) {
            // A lazy seed that is none of the asked versions hides them.
            expandUniverse(pkg);
            admitDeclared(pkg, candidatesNamedFor(pkg));
            pick = choose(pkg, declared, pinCandidates(pkg));
        }
        return pick;
    }

    /** Learn that {@code pkg} has no version its constraint allows. */
    private String noVersions(String pkg) throws IOException, InterruptedException {
        phase = "choosing a version for " + pkg;
        // Diagnostics: if we never widened, expand once for a useful sample.
        if (widenable(pkg)) {
            expandUniverse(pkg);
        }
        VersionUniverse known = universes.get(pkg);
        boolean unknownPackage = known == null || known.size() == 0 || declaredOnlyUniverses.contains(pkg);
        VersionSet allowed = solution.positiveSet(pkg);
        if (allowed.isEmpty()) allowed = VersionSet.ALL;
        List<String> available = unknownPackage ? List.of() : sampleAvailable(pkg);
        List<String> notes = new ArrayList<>(source.refusalNotes(pkg));
        if (pinCandidates(pkg).isPresent() && solution.choosePreferred(pkg, steeringDeclarations(pkg)) != null) {
            notes.add("pinned " + pinFloor(pkg).orElse("") + ": no version the graph asks for fits");
        }
        assumeEmpty(pkg, allowed);
        addIncompatibility(new Incompatibility(
                List.of(Term.positive(pkg, allowed)),
                new Incompatibility.Cause.NoVersions(
                        pkg, allowed, unknownPackage, available, notes, source.unasked(pkg))));
        return pkg;
    }

    /** Decide {@code pkg} at {@code pick}, recording its dependencies, or learn why it cannot be. */
    private String decide(String pkg, String pick) throws IOException, InterruptedException {
        String coord = pkg + "@" + pick;
        boolean dependenciesKnown = dependenciesRecorded.contains(coord);
        List<Term> deps = List.of();
        if (!dependenciesKnown) {
            phase = "reading the dependencies of " + coord;
            try {
                deps = source.dependencies(pkg, pick);
            } catch (PackageSource.VersionUnavailableException e) {
                // Expand before recording Unavailable so unit-prop can exclude `pick` against a
                // full candidate list (a lazy singleton of only `pick` would mark the inco as
                // already SATISFIED and short-circuit into a false unsatisfiable).
                if (widenable(pkg)) {
                    expandUniverse(pkg);
                }
                // Exact pin that was never advertised (or only candidate failed): NoVersions gives
                // better diagnostics ("available: …") than Unavailable alone.
                if (solution.hasNoCandidates(pkg)) {
                    VersionUniverse known = universes.get(pkg);
                    boolean unknownPackage = known == null || known.size() == 0;
                    VersionSet allowed = solution.positiveSet(pkg);
                    if (allowed.isEmpty()) allowed = VersionSet.ALL;
                    assumeEmpty(pkg, allowed);
                    addIncompatibility(new Incompatibility(
                            List.of(Term.positive(pkg, allowed)),
                            new Incompatibility.Cause.NoVersions(
                                    pkg,
                                    allowed,
                                    unknownPackage,
                                    sampleAvailable(pkg),
                                    source.refusalNotes(pkg),
                                    source.unasked(pkg))));
                    return pkg;
                }
                addIncompatibility(new Incompatibility(
                        List.of(Term.positive(pkg, VersionSet.exact(pick))),
                        new Incompatibility.Cause.Unavailable(
                                pkg,
                                pick,
                                e.getMessage(),
                                declaredOnlyUniverses.contains(pkg),
                                e.isUnreadable(),
                                source.unasked(pkg))));
                return pkg;
            }
        }
        solution.decide(pkg, pick);
        decisionCount++;
        checkBudget();
        if (onDecision != null) {
            onDecision.accept(pkg, pick);
        }

        if (dependenciesKnown) return pkg;
        dependenciesRecorded.add(coord);
        Term decisionTerm = Term.positive(pkg, VersionSet.exact(pick));
        for (Term depTerm : deps) {
            addIncompatibility(new Incompatibility(
                    List.of(decisionTerm, depTerm.invert()),
                    new Incompatibility.Cause.Dependency(decisionTerm, depTerm, pinnedBy(depTerm), null)));
        }
        return pkg;
    }

    /** What decided the versions {@code edge} allows, when its own version did not; see {@link PackageSource#pinnedBy}. */
    private @Nullable String pinnedBy(Term edge) {
        return source.pinnedBy(edge.pkg(), edge.effectiveVersions());
    }

    /**
     * The versions dependency edges declared for {@code pkg} when those should decide its version:
     * nothing asked for "newest in range" (no floating root selector, no range or caret anywhere
     * in its constraint) and no lock/BOM pin is still in play. Empty otherwise, which leaves the
     * highest allowed release as the pick. The declared versions are candidates either way; this
     * only says whether the pick steers to one.
     *
     * <p>Only a version a parent still decided at the declaring version names steers: a POM read
     * for a version conflict resolution has since dropped no longer speaks for the graph. When the
     * constraint has outgrown every such version, the pick is the least stable upgrade past the
     * highest of them, not the newest release.
     *
     * <p>A floor the constraint allows replaces every declared version below it, so the pick is the
     * higher of the floor and the highest declared version.
     */
    private Set<String> steeringDeclarations(String pkg) {
        Optional<String> pinFloor = pinFloor(pkg);
        if (floatingRoots.contains(pkg) && pinFloor.isEmpty()) return Set.of();
        if (lazyUniverses.contains(pkg)) return Set.of();
        VersionSet constraint = solution.constraint(pkg);
        if (constraint.hasUpperBound()) return Set.of();
        Optional<String> preferred = source.preferredVersion(pkg);
        if (preferred.isPresent() && constraint.contains(preferred.get())) return Set.of();
        Set<String> declared = liveDeclarations(pkg);
        if (!declared.isEmpty() && declared.stream().noneMatch(constraint::contains)) {
            declared = leastUpgrade(pkg, constraint, declared);
        }
        Optional<String> floor = higher(source.floorVersion(pkg), pinFloor).filter(constraint::contains);
        if (floor.isEmpty()) return declared;
        Set<String> steer = new LinkedHashSet<>();
        steer.add(floor.get());
        for (String v : declared) {
            if (Versions.compare(v, floor.get()) > 0) steer.add(v);
        }
        return steer;
    }

    /**
     * The first undecided package that is not a floored pin whose candidates are all ruled out, else
     * {@code first}. Every other package is decided before such a pin fails, so each edge that could
     * still name it a candidate is recorded by then.
     */
    private String deferExhaustedPins(String first) {
        for (String pkg : solution.undecidedPositives()) {
            Optional<Set<String>> asked = pinCandidates(pkg);
            if (asked.isEmpty() || !universes.containsKey(pkg)) return pkg;
            if (choose(pkg, Set.of(), asked) != null) return pkg;
        }
        return first;
    }

    private @Nullable String choose(String pkg, Set<String> declared, Optional<Set<String>> asked) {
        if (solution.hasNoCandidates(pkg)) return null;
        if (asked.isEmpty()) return solution.choosePreferred(pkg, declared);
        return solution.choosePreferred(pkg, declared, asked.get()::contains);
    }

    /**
     * The only candidates of a floored pin's package: the pin, and the lowest version each recorded
     * dependency edge onto the package admits. Empty when {@code pkg} has no pin floor. The highest
     * declared floor is one of these, so no other release is tried, and a conflict cannot walk every newer
     * release. Edges are only ever added, so the set only grows as the solve reads POMs.
     */
    private Optional<Set<String>> pinCandidates(String pkg) {
        Optional<String> pin = pinFloor(pkg);
        if (pin.isEmpty()) return Optional.empty();
        Set<String> asked = new LinkedHashSet<>();
        asked.add(pin.get());
        VersionUniverse u = universes.get(pkg);
        if (u == null) return Optional.of(asked);
        for (Incompatibility inco : incompatibilitiesByPackage.getOrDefault(pkg, List.of())) {
            if (!(inco.cause() instanceof Incompatibility.Cause.Dependency dependency)) continue;
            Term to = dependency.to();
            if (!to.positive() || !to.pkg().equals(pkg)) continue;
            String lowest = null;
            for (String v : u.versions()) {
                if (to.versions().contains(v) && (lowest == null || Versions.compare(v, lowest) < 0)) lowest = v;
            }
            if (lowest != null) asked.add(lowest);
        }
        return Optional.of(asked);
    }

    /** The pin floor of {@code pkg}, a package key whose first two segments are its {@code group:artifact}. */
    private Optional<String> pinFloor(String pkg) {
        int group = pkg.indexOf(':');
        int artifact = group < 0 ? -1 : pkg.indexOf(':', group + 1);
        return Optional.ofNullable(pinFloors.get(artifact < 0 ? pkg : pkg.substring(0, artifact)));
    }

    private static Optional<String> higher(Optional<String> a, Optional<String> b) {
        if (a.isEmpty()) return b;
        if (b.isEmpty()) return a;
        return Versions.compare(a.get(), b.get()) >= 0 ? a : b;
    }

    /** The versions of {@code pkg} that an edge from a parent decided at the declaring version names. */
    private Set<String> liveDeclarations(String pkg) {
        Map<String, String> decided = solution.decisionsUnsorted();
        Set<String> live = new LinkedHashSet<>();
        source.declaredVersions(pkg).forEach((version, parents) -> {
            for (String parent : parents) {
                int at = parent.lastIndexOf('@');
                if (parent.substring(at + 1).equals(decided.get(parent.substring(0, at)))) {
                    live.add(version);
                    return;
                }
            }
        });
        return live;
    }

    /** The lowest stable candidate {@code constraint} allows above every version in {@code declared}. */
    private Set<String> leastUpgrade(String pkg, VersionSet constraint, Set<String> declared) {
        VersionUniverse u = universes.get(pkg);
        if (u == null) return Set.of();
        String highest = Collections.max(declared, Versions::compare);
        String least = null;
        for (String v : u.versions()) {
            if (!Versions.isStable(v) || !constraint.contains(v) || Versions.compare(v, highest) <= 0) continue;
            if (least == null || Versions.compare(v, least) < 0) least = v;
        }
        return least == null ? Set.of() : Set.of(least);
    }

    /** The declared versions of {@code pkg} plus its floor: each must be a candidate to be steered to. */
    private Set<String> candidatesNamedFor(String pkg) {
        Set<String> declared = source.declaredVersions(pkg).keySet();
        Optional<String> floor = source.floorVersion(pkg);
        Optional<String> pinFloor = pinFloor(pkg);
        boolean floorNamed = floor.isEmpty() || declared.contains(floor.get());
        boolean pinNamed = pinFloor.isEmpty() || declared.contains(pinFloor.get());
        if (floorNamed && pinNamed) return declared;
        Set<String> named = new LinkedHashSet<>(declared);
        floor.ifPresent(named::add);
        pinFloor.ifPresent(named::add);
        return named;
    }

    /**
     * Make sure every declared version is a candidate. The compact window holds the newest
     * releases, and a version an edge names is usually older than all of them; a universe that
     * cannot see it would resolve past it. A full catalog can be short of one too — a release the
     * repository's metadata omits — and then the edge naming it is the only way in.
     */
    private void admitDeclared(String pkg, Set<String> declared) {
        if (declared.isEmpty()) return;
        VersionUniverse u = universes.get(pkg);
        if (u == null) return;
        List<String> missing = new ArrayList<>();
        for (String v : declared) {
            if (u.indexOf(v) < 0) missing.add(v);
        }
        if (missing.isEmpty()) return;
        List<String> current = u.versions();
        List<String> merged = new ArrayList<>(current);
        merged.addAll(missing);
        merged.sort((a, b) -> Versions.compare(b, a));
        // A repository that advertises nothing for the package (no maven-metadata) leaves the
        // universe empty; the declared versions are then its only candidates, and each is tried
        // against the POM it names. Otherwise a soft-prefer pin at the front keeps its place.
        if (current.isEmpty()) {
            declaredOnlyUniverses.add(pkg);
        } else {
            String front = current.getFirst();
            boolean pinnedFront = current.stream().anyMatch(v -> Versions.compare(v, front) > 0);
            if (pinnedFront) {
                merged.remove(front);
                merged.addFirst(front);
            }
        }
        universes.put(pkg, VersionUniverse.of(pkg, merged));
        solution.rebindAfterUniverseExpand(pkg);
        checkGrowth(pkg, u);
    }

    private List<String> sampleAvailable(String pkg) {
        VersionUniverse u = universes.get(pkg);
        if (u == null || u.size() == 0) return List.of();
        List<String> all = u.versions();
        if (all.size() <= AVAILABLE_SAMPLE) return List.copyOf(all);
        return List.copyOf(all.subList(0, AVAILABLE_SAMPLE));
    }

    /**
     * Bind a discrete universe for {@code pkg}. Prefer a singleton seed (exact constraint or
     * soft-prefer pin) to avoid maven-metadata on the happy path; expand later if needed.
     */
    private void ensureUniverse(String pkg) throws IOException, InterruptedException {
        if (!universes.containsKey(pkg)) {
            VersionSet positive = solution.positiveSet(pkg);
            Optional<String> exact = positive.asExactSingleton();
            if (exact.isPresent()) {
                // Exact pin: singleton is complete for success; no lazy expand needed unless we
                // want metadata samples on failure (handled at NoVersions).
                universes.put(pkg, VersionUniverse.of(pkg, List.of(exact.get())));
                lazyUniverses.add(pkg);
            } else if (wideUniverses) {
                universes.put(pkg, VersionUniverse.of(pkg, capExpanded(pkg, source.expandedVersions(pkg))));
            } else {
                Optional<String> preferred = source.preferredVersion(pkg);
                if (preferred.isPresent() && positive.contains(preferred.get())) {
                    universes.put(pkg, VersionUniverse.of(pkg, List.of(preferred.get())));
                    lazyUniverses.add(pkg);
                    usedCompactUniverse = true;
                } else {
                    List<String> versions = source.versions(pkg);
                    universes.put(pkg, VersionUniverse.of(pkg, versions));
                    cappedUniverses.add(pkg); // compact list — widenable on exhaustion
                    usedCompactUniverse = true;
                }
            }
        }
        solution.bindUniverse(pkg);
    }

    /**
     * Replace a lazy singleton with the advertised list and re-project constraints.
     *
     * <p>filter to versions that satisfy the package's positive constraint, and cap the
     * list. Full maven-metadata histories (hundreds of releases) made AllowedSet/BitSet work and
     * soft-prefer scans dominate CPU on large BOM graphs once any pin failed.
     */
    private void expandUniverse(String pkg) throws IOException, InterruptedException {
        boolean wasLazy = lazyUniverses.remove(pkg);
        boolean wasCapped = cappedUniverses.remove(pkg);
        if (!wasLazy && !wasCapped) return;
        // Widen from the FULL advertised historyversions is compacted for the
        // happy path, and re-reading it here left MAX_EXPANDED_VERSIONS dead — a range below
        // the compact candidates (or backtracking past them) hard-failed a satisfiable graph.
        // Cap long metadata histories. Do not filter against the continuous positive set
        // here: after a failed soft-prefer pin the discrete rebind must still see every advertised
        // candidate the pin was chosen from, or Unavailable(pin) can empty the domain incorrectly.
        VersionUniverse before = universes.get(pkg);
        universes.put(pkg, VersionUniverse.of(pkg, capExpanded(pkg, source.expandedVersions(pkg))));
        solution.rebindAfterUniverseExpand(pkg);
        checkGrowth(pkg, before);
    }

    /** Expand every lazy singleton and capped universe; true when any changed. */
    private boolean widenIncompleteUniverses() throws IOException, InterruptedException {
        List<String> incomplete = new ArrayList<>(lazyUniverses);
        incomplete.addAll(cappedUniverses);
        // Every catalog at once, then the sequential rebinds read memos: a widening pass over a
        // few hundred lazy singletons is otherwise one catalog round trip after another.
        source.warmExpandedVersions(incomplete);
        for (String pkg : incomplete) expandUniverse(pkg);
        return !incomplete.isEmpty();
    }

    /** A universe that can still grow: a lazy singleton or a compact (capped) candidate list. */
    private boolean widenable(String pkg) {
        return lazyUniverses.contains(pkg) || cappedUniverses.contains(pkg);
    }

    /** Max candidates kept after expand (highest-first order already applied by PackageSource). */
    private static final int MAX_EXPANDED_VERSIONS = 48;

    /**
     * The highest {@value #MAX_EXPANDED_VERSIONS} of {@code versions}, plus every version below
     * them that something asked for by number: the project's exact pin on {@code pkg} and the
     * versions POM edges declared. A release deep in a long history is exactly what such a pin
     * names, and a cap that dropped it would report the pin as matching nothing the repository
     * advertises.
     *
     * <p>Wide mode keeps every version. The cap is judged against the set as it stands, and a
     * ceiling that arrives later finds nothing below the newest slice, so the retry meant to rule
     * out a cap artifact would report the same false unsat.
     */
    private List<String> capExpanded(String pkg, List<String> versions) {
        if (wideUniverses || versions.size() <= MAX_EXPANDED_VERSIONS) return versions;
        VersionSet positive = solution.positiveSet(pkg);
        Set<String> named = new LinkedHashSet<>(source.declaredVersions(pkg).keySet());
        positive.asExactSingleton().ifPresent(named::add);
        // A range is not an exact pin and records no declared version. Keeping only the newest
        // slice drops every release the range still allows once the catalog is longer than the cap.
        // Only a set with a ceiling earns that: an open `>= x` — the ordinary bare-version floor —
        // admits nearly the whole catalog, and keeping all of it is the cap not firing at all.
        boolean bounded = positive.hasUpperBound();
        List<String> kept = new ArrayList<>(versions.subList(0, MAX_EXPANDED_VERSIONS));
        for (String v : versions.subList(MAX_EXPANDED_VERSIONS, versions.size())) {
            if (named.contains(v) || (bounded && positive.contains(v))) kept.add(v);
        }
        return List.copyOf(kept);
    }

    protected void addIncompatibility(Incompatibility inco) {
        if (!recorded.add(inco)) return;
        incompatibilities.add(inco);
        Set<String> pkgs = new LinkedHashSet<>();
        for (Term term : inco.terms()) pkgs.add(term.pkg());
        for (String pkg : pkgs) {
            incompatibilitiesByPackage
                    .computeIfAbsent(pkg, k -> new ArrayList<>())
                    .add(inco);
        }
    }

    private static String removeFirst(Set<String> set) {
        var iter = set.iterator();
        String first = iter.next();
        iter.remove();
        return first;
    }
}
