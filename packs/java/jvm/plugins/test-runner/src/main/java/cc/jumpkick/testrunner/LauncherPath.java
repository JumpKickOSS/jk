// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import cc.jumpkick.host.Cuts;
import cc.jumpkick.host.Errors;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.testrunner.env.EnvLookups;
import java.io.IOException;
import java.io.PrintWriter;
import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.Supplier;
import org.jspecify.annotations.Nullable;
import org.junit.platform.engine.TestExecutionResult;
import org.junit.platform.engine.discovery.ClassNameFilter;
import org.junit.platform.engine.discovery.DiscoverySelectors;
import org.junit.platform.engine.support.descriptor.ClassSource;
import org.junit.platform.engine.support.descriptor.MethodSource;
import org.junit.platform.launcher.EngineFilter;
import org.junit.platform.launcher.Launcher;
import org.junit.platform.launcher.LauncherDiscoveryRequest;
import org.junit.platform.launcher.PostDiscoveryFilter;
import org.junit.platform.launcher.TagFilter;
import org.junit.platform.launcher.TestExecutionListener;
import org.junit.platform.launcher.TestIdentifier;
import org.junit.platform.launcher.TestPlan;
import org.junit.platform.launcher.core.LauncherConfig;
import org.junit.platform.launcher.core.LauncherDiscoveryRequestBuilder;
import org.junit.platform.launcher.core.LauncherFactory;

/**
 * JUnit Platform <em>Launcher</em> path for {@code jk test} — the only way this runner discovers or
 * executes tests.
 *
 * <p>Unlike raw {@code TestEngine.discover/execute}, the Launcher opens a {@code LauncherSession}
 * and fires {@code LauncherSessionListener} / {@code LauncherDiscoveryListener} SPIs. Quarkus
 * ({@code CustomLauncherInterceptor}) needs those to install {@code FacadeClassLoader} and register
 * {@code TestConfig} before {@code @QuarkusTest} runs, so every launcher that executes fires them.
 * A discovery that only names classes runs on {@link #listingLauncher()}, which fires none. It is
 * also the sole owner of tag filtering and of the wire payloads ({@link Adapter}); nothing in this
 * plugin re-decides either.
 *
 * <p>Compile-only against launcher; the forked test JVM must put a matching launcher jar on the CP.
 * {@code jk lock} injects {@code org.junit.platform:junit-platform-launcher} into every project's
 * test classpath, so this holds regardless of which test framework the project chose.
 */
final class LauncherPath {

    private LauncherPath() {}

    /** {@code true} when the launcher core is loadable on the current classpath. */
    static boolean available() {
        try {
            Class.forName("org.junit.platform.launcher.core.LauncherFactory");
            return true;
        } catch (ClassNotFoundException e) {
            return false;
        }
    }

    static int runOneShot(
            Path scanClasspath,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            int workerId,
            EventWriter writer) {
        return runOneShot(
                scanClasspath,
                filter,
                methods,
                tags,
                workerId,
                writer,
                launcherHooksRegistered(Thread.currentThread().getContextClassLoader()));
    }

    /**
     * {@code launcherHooked} is whether the classpath registers a launcher hook ({@link
     * #launcherHooksRegistered}); without one, the listed plan is executed as it is.
     */
    static int runOneShot(
            Path scanClasspath,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            int workerId,
            EventWriter writer,
            boolean launcherHooked) {
        Adapter adapter = new Adapter(writer, workerId, ClassSelection.of(filter), methods);
        Clock clock = Clock.SYSTEM;
        long planStart = clock.nanos();
        ClassByClass.Engines engines =
                ClassByClass.engines(Thread.currentThread().getContextClassLoader());
        Seen seen = new Seen(adapter);
        SuitesLeft left = new SuitesLeft(tags);
        Claims claims = new Claims();
        Launcher launcher = null;
        if (!engines.vintage() || !engines.others().isEmpty()) {
            List<Listed> found;
            try {
                found = discover(scanClasspath, filter, methods, tags, engines, left, claims);
            } catch (RuntimeException e) {
                if (emptyRunWithoutEngine(e, scanClasspath, filter, adapter)) {
                    adapter.emitPlanFinished(0);
                    return 0;
                }
                reportDiscoveryFailure(scanClasspath, e);
                throw e;
            }
            // A class discovery dropped is a suite that cannot run as written: fail before executing,
            // so the engine sees the header and no event, never a green run minus the class.
            if (found == null) return Exit.SOFTWARE;
            for (Listed l : found) seen.add(l);
            launcher = LauncherFactory.create();
            for (Listed l : found) {
                execute(launcher, l.plan(), l.request(), filter, methods, tags, launcherHooked, scanClasspath, adapter);
            }
        }
        if (engines.vintage()) {
            TestClassShape shape = new TestClassShape(scanClasspath, contextLoader());
            Launcher listing = listingLauncher();
            for (List<String> batch : ClassByClass.batches(scanClasspath, filter)) {
                // A class no word of which, nor of its supertypes', is JUnit 3's or 4's is no
                // test of Vintage's: asking the engine for each would cost a discovery apiece.
                if (batch.stream().noneMatch(shape::mayBeJUnit4)) continue;
                LauncherDiscoveryRequestBuilder b =
                        ClassByClass.vintageBatch(batch).filters(claims);
                narrow(b, filter, methods, tags, left.counting());
                DiscoveryFailures dropped = DiscoveryFailures.selected(scanClasspath, shape);
                b.listeners(dropped);
                LauncherDiscoveryRequest request = b.build();
                TestPlan plan = listing.discover(request);
                if (dropped.report(System.err)) return Exit.SOFTWARE;
                if (!hasTest(plan)) continue;
                seen.add(plan);
                if (launcher == null) launcher = LauncherFactory.create();
                // One class's plan at a time: what it built is garbage once it ran.
                execute(launcher, plan, request, filter, methods, tags, launcherHooked, scanClasspath, adapter);
            }
        }
        adapter.emitDiscoveryTotal(seen.classes.size(), seen.tests);
        adapter.emitLeft(left.of(scanClasspath, contextLoader()));
        warnIfEmptyPlan(scanClasspath, filter, seen.anyTest || claims.anyTest(), adapter);
        warnRefused(claims, seen, ClassSelection.of(filter), adapter);
        warnUnrun(scanClasspath, filter, engines, seen, claims, adapter);
        warnTagExcluded(() -> named(scanClasspath, filter, methods, tags), tags, seen.classes, adapter);
        adapter.warnWholeClasses();
        long planMs = Math.max(0, (clock.nanos() - planStart) / 1_000_000);
        adapter.emitPlanFinished(planMs);
        return adapter.hasFailures() ? 1 : 0;
    }

    /** A discovery and the plan it listed; {@code beside} is whether its tests are those in no class. */
    private record Listed(LauncherDiscoveryRequest request, TestPlan plan, boolean beside) {}

