// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.model;

import cc.jumpkick.host.Platform;
import java.time.LocalDate;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.TreeMap;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * Optional {@code [java.build]} block: order-only deps, test plugin jars, lint, debug info, Kotlin
 * plugins, KSP options, javac plugins, extra source roots, and per-module test worker pin —
 * never on a classpath or lockfile.
 */
public record BuildBlock(
        List<String> orderAfter,
        List<String> testPluginJars,
        boolean lint,
        /** {@code [java.build] debug}: the debug information every javac compile writes. Default {@link DebugInfo#FULL}. */
        DebugInfo debug,
        List<KotlinPluginDecl> kotlinPlugins,
        List<String> kspOptions,
        /** {@code [java.build] ksp-version}: the KSP2 release this module's round runs; {@code null} is jk's default. */
        @Nullable String kspVersion,
        /** {@code [java.javac]}: the javac plugins compile-main and compile-test invoke, and verbatim args. */
        JavacConfig javac,
        List<String> extraSrc,
        /**
         * {@code [java.build] generated-src}: the {@link #extraSrc} roots whose files a tool writes and
         * the repository commits (generated sources). They compile like any other root, and are
         * never formatted.
         */
        List<String> generatedSrc,
        /**
         * {@code [java.test] extra-src}: extra module-relative source roots (or single files) compiled
         * with the test tier into test classes. The test-scoped twin of {@code extraSrc}. Use
         * {@link #fixtures} for a sibling-consumed helper source set.
         */
        List<String> testExtraSrc,
        /**
         * {@code [java.test] fixtures}: module-relative source root compiled by
         * {@code compile-test-fixtures} into a directory that is never an artifact. {@code null}
         * leaves it to the convention: {@code src/fixtures} when it is there. Boolean {@code true}
         * in the manifest stores {@link #DEFAULT_FIXTURES}, {@code false} {@link #NO_FIXTURES}.
         */
        @Nullable String fixtures,
        /** {@code [test] workers}: {@code null} = inherit CLI/auto; {@code 0} = auto; {@code 1} = serial. */
        @Nullable Integer testWorkers,
        /**
         * {@code [test] serial-tags}: class-level JUnit tags whose classes never share the
         * sharded worker pool — they run in a single trailing worker while untagged classes
         * shard across {@code workers}. Lets a module keep {@code workers = 0} for its unit
         * tier while its nested-engine/integration classes stay serial.
         */
        List<String> testSerialTags,
        /**
         * {@code [java.test] exclude-classes}: class patterns, in {@code --class} syntax, that no suite
         * runs; an excluded class takes its nested classes with it.
         */
        List<String> testExcludeClasses,
        /**
         * {@code [java.test] exclude-src}: globs over a test source's path under its source root; a
         * matching file is not compiled.
         */
        List<String> testExcludeSrc,
        /**
         * {@code [java.test] exclude-dependencies}: {@code group:artifact} coordinates left off the test
         * runtime classpath, whether declared or reached transitively; compile-test still sees them.
         */
        List<String> testExcludeDependencies,
        /**
         * {@code [test.suites.<name>]}: suites selected by class pattern over the default suite's
         * compiled classes, in manifest order. The default suite leaves every class a suite's
         * {@code classes} match to that suite.
         */
        Map<String, DeclaredSuite> testSuites,
        /**
         * {@code [java.test] assertions}: whether every forked test JVM runs with {@code -ea}, as
         * Surefire's and Gradle's do. Default {@code true}; {@code false} runs the suite with Java
         * and Kotlin {@code assert} statements disabled.
         */
        boolean testAssertions,
        /**
         * {@code [java.test] failure-snapshot}: whether a failed test's report carries the arguments and
         * locals at the frame that threw and the project frames above it, read through a debugger
         * the test JVM attaches to itself. Default {@code false}.
         */
        boolean testFailureSnapshot,
        /**
         * {@code [test] coverage}: whether every test run of this module is a coverage run —
         * the JaCoCo agent on each forked test JVM and the module's report written — without
         * {@code --coverage} on the command line. Default {@code false}.
         */
        boolean testCoverage,
        /**
         * {@code [test] network = "allowed"}: a suite that reaches past this host keeps its green
         * marker, its author vouching that what it reaches does not change its outcome. Default
         * {@code false}: such a suite runs on every build.
         */
        boolean testNetworkAllowed,
        /** {@code [test] failures}: whether a test failure fails the run. Default {@link TestFailureMode#FAIL}. */
        TestFailureMode testFailures,
        /**
         * {@code [test] fast-method-budget}: the wall, in milliseconds, a fast-tier test method may
         * take before the run warns about it; 0 means no budget.
         */
        long testFastMethodBudgetMs,
        /**
         * {@code [test] idle-timeout}: how long, in milliseconds, a test JVM may go without printing
         * a line (every test start and finish prints one) before it is taken for hung and killed;
         * 0 means jk's default.
         */
        long testIdleTimeoutMs,
        /**
         * {@code [test] cache}: which classes a run may leave out. Default {@link TestCache#CLASS}.
         */
        TestCache testCache,
        /**
         * {@code [java.resolve] platform}: how BOM managed pins constrain the graph. Default
         * {@link PlatformPolicy#ENFORCED}.
         */
        PlatformPolicy platformPolicy,
        /**
         * {@code [java.resolve] unmapped}: how bare fills for GAs the platform does NOT manage are
         * constrained. Default {@link UnmappedPolicy#MEDIATE}.
         */
        UnmappedPolicy unmappedPolicy,
        /**
         * {@code [java.resolve] pom-repositories}: whether repositories a dependency's POM declares are
         * consulted. Default {@link PomRepositoriesPolicy#USE}.
         */
        PomRepositoriesPolicy pomRepositories,
        /**
         * {@code [java.resolve] lock-platforms}: the platforms a lock covers, each holding its own row of a
         * dependency whose classifier names the platform. Default {@link Platform#ALL}.
         */
        List<Platform> lockPlatforms,
        /**
         * {@code [test] env} — what every forked test JVM's environment gets, in the order the
         * manifest lists it. Test-scoped like {@code testPluginJars}, hence its home here.
         *
         * <p>A list rather than a map because the two things a module says about the environment
         * are different statements — {@link EnvDecl.Forward} names a variable it wants if the
         * caller has one, {@link EnvDecl.Set} states a value outright — and because order is
         * then a rule the manifest can express instead of one a reader has to memorise: later
         * wins, top to bottom.
         */
        List<EnvDecl> testEnv,
        /**
         * {@code [test] tools} — the external executables the suite shells out to ({@code node},
         * {@code git}, {@code protoc}), by the name the tests invoke them under. Each one's
         * identity — where it resolves on the PATH the test JVM gets, and what its
         * {@code --version} says — is a run-tests input, so upgrading the tool re-runs the tests
         * that depend on it. Test-scoped like {@code testEnv}, hence its home here.
         */
        List<String> testTools,
        /**
         * {@code [java.test] jvm-args} and {@code [java.test] system-properties} — what every forked
         * test JVM's command line carries beyond jk's own tuning. Test-scoped like {@code
         * testEnv}, hence its home here.
         */
        TestJvm testJvm,
        /**
         * {@code [dev.sidecars]} — processes {@code jk dev} runs beside the application (a
         * frontend dev server, a docs server), in manifest order. Dev-only: {@code jk run},
         * {@code jk build}, and {@code jk test} never read it, and nothing here enters an action
         * key. Not a build input, like {@code [test]}, hence its home here.
         */
        List<Sidecar> devSidecars,
        /**
         * {@code [dev] ready} / {@code ready-pattern} / {@code ready-timeout} — the probe that
         * says the application itself is listening under {@code jk dev}; null means none, and
         * the app counts as ready once forked. Dev-only, like {@code devSidecars}.
         */
        @Nullable DevReady devReady,
        /**
         * {@code [run] log} — a file the application writes its own log to, relative to the module,
         * which the MCP {@code run} tool tails beside the app's stdout and stderr; null for none.
         */
        @Nullable String runLog,
        /**
         * {@code [audit] ignore} — advisories {@code jk audit} reports but does not gate on,
         * each with its reason and an optional expiry date. Read by the audit alone; never an
         * action-key input.
         */
        List<AuditIgnore> auditIgnores,
        /**
         * {@code [env]} — what this module's workers may take from the environment beyond the
         * allow-list, and whether they inherit all of it. Per module, like {@code [test]}.
         */
        EnvConfig env,
        /**
         * {@code [java.build-info]} — the git build-info resources the module's jar carries. {@code
         * null} when the table is absent: nothing is written.
         */
        @Nullable BuildInfo buildInfo,
        /** {@code [java.dokka]} — Dokka's version and output format for a Kotlin or mixed module's javadoc jar. */
        Dokka dokka,
        /**
         * {@code [java.multi-release]} — the extra source sets compiled at a newer release into the jar's
         * {@code META-INF/versions/<N>/}, in ascending release order. Empty for an ordinary jar.
         */
        List<ReleaseSources> multiRelease,
        /** {@code [java.war]} — the web archive the module packages beside its jar; {@code null} for none. */
        @Nullable War war,
        /** {@code [java.node]} as written; {@code null} when the table is absent. */
        @Nullable NodeTable node,
        /** {@code [java.resources]}: extra and filtered resource roots; {@link Resources#EMPTY} when absent. */
        Resources resources,
        /** {@code [java.nullness]} as written; {@code null} when the table is absent. */
        @Nullable NullnessConfig nullness,
        /** {@code [java.jlink]} — the custom runtime image the module packages; {@code null} for none. */
        @Nullable Jlink jlink,
        /**
         * {@code [java.build] module-services}: whether the {@code module-services} step writes a
         * {@code META-INF/services/<service>} file into the classes tree for every {@code provides}
         * the compiled {@code module-info} declares, so a {@code ServiceLoader} on a class path or a
         * processor path finds what the module path would. Default {@code false}.
         */
        boolean moduleServices,
        /**
         * {@code [java.build] cache-heavy-outputs}: whether this module's heavy outputs (a native image,
         * a fat jar, a jlink image) may enter the cache at all, under the machine's {@code [cache]
         * heavy-ttl}. {@code false} keeps them where they were built. A project can only turn this
         * off; the window is the machine's. Default {@code true}.
         */
        boolean cacheHeavyOutputs,
        /**
         * {@code [java.test] include-classes}, {@code nested-classes} and {@code on-jar}: which compiled
         * test classes the default suite looks at, and whether the tests read the module's jar in
         * place of its classes. {@link TestScan#DEFAULT} when none is set.
         */
        TestScan testScan,
        /**
         * {@code [java.jar] exclude}: globs over entry names (paths under the classes root, {@code /}
         * separated) the module's jar leaves out; the classes tree keeps them.
         */
        List<String> jarExclude,
        /**
         * {@code [java.build] include-src} and {@code exclude-src}, {@code [java.test] include-src}: which
         * sources under the main and test roots compile, as a compiler's own source includes and
         * excludes declare them. {@link SourceGlobs#DEFAULT} when none is set; {@code [test]
         * exclude-src} stays {@link #testExcludeSrc}.
         */
        SourceGlobs sourceGlobs,
        /**
         * {@code [java.test] jdk}: the Java line the tests run on, as a soft request (the nearest installed
         * JDK at or above it), in place of the {@code jdk} table's version, which is then the
         * compile's alone — Surefire's {@code jdkToolchain} beside a {@code <toolchains>} JDK. Empty
         * when unset.
         */
        String testJdk) {

    /** Default {@code [java.test] fixtures = true} root — {@code src/fixtures/java}. */
    public static final String DEFAULT_FIXTURES = "src/fixtures/java";

    /** What {@code [java.test] fixtures = false} stores: the module has none, whatever lies in {@code src/fixtures}. */
    public static final String NO_FIXTURES = "";

    public static final BuildBlock EMPTY = new BuildBlock(
            List.of(),
            List.of(),
            true,
            DebugInfo.FULL,
            List.of(),
            List.of(),
            null,
            JavacConfig.EMPTY,
            List.of(),
            List.of(),
            List.of(),
            null,
            null,
            List.of(),
            List.of(),
            List.of(),
            List.of(),
            Map.of(),
            true,
            false,
            false,
            false,
            TestFailureMode.FAIL,
            0,
            0,
            TestCache.CLASS,
            PlatformPolicy.ENFORCED,
            UnmappedPolicy.MEDIATE,
            PomRepositoriesPolicy.USE,
            Platform.ALL,
            List.of(),
            List.of(),
            TestJvm.EMPTY,
            List.of(),
            null,
            null,
            List.of(),
            EnvConfig.EMPTY,
            null,
            Dokka.DEFAULT,
            List.of(),
            null,
            null,
            Resources.EMPTY,
            null,
            null,
            false,
            true,
            TestScan.DEFAULT,
            List.of(),
            SourceGlobs.DEFAULT,
            "");

    public BuildBlock {
        testJdk = testJdk == null ? "" : testJdk.strip();
        sourceGlobs = sourceGlobs == null ? SourceGlobs.DEFAULT : sourceGlobs;
        testScan = testScan == null ? TestScan.DEFAULT : testScan;
        jarExclude = jarExclude == null ? List.of() : List.copyOf(jarExclude);
        resources = resources == null ? Resources.EMPTY : resources;
        orderAfter = orderAfter == null ? List.of() : List.copyOf(orderAfter);
        testPluginJars = testPluginJars == null ? List.of() : List.copyOf(testPluginJars);
        debug = debug == null ? DebugInfo.FULL : debug;
        kotlinPlugins = kotlinPlugins == null ? List.of() : List.copyOf(kotlinPlugins);
        kspOptions = kspOptions == null ? List.of() : List.copyOf(kspOptions);
        javac = javac == null ? JavacConfig.EMPTY : javac;
        testFailures = testFailures == null ? TestFailureMode.FAIL : testFailures;
        testCache = testCache == null ? TestCache.CLASS : testCache;
        if (testFastMethodBudgetMs < 0) testFastMethodBudgetMs = 0;
        if (testIdleTimeoutMs < 0) testIdleTimeoutMs = 0;
        extraSrc = extraSrc == null ? List.of() : List.copyOf(new LinkedHashSet<>(extraSrc));
        generatedSrc = generatedSrc == null ? List.of() : List.copyOf(new LinkedHashSet<>(generatedSrc));
        testExtraSrc = testExtraSrc == null ? List.of() : List.copyOf(testExtraSrc);
        if (testWorkers != null && testWorkers < 0) testWorkers = 0;
        testSerialTags = testSerialTags == null ? List.of() : List.copyOf(testSerialTags);
        testExcludeClasses = testExcludeClasses == null ? List.of() : List.copyOf(testExcludeClasses);
        testExcludeSrc = testExcludeSrc == null ? List.of() : List.copyOf(testExcludeSrc);
        testExcludeDependencies = testExcludeDependencies == null ? List.of() : List.copyOf(testExcludeDependencies);
        testSuites = suiteClasses(testSuites);
        platformPolicy = platformPolicy == null ? PlatformPolicy.ENFORCED : platformPolicy;
        unmappedPolicy = unmappedPolicy == null ? UnmappedPolicy.MEDIATE : unmappedPolicy;
        pomRepositories = pomRepositories == null ? PomRepositoriesPolicy.USE : pomRepositories;
        lockPlatforms = lockPlatforms == null || lockPlatforms.isEmpty() ? Platform.ALL : List.copyOf(lockPlatforms);
        testEnv = testEnv == null ? List.of() : List.copyOf(testEnv);
        testTools = testTools == null ? List.of() : List.copyOf(testTools);
        testJvm = testJvm == null ? TestJvm.EMPTY : testJvm;
        devSidecars = devSidecars == null ? List.of() : List.copyOf(devSidecars);
        auditIgnores = auditIgnores == null ? List.of() : List.copyOf(auditIgnores);
        env = env == null ? EnvConfig.EMPTY : env;
        dokka = dokka == null ? Dokka.DEFAULT : dokka;
        multiRelease = multiRelease == null
                ? List.of()
                : multiRelease.stream()
                        .sorted(Comparator.comparingInt(ReleaseSources::release))
                        .toList();
    }

    /**
     * What every forked test JVM's environment is declared to get, in precedence order: the
     * {@code [env]} table for every worker of the module, then {@code [test] env} on top.
     */
    public List<EnvDecl> testEnvDecls() {
        List<EnvDecl> module = env.decls();
        if (module.isEmpty()) return testEnv;
        List<EnvDecl> all = new ArrayList<>(module);
        all.addAll(testEnv);
        return List.copyOf(all);
    }

    /** Append {@code dirs} to {@code extra-src} (variant fold point). */
    public BuildBlock withExtraSrc(List<String> dirs) {
        if (dirs.isEmpty()) return this;
        var all = new ArrayList<>(extraSrc);
        all.addAll(dirs);
        return with(f -> f.extraSrc = all);
    }

    /** Append {@code dirs} to {@code [java.test] extra-src}. */
    public BuildBlock withTestExtraSrc(List<String> dirs) {
        if (dirs.isEmpty()) return this;
        var all = new ArrayList<>(testExtraSrc);
        all.addAll(dirs);
        return with(f -> f.testExtraSrc = all);
    }

    public BuildBlock withPlatformPolicy(PlatformPolicy policy) {
        return with(f -> f.platformPolicy = policy == null ? PlatformPolicy.ENFORCED : policy);
    }

    /** The same block with {@code [[java.kotlin-plugins]]} set. */
    public BuildBlock withKotlinPlugins(List<KotlinPluginDecl> plugins) {
        return with(f -> f.kotlinPlugins = plugins);
    }

    /** The same block with {@code [java.test] fixtures} set to {@code root}; {@code null} writes no key. */
    public BuildBlock withFixtures(@Nullable String root) {
        return with(f -> f.fixtures = root);
    }

    /** The same block with {@code [java.test] exclude-classes} set. */
    public BuildBlock withTestExcludeClasses(List<String> patterns) {
        return with(f -> f.testExcludeClasses = patterns);
    }

    /** The same block with {@code [java.test] include-classes}, {@code nested-classes} and {@code on-jar} set. */
    public BuildBlock withTestScan(TestScan scan) {
        return with(f -> f.testScan = scan);
    }

    /** The same block with {@code [java.build] include-src}, {@code exclude-src} and {@code [java.test] include-src} set. */
    public BuildBlock withSourceGlobs(SourceGlobs globs) {
        return with(f -> f.sourceGlobs = globs);
    }

    /**
     * The sources a module's compiles take from their roots, beyond every source there: globs over
     * a source's path under the root it was found in ({@code **}{@code /} also matching at the
     * root), as maven-compiler-plugin's {@code <includes>}, {@code <excludes>} and {@code
     * <testIncludes>} spell them. An include narrows a compile to the sources it matches; an
     * exclude removes sources after that.
     *
     * @param include main source globs; empty for every source
     * @param exclude main source globs that are not compiled
     * @param testInclude test source globs; empty for every source
     */
    public record SourceGlobs(List<String> include, List<String> exclude, List<String> testInclude) {
        public static final SourceGlobs DEFAULT = new SourceGlobs(List.of(), List.of(), List.of());

        public SourceGlobs {
            include = include == null ? List.of() : List.copyOf(include);
            exclude = exclude == null ? List.of() : List.copyOf(exclude);
            testInclude = testInclude == null ? List.of() : List.copyOf(testInclude);
        }

        public boolean isDefault() {
            return include.isEmpty() && exclude.isEmpty() && testInclude.isEmpty();
        }
    }

    /** The same block with {@code [java.jar] exclude} set. */
    public BuildBlock withJarExclude(List<String> globs) {
        return with(f -> f.jarExclude = globs);
    }

    /**
     * Which compiled test classes a module's tests are, beyond jk's defaults, and what they run
     * against: as Surefire's {@code <includes>} and its default exclude of nested classes, and as
     * Gradle's test task {@code include} patterns and its test runtime classpath, declare them.
     *
     * @param includeClasses class patterns ({@code --class} syntax, or {@code regex:} over the
     *     binary name) the default suite's classes must match; empty for every class
     * @param nestedClasses whether a nested class an engine reports as a class of its own runs (as
     *     under Surefire with {@code <excludes>} of its own, which drop its default {@code **}{@code
     *     /*$*}); by default jk leaves them out, as Surefire and Gradle do
     * @param onJar whether the tests read the module's jar in place of its classes tree (Gradle's
     *     test runtime classpath with {@code java-test-fixtures}: the project's own jar)
     */
    public record TestScan(List<String> includeClasses, boolean nestedClasses, boolean onJar) {
        public static final TestScan DEFAULT = new TestScan(List.of(), false, false);

        public TestScan {
            includeClasses = includeClasses == null ? List.of() : List.copyOf(includeClasses);
        }

        public boolean isDefault() {
            return includeClasses.isEmpty() && !nestedClasses && !onJar;
        }
    }

    /** The same block with {@code [java.test] jdk} set: the tests' Java line ({@code ""} unsets it). */
    public BuildBlock withTestJdk(String line) {
        return with(f -> f.testJdk = line);
    }

    /** The same block with {@code [java.test] exclude-src} set. */
    public BuildBlock withTestExcludeSrc(List<String> globs) {
        return with(f -> f.testExcludeSrc = globs);
    }

    /** The same block with {@code [java.test] exclude-dependencies} set. */
    public BuildBlock withTestExcludeDependencies(List<String> coordinates) {
        return with(f -> f.testExcludeDependencies = coordinates);
    }

    /**
     * The suites a module runs beyond its directory suites: its {@code [test.suites.<name>]} tables
     * ({@link #testSuites}, as written) with the built-in {@code integration} suite
     * ({@link DeclaredSuite#withConvention}). Everything that selects, compiles or stamps tests reads
     * this; only the manifest's own round trip reads {@link #testSuites}.
     */
    public Map<String, DeclaredSuite> runSuites() {
        return DeclaredSuite.withConvention(testSuites);
    }

    /**
     * Whether the module routes test tiers: one of its {@code [test.suites.<name>]} tables (its own
     * or, once inherited, its workspace root's) claims tests by tag.
     */
    public boolean routesTiers() {
        return testSuites.values().stream().anyMatch(suite -> !suite.tags().isEmpty());
    }

    /** The same block with its {@code [test.suites.<name>]} declared suites set. */
    public BuildBlock withTestSuites(Map<String, DeclaredSuite> suites) {
        return with(f -> f.testSuites = suites);
    }

    /** An unmodifiable copy that keeps the manifest's suite order. */
    private static Map<String, DeclaredSuite> suiteClasses(@Nullable Map<String, DeclaredSuite> suites) {
        if (suites == null || suites.isEmpty()) return Map.of();
        return Collections.unmodifiableMap(new LinkedHashMap<>(suites));
    }

    /** True when {@code [java.test] exclude-dependencies} names {@code group:artifact}. */
    public boolean testExcludesDependency(String group, String artifact) {
        return testExcludeDependencies.contains(group + ":" + artifact);
    }

    /** The same block with {@code [test] env} set. */
    public BuildBlock withTestEnv(List<EnvDecl> decls) {
        return with(f -> f.testEnv = decls);
    }

    /** The same block with {@code [test] tools} set. */
    public BuildBlock withTestTools(List<String> tools) {
        return with(f -> f.testTools = tools);
    }

    /** The same block with {@code [java.test] jvm-args} / {@code system-properties} set. */
    public BuildBlock withTestFailures(TestFailureMode failures) {
        return with(f -> f.testFailures = failures);
    }

    public BuildBlock withTestJvm(TestJvm jvm) {
        return with(f -> f.testJvm = jvm);
    }

    /** The same block with {@code [dev.sidecars]} set. */
    public BuildBlock withDevSidecars(List<Sidecar> sidecars) {
        return with(f -> f.devSidecars = sidecars);
    }

    /** The same block with the {@code [dev]} probe of the application set. */
    public BuildBlock withDevReady(@Nullable DevReady ready) {
        return with(f -> f.devReady = ready);
    }

    /** The same block with {@code [run] log} set. */
    public BuildBlock withRunLog(@Nullable String log) {
        return with(f -> f.runLog = log);
    }

    /** The same block with {@code [java.javac]} set. */
    public BuildBlock withJavac(JavacConfig config) {
        return with(f -> f.javac = config);
    }

    /** The same block with {@code [env]} set. */
    public BuildBlock withEnv(EnvConfig config) {
        return with(f -> f.env = config);
    }

    /** The same block with {@code [audit] ignore} set. */
    public BuildBlock withAuditIgnores(List<AuditIgnore> ignores) {
        return with(f -> f.auditIgnores = ignores);
    }

    /** The same block with the {@code [java.build-info]} table set. */
    public BuildBlock withBuildInfo(@Nullable BuildInfo info) {
        return with(f -> f.buildInfo = info);
    }

    /** The same block with {@code [java.build] module-services} set. */
    public BuildBlock withModuleServices(boolean on) {
        return with(f -> f.moduleServices = on);
    }

    /** The same block with the {@code [java.multi-release]} table set. */
    public BuildBlock withMultiRelease(List<ReleaseSources> releases) {
        return with(f -> f.multiRelease = releases);
    }

    /** True when the module packages a multi-release jar. */
    public boolean isMultiRelease() {
        return !multiRelease.isEmpty();
    }

    /** The same block with the {@code [java.node]} table set. */
    public BuildBlock withNode(@Nullable NodeTable node) {
        return with(f -> f.node = node);
    }

    /** The same block with the {@code [java.nullness]} table set. */
    public BuildBlock withNullness(@Nullable NullnessConfig nullness) {
        return with(f -> f.nullness = nullness);
    }

    /** The same block with the {@code [java.resources]} table set. */
    public BuildBlock withResources(Resources resources) {
        return with(f -> f.resources = resources);
    }

    /** The same block with the {@code [java.war]} table set. */
    public BuildBlock withWar(@Nullable War war) {
        return with(f -> f.war = war);
    }

    /** The same block with the {@code [java.jlink]} table set. */
    public BuildBlock withJlink(@Nullable Jlink jlink) {
        return with(f -> f.jlink = jlink);
    }

    /** The same block with the {@code [java.dokka]} table set. */
    public BuildBlock withDokka(Dokka dokka) {
        return with(f -> f.dokka = dokka);
    }

    /** One component changed, the rest copied — the one spelling of the copy every {@code with*} shares. */
    private BuildBlock with(Consumer<BuildFields> change) {
        return BuildFields.with(this, change);
    }

    /**
     * Effective test-worker request for this module: a positive module pin wins (hermetic
     * opt-out); otherwise the request's value — the build's resolved auto share, or {@code 0}
     * for a single-project build's own auto. A pin of {@code 0} is the same as no pin: it says
     * "auto", and auto is the share, not the whole machine — a module must not escape the
     * budget the rest of the build is sharing by spelling the default out loud.
     */
    public int effectiveTestWorkers(int cliOrGlobal) {
        if (testWorkers != null && testWorkers > 0) return testWorkers;
        return Math.max(0, cliOrGlobal);
    }

    /**
     * {@code [java.dokka]}: how a Kotlin or mixed module's javadoc jar is documented. Dokka runs at
     * {@code version} — the manifest's selector, a pin by default — and writes {@code format}:
     * javadoc-shaped HTML, which is what Maven Central's javadoc jar convention expects, or Dokka's
     * own HTML. A pure Java module never reads this table.
     */
    public record Dokka(VersionSelector version, Format format) {

        /** The output Dokka writes into the javadoc jar. */
        public enum Format {
            JAVADOC,
            HTML;

            public String wireName() {
                return name().toLowerCase(Locale.ROOT);
            }

            /** Parse {@code javadoc} / {@code html} (case-insensitive). */
            public static Format parse(String raw) {
                return switch (raw.trim().toLowerCase(Locale.ROOT)) {
                    case "javadoc" -> JAVADOC;
                    case "html" -> HTML;
                    default ->
                        throw new IllegalArgumentException("unknown dokka format `" + raw + "` (want javadoc or html)");
                };
            }
        }

        /** The Dokka release a module gets when the table names none. */
        public static final String DEFAULT_VERSION = "2.3.1";

        /** The table at its defaults: {@link #DEFAULT_VERSION}, javadoc format. */
        public static final Dokka DEFAULT =
                new Dokka(new VersionSelector.Exact(DEFAULT_VERSION, DEFAULT_VERSION), Format.JAVADOC);

        public Dokka {
            Objects.requireNonNull(version, "version");
            Objects.requireNonNull(format, "format");
        }

        public boolean isDefault() {
            return equals(DEFAULT);
        }
    }

    /**
     * {@code [java.build-info]}: the module's jar carries {@code git.properties} — the keys Spring Boot's
     * {@code GitProperties} and the git-commit-id plugins' consumers read — and, when the module is
     * a Spring Boot application, {@code META-INF/build-info.properties} with Boot's {@code build.*}
     * keys. Both are written into the classes tree as cached resources, so every jar shape (thin,
     * fat, Boot) carries them.
     *
     * @param file the resource path of the git properties file inside the jar, default {@code
     *     git.properties}
     * @param buildTime {@code time = "build"}: the {@code git.build.time} and {@code build.time}
     *     keys read the wall clock at build time, so every build regenerates the file and
     *     repackages the jar. The default reads the commit time, which keeps one commit's builds
     *     byte-identical.
     */
    public record BuildInfo(String file, boolean buildTime) {

        public static final String DEFAULT_FILE = "git.properties";

        /** The table with every key at its default. */
        public static final BuildInfo DEFAULT = new BuildInfo(DEFAULT_FILE, false);

        public BuildInfo {
            file = file == null || file.isBlank() ? DEFAULT_FILE : file;
        }
    }

    /**
     * {@code [java.resources]}: resource roots beyond the layout's ({@code dirs}, copied as written), roots
     * whose files are expanded while copied ({@code filtered}; a layout root may be listed), the same
     * two for the test classpath, the values {@code ${name}} and {@code @name@} expand to, and the
     * {@code source-templates} expanded into Java sources the main compile takes, and the main
     * classes copied in as resources under other names ({@code from-classes}). Paths are
     * module-relative.
     */
    public record Resources(
            List<String> dirs,
            List<String> filtered,
            List<String> testDirs,
            List<String> testFiltered,
            Map<String, String> properties,
            List<String> delimiters,
            List<SourceTemplate> sourceTemplates,
            List<ClassResource> fromClasses) {

        /** Maven's default delimiters: {@code ${name}} and {@code @name@}. */
        public static final List<String> DEFAULT_DELIMITERS = List.of("${*}", "@");

        public static final Resources EMPTY =
                new Resources(List.of(), List.of(), List.of(), List.of(), Map.of(), DEFAULT_DELIMITERS);

        public Resources {
            dirs = dirs == null ? List.of() : List.copyOf(dirs);
            filtered = filtered == null ? List.of() : List.copyOf(filtered);
            testDirs = testDirs == null ? List.of() : List.copyOf(testDirs);
            testFiltered = testFiltered == null ? List.of() : List.copyOf(testFiltered);
            properties = properties == null ? Map.of() : Collections.unmodifiableMap(new TreeMap<>(properties));
            delimiters = delimiters == null ? DEFAULT_DELIMITERS : List.copyOf(delimiters);
            sourceTemplates = sourceTemplates == null ? List.of() : List.copyOf(sourceTemplates);
            fromClasses = fromClasses == null ? List.of() : List.copyOf(fromClasses);
        }

        /** The table without class resources. */
        public Resources(
                List<String> dirs,
                List<String> filtered,
                List<String> testDirs,
                List<String> testFiltered,
                Map<String, String> properties,
                List<String> delimiters,
                List<SourceTemplate> sourceTemplates) {
            this(dirs, filtered, testDirs, testFiltered, properties, delimiters, sourceTemplates, List.of());
        }

        /** The table without source templates. */
        public Resources(
                List<String> dirs,
                List<String> filtered,
                List<String> testDirs,
                List<String> testFiltered,
                Map<String, String> properties,
                List<String> delimiters) {
            this(dirs, filtered, testDirs, testFiltered, properties, delimiters, List.of());
        }

        /** This table with {@code templates} as its source templates. */
        public Resources withSourceTemplates(List<SourceTemplate> templates) {
            return new Resources(
                    dirs, filtered, testDirs, testFiltered, properties, delimiters, templates, fromClasses);
        }

        /** This table with {@code copies} as its class resources. */
        public Resources withFromClasses(List<ClassResource> copies) {
            return new Resources(
                    dirs, filtered, testDirs, testFiltered, properties, delimiters, sourceTemplates, copies);
        }

        public boolean isEmpty() {
            return dirs.isEmpty()
                    && filtered.isEmpty()
                    && testDirs.isEmpty()
                    && testFiltered.isEmpty()
                    && properties.isEmpty()
                    && delimiters.equals(DEFAULT_DELIMITERS)
                    && sourceTemplates.isEmpty()
                    && fromClasses.isEmpty();
        }
    }

    /**
     * One {@code [java.resources] from-classes} entry: a file the main compile wrote ({@code from},
     * below the classes, {@code org/acme/Dispatcher.class}) copied to {@code to} below them, as a
     * resource (Mockito's {@code inject-MockMethodDispatcher.raw}, which a Gradle {@code Copy} task
     * renames from the compiled class). A generation step after the compile; the class stays.
     */
    public record ClassResource(String from, String to) {
        public ClassResource {
            Objects.requireNonNull(from, "from");
            Objects.requireNonNull(to, "to");
        }
    }

    /**
     * One {@code [java.resources] source-templates} entry: Maven's source templating (the
     * templating-maven-plugin's {@code filter-sources}, a replacer execution writing a {@code .java}
     * from a {@code .java.in}) as a generation step ahead of the main compile. Without {@code to},
     * {@code from} is a directory whose every file lands at its path below the generated root; with
     * it, {@code from} is one file and {@code to} its path there. A template's text is expanded as
     * a filtered resource is ({@code ${name}}, {@code @name@}, the module's values and delimiters),
     * or, when {@code replace} is given, each of its tokens is replaced literally by its value (the
     * value itself expanded, so {@code ${project.version}} follows the manifest) and nothing else.
     */
    public record SourceTemplate(String from, @Nullable String to, Map<String, String> replace) {
        public SourceTemplate {
            Objects.requireNonNull(from, "from");
            replace = replace == null ? Map.of() : Collections.unmodifiableMap(new LinkedHashMap<>(replace));
        }
    }

    /**
     * {@code [java.war]}: a web archive of the module's classes in {@code WEB-INF/classes}, its runtime
     * dependencies (not {@code provided} ones) in {@code WEB-INF/lib}, and the {@code webapp}
     * directory's files at its root, written exploded to {@code target/<file name>/} and archived to
     * {@code target/<file name>.war}.
     *
     * @param name the file name without {@code .war}, Maven's {@code finalName}; {@code null} is
     *     {@code <name>-<version>}
     * @param webapp the module-relative directory of the web resources, default {@value
     *     #DEFAULT_WEBAPP}
     */
    public record War(@Nullable String name, String webapp) {

        public static final String DEFAULT_WEBAPP = "src/main/webapp";

        public War {
            if (name != null && name.isBlank()) name = null;
            webapp = webapp == null || webapp.isBlank() ? DEFAULT_WEBAPP : webapp;
        }
    }

    /**
     * One {@code [audit] ignore} entry: the advisory {@code id} ({@code GHSA-…}, {@code CVE-…}) the
     * audit reports without gating on, why, and — when {@code until} is set — the last day that
     * holds. From the day after, the entry is expired: the finding gates again and the report says
     * so.
     */
    public record AuditIgnore(
            String id, String reason, @Nullable LocalDate until) {
        /** True once {@code today} is past {@code until}; an entry without a date never expires. */
        public boolean expiredOn(LocalDate today) {
            return until != null && today.isAfter(until);
        }
    }

    /**
     * {@code [[java.kotlin-plugins]]} entry: {@code group:artifact[:version]} (omit version to match
     * the project Kotlin version); {@code id} defaults to the artifact name.
     */
    public record KotlinPluginDecl(String id, String coordinate, List<String> options) {
        public KotlinPluginDecl {
            Objects.requireNonNull(coordinate, "coordinate");
            options = options == null ? List.of() : List.copyOf(options);
        }
    }
}
