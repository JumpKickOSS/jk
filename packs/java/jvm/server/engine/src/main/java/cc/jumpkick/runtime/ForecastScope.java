// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.host.Log;
import cc.jumpkick.layout.BuildLayout;
import cc.jumpkick.layout.InputTrees;
import cc.jumpkick.layout.NodeShape;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.LockPaths;
import cc.jumpkick.lock.Lockfile;
import cc.jumpkick.lock.LockfileReader;
import cc.jumpkick.lock.MemberRows;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.run.StepForecast;
import cc.jumpkick.run.Task;
import cc.jumpkick.run.TaskForecast;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.runtime.base.CompileSupport;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.ProjectedFiles;
import cc.jumpkick.task.SourceApiIndex;
import cc.jumpkick.wire.runtime.BuildKnobs;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Objects;
import java.util.concurrent.Callable;
import java.util.concurrent.ConcurrentHashMap;
import org.jspecify.annotations.Nullable;

/**
 * One module's forecast while the walk prices its plan, step by step: what every predictor reads
 * of the module ({@link #prepared}, its test sources), what the steps it requires left for it
 * (compile dirtiness, the keys a wiped tree is projected from, resource drift), the workspace state
 * it keys siblings by ({@link #restored}, the dependencies' dirtiness and API hints), and the
 * verdicts so far. Each step's predictor lives beside the step's body, in its planner, and reads
 * these fields; the walk ({@code TaskForecaster}) runs them in the plan's order and adds the
 * module verdicts ({@code restore-outputs}, {@code order-check}) once every step is priced.
 */
public final class ForecastScope implements StepForecast.Scope {

    final BuildGraph.BuildUnit u;
    final TaskForecaster.DepDirtiness dep;
    final boolean force;

    /** The request's knobs the module's plan is built under: its goal, profile and variant. */
    final BuildKnobs knobs;

    /**
     * The plan runs no JUnit, as its {@link BuildPlanner.Inputs#skipTests} says: the goal's test
     * policy, or a guard-scripts-only selection.
     */
    final boolean skipTests;

    /**
     * The plan carries no guard lane, as {@code PlannerGuards.detect} skips them: tests skipped
     * outside a test goal and no {@code --guard}.
     */
    final boolean guardLanesSkipped;

    /** The plan's module lane indexes the test classes, as {@code PlannerGuards.indexesTestClasses} says. */
    final boolean testsIndexed;

    final Cas cas;
    final ClasspathResolver resolver;
    final ActionCache actionCache;
    final Path cache;

    /**
     * What the walk knows the build restores before a consumer keys on it: wiped sibling trees by
     * the token and identity of the tree that comes back, wiped jars by their payload sha. Every
     * predictor that keys on a sibling reads through it; this module publishes its own trees and
     * jar here once their records are known.
     */
    final RestoredOutputs restored;

    final Map<Path, TaskForecaster.ModuleHint> hints;
    final @Nullable Path workerJar;
    final JkBuild project;
    final Path dir;
    final Path lockFile;

    final boolean compileDepDirty;
    final boolean testDepDirty;
    /**
     * A dirty sibling on this module's runtime classpath: its jar's bytes change, so whatever keys
     * on those bytes (an assembly, a native image) reruns even when this module's own compile, keyed
     * on the sibling's ABI, still hits.
     */
    final boolean runtimeDepDirty;

    /**
     * The dirty siblings this module reaches only by build order ({@code order-after}, {@code
     * test-plugin-jars}): they price nothing here but a worker jar of theirs the suite's stamp
     * hashes ({@link TestStampInputs#rebuildingWorker}), and schedule the module.
     */
    final List<Path> orderDeps;

    /**
     * Every dirty sibling whose jar the suite may be handed by path ({@code -Djk.engine.jar}, a
     * {@code test-plugin-jars} worker): one on its compile or test classpath as well as one it
     * reaches by build order alone.
     */
    List<Path> dirtySiblings() {
        return dirtySiblings(dep);
    }

    /** Every sibling {@code dep} names dirty: on the compile classpath, on a test scope only, or by build order alone. */
    static List<Path> dirtySiblings(TaskForecaster.DepDirtiness dep) {
        List<Path> out = new ArrayList<>(dep.compileDeps());
        out.addAll(dep.testDeps());
        out.addAll(dep.orderDeps());
        return out;
    }

    /** What this module's dirty compile-scope dependencies' edits look like, for its compile texts. */
    final TaskForecaster.DepHint depHint;

    /**
     * What this module's dirty test-scope-only dependencies' edits look like: the test compile keys
     * on their ABI as the main compile keys on its dependencies'.
     */
    final TaskForecaster.DepHint testDepHint;

    /** A main compile, or a compile-scope sibling's, will run: everything packaged from the classes is dirty. */
    boolean compileDirty;