    /**
     * The tests of every engine but Vintage's under {@code root}, as the run narrows them; null
     * after a failure to load was printed. An engine that answers with classes the run does not
     * name ({@link ClassSelection#outside}) is asked again, by class selectors, and the others
     * without it; one that answers with nothing is asked so about the classes nobody claimed
     * ({@link Claims}); and one that finds tests in no class is asked so for those ({@link
     * OutsideClasses}), a plan of their own, the last.
     */
    private static @Nullable List<Listed> discover(
            Path root,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            ClassByClass.Engines engines,
            SuitesLeft left,
            Claims claims) {
        ClassSelection selection = ClassSelection.of(filter);
        LauncherDiscoveryRequestBuilder all = scan(root);
        if (engines.vintage()) all.filters(ClassByClass.withoutVintage());
        DiscoveryFailures dropped = new DiscoveryFailures(root, filter);
        Listed first = listed(all, claims.outside.dropping(), dropped, filter, methods, tags, left.counting(), claims);
        if (dropped.report(System.err)) return null;
        Set<String> deaf = selection.outside(first.plan()).keySet();
        List<Listed> out = new ArrayList<>();
        TestClassShape shape = new TestClassShape(root, contextLoader());
        if (deaf.isEmpty()) out.add(first);
        else if (!askAgain(root, first, deaf, filter, methods, tags, left, claims, shape, out)) return null;
        List<String> mute = claims.mute(engines.others());
        List<String> unclaimed =
                mute.isEmpty() ? List.of() : claims.unclaimed(root, selection, engines.vintage(), shape);
        if (!unclaimed.isEmpty()) {
            LauncherDiscoveryRequestBuilder b = selecting(unclaimed).filters(EngineFilter.includeEngines(mute));
            DiscoveryFailures lost = DiscoveryFailures.selected(root, shape);
            Listed more = listed(b, OutsideClasses.NONE, lost, filter, methods, tags, left.counting(), claims);
            if (lost.report(System.err)) return null;
            if (hasTest(more.plan())) out.add(more);
        }
        List<String> beside = claims.outside.engines();
        // A run that names its classes names none of these.
        if (beside.isEmpty() || !selection.admits("")) return out;
        DiscoveryFailures lost = DiscoveryFailures.selected(root, shape);
        Listed own = listed(
                besideClasses(root, beside), OutsideClasses.ONLY, lost, filter, methods, tags, left.counting(), claims);
        if (lost.report(System.err)) return null;
        if (hasTest(own.plan())) out.add(own);
        return out;
    }

    /**
     * What {@code engines} answer the classes under {@code root} with. A class that cannot be loaded
     * is no selector: the scan passed over it, or said that it could not.
     */
    private static LauncherDiscoveryRequestBuilder besideClasses(Path root, List<String> engines) {
        ClassLoader loader = contextLoader();
        List<String> names = ClassSelection.of(null).names(root).stream()
                .filter(name -> loads(name, loader))
                .toList();
        return selecting(names).filters(EngineFilter.includeEngines(engines));
    }

    private static boolean loads(String name, ClassLoader loader) {
        try {
            Class.forName(name, false, loader);
            return true;
        } catch (ClassNotFoundException | LinkageError unloadable) {
            return false;
        }
    }

    /**
     * Into {@code out}, what the engines of {@code first} found that kept to the selection, and what
     * the {@code deaf} ones find by class selectors; false after a failure to load was printed.
     */
    private static boolean askAgain(
            Path root,
            Listed first,
            Set<String> deaf,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            SuitesLeft left,
            Claims claims,
            TestClassShape shape,
            List<Listed> out) {
        left.askedAgain(deaf);
        Set<String> keeping = new LinkedHashSet<>();
        for (TestIdentifier engine : first.plan().getRoots()) {
            if (!first.plan().getChildren(engine).isEmpty()) keeping.add(engineOf(engine));
        }
        keeping.removeAll(deaf);
        if (!keeping.isEmpty()) {
            LauncherDiscoveryRequestBuilder b = scan(root).filters(EngineFilter.includeEngines(List.copyOf(keeping)));
            DiscoveryFailures scanned = DiscoveryFailures.selected(root, shape);
            out.add(listed(b, OutsideClasses.NONE, scanned, filter, methods, tags, null, claims));
        }
        List<String> names = ClassSelection.of(filter).names(root);
        if (names.isEmpty()) return true;
        LauncherDiscoveryRequestBuilder b = selecting(names).filters(EngineFilter.includeEngines(List.copyOf(deaf)));
        DiscoveryFailures lost = DiscoveryFailures.selected(root, shape);
        out.add(listed(b, OutsideClasses.NONE, lost, filter, methods, tags, left.counting(), claims));
        return !lost.report(System.err);
    }

    /** {@code where} keeps the tests in classes, or those in none ({@link OutsideClasses}). */
    private static Listed listed(
            LauncherDiscoveryRequestBuilder b,
            PostDiscoveryFilter where,
            DiscoveryFailures dropped,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            @Nullable PostDiscoveryFilter left,
            Claims claims) {
        // First, so that it sees what the filters after it drop.
        b.filters(claims, where);
        narrow(b, filter, methods, tags, left);
        b.listeners(dropped, claims.refused);
        LauncherDiscoveryRequest request = b.build();
        return new Listed(request, listingLauncher().discover(request), where == OutsideClasses.ONLY);
    }

    /** The id of the engine {@code root}, a root of a plan, stands for. */
    static String engineOf(TestIdentifier root) {
        return root.getUniqueIdObject().getEngineId().orElse(root.getDisplayName());
    }

    /**
     * Run one listed {@code plan}, discovered from {@code request}. With a launcher hook on the
     * classpath, executed class by class on a launcher that fires it, as the pull workers execute:
     * a framework readies the JVM for the class about to run, not for every class the root holds —
     * Quarkus augments one application per test profile as the classes load, which over a root of
     * hundreds of {@code @QuarkusTest} classes is more heap than a JVM has before the first test is
     * named. A plan with a test under no class — an engine that runs features or scripts — is
     * executed whole, as the one request it was listed from. With no hook, discovering each class
     * again buys nothing: the listed plan runs.
     */
    private static void execute(
            Launcher launcher,
            TestPlan plan,
            LauncherDiscoveryRequest request,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            boolean launcherHooked,
            Path root,
            Adapter adapter) {
        List<String> classes = discoveredClasses(plan);
        if (!launcherHooked) {
            TestThread.execute(launcher, plan, adapter);
        } else if (!classes.isEmpty() && everyTestUnderAClass(plan)) {
            for (String className : classes) {
                LauncherDiscoveryRequestBuilder one =
                        LauncherDiscoveryRequestBuilder.request().selectors(DiscoverySelectors.selectClass(className));
                for (var engines : request.getEngineFilters()) one.filters(engines);
                one.filters(OutsideClasses.NONE);
                narrow(one, filter, methods, tags, null);
                adapter.asks(className, root);
                TestThread.execute(launcher, one.build(), adapter);
            }
        } else {
            TestThread.execute(launcher, request, adapter);
        }
    }

    /**
     * The run's class filter, method selections and tag and suite filters on {@code b}; {@code
     * left}, when given, sees every test the selection keeps before a suite or an excluded tag
     * drops it ({@link SuitesLeft#counting}).
     */
    private static void narrow(
            LauncherDiscoveryRequestBuilder b,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            @Nullable PostDiscoveryFilter left) {
        if (filter != null && !filter.isBlank()) {
            b.filters(ClassNameFilter.includeClassNamePatterns(TestRunner.classNamePattern(filter)));
        }
        applyMethodFilter(b, methods);
        applyTagFilters(b, tags, left);
    }

    private static ClassLoader contextLoader() {
        ClassLoader loader = Thread.currentThread().getContextClassLoader();
        return loader != null ? loader : ClassLoader.getSystemClassLoader();
    }

    /**
     * The classes and tests a run's discoveries found, each class announced once as it is found
     * ({@link EventType#DISCOVERED}); a plan is let go once its classes are counted.
     */
    private static final class Seen {
        private final @Nullable Adapter adapter;
        final Set<String> classes = new LinkedHashSet<>();
        /** The engines that run tests in no class ({@link OutsideClasses}). */
        final Set<String> beside = new LinkedHashSet<>();

        int tests;
        boolean anyTest;

        Seen(@Nullable Adapter adapter) {
            this.adapter = adapter;
        }

        void add(TestPlan plan) {
            add(plan, null);
        }

