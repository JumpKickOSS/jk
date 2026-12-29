// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.resolver;

import cc.jumpkick.model.Dependency;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.PackageId;
import cc.jumpkick.model.Scope;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.version.Versions;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.function.Function;
import java.util.function.Predicate;
import java.util.function.Supplier;
import java.util.stream.Stream;
import org.jspecify.annotations.Nullable;

/**
 * The JUnit Platform launcher and engines {@code jk lock} adds to a test classpath. {@code jk
 * test} discovers and runs tests only through the Platform launcher, so a framework with no engine
 * of its own on the classpath is a suite the launcher cannot see. As Maven Surefire does, the
 * solved test classpath decides — the test graph and the module's main and provided dependencies
 * alike: a Jupiter API it reaches without an engine gets the engine at the API's version, and
 * the launcher rides the resolved Jupiter's Platform line. JUnit 4 and TestNG have no engine of
 * their own: each {@link Row} names such a framework and the engine that runs it. The engine joins
 * when the module declares the framework, or kotlin-test's library for it, and when something it
 * declares brings the framework and the classpath holds no other ({@link #wants}): the tests of
 * a module with kotlin-test-junit, or with a library that hands on {@code junit:junit}, are JUnit 4's.
 *
 * <p>An engine the JUnit team releases with the Platform (Vintage) is injected on the resolved
 * Jupiter's version line — the line the launcher rides too ({@link JupiterLine}) — and {@code
 * latest} when the graph holds no Jupiter, so launcher and engines land on one Platform line. An
 * engine released on a line of its own (the TestNG engine) is injected at its row's own selector
 * and rides the launcher's Platform through its own {@code junit-platform-engine} edge. The framework's declared version stays the framework version: an exact pin on the
 * trigger mediates the engine's own edge onto it ({@link #declaredTriggerPins}), as a direct
 * dependency mediates a transitive one in Maven.
 */
public final class TestEngines {

    private TestEngines() {}

    /**
     * The JUnit Platform launcher: always on the test graph, since {@code jk test} runs every suite
     * through the launcher API whatever framework the module chose.
     */
    public static final Dependency LAUNCHER = new Dependency(JupiterLine.LAUNCHER, VersionSelector.parse("latest"));

    /**
     * JUnit Jupiter, on the test graph of a module that brings no test framework of its own ({@link
     * #addsJupiter}). {@code latest} is pinned by {@code jk lock} and advanced by {@code jk update}.
     */
    public static final Dependency JUPITER =
            new Dependency("org.junit.jupiter:junit-jupiter", VersionSelector.parse("latest"));

    /**
     * What a test graph holds when something the module declares brings a test framework the
     * Platform runs as it is: a Jupiter, or the Platform's engine API, which every engine is written
     * against (Spock, Kotest, Cucumber, jqwik, a declared Vintage).
     */
    private static final Set<String> ENGINED =
            Set.of("org.junit.jupiter:junit-jupiter", JupiterLine.API, JupiterLine.ENGINE, JupiterLine.PLATFORM_ENGINE);

    private static final String TESTNG_GA = "org.testng:testng";

    /** Kotlin's test library, whose {@code kotlin.test.Test} is in the library of one framework. */
    private static final String KOTLIN_TEST = "org.jetbrains.kotlin:kotlin-test";

    private static final String KOTLIN_TEST_JUNIT4 = KOTLIN_TEST + "-junit";
    private static final String KOTLIN_TEST_JUPITER = KOTLIN_TEST + "-junit5";
    private static final String KOTLIN_TEST_TESTNG = KOTLIN_TEST + "-testng";

    /**
     * What {@code jk lock} first solves a module's test graph with beyond its declarations: the
     * launcher on the declared Jupiter's Platform line ({@link JupiterLine}), Jupiter on that
     * Jupiter's line when the module declares no test dependencies, and the engine of every
     * declared framework that has none of its own. The solved graph then decides what is added for
     * good ({@link #injectedRoots(JkBuild, Function, Function)}); these seeds only spare the second
     * solve when they already say the same. Whether declared test dependencies bring a framework only
     * their graph says, and a Jupiter seeded beside one could raise its version: a module whose
     * test dependencies bring none has its Jupiter from the second solve.
     */
    public static List<Dependency> seedRoots(JkBuild project) {
        List<Dependency> roots = new ArrayList<>();
        roots.add(new Dependency(LAUNCHER.module(), JupiterLine.launcherSelector(project)));
        VersionSelector line = JupiterLine.engineSelector(project);
        roots.addAll(frameworkRoots(project, declaresNoTests(project), row -> row.namedIn(project), line, line));
        return roots;
    }