    /**
     * True when the module's compile is dirty only because a compile-scope sibling is rebuilding —
     * its own key hit — so the package and test steps that follow are dirty for the sibling's jar
     * bytes, not for anything of this module's, and say so.
     */
    boolean depOnlyDirty;

    /**
     * The compile is held fresh by its freshness stamp, not by a key hit: the stamp vouches for the
     * tree on disk, which is then what the build keeps.
     */
    boolean compileStampHeld;

    /** What this module's own edit looks like to its consumers; published into {@link #hints}. */
    SourceApiIndex.Hint ownHint = SourceApiIndex.Hint.UNKNOWN;

    /**
     * Whether a compile keyed on this module's classes by ABI (its tests, fixtures and guard suite)
     * sees them change: the main compile runs and its API may move. A body-only edit ({@link
     * #ownHint}, its dependencies' edits body-only too) recompiles main to the same ABI, so those
     * compiles key against the classes on disk, whose ABI is the one the build will write, and hit
     * as the build's do. A forced build always runs them.
     */
    boolean compileApiDirty() {
        if (!compileDirty) return false;
        return force || ownHint.kind() != SourceApiIndex.Kind.BODY_ONLY;
    }

    /** The keys each compile priced by: the records a wiped classes or test tree is projected from. */
    @Nullable
    String compileMainKey, compileKotlinKey, compileGroovyKey;

    @Nullable
    String compileTestKey, compileTestKotlinKey, compileTestGroovyKey;

    /** A test compile, or the fixtures it reads, will run: the suite runs. */
    boolean testDirty;

    /** Main resources drifted from the classes tree (null when the compile runs and drift is moot). */
    @Nullable
    Boolean knownResourceDrift;

    boolean mainResourceDrift;

    /**
     * Main resources drifted from the classes tree, measured whether or not the compile runs: what
     * the module's hint reads, where {@link #mainResourceDrift} prices the copy alone.
     */
    boolean treeDrift;

    /** {@code [java.build-info]} would rewrite its files: the checkout moved since the classes tree was written. */
    boolean buildInfoDrift;

    /** {@code [java.build] module-services} would write or remove a services file, or fail on a conflicting one. */
    boolean moduleServicesDrift;

    /** The native binary this build must bring back: absent on disk while its step forecasts a restore. */
    boolean nativeBinaryToRestore;

    int testCount;

    /** How many of {@link #testCount} the suite runs when it does, the rest replayed; negative for all. */
    int rerunTests = -1;

    private @Nullable Prepared prepared;
    private @Nullable TestSources testSources;
    private boolean ownOutputsProjected;
    private KspForecast.@Nullable Round testRound;

    /**
     * The KSP output dirs this module's build lays down before its compilers read them, which every
     * predictor of the module reads through ({@link #price}); their bytes are the action cache's.
     */
    private final ProjectedFiles projection;

    private final Map<String, TaskForecast.Task> verdicts = new LinkedHashMap<>();
    private final Map<String, Callable<TaskForecast.@Nullable Task>> deferred = new LinkedHashMap<>();
    private final List<String> order = new ArrayList<>();
    private final List<TaskForecast.Task> moduleVerdicts = new ArrayList<>();
    private @Nullable String pricing;
    private @Nullable Map<String, TaskForecast.Task> nodeVerdicts;

    /** A dedicated node module: its steps are node's, and it has no JVM sources to count or restore. */
    final boolean nodeModule;

    ForecastScope(
            BuildGraph.BuildUnit u,
            TaskForecaster.DepDirtiness dep,
            boolean force,
            BuildKnobs knobs,
            Cas cas,
            ClasspathResolver resolver,
            ActionCache actionCache,
            Path cache,
            RestoredOutputs restored,
            Map<Path, TaskForecaster.ModuleHint> hints,
            @Nullable Path workerJar,
            JkBuild project) {
        this.u = u;
        this.dep = dep;
        this.force = force;
        this.knobs = knobs;
        TestSelection selection = SessionContext.current().testSelection();
        this.skipTests = knobs.planSkipsTests(selection);
        this.guardLanesSkipped = skipTests && !knobs.target().testOnly() && !selection.runGuardScripts();
        this.testsIndexed = !knobs.target().compileOnly() && !skipTests;
        this.cas = cas;
        this.resolver = resolver;
        this.actionCache = actionCache;
        this.projection = new ProjectedFiles(actionCache.cas()::pathFor);
        this.cache = cache;
        this.restored = restored;
        this.hints = hints;
        this.workerJar = workerJar;
        this.project = project;
        this.dir = u.dir();
        this.lockFile = LockPaths.lockFile(dir);
        this.compileDepDirty = dep.compileDepDirty();
        this.testDepDirty = dep.testDepDirty();
        this.runtimeDepDirty = dep.runtimeDepDirty();
        this.orderDeps = dep.orderDeps();
        this.depHint = TaskForecaster.depHint(dep.compileDeps(), hints);
        this.testDepHint = TaskForecaster.depHint(dep.testDeps(), hints);
        // Whether this module's classes change is the compile forecasts' verdict, set as each
        // prices its step: a dirty compile-scope sibling whose edit leaves its ABI alone leaves the
        // ABI-keyed compile hitting, and then nothing downstream of the classes (package, javadoc,
        // compile-test) moves. Only a forced rebuild decides it before them.
        this.compileDirty = force;
        this.nodeModule = NodeShape.kind(project, dir) == NodeShape.Kind.MODULE;
    }