        void add(Listed listed) {
            add(listed.plan());
            if (!listed.beside()) return;
            for (TestIdentifier engine : listed.plan().getRoots()) {
                if (!listed.plan().getChildren(engine).isEmpty()) beside.add(engineOf(engine));
            }
        }

        /** {@link #add(TestPlan)}, naming only the classes of {@code only} when it is given. */
        void add(TestPlan plan, @Nullable List<String> only) {
            for (String c : discoveredClasses(plan)) {
                if (only != null && !only.contains(c)) continue;
                if (classes.add(c) && adapter != null) adapter.emitDiscovered(c, false);
            }
            tests += countTests(plan);
            anyTest |= hasTest(plan);
        }
    }

    /** The services a framework registers to ready the JVM for the tests a discovery selects. */
    private static final List<String> LAUNCHER_HOOKS = List.of(
            "org.junit.platform.launcher.LauncherSessionListener",
            "org.junit.platform.launcher.LauncherDiscoveryListener",
            "org.junit.platform.launcher.LauncherInterceptor");

    /**
     * True when {@code loader} registers a launcher session or discovery listener or a launcher
     * interceptor, read from the service files without loading a provider; an unreadable file counts
     * as one.
     */
    static boolean launcherHooksRegistered(@Nullable ClassLoader loader) {
        ClassLoader l = loader != null ? loader : ClassLoader.getSystemClassLoader();
        for (String service : LAUNCHER_HOOKS) {
            try {
                if (l.getResources("META-INF/services/" + service).hasMoreElements()) return true;
            } catch (IOException e) {
                return true;
            }
        }
        return false;
    }

    /**
     * A discovery of every test class under {@code scanClasspath}, Vintage's nested classes aside
     * ({@link MemberClasses}).
     */
    private static LauncherDiscoveryRequestBuilder scan(Path scanClasspath) {
        return LauncherDiscoveryRequestBuilder.request()
                .selectors(DiscoverySelectors.selectClasspathRoots(Set.of(scanClasspath)))
                .filters(MemberClasses.FILTER);
    }

    /** A discovery of the classes {@code names}, nested classes found as classes of their own aside. */
    private static LauncherDiscoveryRequestBuilder selecting(List<String> names) {
        return LauncherDiscoveryRequestBuilder.request()
                .selectors(names.stream().map(DiscoverySelectors::selectClass).toList())
                .filters(MemberClasses.FILTER);
    }

    /** True when every test of {@code plan} sits under a class container, so selecting the classes selects the tests. */
    private static boolean everyTestUnderAClass(TestPlan plan) {
        for (TestIdentifier root : plan.getRoots()) if (!everyTestUnderAClass(plan, root)) return false;
        return true;
    }

    private static boolean everyTestUnderAClass(TestPlan plan, TestIdentifier node) {
        if (isClassContainer(node)) return true;
        if (node.isTest()) return false;
        for (TestIdentifier child : plan.getChildren(node)) if (!everyTestUnderAClass(plan, child)) return false;
        return true;
    }

    /**
     * The launcher for a discovery that names classes and runs nothing: the {@code --list-only}
     * fork, and the second looks a run takes to explain an empty or tag-filtered plan. No
     * auto-registered {@code LauncherSessionListener}, {@code LauncherDiscoveryListener} or {@code
     * TestExecutionListener} fires on it — those are how a framework readies a JVM for the tests it
     * is about to run, and Quarkus's augments one application per test profile as the classes load
     * through its {@code FacadeClassLoader}, which a JVM that runs no test has no use for and, over
     * hundreds of {@code @QuarkusTest} classes, no heap for. Engines and post-discovery filters stay
     * auto-registered: they decide what the list holds.
     */
    static Launcher listingLauncher() {
        return LauncherFactory.create(LauncherConfig.builder()
                .enableLauncherSessionListenerAutoRegistration(false)
                .enableLauncherDiscoveryListenerAutoRegistration(false)
                .enableTestExecutionListenerAutoRegistration(false)
                .build());
    }

    /** Exit 0 with the plan's classes announced, or {@link Exit#SOFTWARE} after a discovery failure was printed. */
    static int runListOnly(
            Path scanClasspath,
            @Nullable String filter,
            List<MethodSelection> methods,
            TagFilters tags,
            int workerId,
            EventWriter writer) {
        Adapter adapter = new Adapter(writer, workerId, ClassSelection.of(filter), methods);
        ClassByClass.Engines engines =
                ClassByClass.engines(Thread.currentThread().getContextClassLoader());
        Seen seen = new Seen(null);
        Set<String> guessed = new HashSet<>();
        SuitesLeft left = new SuitesLeft(tags);
        Claims claims = new Claims();
        if (!engines.vintage() || !engines.others().isEmpty()) {
            List<Listed> found;
            try {
                found = discover(scanClasspath, filter, methods, tags, engines, left, claims);
            } catch (RuntimeException e) {
                if (emptyRunWithoutEngine(e, scanClasspath, filter, adapter)) return 0;
                reportDiscoveryFailure(scanClasspath, e);
                throw e;
            }
            // Printed before any class is announced: a list the engine cannot trust is no list.
            if (found == null) return Exit.SOFTWARE;
            for (Listed l : found) seen.add(l);
        }
        if (engines.vintage() && VintageNames.listable(methods, tags)) {
            TestClassShape shape = new TestClassShape(scanClasspath, contextLoader());
            List<String> names = VintageNames.of(scanClasspath, filter, shape);
            if (DiscoveryFailures.loading(scanClasspath, names, contextLoader()).report(System.err))
                return Exit.SOFTWARE;
            for (String name : names) if (seen.classes.add(name)) guessed.add(name);
            seen.anyTest |= !names.isEmpty();
        } else if (engines.vintage()) {
            // Each class's plan is counted and let go: the list is the classes, never every runner at once.
            TestClassShape shape = new TestClassShape(scanClasspath, contextLoader());
            Launcher listing = listingLauncher();
            for (List<String> batch : ClassByClass.batches(scanClasspath, filter)) {
                // A class no word of which, nor of its supertypes', is JUnit 3's or 4's is no
                // test of Vintage's: asking the engine for each would cost a discovery apiece.
                if (batch.stream().noneMatch(shape::mayBeJUnit4)) continue;
                LauncherDiscoveryRequestBuilder b =
                        ClassByClass.vintageBatch(batch).filters(claims);
                narrow(b, filter, methods, tags, left.counting());
                DiscoveryFailures dropped = DiscoveryFailures.selected(scanClasspath, shape);
                b.listeners(dropped);
                TestPlan plan = listing.discover(b.build());
                if (dropped.report(System.err)) return Exit.SOFTWARE;
                seen.add(plan, batch);
            }
        }
        for (String className : seen.classes) adapter.emitDiscovered(className, guessed.contains(className));
        for (String engine : seen.beside) adapter.emitDiscovered(OutsideClasses.turn(engine), false);
        adapter.emitDiscoveryTotal(seen.classes.size(), seen.tests);
        adapter.emitLeft(left.of(scanClasspath, contextLoader()));
        warnIfEmptyPlan(scanClasspath, filter, seen.anyTest || claims.anyTest(), adapter);
        warnRefused(claims, seen, ClassSelection.of(filter), adapter);
        warnUnrun(scanClasspath, filter, engines, seen, claims, adapter);
        warnTagExcluded(() -> named(scanClasspath, filter, methods, tags), tags, seen.classes, adapter);
        return 0;
    }