    /**
     * What jk adds to a module's test graph beyond its declarations, read off the solved graphs the
     * way Maven Surefire reads the resolved test classpath, which holds the module's main and
     * provided dependencies as well as its test ones. A Jupiter API reached without an engine gets
     * the Jupiter engine at the API's version; the launcher rides the Platform line of the resolved
     * Jupiter (engine, else API), else of the resolved {@code junit-platform-engine} a Vintage or
     * TestNG engine carries, else {@code latest}; Jupiter joins when the module brings no test
     * framework of its own ({@link #addsJupiter}), on the line of a Jupiter its main or provided dependencies reach, else at
     * {@code latest}; the engine of a framework that has none joins ({@link #wants}) on the resolved
     * Jupiter's line, but not one of a framework that only others bring, held below what the engine runs
     * by the main graph or by a managed version, neither of which a test root moves: Vintage refuses a
     * JUnit 4.11, and with it the run. A declared kotlin-test gets its library for the
     * framework ({@link #kotlinTest}). Anything
     * the module declares itself, in any scope on its test classpath, is its own and is not added.
     *
     * @param reach the package keys the module's main and test graphs reach from the given package keys
     * @param resolved the version the module's test classpath resolved for a {@code group:artifact}, or null
     * @param holds the version of a {@code group:artifact} that no test root moves, or null: the main graph's, else
     *     the managed one
     */
    public static List<Dependency> injectedRoots(
            JkBuild project,
            Function<Set<String>, Set<String>> reach,
            Function<String, @Nullable String> resolved,
            Function<String, @Nullable String> holds) {
        Set<String> declared = declaredTestKeys(project);
        Set<String> classpath = declaredClasspathKeys(project);
        Set<String> own = union(declared, classpath);
        boolean adds = addsJupiter(project, own, reach);
        Predicate<Row> wanted =
                row -> row.namedIn(project) || wants(row, own, reach) && row.runs(holds.apply(row.trigger()));
        String kotlinTest = kotlinTest(project, own, adds, wanted, reach);
        Set<String> start = walkStart(project, declared, adds, wanted, kotlinTest);
        start.addAll(classpath);
        Set<String> reached = gas(reach.apply(start));
        String api = reached.contains(JupiterLine.API) ? resolved.apply(JupiterLine.API) : null;
        String engine = reached.contains(JupiterLine.ENGINE) ? resolved.apply(JupiterLine.ENGINE) : null;
        String jupiter = engine != null ? engine : api;
        List<Dependency> roots = new ArrayList<>();
        String platform =
                jupiter != null ? JupiterLine.platformVersion(jupiter) : resolved.apply(JupiterLine.PLATFORM_ENGINE);
        roots.add(new Dependency(LAUNCHER.module(), platform == null ? LAUNCHER.version() : exact(platform)));
        VersionSelector seeded = JupiterLine.engineSelector(project);
        String inherited = jupiterThrough(classpath, reach, resolved);
        roots.addAll(frameworkRoots(
                project,
                adds,
                wanted,
                inherited == null ? seeded : exact(inherited),
                jupiter == null ? seeded : exact(jupiter)));
        if (kotlinTest != null) {
            String version = resolved.apply(KOTLIN_TEST);
            roots.add(new Dependency(kotlinTest, version == null ? LAUNCHER.version() : exact(version)));
        }
        if (api != null) roots.add(new Dependency(JupiterLine.ENGINE, exact(engine != null ? engine : api)));
        roots.removeIf(root -> declared.contains(root.packageKey()) || classpath.contains(root.packageKey()));
        return roots;
    }