    /**
     * A scope for pricing one module's tail on its own, outside a walk: no sibling is dirty and
     * nothing is restored ahead of it, so its steps answer from the caches alone.
     */
    public static ForecastScope alone(BuildGraph.BuildUnit unit, JkBuild project, Path cache, ActionCache actionCache) {
        Cas cas = JkStores.storeCas();
        return new ForecastScope(
                unit,
                TaskForecaster.DepDirtiness.NONE,
                false,
                BuildKnobs.of(SessionContext.current()),
                cas,
                new ClasspathResolver(cas),
                actionCache,
                cache,
                new RestoredOutputs(actionCache),
                new ConcurrentHashMap<>(),
                null,
                project);
    }

    /** The engine's scope behind a predictor's argument. */
    static ForecastScope of(StepForecast.Scope scope) {
        if (scope instanceof ForecastScope s) return s;
        throw new IllegalArgumentException("not an engine forecast scope: " + scope);
    }

    /**
     * What every predictor reads of the module, resolved once, the first time one needs it; never
     * rewritten: the module as parsed, its classpaths as the build's classpath step derives them,
     * the JDK it compiles with, and its main KSP round as the build will leave it.
     */
    record Prepared(Parsed parsed, ModuleClasspaths classpaths, Path javaHome, KspForecast.Round mainRound) {

        /** Whether the main KSP round's output joins the module: the build runs one with a KSP processor. */
        boolean ksp() {
            return mainRound.state() != KspForecast.State.NONE;
        }
    }

    /**
     * The module as its plan reads it once parsed: the lock as the member reads it, its layout,
     * release and javac args, its plugins, its shape and the source sets the build compiles.
     */
    record Parsed(
            Lockfile lock,
            BuildLayout layout,
            int release,
            List<String> javacArgs,
            ActivePlugins.@Nullable Declared plugin,
            @Nullable PluginDeclarations pkgDecls,
            ModuleShape shape,
            Path mainSrcDir,
            List<Path> mainSrc,
            List<Path> ktSrc,
            List<Path> gvSrc) {

        boolean compact() {
            return shape.compact();
        }

        /** javac reads the Kotlin output: Kotlin and Java in one module, as {@link ModuleShape#mixed}. */
        boolean mixedKotlin() {
            return shape.mixed();
        }

        boolean mixedGroovy() {
            return shape.mixedGroovy();
        }

        /** javac runs in this module, whatever else does. */
        boolean mixedWithJava() {
            return shape.java();
        }

        boolean kotlinModule() {
            return shape.kotlin();
        }

        boolean noSources() {
            return mainSrc.isEmpty() && ktSrc.isEmpty() && gvSrc.isEmpty();
        }
    }

    Prepared prepared() throws Exception {
        Prepared p = prepared;
        if (p == null) prepared = p = ProjectedFiles.with(projection, this::prepare);
        return p;
    }