    /**
     * The classes and methods {@code --class} names under {@code scanClasspath} in the run's
     * suites, before any tag expression: the selection the tag expressions are judged against. Null
     * when no class filter is in force.
     */
    private static @Nullable LauncherDiscoveryRequestBuilder named(
            Path scanClasspath, @Nullable String filter, List<MethodSelection> methods, TagFilters tags) {
        if (filter == null || filter.isBlank()) return null;
        List<String> names = ClassSelection.of(filter).names(scanClasspath);
        if (names.isEmpty()) return null;
        LauncherDiscoveryRequestBuilder b = selecting(names);
        applyMethodFilter(b, methods);
        applyTagFilters(b, new TagFilters(List.of(), List.of(), tags.members()), null);
        return b;
    }

    /** {@code --class Foo#bar}: the post-discovery filter that keeps only the named methods of the named classes. */
    private static void applyMethodFilter(LauncherDiscoveryRequestBuilder b, List<MethodSelection> methods) {
        PostDiscoveryFilter filter = MethodSelection.filter(methods);
        if (filter != null) b.filters(filter);
    }

    /** Says on {@code writer} which classes the tag filter dropped. */
    static void warnTagExcluded(
            Supplier<@Nullable LauncherDiscoveryRequestBuilder> named,
            TagFilters tags,
            TestPlan filtered,
            EventWriter writer,
            int workerId) {
        warnTagExcluded(named, tags, new HashSet<>(discoveredClasses(filtered)), new Adapter(writer, workerId));
    }

    /**
     * Naming a class is the strongest selection {@code jk test} has, so a class the {@code -S}
     * filter matched and the tag filter then dropped is reported by name — with the tags that
     * dropped it and the flag that runs it — instead of vanishing into a green run that ran
     * nothing of what was named. Found by discovering the named classes once more without the
     * tag filter and taking the difference; only when the person named classes and a tag filter is
     * in force, so an ordinary run costs nothing.
     */
    private static void warnTagExcluded(
            Supplier<@Nullable LauncherDiscoveryRequestBuilder> named,
            TagFilters tags,
            Set<String> kept,
            Adapter adapter) {
        List<String> inc = expressions(tags.include());
        List<String> exc = expressions(tags.exclude());
        if (!tags.classesNamed() || (inc.isEmpty() && exc.isEmpty())) return;
        LauncherDiscoveryRequestBuilder selection = named.get();
        if (selection == null) return;
        TestPlan unfiltered;
        try {
            unfiltered = listingLauncher().discover(selection.build());
        } catch (RuntimeException e) {
            return;
        }
        Map<String, Set<String>> dropped = new LinkedHashMap<>();
        for (TestIdentifier root : unfiltered.getRoots()) collectDropped(unfiltered, root, kept, dropped);
        if (dropped.isEmpty()) return;
        adapter.emitWarning("tag-excluded", tagExcludedMessage(dropped, inc, exc));
    }

    /** Top-level classes of {@code plan} absent from {@code kept}, each with every tag it or its tests carry. */
    private static void collectDropped(
            TestPlan plan, TestIdentifier node, Set<String> kept, Map<String, Set<String>> dropped) {
        if (isClassContainer(node)
                && !plan.getParent(node).map(LauncherPath::isClassContainer).orElse(false)) {
            String className = ((ClassSource) node.getSource().orElseThrow()).getClassName();
            if (!kept.contains(className)) {
                Set<String> tags = new TreeSet<>();
                collectTags(plan, node, tags);
                dropped.put(className, tags);
            }
            return;
        }
        for (TestIdentifier child : plan.getChildren(node)) collectDropped(plan, child, kept, dropped);
    }

    private static void collectTags(TestPlan plan, TestIdentifier node, Set<String> tags) {
        node.getTags().forEach(t -> tags.add(t.getName()));
        for (TestIdentifier child : plan.getChildren(node)) collectTags(plan, child, tags);
    }

    /** The warning's text: each dropped class with its tags, then the flag that would run them. */
    static String tagExcludedMessage(
            Map<String, Set<String>> dropped, List<String> includeTags, List<String> excludeTags) {
        StringBuilder sb = new StringBuilder("the tags leave out ")
                .append(dropped.size())
                .append(dropped.size() == 1 ? " class" : " classes")
                .append(" -S names: ");
        Set<String> allTags = new TreeSet<>();
        boolean first = true;
        for (Map.Entry<String, Set<String>> e : dropped.entrySet()) {
            if (!first) sb.append(", ");
            first = false;
            sb.append(e.getKey()).append(e.getValue().isEmpty() ? " (untagged)" : " " + e.getValue());
            allTags.addAll(e.getValue());
        }
        if (!excludeTags.isEmpty() && !allTags.isEmpty()) {
            sb.append("; drop -E ")
                    .append(String.join(",", excludeTags))
                    .append(" to run ")
                    .append(dropped.size() == 1 ? "it" : "them");
        } else {
            sb.append("; drop -I ")
                    .append(String.join(",", includeTags))
                    .append(" to run ")
                    .append(dropped.size() == 1 ? "it" : "them");
        }
        return sb.toString();
    }

    /** The warning code of an engine that runs classes the run does not name ({@link ClassSelection#outside}). */
    static final String SELECTION_IGNORED = "selection-ignored";

    /** The warning code of JUnit 3 and 4 classes no engine on the test class path runs ({@link #warnUnrun}). */
    static final String JUNIT4_UNRUN = "junit4-unrun";

    /** The warning code of any other test class in which no engine finds a test ({@link #warnUnrun}). */
    static final String TESTS_UNCLAIMED = "tests-unclaimed";

    /** The warning code of a test its engine refuses to run ({@link RefusedTests}). */
    static final String TESTS_REFUSED = "tests-refused";

    /** The warning code of an engine's tests in no class that no test class selects ({@link OutsideClasses}). */
    static final String TESTS_UNSELECTED = "tests-unselected";

    /** The warning code the engine turns into a failed run-tests step. */
    static final String NO_TESTS_DISCOVERED = "no-tests-discovered";

    /**
     * The warning code of a test root whose classes declare no test framework at all: an empty run
     * the engine leaves green, as Maven's surefire reports {@code No tests to run}.
     */
    static final String NO_TEST_CLASSES = "no-test-classes";

    /** How many of the classes a {@link #NO_TEST_CLASSES} warning names before counting the rest. */
    static final int NAMED_CLASSES = 8;

    /**
     * A plan with no test where test classes exist is a run that would report success having run
     * nothing: an engine the Platform dropped, a class filter that admits no test. A class the
     * loader could not produce is reported before this by {@link DiscoveryFailures}. {@code anyTest} is
     * judged before the tag filters ({@link Claims}), so a plan the filters emptied stays what it is —
     * a tier with nothing in it. Not under a
     * class filter: in a workspace every module but the one holding the named class is empty, and
     * the engine judges an unmatched {@code --class} across the run.
     *
     * <p>When no class under the root is test-shaped by its bytes ({@link TestClassShape}: no test
     * annotation, no specification base) there is no framework whose engine could be missing — the
     * root holds simulators, fixtures, a {@code main} — and the run is empty rather than broken:
     * {@link #NO_TEST_CLASSES} names the classes it skipped. One class that does declare a test
     * keeps the failure, since a declared framework whose engine is absent is exactly the case it
     * exists for.
     */
    private static void warnIfEmptyPlan(Path scanClasspath, @Nullable String filter, boolean anyTest, Adapter adapter) {
        if (filter != null && !filter.isBlank()) return;
        if (anyTest) return;
        if (countClassFiles(scanClasspath) > 0) warnEmpty(scanClasspath, adapter);
    }

    private static void warnEmpty(Path scanClasspath, Adapter adapter) {
        // Protocol warning, not stderr: passthrough stderr is muted unless --verbose and the
        // crash buffer only surfaces on non-zero exit — an empty plan exits 0.
        List<String> plain = classesDeclaringNoTest(scanClasspath);
        if (plain != null) {
            adapter.emitWarning(NO_TEST_CLASSES, noTestClassesMessage(plain, scanClasspath));
            return;
        }
        adapter.emitWarning(NO_TESTS_DISCOVERED, noTestsMessage(scanClasspath));
    }