    /**
     * The version of the Jupiter the module's main and provided declarations reach (engine, else
     * API), or null: the line the Jupiter jk adds rides.
     */
    private static @Nullable String jupiterThrough(
            Set<String> classpath,
            Function<Set<String>, Set<String>> reach,
            Function<String, @Nullable String> resolved) {
        if (classpath.isEmpty()) return null;
        Set<String> reached = gas(reach.apply(classpath));
        String engine = reached.contains(JupiterLine.ENGINE) ? resolved.apply(JupiterLine.ENGINE) : null;
        if (engine != null) return engine;
        return reached.contains(JupiterLine.API) ? resolved.apply(JupiterLine.API) : null;
    }

    /**
     * The package keys of the roots jk adds to a module's test graph ({@link #injectedRoots(JkBuild,
     * Function, Function)}), for a reader that walks the lock's rows rather than a solve: the
     * launcher, Jupiter when the module brings no framework of its own, the engine of each
     * framework that has none, kotlin-test's library for the framework, and the Jupiter engine when
     * the walk from the rest and from the module's main and
     * provided declarations reaches a Jupiter API. A key the module declares itself is not added.
     * One the lock holds no row for (an engine whose framework main holds too old for it) is named
     * all the same, and leads nowhere.
     *
     * @param declared the package keys the module's {@code [java.test-dependencies]} and {@code
     *     [java.test-dev-dependencies]} stand for in the graph walked
     * @param classpath the package keys the module's other declarations on its test classpath
     *     ({@link #CLASSPATH_SCOPES}) stand for in the graph walked
     * @param siblings the package keys the workspace siblings the module depends on pass on to its
     *     test classpath; empty where {@code project} has them folded in, as the lock's solves do
     * @param reach the package keys the graph reaches from the given package keys
     */
    public static List<String> injectedKeys(
            JkBuild project,
            Set<String> declared,
            Set<String> classpath,
            Supplier<Set<String>> siblings,
            Function<Set<String>, Set<String>> reach) {
        Set<String> own = union(union(declared, classpath), siblings.get());
        boolean adds = addsJupiter(project, own, reach);
        Predicate<Row> wanted = row -> row.namedIn(project) || wants(row, own, reach);
        Set<String> start = walkStart(project, declared, adds, wanted, kotlinTest(project, own, adds, wanted, reach));
        List<String> keys = new ArrayList<>(start);
        keys.removeAll(declared);
        keys.removeAll(classpath);
        start.addAll(own);
        String engine = new Dependency(JupiterLine.ENGINE, LAUNCHER.version()).packageKey();
        if (gas(reach.apply(start)).contains(JupiterLine.API) && !own.contains(engine)) keys.add(engine);
        return keys;
    }

    /** The package keys of {@code project}'s declared test and test-dev dependencies. */
    public static Set<String> declaredTestKeys(JkBuild project) {
        return keysOf(project, Scope.TEST, Scope.TEST_DEV);
    }

    /**
     * The scopes besides test and test-dev a module's test classpath holds, as Maven's does: what
     * Surefire reads a Jupiter off as much as the test dependencies.
     */
    public static final List<Scope> CLASSPATH_SCOPES = List.of(Scope.EXPORT, Scope.MAIN, Scope.PROVIDED, Scope.RUNTIME);

    /** The package keys of {@code project}'s declared dependencies in {@link #CLASSPATH_SCOPES}. */
    public static Set<String> declaredClasspathKeys(JkBuild project) {
        return keysOf(project, CLASSPATH_SCOPES.toArray(Scope[]::new));
    }

    private static Set<String> keysOf(JkBuild project, Scope... scopes) {
        Set<String> keys = new LinkedHashSet<>();
        for (Scope scope : scopes) {
            for (Dependency d : project.dependencies().of(scope)) keys.add(d.packageKey());
        }
        return keys;
    }

    /**
     * Where the walk that asks whether the module reaches a Jupiter API starts: its declared test
     * roots plus every other root jk adds (launcher, Jupiter, framework engines, {@code kotlinTest}).
     */
    private static Set<String> walkStart(
            JkBuild project,
            Set<String> declared,
            boolean addsJupiter,
            Predicate<Row> wanted,
            @Nullable String kotlinTest) {
        Set<String> start = new LinkedHashSet<>(declared);
        start.add(LAUNCHER.packageKey());
        for (Dependency d : frameworkRoots(project, addsJupiter, wanted, LAUNCHER.version(), LAUNCHER.version())) {
            start.add(d.packageKey());
        }
        if (kotlinTest != null) start.add(new Dependency(kotlinTest, LAUNCHER.version()).packageKey());
        return start;
    }