    private Prepared prepare() throws Exception {
        // The lock as this member reads it, the view the build compiles against: a partition row
        // the member does not hold must not put its jar on this module's processor path.
        Lockfile lock = MemberRows.view(LockfileReader.read(lockFile), lockFile, dir);
        BuildLayout layout = BuildLayout.of(dir, project);
        int release = project.project().javaRelease();
        // ActionKey.forJavac hashes the project JDK, so the forecast has to resolve the same
        // one the build will compile with. Never installs: a forecast that could
        // download a JDK is not read-only, and an unresolvable JDK throws out of this block
        // and is reported as a step that will run, which is the pessimistic answer.
        Path javaHome = TaskForecaster.forecastJavaHome(dir, project, lock);
        // The build's own derivation, against the same lock and the same --profile: forecast
        // action keys must match the keys the build will actually use, and a profile whose
        // javac args differ from the default's keys a different compile.
        List<String> javacArgs = SetupSteps.effectiveJavacArgs(project, dir, lock, knobs.profile());
        // Resolved once: the declarations decide both the generated source roots compile-main
        // folds in and, at package time, whether jk packs the jar or a plugin does.
        ActivePlugins.@Nullable Declared plugin = PackagingKeys.pluginFor(project, layout, cache);
        @Nullable PluginDeclarations pkgDecls = plugin == null ? null : plugin.decls();
        restored.projectContributedSources(projection, layout, pkgDecls);
        // The compilers the plan runs, from the declarations the plan reads too: a Kotlin or
        // Groovy module whose processors or plugin steps generate Java runs javac.
        ModuleShape shape = ModuleShape.of(project, dir, pkgDecls);
        boolean compact = shape.compact();
        Path mainSrcDir = compact ? dir.resolve("src") : dir.resolve("src/main/java");
        InputTrees.coverModule(dir);
        // The build's classpaths exactly — workspace siblings, the plugins' provided jars and
        // processors included — or the forecast hashes a classpath or -processorpath the build
        // never uses and forecasts a phantom compile. A plugin's jar that does not resolve
        // read-only is left out: a predicted miss, never a false hit.
        ModuleClasspaths classpaths = ModuleClasspaths.derive(
                dir,
                project,
                shape,
                lock,
                resolver,
                new ModuleClasspaths.Contributions(
                        ProvidedClasspath.forecast(project, dir, lockFile, cas, !skipTests),
                        ContributedProcessors.forecast(project, dir, lock, cas)),
                ModuleClasspaths.Mode.FORECAST);
        // The source set the build compiles, derived by its owner: the src walk plus the
        // [java.build] extra-src overlay, plugin source roots, every .scala (one Zinc session
        // compiles both languages) and the generated roots — the KSP round's as the build will
        // leave them: none when no round runs, its record's when the build restores one.
        boolean ksp = shape.ksp();
        List<Path> javaAndScala = PlannerCompile.javaAndScalaSources(
                project, dir, compact, CompileSupport.collectJavaSources(mainSrcDir));
        List<Path> kotlin = PlannerCompile.mainKotlinSources(project, dir, compact);
        KspForecast.Round mainRound = KspForecast.mainRound(
                kspInputs(lock, javaHome, release),
                layout,
                ksp ? PlannerKsp.mainRoundInputs(kotlin, javaAndScala, layout, pkgDecls) : List.of(),
                classpaths.main(),
                classpaths.processor());
        mainRound.projectInto(projection);
        List<Path> mainSrc = PlannerCompile.mainJavaSources(javaAndScala, layout, pkgDecls, ksp);
        List<Path> ktSrc = PlannerCompile.mainKotlinSourcesWithGenerated(kotlin, layout, pkgDecls, ksp);
        List<Path> gvSrc = PlannerCompile.mainGroovySourcesWithGenerated(
                PlannerCompile.mainGroovySources(project, dir, compact), layout, pkgDecls);
        Parsed parsed = new Parsed(
                lock, layout, release, javacArgs, plugin, pkgDecls, shape, mainSrcDir, mainSrc, ktSrc, gvSrc);
        return new Prepared(parsed, classpaths, javaHome, mainRound);
    }

    /** What decides a KSP round of this module, its sibling trees read as the build restores them. */
    private KspForecast.Inputs kspInputs(Lockfile lock, Path javaHome, int release) {
        return new KspForecast.Inputs(project, dir, lock, javaHome, release, actionCache, restored.identity());
    }

    /**
     * The suites this session selected, as the build's source lists see them once compile-test's
     * KSP round has run (empty when unreadable): the round is decided over the hand-written sources
     * after this module's classes tree is known, and its output laid where the build leaves it.
     */
    TestSources testSources() throws Exception {
        TestSources t = testSources;
        if (t != null) return t;
        Prepared p = prepared();
        var selection = SessionContext.current().testSelection();
        List<String> selected = TestSupport.selectedSuites(dir, p.parsed().compact(), project.build(), selection);
        try {
            t = collectTests(p, selected);
        } catch (IOException e) {
            return testSources = new TestSources(Path.of(""), List.of(), List.of(), List.of(), List.of());
        }
        projectOwnOutputs();
        KspForecast.Round round = decideTestRound(p, selected, t.all());
        testRound = round;
        round.projectInto(projection);
        if (round.state() == KspForecast.State.RECORDED || round.state() == KspForecast.State.NONE) {
            t = collectTests(p, selected); // the round's sources as the build leaves them
        }
        return testSources = t;
    }