    /**
     * Test classes beside others' tests that no engine runs are named: the others pass and the run
     * is green without them. JUnit 3 and 4's, with no Vintage engine to run them, have a code of
     * their own. An empty run says so by itself ({@link #warnIfEmptyPlan}).
     */
    private static void warnUnrun(
            Path root,
            @Nullable String filter,
            ClassByClass.Engines engines,
            Seen seen,
            Claims claims,
            Adapter adapter) {
        if (!seen.anyTest && !claims.anyTest() && (filter == null || filter.isBlank())) return;
        Claims.Unrun unrun =
                claims.unrun(root, ClassSelection.of(filter), engines.vintage(), seen.classes, contextLoader());
        if (!unrun.junit4().isEmpty()) adapter.emitWarning(JUNIT4_UNRUN, unrunMessage(unrun.junit4()));
        if (!unrun.others().isEmpty()) {
            String commands = EngineAdvice.commands(root, unrun.others(), contextLoader());
            adapter.emitWarning(TESTS_UNCLAIMED, Claims.message(unrun.others(), commands));
        }
    }

    /** The tests that were found and do not run, for how they are declared or as no class selects them. */
    private static void warnRefused(Claims claims, Seen seen, ClassSelection selection, Adapter adapter) {
        for (String refused : claims.refused.messages()) adapter.emitWarning(TESTS_REFUSED, refused);
        if (!selection.admits("")) return;
        for (String engine : claims.outside.engines()) {
            String unselected = seen.beside.contains(engine) ? null : claims.outside.unselected(engine);
            if (unselected != null) adapter.emitWarning(TESTS_UNSELECTED, unselected);
        }
    }

    /** The classes of {@link #warnUnrun}, and what makes them run. */
    static String unrunMessage(List<String> classes) {
        return (classes.size() == 1 ? "a JUnit 4 test class was" : classes.size() + " JUnit 4 test classes were")
                + " not run: "
                + Claims.named(classes)
                + "; no engine on the test class path runs JUnit 4 (jk add junit:junit --test brings it)";
    }

    /**
     * The top-level classes under {@code root} when none of them is test-shaped; {@code null} as
     * soon as one is, or when there is none to judge. A class whose bytes cannot be read counts as
     * test-shaped, so an unreadable root keeps the failure.
     */
    private static @Nullable List<String> classesDeclaringNoTest(Path root) {
        List<String> names = DiscoveryFailures.topLevelClassNames(root);
        if (names.isEmpty()) return null;
        TestClassShape shape = new TestClassShape(root, contextLoader());
        for (String name : names) {
            if (shape.isTestClass(name)) return null;
        }
        return names;
    }

    /** What the Platform says when no engine is on the classpath; discovery cannot begin at all. */
    static final String NO_ENGINE = "without at least one TestEngine";

    /**
     * True when {@code noLauncher} is the Platform's no-engine refusal and the run has said what it
     * is through {@code adapter}: a discovery of nothing, and {@link #NO_TEST_CLASSES} where the root's
     * classes declare no test, since there was none an engine could have served, or {@link
     * #NO_TESTS_DISCOVERED}, which fails the run, with what to add for those that do. A class filter
     * is left to fail.
     */
    static boolean emptyRunWithoutEngine(
            RuntimeException noLauncher,
            Path scanClasspath,
            @Nullable String filter,
            EventWriter writer,
            int workerId) {
        return emptyRunWithoutEngine(noLauncher, scanClasspath, filter, new Adapter(writer, workerId));
    }

    private static boolean emptyRunWithoutEngine(
            RuntimeException noLauncher, Path scanClasspath, @Nullable String filter, Adapter adapter) {
        if (!String.valueOf(noLauncher.getMessage()).contains(NO_ENGINE)) return false;
        if (filter != null && !filter.isBlank()) return false;
        adapter.emitDiscoveryTotal(0, 0);
        warnEmpty(scanClasspath, adapter);
        return true;
    }

    /** The empty-run line: how many classes, where, and which — none of them a test. */
    static String noTestClassesMessage(List<String> classes, Path scanClasspath) {
        int n = classes.size();
        StringBuilder sb = new StringBuilder("no test classes: ")
                .append(n == 1 ? "the one class" : "none of the " + n + " classes")
                .append(" under ")
                .append(scanClasspath)
                .append(n == 1 ? " declares" : " declare")
                .append(" a test framework: ")
                .append(String.join(", ", classes.subList(0, Math.min(n, NAMED_CLASSES))));
        if (n > NAMED_CLASSES) sb.append(" and ").append(n - NAMED_CLASSES).append(" more");
        return sb.toString();
    }

    /** The failure line: the classes that declare a test, then what to add for the engine of each framework. */
    static String noTestsMessage(Path scanClasspath) {
        ClassLoader loader = contextLoader();
        TestClassShape shape = new TestClassShape(scanClasspath, loader);
        List<String> declaring = DiscoveryFailures.topLevelClassNames(scanClasspath).stream()
                .filter(shape::isTestClass)
                .toList();
        int n = declaring.size();
        return "no tests discovered in " + n + (n == 1 ? " test class" : " test classes") + " under " + scanClasspath
                + ": no engine on the test class path finds a test in " + (n == 1 ? "it" : "them")
                + EngineAdvice.lines(scanClasspath, declaring, loader);
    }

    /**
     * Whether {@code plan} holds a test, or a container that registers its tests as it runs: a
     * {@code @ParameterizedTest}, {@code @RepeatedTest} or {@code @TestFactory} is a container with
     * no test under it until it executes. The Platform prunes every node below an engine that
     * neither is a test nor may register one, so a childless container it kept is such a one.
     */
    static boolean hasTest(TestPlan plan) {
        for (TestIdentifier root : plan.getRoots()) {
            if (hasTest(plan, root)) return true;
        }
        return false;
    }

    private static boolean hasTest(TestPlan plan, TestIdentifier node) {
        if (node.isTest()) return true;
        Set<TestIdentifier> children = plan.getChildren(node);
        if (children.isEmpty())
            return node.isContainer() && plan.getParent(node).isPresent();
        for (TestIdentifier child : children) {
            if (hasTest(plan, child)) return true;
        }
        return false;
    }

    /** Top-level class files under {@code root}; a nested or anonymous class is part of its outer one. */
    private static long countClassFiles(Path root) {
        if (root == null || !Files.isDirectory(root)) return 0;
        try {
            long[] count = {0};
            PathUtil.forEachRegularFile(root, (p, attrs) -> {
                String name = p.getFileName().toString();
                if (name.endsWith(".class") && !name.contains("$")) count[0]++;
            });
            return count[0];
        } catch (Exception e) {
            return 0;
        }
    }

    /**
     * One header line the engine reads back — {@code jk-test-runner: test discovery failed:
     * <exception class>: <message>} — then the classpath root and the cause chain.
     */
    private static void reportDiscoveryFailure(Path scanClasspath, RuntimeException e) {
        System.err.println(
                "jk-test-runner: test discovery failed: " + e.getClass().getName() + ": " + e.getMessage());
        System.err.println("  under " + scanClasspath);
        for (Throwable c : Errors.chain(e).stream().skip(1).limit(6).toList()) {
            System.err.println("  caused by: " + c.getClass().getName() + ": " + c.getMessage());
        }
    }