    /**
     * Whether what {@code own} stands for, and not the module's own word for the framework ({@link
     * Row#namedIn}), calls for {@code row}'s engine: a sibling names the framework, or something brings
     * it. A JUnit 4 is enough wherever it comes from, as Surefire 3.6 adds Vintage for any on the test class
     * path: beside a Jupiter it may be a rule's (Testcontainers) or a suite's whose cases are JUnit 3's
     * (guava-testlib), and only the engine tells. A TestNG that a library brings beside a framework the
     * Platform runs as it is is the library's.
     */
    private static boolean wants(Row row, Set<String> own, Function<Set<String>, Set<String>> reach) {
        if (row.namedAmong(gas(own))) return true;
        Set<String> reached = gas(reach.apply(withoutLauncher(own)));
        return reached.contains(row.trigger()) && (row.platformLine() || Collections.disjoint(reached, ENGINED));
    }

    /**
     * The library of kotlin-test that holds {@code kotlin.test.Test} for the framework of {@code
     * project}'s tests, or null: for a module whose test dependencies declare {@code kotlin-test} and
     * bring none of the three. The Kotlin Gradle plugin adds it the same way, and Maven's metadata,
     * which jk reads, names none of them. Jupiter's where there is a Jupiter, else the one framework's that
     * needs an engine; none beside Kotest or another engine, whose tests are not annotated.
     */
    private static @Nullable String kotlinTest(
            JkBuild project,
            Set<String> own,
            boolean addsJupiter,
            Predicate<Row> wanted,
            Function<Set<String>, Set<String>> reach) {
        boolean declares = Stream.of(Scope.TEST, Scope.TEST_DEV)
                .flatMap(scope -> project.dependencies().of(scope).stream())
                .anyMatch(d -> d.module().equals(KOTLIN_TEST) && !d.isFile());
        if (!declares) return null;
        Set<String> reached = gas(reach.apply(withoutLauncher(own)));
        if (Stream.of(KOTLIN_TEST_JUPITER, KOTLIN_TEST_JUNIT4, KOTLIN_TEST_TESTNG)
                .anyMatch(reached::contains)) {
            return null;
        }
        if (addsJupiter || reached.contains(JupiterLine.API)) return KOTLIN_TEST_JUPITER;
        boolean engined = !Collections.disjoint(reached, ENGINED);
        return ROWS.stream()
                .filter(wanted.and(row -> !engined || row.namedIn(project) || row.namedAmong(gas(own))))
                .map(Row::kotlinTest)
                .findFirst()
                .orElse(null);
    }

    /**
     * The engines, beyond those the module's own declarations name, that what {@code own} stands for
     * calls for ({@link #wants}): what a member of a workspace needs of a solve that holds other members' frameworks.
     *
     * @param holds as for {@link #injectedRoots}, of the member
     */
    public static List<Dependency> reachedEngines(
            JkBuild project,
            Set<String> own,
            Function<Set<String>, Set<String>> reach,
            Function<String, @Nullable String> holds) {
        return ROWS.stream()
                .filter(row -> !row.namedIn(project) && wants(row, own, reach) && row.runs(holds.apply(row.trigger())))
                .map(Row::engine)
                .toList();
    }

    /** Whether {@code key} is a package jk adds that the tests themselves compile against: Jupiter, or kotlin-test's. */
    public static boolean testsOwn(String key) {
        if (!PackageId.isMavenPackageKey(key)) return false;
        String ga = PackageId.parse(key).ga();
        return ga.equals(JUPITER.module()) || ga.startsWith(KOTLIN_TEST + "-");
    }

    private static Set<String> withoutLauncher(Set<String> keys) {
        Set<String> start = new LinkedHashSet<>(keys);
        start.remove(LAUNCHER.packageKey());
        return start;
    }