    /** The test round over the hand-written {@code sources}; one that cannot be decided runs. */
    private KspForecast.Round decideTestRound(Prepared p, List<String> selected, List<Path> sources) throws Exception {
        List<Path> roundCp = PlannerFixtures.withOwnFixtures(
                project,
                p.parsed().layout(),
                new ArrayList<>(List.of(p.parsed().layout().classesDir())));
        roundCp.addAll(p.classpaths().testCompile());
        try {
            return KspForecast.testRound(
                    kspInputs(p.parsed().lock(), p.javaHome(), p.parsed().release()),
                    p.parsed().layout(),
                    p.parsed().kotlinModule(),
                    p.parsed().compact(),
                    TestSuites.compiled(
                            dir, p.parsed().compact(), selected, project.build().runSuites()),
                    p.parsed().pkgDecls(),
                    sources,
                    roundCp,
                    p.classpaths().kspTestProcessor());
        } catch (IOException e) {
            Log.debug("testRound: the round could not be decided", e);
            return new KspForecast.Round(
                    KspForecast.State.RUNS, PlannerKsp.kspTestOutBase(p.parsed().layout()), null);
        }
    }

    private TestSources collectTests(Prepared p, List<String> selected) throws Exception {
        return ProjectedFiles.with(
                projection,
                () -> TestSources.collect(
                        project,
                        dir,
                        p.parsed().compact(),
                        selected,
                        p.parsed().layout(),
                        p.parsed().pkgDecls()));
    }

    /** compile-test's KSP round, once {@link #testSources} decided it; none before. */
    KspForecast.Round testRound() throws Exception {
        testSources();
        KspForecast.Round round = testRound;
        return round != null
                ? round
                : KspForecast.Round.none(
                        PlannerKsp.kspTestOutBase(prepared().parsed().layout()));
    }

    boolean haveTests() throws Exception {
        return !testSources().isEmpty();
    }

    /**
     * Publish this module's own classes tree for what keys on it next — this module's tests and
     * packaging, and the consumers that follow it in the walk — when the tree is not whole on disk
     * but every compile that writes into it is answered by a record: the build restores the tree
     * from those records before anything keys on it. The tree is the merge the build assembles —
     * javac's outputs, then each other compiler's copied over them, then the resource roots and a
     * plugin worker's module-root manifest. A compile that will run projects nothing: what keys on
     * it is dirty on its account already. Once per module, after its compiles are priced.
     */
    void projectOwnOutputs() throws Exception {
        if (ownOutputsProjected) return;
        ownOutputsProjected = true;
        // A module dirty only for a dependency whose key still hits does not compile: the build
        // restores its record, and its dependents key on that tree. Left unprojected, reverting an
        // API edit priced every dependent of the reverted module against the tree it reverts from.
        // A stamp-held compile keeps the tree on disk, stray files and all, so it projects nothing.
        if (compileDirty && !(depOnlyDirty && !compileStampHeld)) return;
        Prepared p = prepared();
        try {
            if (classesTreeWhole(p.parsed().layout())) return;
            // The KSP round's bytecode and resources come back from its own record, which
            // `jk clean` leaves where it took target/ksp. A round with no record runs, and what
            // it writes cannot be described.
            Map<String, String> ksp = kspTreeOutputs();
            if (ksp == null) return;
            List<@Nullable String> keys = new ArrayList<>();
            if (!p.parsed().mainSrc().isEmpty()) keys.add(compileMainKey);
            if (!p.parsed().ktSrc().isEmpty()) keys.add(compileKotlinKey);
            if (!p.parsed().gvSrc().isEmpty()) keys.add(compileGroovyKey);
            restored.projectFromRecords(
                    p.parsed().layout().classesDir(),
                    keys,
                    ksp,
                    PackagingKeys.packageResourceRoots(dir, p.parsed().compact()),
                    PackagingKeys.copiedPluginManifest(dir));
        } catch (IOException e) {
            // Without the projection a consumer keys on the tree's absence: the pessimistic
            // answer, never a false hit.
            Log.debug("projectOwnOutputs: consumers key on the tree as it is", e);
        }
    }

    /**
     * What the main KSP round places in the classes tree ({@link KspForecast.Round#classesTree}):
     * empty for a module that runs no round, null when what the round writes is unknown.
     */
    @Nullable
    Map<String, String> kspTreeOutputs() {
        try {
            return prepared().mainRound().classesTree();
        } catch (Exception e) {
            // Unknown, so nothing is projected from it: the pessimistic answer.
            Log.debug("kspTreeOutputs: the round could not be decided", e);
            return null;
        }
    }

    /** Whether the main KSP round runs: its stamp is stale and no record answers its inputs. */
    boolean kspRuns() throws Exception {
        return prepared().mainRound().runs();
    }

    /** The Kotlin and Groovy arms, over this module's dirtiness and its dependencies' hint. */
    ForecastLangArms arms() {
        return new ForecastLangArms(actionCache, compileDepDirty, force, depHint, restored);
    }

    /** A dedicated node module's node directory, or null for any other module. */
    @Nullable
    Path nodeDir() {
        return nodeModule ? Objects.requireNonNull(NodeShape.nodeDir(project, dir), "node directory") : null;
    }