    /**
     * Pull-mode: run one class of those under {@code root}, or an engine's tests in none ({@link
     * OutsideClasses#turn}), through {@code launcher}, the worker's one. Returns whether any test failed.
     */
    static boolean runClass(
            Launcher launcher,
            Path root,
            String className,
            List<MethodSelection> methods,
            TagFilters tags,
            int workerId,
            EventWriter writer) {
        Adapter adapter = new Adapter(writer, workerId, ClassSelection.only(className), methods);
        String engine = OutsideClasses.engineOf(className);
        LauncherDiscoveryRequestBuilder b = engine == null
                ? LauncherDiscoveryRequestBuilder.request()
                        .selectors(DiscoverySelectors.selectClass(className))
                        .filters(OutsideClasses.NONE)
                : besideClasses(root, List.of(engine)).filters(OutsideClasses.ONLY);
        applyMethodFilter(b, methods);
        applyTagFilters(b, tags, null);
        adapter.asks(className, root);
        TestThread.execute(launcher, b.build(), adapter);
        adapter.warnWholeClasses();
        return adapter.hasFailures();
    }

    /** Pull-mode handshake: "send me the next class". Same emit path as every other event. */
    static void emitReady(EventWriter writer, int workerId) {
        new Adapter(writer, workerId).emit(EventType.READY, new LinkedHashMap<>());
    }

    /**
     * Say the most this JVM held ({@link EventType#PEAK}): resident, when the OS says it, and its
     * heap at its fullest, after collections and committed ({@link HeapWatch}).
     */
    static void emitPeak(EventWriter writer, int workerId) {
        long bytes = peakResident(Path.of("/proc/self/status"));
        long heap = HeapWatch.fullest();
        if (bytes <= 0 && heap <= 0) return;
        Map<String, Object> p = new LinkedHashMap<>();
        if (bytes > 0) p.put("bytes", bytes);
        if (heap > 0) {
            p.put("heapBytes", heap);
            p.put("liveBytes", HeapWatch.live());
            p.put("committedBytes", HeapWatch.committed());
        }
        new Adapter(writer, workerId).emit(EventType.PEAK, p);
    }

    /** Say the runner returns {@code exit} ({@link EventType#RETURNED}): nothing follows it. */
    static void emitReturned(EventWriter writer, int workerId, int exit) {
        Map<String, Object> p = new LinkedHashMap<>();
        p.put("exit", exit);
        new Adapter(writer, workerId).emit(EventType.RETURNED, p);
    }

    /** The {@code VmHWM} line of a Linux {@code status} file, in bytes; 0 when it has none. */
    static long peakResident(Path status) {
        try {
            for (String line : Files.readAllLines(status, StandardCharsets.UTF_8)) {
                if (!line.startsWith("VmHWM:")) continue;
                String[] f = line.substring("VmHWM:".length()).trim().split("\\s+");
                long kb = Long.parseLong(f[0]);
                return f.length > 1 && f[1].equalsIgnoreCase("kB") ? kb << 10 : kb;
            }
        } catch (IOException | RuntimeException none) {
            // not Linux, or unreadable
        }
        return 0;
    }

    /**
     * The one tag filter in this plugin. Entries are JUnit Platform <em>tag expressions</em>, not
     * bare names: {@code slow}, {@code !slow}, {@code slow | bench} and {@code any()} all mean what
     * JUnit says they mean, because {@link TagFilter} is the parser of record.
     *
     * <p>Discovery ({@code --list-only}) and execution (one-shot and pull) both come through here,
     * so a filter can never select one set of tests to list and a different set to run.
     */
    private static void applyTagFilters(
            LauncherDiscoveryRequestBuilder b, TagFilters tags, @Nullable PostDiscoveryFilter left) {
        List<String> inc = expressions(tags.include());
        if (!inc.isEmpty()) b.filters(TagFilter.includeTags(inc));
        if (left != null) b.filters(left);
        List<String> exc = expressions(tags.exclude());
        if (!exc.isEmpty()) b.filters(TagFilter.excludeTags(exc));
        PostDiscoveryFilter members = SuiteMembers.filter(tags.members());
        if (members != null) b.filters(members);
    }

    private static List<String> expressions(List<String> raw) {
        if (raw == null || raw.isEmpty()) return List.of();
        return raw.stream().map(String::trim).filter(s -> !s.isEmpty()).toList();
    }

    /**
     * The test classes a plan runs, top-level classes only, in plan order. A {@code @Nested} class
     * is a child of its enclosing class and runs as part of it; announcing it as a class of its own
     * had the pull workers run its tests twice — once inside the outer class, once on their own —
     * and report both.
     */
    /** {@link #discoveredClasses(TestPlan)} over the plan of one selected class. */
    static List<String> discoveredClassesOf(Class<?> testClass) {
        return discoveredClasses(LauncherFactory.create()
                .discover(LauncherDiscoveryRequestBuilder.request()
                        .selectors(DiscoverySelectors.selectClass(testClass))
                        .build()));
    }

    static List<String> discoveredClasses(TestPlan plan) {
        List<String> out = new ArrayList<>();
        for (TestIdentifier root : plan.getRoots()) collectClasses(plan, root, out);
        return out;
    }

    private static void collectClasses(TestPlan plan, TestIdentifier node, List<String> out) {
        if (isClassContainer(node)
                && !plan.getParent(node).map(LauncherPath::isClassContainer).orElse(false)) {
            out.add(((ClassSource) node.getSource().orElseThrow()).getClassName());
        }
        for (TestIdentifier child : plan.getChildren(node)) collectClasses(plan, child, out);
    }

    private static int countTests(TestPlan plan) {
        int[] tests = {0};
        for (TestIdentifier root : plan.getRoots()) countTests(plan, root, tests);
        return tests[0];
    }

    private static void countTests(TestPlan plan, TestIdentifier node, int[] tests) {
        if (node.isTest()) tests[0]++;
        for (TestIdentifier child : plan.getChildren(node)) countTests(plan, child, tests);
    }

    /** An engine that names its own class as its source (Cucumber with {@code cucumber.features}) is none. */
    private static boolean isClassContainer(TestIdentifier node) {
        return node.isContainer()
                && node.getUniqueId().indexOf('/') >= 0
                && node.getSource().isPresent()
                && node.getSource().get() instanceof ClassSource;
    }

    /** Bound for a failure message on the wire: capping here bounds the JSONL line itself. */
    private static final int MAX_MESSAGE_CHARS = 4_096;

    /**
     * Render a throwable in a form the parent process can display without needing the failure's
     * classes on its own classpath. {@code stack} is a single string ({@code printStackTrace} text).
     *
     * <p>The message is worker-controlled input that rides every downstream copy — wire, SSE,
     * journal, web card — so an {@code assertEquals} diff of two multi-MB strings must not put
     * hundreds of MB of transients through the engine for one bad suite.
     */
    static Map<String, Object> throwableMap(Throwable t) {
        Map<String, Object> m = new LinkedHashMap<>();
        m.put("class", t.getClass().getName());
        m.put("message", capMessage(t.getMessage() == null ? "" : t.getMessage()));
        StringWriter sw = new StringWriter();
        t.printStackTrace(new PrintWriter(sw));
        m.put("stack", capStack(sw.toString())); // single string — not a line array
        return m;
    }

    /** {@link #throwableMap} of what an engine failed by: the Platform's own wrapper names the engine alone. */
    static Map<String, Object> engineThrowable(Throwable t) {
        Throwable why = t;
        for (Throwable cause : Errors.chain(t)) {
            why = cause;
            if (!namesTheEngineAlone(String.valueOf(cause.getMessage()))) break;
        }
        Map<String, Object> m = throwableMap(t);
        m.put("class", why.getClass().getName());
        m.put("message", capMessage(why.getMessage() == null ? "" : why.getMessage()));
        return m;
    }

    private static boolean namesTheEngineAlone(String message) {
        return message.startsWith("TestEngine with ID '") && message.contains("' failed to ")
                || message.startsWith("Error executing tests for engine ");
    }