    /**
     * Whether jk adds {@link #JUPITER} to {@code project}'s test graph: it declares no test
     * dependencies, or nothing it declares is or reaches a test framework ({@link #ENGINED}, TestNG,
     * a JUnit 4 it names). So
     * the first {@code jk add mockito-core --test} leaves a new module's tests as they were, and a
     * module that brings its own JUnit never meets a second one. A JUnit 4 that only comes with a
     * library (Testcontainers) does not say what the tests are written with: they may be either's. A
     * launcher the module declares runs tests and is no framework.
     *
     * @param own the package keys the declarations on the module's test classpath stand for in the
     *     graph walked
     * @param reach the package keys the graph reaches from the given package keys
     */
    public static boolean addsJupiter(JkBuild project, Set<String> own, Function<Set<String>, Set<String>> reach) {
        if (declaresNoTests(project)) return true;
        if (ROWS.stream().anyMatch(row -> row.namedIn(project))) return false;
        Set<String> named = gas(own);
        if (JUNIT4.namedAmong(named)) return false;
        Set<String> reached = gas(reach.apply(withoutLauncher(own)));
        return !reached.contains(TESTNG_GA) && Collections.disjoint(reached, ENGINED);
    }

    private static boolean declaresNoTests(JkBuild project) {
        return project.dependencies().of(Scope.TEST).isEmpty();
    }

    private static Set<String> union(Set<String> a, Set<String> b) {
        Set<String> out = new LinkedHashSet<>(a);
        out.addAll(b);
        return out;
    }

    /**
     * Jupiter at {@code jupiter} when {@code addsJupiter}, then the engine of each {@code wanted}
     * framework: a Platform-line engine at {@code line}, another at its own
     * selector. Refuses a declared exact framework pin below its engine's floor.
     */
    private static List<Dependency> frameworkRoots(
            JkBuild project,
            boolean addsJupiter,
            Predicate<Row> wanted,
            VersionSelector jupiter,
            VersionSelector line) {
        List<Dependency> roots = new ArrayList<>();
        if (addsJupiter) roots.add(new Dependency(JUPITER.module(), jupiter));
        for (Row row : ROWS) {
            Dependency declared = row.declaredIn(project);
            if (declared != null) row.checkFloor(declared);
            if (!wanted.test(row)) continue;
            roots.add(new Dependency(
                    row.engine().module(),
                    row.platformLine() ? line : row.engine().version()));
        }
        return roots;
    }

    private static VersionSelector exact(String version) {
        return VersionSelector.parse("=" + version);
    }

    /** The {@code group:artifact} of every Maven package key among {@code keys}. */
    private static Set<String> gas(Set<String> keys) {
        Set<String> gas = new HashSet<>();
        for (String key : keys) {
            if (PackageId.isMavenPackageKey(key)) gas.add(PackageId.parse(key).ga());
        }
        return gas;
    }