    /**
     * A node step's price in a dedicated node module: install, build, test and the declared steps
     * are priced together by {@code all}, once. Null in any other module, where a node unit rides
     * with the JVM steps around it.
     */
    TaskForecast.@Nullable Task nodeVerdict(String step, Callable<List<TaskForecast.Task>> all) throws Exception {
        if (nodeDir() == null) return null;
        Map<String, TaskForecast.Task> v = nodeVerdicts;
        if (v == null) {
            v = new LinkedHashMap<>();
            for (TaskForecast.Task t : all.call()) v.put(t.name(), t);
            nodeVerdicts = v;
        }
        return v.get(step);
    }

    /** The verdict a step this one requires left, or null when it reported none. */
    TaskForecast.@Nullable Task verdict(String step) {
        return verdicts.get(step);
    }

    /** True when {@code step} was priced and will run. */
    boolean runs(String step) {
        TaskForecast.Task v = verdicts.get(step);
        return v != null && !v.cached();
    }

    /**
     * Price the current step once every step is priced, for a step whose price depends on work
     * that runs after it (a plugin step ahead of the compile, priced by whether the module
     * compiles). The predictor returns what this returns: nothing, until then.
     */
    TaskForecast.@Nullable Task defer(Callable<TaskForecast.@Nullable Task> price) {
        deferred.put(Objects.requireNonNull(pricing, "defer outside a predictor"), price);
        return null;
    }

    /** Why the module runs before any step is priced (no lock, or a lock jk.toml moved past), or null. */
    @Nullable
    String unlocked() {
        if (!Files.isRegularFile(lockFile)) return "no jk-lock.toml yet";
        // Digest-only staleness — the same predicate the build's freshen uses, so the forecast
        // and the live build agree on whether a lock update runs.
        String stale = AutoLock.staleReason(dir, lockFile);
        if (stale != null) return stale + "; the build updates it first";
        return null;
    }

    /** Ask {@code step}'s predictor for its verdict and keep it under the step's name. */
    void price(String step, StepForecast.Predictor predictor) throws Exception {
        pricing = step;
        order.add(step);
        try {
            record(step, ProjectedFiles.with(projection, () -> predictor.predict(this)));
        } finally {
            pricing = null;
        }
    }

    /** {@code step} runs on every invocation: no key proves it done. */
    void always(String step, String why) {
        order.add(step);
        record(step, new TaskForecast.Task(step, TaskForecast.Status.RUN, why, null));
    }

    void record(String step, TaskForecast.@Nullable Task verdict) {
        if (verdict == null) return;
        verdicts.put(
                step,
                step.equals(verdict.name())
                        ? verdict
                        : new TaskForecast.Task(step, verdict.status(), verdict.text(), verdict.key()));
    }

    /**
     * The module verdicts, once every step is priced: the deferred steps, the restore gate, the
     * order-after gate, and this module's API hint for the consumers after it.
     */
    TaskForecast.Module finish() throws Exception {
        return ProjectedFiles.with(projection, this::finishModule);
    }

    private TaskForecast.Module finishModule() throws Exception {
        for (var e : deferred.entrySet()) record(e.getKey(), e.getValue().call());
        List<TaskForecast.Task> steps = new ArrayList<>();
        if (nodeModule) {
            publishHint();
            for (String step : order) {
                TaskForecast.Task v = verdicts.get(step);
                if (v != null) steps.add(v);
            }
            // Its outputs are what a JVM sibling compiles and runs against: when every step is cached
            // and they are gone (a jk clean), the module restores them, or the sibling is admitted
            // against outputs nothing produces. The same judgment the preflight memo makes.
            if (allCached() && ModuleOutputs.nodeOutputsMissing(dir, project, actionCache)) {
                steps.add(new TaskForecast.Task(
                        TaskNames.RESTORE_OUTPUTS, TaskForecast.Status.RUN, "restore from cache", null));
            }
            return new TaskForecast.Module(u.dir(), u.coord(), steps, 0, 0, false, false);
        }
        projectOwnOutputs();
        restore();
        orderAfter();
        publishHint();
        Prepared p = prepared();
        for (String step : order) {
            TaskForecast.Task v = verdicts.get(step);
            if (v != null) steps.add(v);
        }
        steps.addAll(moduleVerdicts);
        int sourceCount = p.parsed().mainSrc().size()
                + p.parsed().ktSrc().size()
                + p.parsed().gvSrc().size()
                + testSources().all().size()
                + PlannerFixtures.forecastSources(project, dir).size();
        boolean producesImage =
                project.image().base() != null || project.image().registry() != null;
        return new TaskForecast.Module(
                u.dir(),
                u.coord(),
                steps,
                sourceCount,
                testCount,
                !p.parsed().noSources(),
                producesImage,
                null,
                rerunTests < 0 ? testCount : rerunTests);
    }