    /** Whether {@code id} is an engine's own node, at the top of a plan or under a suite. */
    private static boolean isEngine(TestIdentifier id) {
        return id.getUniqueIdObject().getLastSegment().getType().equals("engine");
    }

    /** Stack lines sent from the top of a trace; past them only the {@code Caused by:} headers go. */
    private static final int MAX_STACK_LINES = 256;

    /**
     * {@code stack} bounded as the message is: a header line repeats its exception's whole message,
     * so each line is cut at {@link #MAX_MESSAGE_CHARS}, and past {@link #MAX_STACK_LINES} lines only
     * the cause headers are kept, so the innermost cause still arrives.
     */
    static String capStack(String stack) {
        String[] lines = stack.split("\n", -1);
        List<String> kept = new ArrayList<>();
        int elided = 0;
        for (int i = 0; i < lines.length; i++) {
            String line = lines[i];
            if (i >= MAX_STACK_LINES && !line.strip().startsWith("Caused by: ")) {
                if (!line.isEmpty()) elided++;
                continue;
            }
            if (elided > 0) kept.add("\t... " + elided + " lines");
            elided = 0;
            kept.add(capMessage(line));
        }
        if (elided > 0) kept.add("\t... " + elided + " lines");
        return String.join("\n", kept);
    }

    /** {@code message}, or its beginning, the cut marked for jkd, which masks secrets, and what is left out. */
    private static String capMessage(String message) {
        if (message.length() <= MAX_MESSAGE_CHARS) return message;
        String head = Cuts.head(message, MAX_MESSAGE_CHARS);
        return head + " (" + (message.length() - head.length() + Cuts.MARK.length()) + " more chars)";
    }

    /**
     * Structured identity from the uniqueId, plus the human display name when the engine has no
     * class/method segments (Spock spec/feature, Cucumber feature/scenario) — without it, progress
     * and FAILED labels regress to the raw bracketed uniqueId — and for every invocation of a
     * parameterized or dynamic test, whose display name is its only distinct name.
     */
    static void putIdentity(String uniqueId, @Nullable String displayName, Map<String, Object> payload) {
        JUnitUniqueId id = JUnitUniqueId.parse(uniqueId);
        id.putIdentity(payload);
        if (displayName == null || displayName.isBlank()) return;
        boolean unnamed = !payload.containsKey("testClass") && !payload.containsKey("testMethod");
        // An invocation of a parameterized or dynamic test is one of several under one method; its
        // display name ("[1] "build"") is what tells them apart, and what every other JUnit XML
        // writer records for it.
        boolean invocation = id.testMethod.endsWith("]");
        if (unnamed || invocation || id.nameless()) payload.put("display", displayName);
    }

    /**
     * A start as the parent reads it: the unique id (what the finish names again), the display
     * name and the node type, nothing parsed. A start is only the "running now" mark a hung
     * test is named by; the finish carries the identity a case is counted under. Parsing the id
     * here as well, with its parent and source, was half of what guava's test thread did
     * (Vintage ids of nested suites, a million and a half cases: JFR, e2e/BENCH.md).
     */
    static Map<String, Object> started(TestIdentifier id, @Nullable String display) {
        Map<String, Object> p = new LinkedHashMap<>();
        p.put("uniqueId", id.getUniqueId());
        if (display != null && !display.isBlank()) p.put("display", display);
        p.put("type", Adapter.typeName(id));
        return p;
    }

    /** The one listener: every event the parent sees is written here. */
    private static final class Adapter implements TestExecutionListener {
        private final EventWriter out;
        private final int workerId;
        private final ConcurrentHashMap<String, Long> startNanos = new ConcurrentHashMap<>();

        private final AtomicBoolean failed = new AtomicBoolean(false);
        /** The name each node is reported by. */
        private final SiblingNames names = new SiblingNames();
        /** The running containers a child of which has started. */
        private final Set<String> entered = ConcurrentHashMap.newKeySet();

        /** The plan executing now, for the tests under a container the Platform skips whole. */
        private volatile @Nullable TestPlan plan;

        /** What the plan executing now is to run. */
        private volatile @Nullable Due due;
        /** The one class the next execution is asked to run, and the root its class file is under. */
        private volatile @Nullable String asked;

        private volatile @Nullable Path askedRoot;

        /** The classes the run names, and the methods it names of them. */
        private final ClassSelection selection;

        private final List<MethodSelection> methods;
        /**
         * The running tests of a method an engine named only as it ran them (Kotest 6): a selection
         * of methods is held to what a discovery lists.
         */
        private final Set<String> unfiltered = ConcurrentHashMap.newKeySet();
        /** The classes of which the run names methods that ran whole, by engine. */
        private final Map<String, Set<String>> whole = new ConcurrentHashMap<>();

        Adapter(EventWriter out, int workerId) {
            this(out, workerId, new ClassSelection(null), List.of());
        }

        Adapter(EventWriter out, int workerId, ClassSelection selection, List<MethodSelection> methods) {
            this.out = out;
            this.workerId = workerId;
            this.selection = selection;
            this.methods = methods;
        }

        boolean hasFailures() {
            return failed.get();
        }

        /** The next execution is to run {@code className}, whose class file is under {@code root}. */
        void asks(String className, Path root) {
            asked = className;
            askedRoot = root;
        }

        void emitDiscovered(String className, boolean guessed) {
            Map<String, Object> p = new LinkedHashMap<>();
            p.put("class", className);
            if (guessed) p.put("guessed", true);
            emit(EventType.DISCOVERED, p);
        }

        void emitDiscoveryTotal(int classes, int tests) {
            Map<String, Object> p = new LinkedHashMap<>();
            p.put("classes", classes);
            p.put("tests", tests);
            emit(EventType.DISCOVERY_TOTAL, p);
        }

        /** One {@link EventType#SUITE_LEFT} per suite the run left tests to. */
        void emitLeft(Map<String, SuitesLeft.Held> suites) {
            suites.forEach((suite, held) -> {
                Map<String, Object> p = new LinkedHashMap<>();
                p.put("suite", suite);
                p.put("tests", held.tests());
                p.put("classes", held.classes);
                emit(EventType.SUITE_LEFT, p);
            });
        }

        void emitWarning(String code, String message) {
            Map<String, Object> p = new LinkedHashMap<>();
            p.put("code", code);
            p.put("message", message);
            emit(EventType.WARNING, p);
        }

        @Override
        public void dynamicTestRegistered(TestIdentifier id) {
            // Without this, every @ParameterizedTest/@TestFactory invocation counts as static
            // and the progress numerator blows past the static-plan denominator.
            names.registered(id);
            if (id.getSource().orElse(null) instanceof MethodSource && methodNode(id) == id) {
                unfiltered.add(id.getUniqueId());
            }
            Map<String, Object> p = identity(id);
            p.put("parent", id.getParentId().orElse(null));
            p.put("type", typeName(id));
            emit(EventType.DYNAMIC_REGISTERED, p);
        }

        void emitPlanFinished(long durationMs) {
            Map<String, Object> p = new LinkedHashMap<>();
            p.put("duration_ms", durationMs);
            p.put("failed", failed.get());
            emit(EventType.PLAN_FINISHED, p);
        }

        @Override
        public void testPlanExecutionStarted(TestPlan testPlan) {
            plan = testPlan;
            due = new Due(testPlan);
            // Said of what runs, whatever the engine and however it was asked: no run that went past
            // its selection reads as one that ran what it names.
            selection.outside(testPlan).forEach((engine, strays) -> {
                List<String> named = strays.stream().filter(s -> !s.isEmpty()).toList();
                if (!named.isEmpty()) emitWarning(SELECTION_IGNORED, ClassSelection.ignoredMessage(engine, named));
            });
        }