    /**
     * One framework the launcher needs an engine for.
     *
     * @param trigger the framework's {@code group:artifact}; declaring it in a scope on the test
     *     classpath injects {@code engine}
     * @param kotlinTest kotlin-test's library for the framework, which says as much
     * @param engine the Platform engine that runs the framework; with {@code platformLine} its
     *     selector is replaced by the declared Jupiter's line at injection, else it is the selector
     *     the lock solves
     * @param platformLine whether the engine is versioned with the JUnit Platform (Vintage) rather
     *     than on a line of its own (the TestNG engine)
     * @param floor the lowest framework version the engine accepts at runtime; an exact declared pin
     *     below it is refused at lock time
     * @param suggested the framework version the refusal and the importer point at
     */
    public record Row(
            String trigger,
            String kotlinTest,
            Dependency engine,
            boolean platformLine,
            String floor,
            String suggested) {

        /** Whether the module declares the framework, or kotlin-test's library for it, on its test classpath. */
        boolean namedIn(JkBuild project) {
            return declaredIn(project) != null || declared(project, kotlinTest) != null;
        }

        /** Whether the engine runs a framework held at {@code version}; null for one that nothing holds. */
        boolean runs(@Nullable String version) {
            return version == null || Versions.compare(version, floor) >= 0;
        }

        /** As {@link #namedIn}, of the declarations whose {@code group:artifact}s are {@code gas}. */
        boolean namedAmong(Set<String> gas) {
            return gas.contains(trigger) || gas.contains(kotlinTest);
        }

        /**
         * The module's own dependency on this row's framework, in a test scope or any other on the
         * test classpath (guava-testlib declares {@code junit:junit} as a main dependency, its
         * helpers being JUnit 4 code, and its own tests run on it, as under Surefire); null when
         * none.
         */
        @Nullable
        Dependency declaredIn(JkBuild project) {
            return declared(project, trigger);
        }

        private static @Nullable Dependency declared(JkBuild project, String module) {
            List<Scope> scopes = new ArrayList<>(List.of(Scope.TEST, Scope.TEST_DEV));
            scopes.addAll(CLASSPATH_SCOPES);
            for (Scope scope : scopes) {
                for (Dependency d : project.dependencies().of(scope)) {
                    if (d.module().equals(module) && !d.isFile()) return d;
                }
            }
            return null;
        }

        /**
         * Refuse an exact pin the engine would reject at discovery time; that failure names the
         * engine, not the fix, and surfaces only after a compile. A platform-managed row carries no
         * version of its own: it is judged once the platform table says which one it supplies
         * ({@link #checkManagedFloor}).
         */
        void checkFloor(Dependency declared) {
            if (declared.isPlatformManaged()) return;
            if (!(declared.version() instanceof VersionSelector.Exact exact)) return;
            if (Versions.compare(exact.version(), floor) >= 0) return;
            throw new IllegalArgumentException("[java.test-dependencies] "
                    + trigger
                    + " "
                    + exact.version()
                    + " is too old for "
                    + engine.module()
                    + "; raise it to "
                    + suggested);
        }

        /**
         * Refuse a platform-managed row whose BOM supplies a version below the floor; {@code
         * managed} is the platform table, {@code group:artifact -> version}. A framework the table
         * does not manage is left to the solve, which names the missing version itself.
         */
        void checkManagedFloor(Dependency declared, Map<String, String> managed) {
            if (!declared.isPlatformManaged()) return;
            String version = managed.get(trigger);
            if (version == null || Versions.compare(version, floor) >= 0) return;
            throw new IllegalArgumentException("[java.test-dependencies] "
                    + trigger
                    + " "
                    + version
                    + " from the BOM is too old for "
                    + engine.module()
                    + "; declare "
                    + trigger
                    + " "
                    + suggested);
        }
    }

    /**
     * JUnit 4 (and the JUnit 3 {@code TestCase} style the JUnit 4 jar still runs) via the Vintage
     * engine. Vintage refuses a JUnit older than 4.12; 4.13.2 is the last release of the line.
     */
    public static final Row JUNIT4 = new Row(
            "junit:junit",
            KOTLIN_TEST_JUNIT4,
            new Dependency("org.junit.vintage:junit-vintage-engine", VersionSelector.parse("latest")),
            true,
            "4.12",
            "4.13.2");

    /**
     * TestNG via the JUnit team's {@code testng-engine}, which is released on its own line and
     * runs TestNG 6.14.3 and every 7.x; {@code @Test} classes are discovered from the test
     * classes directory the way Jupiter's are, and a suite XML is not read.
     */
    public static final Row TESTNG = new Row(
            TESTNG_GA,
            KOTLIN_TEST_TESTNG,
            new Dependency("org.junit.support:testng-engine", VersionSelector.parse("latest")),
            false,
            "6.14.3",
            "7.12.0");

    /** Every framework the lock injects an engine for; a new framework is one more row. */
    public static final List<Row> ROWS = List.of(JUNIT4, TESTNG);

    /**
     * {@code group:artifact -> version} for every trigger the project pins exactly: the constraint
     * every edge onto that framework takes, so the injected engine's own edge cannot lift or fight
     * the declared pin. A platform-managed trigger pins nothing here — its BOM's version is already
     * in the table.
     */
    public static Map<String, String> declaredTriggerPins(JkBuild project) {
        Map<String, String> pins = new LinkedHashMap<>();
        for (Row row : ROWS) {
            Dependency declared = row.declaredIn(project);
            if (declared == null || declared.isPlatformManaged()) continue;
            if (declared.version() instanceof VersionSelector.Exact exact) pins.put(row.trigger(), exact.version());
        }
        return pins;
    }

    /**
     * Refuse every platform-managed trigger whose BOM supplies a version below its engine's floor;
     * {@code managed} is the platform table once every BOM has been read.
     */
    public static void checkManagedFloors(JkBuild project, Map<String, String> managed) {
        for (Row row : ROWS) {
            Dependency declared = row.declaredIn(project);
            if (declared != null) row.checkManagedFloor(declared, managed);
        }
    }
}