    /** The module when its lock must be written first: each priced or always-run step of {@code plan} runs. */
    TaskForecast.Module unlocked(List<Task> plan, String why) {
        List<TaskForecast.Task> steps = new ArrayList<>();
        for (Task t : plan) {
            if (t.forecast() instanceof StepForecast.Priced || t.forecast() instanceof StepForecast.Always) {
                steps.add(new TaskForecast.Task(t.name(), TaskForecast.Status.RUN, why, null));
            }
        }
        publishHint();
        return new TaskForecast.Module(u.dir(), u.coord(), steps, 0, 0, false, false);
    }

    /** The module as far as it could be forecast, with why it runs regardless. */
    TaskForecast.Module failed(String reason) {
        ownHint = SourceApiIndex.Hint.UNKNOWN;
        publishHint();
        return new TaskForecast.Module(u.dir(), u.coord(), List.of(), 0, 0, false, false, reason);
    }

    /** Whether every dirty compile-scope dependency's edit moved comments and layout alone. */
    boolean depCodeKept() {
        return depHint.codeKept() != null;
    }

    /**
     * The names of the dirty siblings on this module's test classpath when every one's edit moved
     * comments and layout alone, so what its suite observes of them is what is on disk; null when
     * any may move code, or none is dirty.
     */
    @Nullable
    List<String> codeKeptSiblings() {
        List<String> compile = depHint.codeKept();
        List<String> test = testDepHint.codeKept();
        if ((compileDepDirty && compile == null) || (testDepDirty && test == null)) return null;
        List<String> names = new ArrayList<>();
        if (compile != null) names.addAll(compile);
        if (test != null) names.addAll(test);
        return names.isEmpty() ? null : names;
    }

    /**
     * What the pending compiles will rewrite of the classes this module's suite runs: its own edit
     * unless its compile is dirty only for a sibling's jar, then each dirty sibling's, as the
     * siblings published them ({@link #hints}). Null when a dirty sibling published none.
     */
    @Nullable
    List<SourceApiIndex.Hint> pendingEdits() {
        List<SourceApiIndex.Hint> edits = new ArrayList<>();
        if (compileDirty && !depOnlyDirty) edits.add(ownHint);
        List<Path> siblings = new ArrayList<>(dep.compileDeps());
        siblings.addAll(dep.testDeps());
        siblings.addAll(orderDeps);
        for (Path sibling : siblings) {
            TaskForecaster.ModuleHint h = hints.get(sibling.toAbsolutePath().normalize());
            if (h == null) return null;
            edits.add(h.hint());
        }
        return edits;
    }

    private void publishHint() {
        SourceApiIndex.Hint hint = ownHint.codeKept() && treeMayMoveBeyondCode()
                ? new SourceApiIndex.Hint(ownHint.kind(), ownHint.files(), false, null)
                : ownHint;
        hints.put(
                dir.toAbsolutePath().normalize(),
                new TaskForecaster.ModuleHint(project.project().name(), hint));
    }

    /**
     * Whether something besides compiled code may change this module's classes tree this build: a
     * resource, a KSP round, {@code [java.build-info]} or {@code [java.build] module-services} output. A
     * resource reaches the tests as surely as code does. Unknown reads as yes.
     */
    private boolean treeMayMoveBeyondCode() {
        if (treeDrift || project.build().buildInfo() != null || project.build().moduleServices()) return true;
        try {
            return kspRuns();
        } catch (Exception unknown) {
            return true;
        }
    }

    private boolean allCached() {
        return verdicts.values().stream().allMatch(TaskForecast.Task::cached);
    }