        /** Says what was to run and did not ({@link EventType#UNRUN}). */
        @Override
        public void testPlanExecutionFinished(TestPlan testPlan) {
            Due d = due;
            String one = asked;
            Path root = askedRoot;
            asked = null;
            if (d == null) return;
            for (Due.Left l : d.left()) {
                Map<String, Object> p = new LinkedHashMap<>();
                p.put("class", l.name());
                p.put("engine", l.engine());
                emit(EventType.UNRUN, p);
            }
            if (one == null || root == null || !d.nothing()) return;
            Map<String, Object> p = new LinkedHashMap<>();
            p.put("class", one);
            p.put("test", new TestClassShape(root, contextLoader()).isTestClass(one));
            emit(EventType.UNRUN, p);
        }

        private void ended(TestIdentifier id) {
            Due d = due;
            if (d != null) d.ended(id.getUniqueId());
        }

        /**
         * A test whose engine names no method a selection is held to (a Kotest spec's) runs with its
         * whole class where the run named one method of it: said once a class, as it ends.
         */
        void warnWholeClasses() {
            whole.forEach((engine, classes) -> emitWarning(
                    SELECTION_IGNORED,
                    "the " + engine + " engine runs whole classes, not the methods the selection names: every test of "
                            + String.join(", ", new TreeSet<>(classes)) + " ran"));
            whole.clear();
        }

        /**
         * The outermost node under its class that is of a method a selection reaches, {@code id}
         * itself or one above; null when none is.
         */
        private @Nullable TestIdentifier methodNode(TestIdentifier id) {
            TestPlan running = plan;
            TestIdentifier found = null;
            for (TestIdentifier at = id;
                    at != null && !isClassContainer(at);
                    at = running == null ? null : running.getParent(at).orElse(null)) {
                if (at.getSource().orElse(null) instanceof MethodSource && !unfiltered.contains(at.getUniqueId())) {
                    found = at;
                }
            }
            return found;
        }

        /** The class {@code id} is a test of, the innermost; null when it is in none. */
        private @Nullable String classOf(TestIdentifier id) {
            TestPlan running = plan;
            for (TestIdentifier at = id;
                    at != null;
                    at = running == null ? null : running.getParent(at).orElse(null)) {
                if (isClassContainer(at)) return ((ClassSource) at.getSource().orElseThrow()).getClassName();
            }
            return null;
        }

        /**
         * A skipped class reports once, for itself, and the Platform says nothing of the tests
         * under it; each is reported skipped here, as Surefire does, so a class its condition
         * disables on this OS is a class that matched and skipped, not a {@code --class} that
         * matched nothing.
         */
        @Override
        public void executionSkipped(TestIdentifier id, String reason) {
            ended(id);
            emitSkipped(id, reason);
            if (!id.isTest()) skipUnder(id, reason);
            names.close(id);
        }

        /** Reports each test under container {@code id} skipped, and says how many there are. */
        private int skipUnder(TestIdentifier id, @Nullable String reason) {
            TestPlan running = plan;
            if (running == null) return 0;
            int skipped = 0;
            names.open(running, id);
            Set<TestIdentifier> below = running.getDescendants(id);
            for (TestIdentifier under : below) names.open(running, under);
            for (TestIdentifier under : below) {
                if (under.isTest()) {
                    emitSkipped(under, reason);
                    skipped++;
                }
                names.close(under);
            }
            return skipped;
        }

        private void emitSkipped(TestIdentifier id, @Nullable String reason) {
            Map<String, Object> p = identity(id);
            p.put("type", typeName(id));
            p.put("reason", reason == null ? "" : reason);
            emit(EventType.SKIPPED, p);
        }

        @Override
        public void executionStarted(TestIdentifier id) {
            startNanos.put(id.getUniqueId(), Clock.SYSTEM.nanos());
            id.getParentId().ifPresent(entered::add);
            TestPlan running = plan;
            if (running != null) names.open(running, id);
            // The environment probe attributes each lookup to the class whose tests are running.
            id.getSource()
                    .filter(ClassSource.class::isInstance)
                    .ifPresent(src -> System.setProperty(EnvLookups.CURRENT_TEST, ((ClassSource) src).getClassName()));
            emit(EventType.STARTED, started(id, names.of(id)));
        }

        @Override
        public void executionFinished(TestIdentifier id, TestExecutionResult result) {
            ended(id);
            // Removed once read: a run of a million cases keeps none of them past its end.
            Long startedAt = startNanos.remove(id.getUniqueId());
            long started = startedAt == null ? Clock.SYSTEM.nanos() : startedAt;
            long durationMs = Math.max(0, (Clock.SYSTEM.nanos() - started) / 1_000_000);
            if (result.getStatus() == TestExecutionResult.Status.FAILED) {
                failed.set(true);
            }
            // An assumption that fails in @BeforeAll ends the class with none of its tests started, and
            // the Platform names none of them: each is skipped, for that reason.
            boolean ran = entered.remove(id.getUniqueId());
            int skipped = 0;
            if (id.isContainer() && !ran && result.getStatus() == TestExecutionResult.Status.ABORTED) {
                skipped = skipUnder(
                        id, result.getThrowable().map(Throwable::getMessage).orElse(null));
            }
            Map<String, Object> p = identity(id);
            p.put("type", typeName(id));
            p.put("status", result.getStatus().name());
            if (skipped > 0) p.put("tests_skipped", skipped);
            p.put("duration_ms", durationMs);
            result.getThrowable()
                    .ifPresent(t -> p.put("throwable", isEngine(id) ? engineThrowable(t) : throwableMap(t)));
            boolean failure = result.getStatus() == TestExecutionResult.Status.FAILED;
            if (id.isTest() && (failure || !methods.isEmpty())) {
                TestIdentifier method = methodNode(id);
                String type = method == null ? classOf(id) : null;
                if (type != null && methods.stream().anyMatch(m -> m.narrows(type))) {
                    whole.computeIfAbsent(engineOf(id), k -> ConcurrentHashMap.newKeySet())
                            .add(type);
                }
                String selects = failure ? selects(id, method) : null;
                if (selects != null) p.put("selects", selects);
            }
            emit(EventType.FINISHED, p);
            unfiltered.remove(id.getUniqueId());
            names.close(id);
        }

        /**
         * The method a selection runs a failed test again by, where its class and its own name do not
         * say it: the one it is an invocation of, or a generated method's title (Spock's features);
         * empty when only the whole class does. Null where they do, and for Jupiter, whose ids name
         * the method.
         */
        private static @Nullable String selects(TestIdentifier id, @Nullable TestIdentifier method) {
            if (id.getUniqueId().contains("[engine:junit-jupiter]")) return null;
            if (method == null || !(method.getSource().orElse(null) instanceof MethodSource source)) return "";
            boolean generated = MethodSelection.generated(source.getMethodName());
            if (method.equals(id) && !generated) return null;
            String name = generated ? method.getDisplayName() : source.getMethodName();
            return MethodSelection.spells(name) ? name : "";
        }

        private Map<String, Object> identity(TestIdentifier id) {
            Map<String, Object> p = new LinkedHashMap<>();
            putIdentity(id.getUniqueId(), names.of(id), p);
            return p;
        }

        private void emit(EventType type, Map<String, Object> payload) {
            try {
                if (workerId > 0) payload.put("worker", workerId);
                out.write(type, payload);
            } catch (Exception e) {
                System.err.println("jk-test-runner: emit failed: " + e.getMessage());
            }
        }

        private static String typeName(TestIdentifier id) {
            if (id.isTest() && id.isContainer()) return "CONTAINER_AND_TEST";
            if (id.isTest()) return "TEST";
            return "CONTAINER";
        }
    }
}