    private void restore() throws Exception {
        Prepared p = prepared();
        boolean compact = p.parsed().compact();
        BuildLayout layout = p.parsed().layout();
        // ---- restore gate ----
        // Right after jk clean every step can predict CACHED (action keys survive the wipe by
        // design), but a clean-forecast module is never scheduled, so nothing restores target/
        // and workspace links dangle. When the promised outputs are absent, add a restore
        // verdict: the module schedules and its steps resolve as cheap cache restores. It is a
        // module verdict, not a compile or package step, so it never seeds downstream
        // dirtiness — restored outputs are byte-identical to what consumers hashed.
        if (!allCached()) return;
        boolean outputsAbsent = false;
        // A non-empty tree that lacks an output its compile record owns is a missing output
        // too: the key hits and every class file present is current, yet the jar packaged
        // from the tree would lack the same classes, build after build, until something
        // else moved the key. The restore brings the record's whole tree back.
        boolean incomplete = false;
        // The jar and what is packaged beside it are outputs of a plan that packages: a compile or
        // a test run that packages nothing (a sibling reads none of its jar) never brings them back.
        boolean packages = knobs.target().packages() || verdicts.containsKey(TaskNames.PACKAGE_JAR);
        // The jar and every tail packaged beside it, as the build's preflight judges them.
        boolean packagedAbsent = (packages
                        && (!Files.isRegularFile(ActivePlugins.mainArtifact(project, dir, layout))
                                || ModuleOutputs.tailsMissing(project, layout)))
                || nativeBinaryToRestore;
        if (!p.parsed().noSources()) {
            boolean present = classesTreePresent(layout);
            incomplete = present && !compileOutputsOnDisk(layout.classesDir());
            outputsAbsent = !present || incomplete || packagedAbsent;
        } else if (!project.isWorkspaceRoot()) {
            // Source-less member: the build still packages its jar, and a resources-only
            // module's classes tree (copied resources) is consumed straight off sibling
            // classpaths, so either missing is a missing output too. A source-less distribution's
            // tails (fat jar, lib-dir, war, runtime image, native binary) are its whole output.
            outputsAbsent = packagedAbsent
                    || (!PackagingKeys.packageResourceRoots(dir, compact).isEmpty()
                            && !TaskForecaster.classesDirHasContent(layout.classesDir()));
        }
        // The test view is an output of a tests-enabled build too: this module's suite runs
        // from it and a sibling's fixtures = true or kind = "tests" edge compiles against it,
        // yet --skip-tests leaves it unproduced while the main outputs are current.
        boolean haveTests = haveTests();
        boolean testViewAbsent = !skipTests && ModuleOutputs.testViewMissing(layout, project, dir, () -> haveTests);
        if (outputsAbsent || testViewAbsent) {
            String why = incomplete
                    ? "restore from cache · classes incomplete"
                    : outputsAbsent ? "restore from cache" : "restore from cache · test classes missing";
            moduleVerdicts.add(new TaskForecast.Task(TaskNames.RESTORE_OUTPUTS, TaskForecast.Status.RUN, why, null));
        }
    }

    /**
     * A dirty order-after-only prereq prices nothing, but the module must still schedule: its real
     * action keys are what re-check the prereq's out-of-band outputs (a rebuilt test-plugin jar
     * hashed by the run-tests stamp). Unchanged inputs resolve as cheap cache hits at execute.
     */
    private void orderAfter() {
        if (!orderDeps.isEmpty() && allCached() && moduleVerdicts.isEmpty()) {
            moduleVerdicts.add(new TaskForecast.Task(
                    TaskNames.ORDER_CHECK, TaskForecast.Status.RUN, "ordered-after sibling rebuilding", null));
        }
        dependencyCheck();
    }

    /**
     * A compile-scope sibling is rebuilding and every step here still hits: its edit leaves its API
     * alone (the source-diff hint), so this module's ABI-keyed compile and everything keyed on its
     * classes stay as they are. That is a forecast, never a reason to skip the module: it schedules,
     * so the build's own keys check the sibling's real output (a constant inlined across modules
     * moves no declaration the hint reads), and it is priced as the check.
     */
    private void dependencyCheck() {
        if (dep.compileDepDirty() && allCached() && moduleVerdicts.isEmpty()) {
            moduleVerdicts.add(new TaskForecast.Task(
                    TaskNames.DEPENDENCY_CHECK,
                    TaskForecast.Status.RUN,
                    depHint.text().isEmpty() ? "dependency rebuilt · keys re-check it" : depHint.text(),
                    null));
        }
    }

    /**
     * True when the classes tree is present and holds every output its compile record owns —
     * the tree a live package or test step would hash. Anything else is priced from the record,
     * as after {@code jk clean}, so an incomplete tree forecasts a restore rather than a
     * repackage of the tree it happens to have.
     */
    boolean classesTreeWhole(BuildLayout layout) throws IOException {
        return classesTreePresent(layout) && compileOutputsOnDisk(layout.classesDir());
    }

    /** The main classes tree is there, as the build's preflight reads it ({@link ModuleOutputs#classesTreePresent}). */
    private boolean classesTreePresent(BuildLayout layout) {
        return ModuleOutputs.classesTreePresent(actionCache, layout.classesDir(), compileKeys());
    }

    /** The tree holds every output of every compile merged into it: javac's, Kotlin's and Groovy's. */
    private boolean compileOutputsOnDisk(Path classesDir) {
        return ModuleOutputs.compileOutputsOnDisk(actionCache, compileKeys(), classesDir);
    }

    /** The keys of every compile merged into the main classes tree: javac's, Kotlin's and Groovy's. */
    private List<@Nullable String> compileKeys() {
        return Arrays.asList(compileMainKey, compileKotlinKey, compileGroovyKey);
    }
}
