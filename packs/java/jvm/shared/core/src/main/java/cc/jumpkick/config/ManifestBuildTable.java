// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.config;

import static cc.jumpkick.config.TomlTableReader.optionalArray;
import static cc.jumpkick.config.TomlTableReader.optionalBool;
import static cc.jumpkick.config.TomlTableReader.rejectUnknownKeys;

import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.DebugInfo;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.SuiteSettings;
import cc.jumpkick.model.TestCache;
import cc.jumpkick.model.TestFailureMode;
import cc.jumpkick.model.TestJdkSpec;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.model.VersionSelector;
import cc.jumpkick.run.TaskNames;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import org.jspecify.annotations.NullMarked;
import org.jspecify.annotations.Nullable;
import org.tomlj.TomlArray;
import org.tomlj.TomlTable;

/**
 * The {@code [java.build]}, {@code [test]} and {@code [java.test]} tables: the module-local compile
 * and test settings that never reach a classpath or the lockfile. {@code [test]} holds what the tests
 * of any language have, {@code [java.test]} what only a JVM's do; no key is in both.
 */
@NullMarked
final class ManifestBuildTable {

    private ManifestBuildTable() {}

    /** Read the three tables, any of which may be absent. */
    static Settings read(@Nullable TomlTable build, @Nullable TomlTable test, @Nullable TomlTable javaTest) {
        Settings s = new Settings();
        if (build != null) readBuildTable(build, s);
        if (test != null) readTestTable(test, s);
        if (javaTest != null) readJavaTestTable(javaTest, s);
        readSuites(test, javaTest, s);
        return s;
    }

    /** The settings as the tables fill them in. */
    static final class Settings {
        final List<String> orderAfter = new ArrayList<>();
        final List<String> testPluginJars = new ArrayList<>();
        boolean lint = true;
        boolean moduleServices = false;
        boolean cacheHeavyOutputs = true;
        DebugInfo debug = DebugInfo.FULL;
        final List<String> kspOptions = new ArrayList<>();

        @Nullable
        String kspVersion;

        final List<String> extraSrc = new ArrayList<>();
        final List<String> generatedSrc = new ArrayList<>();
        final List<String> testExtraSrc = new ArrayList<>();
        final List<String> includeSrc = new ArrayList<>();
        final List<String> excludeSrc = new ArrayList<>();
        final List<String> testIncludeSrc = new ArrayList<>();

        @Nullable
        String fixtures;

        @Nullable
        Integer testWorkers;

        final List<String> testSerialTags = new ArrayList<>();
        final List<String> testExcludeClasses = new ArrayList<>();
        final List<String> testIncludeClasses = new ArrayList<>();
        boolean testNestedClasses;
        boolean testOnJar;
        String testJdk = "";
        final List<String> testExcludeSrc = new ArrayList<>();
        final List<String> testExcludeDependencies = new ArrayList<>();
        final Map<String, DeclaredSuite> testSuites = new LinkedHashMap<>();
        boolean testAssertions = true;
        boolean testFailureSnapshot = false;
        boolean testCoverage = false;
        boolean testNetworkAllowed = false;
        TestFailureMode testFailures = TestFailureMode.FAIL;
        long testFastMethodBudgetMs;
        long testIdleTimeoutMs;
        TestCache testCache = TestCache.CLASS;
        final List<String> testTools = new ArrayList<>();
        final List<String> testJvmArgs = new ArrayList<>();
        final Map<String, String> testSystemProperties = new LinkedHashMap<>();
        String testLocale = TestJvm.DEFAULT_LOCALE;
        String testTimezone = TestJvm.DEFAULT_TIMEZONE;
        int testClassesPerJvm;
        boolean testRerunApart = true;
    }

    /** The keys {@code [java.build]} may carry; {@code logic} is read by {@link BuildLogicToml}. */
    public static final List<String> BUILD_KEYS = List.of(
            "order-after",
            "test-plugin-jars",
            "lint",
            "debug",
            "ksp-options",
            "ksp-version",
            "extra-src",
            "generated-src",
            "include-src",
            "exclude-src",
            TaskNames.MODULE_SERVICES,
            "cache-heavy-outputs",
            "logic");

    private static void readBuildTable(TomlTable build, Settings s) {
        if (build.contains("extra-resources")) {
            throw new JkBuildParseException("[java.build].extra-resources is not a setting; use src/main/resources");
        }
        rejectUnknownKeys(build, BUILD_KEYS, "[java.build]");
        TomlArray arr = optionalArray(build, "order-after", "[java.build].order-after");
        if (arr != null) {
            for (int i = 0; i < arr.size(); i++) {
                Object val = arr.get(i);
                if (!(val instanceof String str))
                    throw new JkBuildParseException("[java.build].order-after must be an array of strings");
                if (!str.isBlank()) s.orderAfter.add(str);
            }
        }
        TomlArray twj = optionalArray(build, "test-plugin-jars", "[java.build].test-plugin-jars");
        if (twj != null) {
            for (int i = 0; i < twj.size(); i++) {
                Object val = twj.get(i);
                if (!(val instanceof String str))
                    throw new JkBuildParseException("[java.build].test-plugin-jars must be an array of strings");
                if (!str.isBlank()) s.testPluginJars.add(str);
            }
        }
        // `lint` defaults on (surface deprecation/unchecked); `lint = false`
        // suppresses jk's default javac lint flags for users who don't want it.
        s.lint = !Boolean.FALSE.equals(optionalBool(build, "lint", "[java.build].lint"));
        // `debug` is the javac debug-info level; absent means full, as Gradle and Maven compile.
        Object rawDebug = build.get("debug");
        if (rawDebug != null) {
            if (!(rawDebug instanceof String level)) {
                throw new JkBuildParseException("[java.build].debug must be a string: full, lines or none");
            }
            try {
                s.debug = DebugInfo.parse(level);
            } catch (IllegalArgumentException e) {
                throw new JkBuildParseException("[java.build].debug: " + e.getMessage());
            }
        }
        // [java.build] ksp-options — project-declared KSP processor options (`key=value`; Room's
        // room.schemaLocation is the canonical consumer). Plugin manifests contribute theirs
        // via [[contribute.compiler-args]] ksp; this is the project-owned lane.
        TomlArray kspOpts = optionalArray(build, "ksp-options", "[java.build].ksp-options");
        if (kspOpts != null) {
            for (int i = 0; i < kspOpts.size(); i++) {
                Object val = kspOpts.get(i);
                if (!(val instanceof String str) || str.isBlank() || !str.contains("=")) {
                    throw new JkBuildParseException("[java.build].ksp-options must be an array of key=value strings");
                }
                s.kspOptions.add(str);
            }
        }
        // [java.build] ksp-version — the KSP2 release the round runs, an exact version; absent is jk's own pin.
        Object rawKsp = build.get("ksp-version");
        if (rawKsp != null) {
            if (!(rawKsp instanceof String text) || text.isBlank()) {
                throw new JkBuildParseException("[java.build].ksp-version must be a version string, e.g. \"2.3.16\"");
            }
            if (!(VersionSelector.parse(text) instanceof VersionSelector.Exact exact)) {
                throw new JkBuildParseException(
                        "[java.build].ksp-version must be an exact version, not `" + text + "`");
            }
            s.kspVersion = exact.version();
        }
        // [java.build] extra-src — additional module-relative source roots (variant overlays append).
        TomlArray es = optionalArray(build, "extra-src", "[java.build].extra-src");
        if (es != null) {
            for (int i = 0; i < es.size(); i++) {
                Object val = es.get(i);
                if (!(val instanceof String str) || str.isBlank())
                    throw new JkBuildParseException("[java.build].extra-src must be an array of directory strings");
                s.extraSrc.add(str);
            }
        }
        // [java.build] generated-src — committed generated source roots: compiled as extra-src roots
        // are, and never formatted.
        TomlArray gs = optionalArray(build, "generated-src", "[java.build].generated-src");
        if (gs != null) {
            for (int i = 0; i < gs.size(); i++) {
                Object val = gs.get(i);
                if (!(val instanceof String str) || str.isBlank())
                    throw new JkBuildParseException("[java.build].generated-src must be an array of directory strings");
                s.generatedSrc.add(str);
                if (!s.extraSrc.contains(str)) s.extraSrc.add(str);
            }
        }
        // [java.build] include-src, exclude-src — globs over a main source's path under its root: an
        // include narrows the compile to what it matches, an exclude is not compiled.
        readStrings(
                build, "[java.build]", "include-src", "source globs: include-src = [\"com/example/**\"]", s.includeSrc);
        readStrings(build, "[java.build]", "exclude-src", "source globs: exclude-src = [\"**/Dummy*\"]", s.excludeSrc);
        // [java.build] module-services — write META-INF/services from module-info's provides, as
        // Helidon's services plugin does, for consumers that read a class or processor path.
        Object rawServices = build.get(TaskNames.MODULE_SERVICES);
        if (rawServices != null) {
            if (!(rawServices instanceof Boolean on)) {
                throw new JkBuildParseException("[java.build].module-services must be true or false");
            }
            s.moduleServices = on;
        }
        // [java.build] cache-heavy-outputs = false — this module's heavy outputs stay where they were built.
        Object rawHeavy = build.get("cache-heavy-outputs");
        if (rawHeavy != null) {
            if (!(rawHeavy instanceof Boolean on)) {
                throw new JkBuildParseException("[java.build].cache-heavy-outputs must be true or false");
            }
            s.cacheHeavyOutputs = on;
        }
    }

    /**
     * The keys {@code [test]} may carry; {@code env}, {@code guard-suites} and {@code quarantine} have
     * readers of their own.
     */
    static final List<String> TEST_KEYS = List.of(
            "workers",
            "serial-tags",
            "network",
            "coverage",
            "failures",
            "fast-method-budget",
            "cache",
            "idle-timeout",
            "tools",
            "locale",
            "timezone",
            "suites",
            "env",
            "guard-suites",
            "quarantine");

    /** The keys {@code [java.test]} may carry. */
    static final List<String> JAVA_TEST_KEYS = List.of(
            "jvm-args",
            "system-properties",
            "classes-per-jvm",
            "rerun-apart",
            "assertions",
            "exclude-dependencies",
            "fixtures",
            "extra-src",
            "include-src",
            "exclude-src",
            "exclude-classes",
            "include-classes",
            "nested-classes",
            "on-jar",
            "jdk",
            "failure-snapshot",
            "suites");

    /**
     * {@code [test] quarantine}: {@code false}, or {@code { flakes = N, runs = M }} with {@code 1
     * <= N <= M}.
     */
    private static void checkQuarantine(TomlTable test) {
        if (!test.contains("quarantine")) return;
        String shape = "[test].quarantine must be false or { flakes = 2, runs = 20 }";
        Object raw = test.get(List.of("quarantine"));
        if (Boolean.FALSE.equals(raw)) return;
        if (!(raw instanceof TomlTable t)) throw JkBuildParseException.at(test, "quarantine", shape);
        rejectUnknownKeys(t, List.of("flakes", "runs"), "[test].quarantine");
        long flakes = count(t, "flakes", QuarantinePolicy.DEFAULT.flakes(), shape);
        long runs = count(t, "runs", QuarantinePolicy.DEFAULT.runs(), shape);
        if (flakes < 1 || runs < flakes) {
            throw JkBuildParseException.at(test, "quarantine", "[test].quarantine needs 1 <= flakes <= runs");
        }
    }

    /** The integer at {@code key} of {@code t}, or {@code fallback} when absent. */
    private static long count(TomlTable t, String key, long fallback, String shape) {
        Object raw = t.get(List.of(key));
        if (raw == null) return fallback;
        if (!(raw instanceof Long n)) throw JkBuildParseException.at(t, key, shape);
        return n;
    }

    private static void readTestTable(TomlTable test, Settings s) {
        rejectUnknownKeys(test, TEST_KEYS, "[test]", JAVA_TEST_KEYS, "[java.test]");
        // [test] workers — pin within-module test JVMs (1 = serial; 0 = same as omitting: the
        // build's auto share).
        if (test.contains("workers")) {
            if (!(test.get("workers") instanceof Long n))
                throw new JkBuildParseException("[test].workers must be an integer >= 0");
            if (n < 0) throw new JkBuildParseException("[test].workers must be >= 0");
            s.testWorkers = n.intValue();
        }
        // [test] serial-tags — class-level tags that never share the sharded worker pool.
        TomlArray st = optionalArray(test, "serial-tags", "[test].serial-tags");
        if (st != null) {
            for (int i = 0; i < st.size(); i++) {
                Object val = st.get(i);
                if (!(val instanceof String str))
                    throw new JkBuildParseException("[test].serial-tags must be an array of tag strings");
                if (!str.isBlank()) s.testSerialTags.add(str);
            }
        }
        checkQuarantine(test);
        // [test] network — "allowed" keeps a suite that reaches past the host replayable.
        if (test.contains("network")) {
            if (!"allowed".equals(test.get("network"))) {
                throw new JkBuildParseException("[test].network must be \"allowed\" (or left out)");
            }
            s.testNetworkAllowed = true;
        }
        readLocaleAndZone(test, s);
        // [test] coverage — every test JVM of this module runs under the JaCoCo agent and the
        // module leaves its coverage report, as `jk test -T` does for the whole run.
        if (test.contains("coverage")) {
            if (!(test.get("coverage") instanceof Boolean coverage)) {
                throw new JkBuildParseException("[test].coverage must be true or false");
            }
            s.testCoverage = coverage;
        }
        // [test] failures — "report" keeps every failure in the results and lets the run succeed.
        if (test.contains("failures")) {
            String raw = test.get("failures") instanceof String str ? str : "";
            s.testFailures = TestFailureMode.parse(raw)
                    .orElseThrow(() -> new JkBuildParseException("[test].failures must be \"fail\" or \"report\""));
        }
        // [test] fast-method-budget — a fast-tier test method over this wall is a warning.
        if (test.contains("fast-method-budget")) {
            s.testFastMethodBudgetMs =
                    ManifestBuild.durationMillis(test.get(List.of("fast-method-budget")), "[test].fast-method-budget");
        }
        // [test] cache — "class" (the default) keeps each class that passed under an unchanged stamp;
        // "module" reruns the suite whole, for suites whose classes share state; "cone" also replays,
        // across a changed stamp, a class whose cone and reads have not moved.
        if (test.contains("cache")) {
            Object cache = test.get(List.of("cache"));
            s.testCache = TestCache.parse(cache)
                    .orElseThrow(() -> new JkBuildParseException(
                            "[test].cache must be \"class\", \"module\" or \"cone\", not " + cache));
        }
        // [test] idle-timeout — how long a test JVM may print nothing before it is killed as hung.
        if (test.contains("idle-timeout")) {
            s.testIdleTimeoutMs =
                    ManifestBuild.durationMillis(test.get(List.of("idle-timeout")), "[test].idle-timeout");
        }
        // [test] tools — external executables the suite shells out to, by the bare name the tests
        // invoke; each one's PATH location and --version become run-tests inputs. A path is refused:
        // the tests resolve the name on PATH, and so must the stamp, or the two would disagree.
        TomlArray tools = optionalArray(test, "tools", "[test].tools");
        if (tools != null) {
            for (int i = 0; i < tools.size(); i++) {
                Object val = tools.get(i);
                if (!(val instanceof String str) || str.isBlank()) {
                    throw new JkBuildParseException(
                            "[test].tools must be an array of executable names: tools = [\"node\"]");
                }
                if (str.contains("/") || str.contains("\\")) {
                    throw new JkBuildParseException(
                            "[test].tools names an executable on PATH, not a path: `" + str + "`");
                }
                if (!s.testTools.contains(str)) s.testTools.add(str);
            }
        }
    }

    private static void readJavaTestTable(TomlTable test, Settings s) {
        rejectUnknownKeys(test, JAVA_TEST_KEYS, "[java.test]", TEST_KEYS, "[test]");
        // [java.test] extra-src — extra test-tier sources compiled into test classes. A single file
        // is legal where a directory would over-reach (clients/cli compiling one IntelliJ
        // parser type). Shared helpers a sibling consumes belong in [java.test] fixtures.
        TomlArray tes = optionalArray(test, "extra-src", "[java.test].extra-src");
        if (tes != null) {
            for (int i = 0; i < tes.size(); i++) {
                Object val = tes.get(i);
                if (!(val instanceof String str) || str.isBlank())
                    throw new JkBuildParseException(
                            "[java.test].extra-src must be an array of directory or file paths");
                s.testExtraSrc.add(str);
            }
        }
        // [java.test] fixtures — a source root compiled to target/test-fixtures/classes, never an
        // artifact. `true` means src/fixtures/java, `false` none; a string names the root.
        if (test.contains("fixtures")) {
            Object raw = test.get("fixtures");
            if (raw instanceof Boolean flag) {
                s.fixtures = flag ? BuildBlock.DEFAULT_FIXTURES : BuildBlock.NO_FIXTURES;
            } else if (raw instanceof String path) {
                if (path.isBlank()) {
                    throw new JkBuildParseException(
                            "[java.test].fixtures must be `true`, `false` or a non-empty module-relative directory");
                }
                s.fixtures = path;
            } else {
                throw new JkBuildParseException(
                        "[java.test].fixtures must be `true`, `false` or a non-empty module-relative directory");
            }
        }
        readTestScan(test, s);
        s.testJdk = testJdk(test);
        // [java.test] exclude-src — globs over a test source's path under its root; matches are not compiled.
        readStrings(test, "exclude-src", "source globs: exclude-src = [\"**/*Benchmark*\"]", s.testExcludeSrc);
        // [java.test] include-src — globs a test source must match to compile; none: every source.
        readStrings(test, "include-src", "source globs: include-src = [\"**/*Test.java\"]", s.testIncludeSrc);
        // [java.test] exclude-dependencies — group:artifact coordinates the test JVM's classpath leaves out.
        String coordinates = "group:artifact coordinates: exclude-dependencies = [\"org.slf4j:slf4j-simple\"]";
        readStrings(test, "exclude-dependencies", coordinates, s.testExcludeDependencies);
        for (String coordinate : s.testExcludeDependencies) {
            String[] parts = coordinate.split(":", -1);
            if (parts.length != 2 || parts[0].isBlank() || parts[1].isBlank()) {
                throw new JkBuildParseException("[java.test].exclude-dependencies must be an array of " + coordinates
                        + " (got `" + coordinate + "`)");
            }
        }
        // [java.test] assertions — -ea on every forked test JVM unless the module turns it off.
        if (test.contains("assertions")) {
            if (!(test.get("assertions") instanceof Boolean assertions)) {
                throw new JkBuildParseException("[java.test].assertions must be true or false");
            }
            s.testAssertions = assertions;
        }
        // [java.test] failure-snapshot — a failed test's report carries its throwing frames' variables.
        if (test.contains("failure-snapshot")) {
            if (!(test.get("failure-snapshot") instanceof Boolean snapshot)) {
                throw new JkBuildParseException("[java.test].failure-snapshot must be true or false");
            }
            s.testFailureSnapshot = snapshot;
        }
        readClassesPerJvm(test, s);
        readRerunApart(test, s);
        readTestJvm(test, s);
    }

    /**
     * {@code [java.test] classes-per-jvm}: how many test classes one test JVM runs before a fresh one
     * takes the next (1: a JVM per class, Surefire's reuseForks = false); 0 or absent for no limit.
     */
    private static void readClassesPerJvm(TomlTable test, Settings s) {
        if (!test.contains("classes-per-jvm")) return;
        String shape =
                "[java.test].classes-per-jvm must be a whole number of classes, 0 for no limit: classes-per-jvm = 1";
        if (!(test.get("classes-per-jvm") instanceof Long n) || n < 0 || n > Integer.MAX_VALUE) {
            throw JkBuildParseException.at(test, "classes-per-jvm", shape);
        }
        s.testClassesPerJvm = (int) (long) n;
    }

    /** {@code [java.test] rerun-apart}: false, and a split suite's failed classes are not run again apart. */
    private static void readRerunApart(TomlTable test, Settings s) {
        if (!test.contains("rerun-apart")) return;
        if (!(test.get("rerun-apart") instanceof Boolean on))
            throw JkBuildParseException.at(test, "rerun-apart", "[java.test].rerun-apart must be true or false");
        s.testRerunApart = on;
    }

    /**
     * {@code [test] locale} and {@code [test] timezone}: the default locale and zone of every test
     * JVM of the module, {@code en-US} and {@code UTC} unless it names others or {@code inherit}s the
     * caller's.
     */
    private static void readLocaleAndZone(TomlTable test, Settings s) {
        // [test] locale — the test JVM's default locale, en-US unless the module names another or
        // "inherit"s the caller's.
        if (test.contains("locale")) {
            if (!(test.get("locale") instanceof String tag) || !TestJvm.validLocale(tag)) {
                throw new JkBuildParseException(
                        "[test].locale must be a BCP 47 tag such as \"de-DE\", or \"inherit\" for the caller's locale");
            }
            s.testLocale = tag;
        }
        // [test] timezone — the test JVM's default zone, UTC unless the module names another or
        // "inherit"s the caller's.
        if (test.contains("timezone")) {
            if (!(test.get("timezone") instanceof String zone) || !TestJvm.validTimezone(zone)) {
                throw new JkBuildParseException(
                        "[test].timezone must be a zone id such as \"Europe/Berlin\", or \"inherit\" for the caller's zone");
            }
            s.testTimezone = zone;
        }
    }

    /**
     * {@code [test.suites.<name>]} and {@code [java.test.suites.<name>]}, one suite in two halves: the
     * tests it claims beyond its own directory — {@code tags} by JUnit tag from every test source ({@code []} for none: the
     * built-in {@code integration} suite then claims none either),
     * {@code classes} by class pattern ({@code --class} syntax, no {@code #method}) over the default
     * suite's classes — and the {@code exclude-tags} / {@code exclude-classes} among them that run in
     * no suite. The default suite, the guard suite and the fixtures source set cannot be one.
     */
    private static void readSuites(@Nullable TomlTable test, @Nullable TomlTable javaTest, Settings s) {
        TomlTable core = suites(test, "[test]", "[test.suites.integration] tags = [\"integration\"]");
        TomlTable java = suites(javaTest, "[java.test]", "[java.test.suites.integration] jvm-args = [\"-Xmx1g\"]");
        Set<String> names = new LinkedHashSet<>();
        if (core != null) names.addAll(core.keySet());
        if (java != null) names.addAll(java.keySet());
        Map<String, String> spelled = new HashMap<>();
        for (String name : names) {
            // One folder, where a file system ignores case.
            String other = spelled.putIfAbsent(name.toLowerCase(Locale.ROOT), name);
            if (other != null) {
                throw new JkBuildParseException(
                        "[test.suites]: " + other + " and " + name + " differ in case alone — keep one");
            }
            s.testSuites.put(name, suite(name, core, java));
        }
    }

    private static @Nullable TomlTable suites(@Nullable TomlTable test, String where, String example) {
        if (test == null || !test.contains("suites")) return null;
        if (test.get("suites") instanceof TomlTable suites) return suites;
        throw new JkBuildParseException(where + ".suites must be a table of suites: " + example);
    }

    private static DeclaredSuite suite(String name, @Nullable TomlTable core, @Nullable TomlTable java) {
        String where = "[test.suites." + name + "]";
        String javaWhere = "[java.test.suites." + name + "]";
        if (!TestSuites.maySuite(name)) {
            throw new JkBuildParseException((core != null && core.contains(List.of(name)) ? where : javaWhere)
                    + " — a suite name is " + TestSuites.NAME_RULE + ", and not main, test, guard or fixtures");
        }
        TomlTable neutral = half(core, name, where, "tags = [\"" + name + "\"]");
        TomlTable jvm = half(java, name, javaWhere, "jvm-args = [\"-Xmx1g\"]");
        if (neutral != null) rejectUnknownKeys(neutral, SUITE_KEYS, where, JAVA_SUITE_KEYS, javaWhere);
        if (jvm != null) rejectUnknownKeys(jvm, JAVA_SUITE_KEYS, javaWhere, SUITE_KEYS, where);
        if ((neutral == null || neutral.isEmpty()) && (jvm == null || jvm.isEmpty())) {
            throw new JkBuildParseException(
                    (neutral != null ? where : javaWhere) + " is empty — set tags = [\"" + name + "\"] or a setting");
        }
        List<String> classes = jvm != null && jvm.contains("classes")
                ? classPatterns(javaWhere, "classes", array(jvm, javaWhere, "classes", "classes = [\"*IT\"]"))
                : List.of();
        List<String> tags = neutral != null && neutral.contains("tags")
                ? tagNames(where, "tags", array(neutral, where, "tags", "tags = [\"integration\"]"))
                : List.of();
        List<String> excludeClasses = jvm != null && jvm.contains("exclude-classes")
                ? classPatterns(
                        javaWhere,
                        "exclude-classes",
                        array(jvm, javaWhere, "exclude-classes", "exclude-classes = [\"*SlowIT\"]"))
                : List.of();
        List<String> excludeTags = neutral != null && neutral.contains("exclude-tags")
                ? tagNames(where, "exclude-tags", array(neutral, where, "exclude-tags", "exclude-tags = [\"slow\"]"))
                : List.of();
        boolean explicit = false;
        if (neutral != null && neutral.contains("explicit")) {
            if (!(neutral.get("explicit") instanceof Boolean flag)) {
                throw new JkBuildParseException(where + " explicit must be true or false");
            }
            explicit = flag;
        }
        return new DeclaredSuite(
                classes,
                tags,
                excludeClasses,
                excludeTags,
                suiteSettings(neutral, where, jvm, javaWhere),
                explicit,
                neutral != null && neutral.contains("tags") && tags.isEmpty());
    }

    /** {@code name}'s table in one half of the suites, or null when unwritten. */
    private static @Nullable TomlTable half(@Nullable TomlTable suites, String name, String where, String example) {
        if (suites == null || !suites.contains(List.of(name))) return null;
        if (!(suites.get(List.of(name)) instanceof TomlTable suite)) {
            throw new JkBuildParseException(where + " must be a table: " + example);
        }
        return suite;
    }

    /** The keys a {@code [test.suites.<name>]} table may carry, in the order errors list them. */
    static final List<String> SUITE_KEYS = List.of("tags", "exclude-tags", "env", "timeout", "explicit");

    /** The keys a {@code [java.test.suites.<name>]} table may carry. */
    static final List<String> JAVA_SUITE_KEYS = List.of("classes", "exclude-classes", "jvm-args", "system-properties");

    /**
     * A suite's own test JVM settings: {@code env} a table of names to strings, {@code jvm-args} an
     * array of flags, {@code system-properties} a table of scalars, {@code timeout} a duration.
     */
    private static SuiteSettings suiteSettings(
            @Nullable TomlTable suite, String where, @Nullable TomlTable jvm, String javaWhere) {
        Map<String, String> env = scalars(suite, where, "env", "env = { NAME = \"value\" }");
        Map<String, String> props = scalars(
                jvm, javaWhere, "system-properties", "system-properties = { \"spring.profiles.active\" = \"it\" }");
        List<String> jvmArgs = new ArrayList<>();
        if (jvm != null && jvm.contains("jvm-args")) {
            TomlArray flags = array(jvm, javaWhere, "jvm-args", "jvm-args = [\"-Xmx1g\"]");
            for (int i = 0; i < flags.size(); i++) {
                if (!(flags.get(i) instanceof String flag) || flag.isBlank()) {
                    throw new JkBuildParseException(
                            javaWhere + " jvm-args must be an array of JVM flags: jvm-args = [\"-Xmx1g\"]");
                }
                jvmArgs.add(flag.trim());
            }
        }
        Long timeout = suite != null && suite.contains("timeout")
                ? ManifestBuild.durationMillis(suite.get(List.of("timeout")), where + " timeout")
                : null;
        return new SuiteSettings(env, jvmArgs, props, timeout);
    }

    /** {@code key} of one half of a suite as a table of names to string, number or boolean values. */
    private static Map<String, String> scalars(@Nullable TomlTable suite, String where, String key, String example) {
        Map<String, String> out = new LinkedHashMap<>();
        if (suite == null || !suite.contains(key)) return out;
        if (!(suite.get(key) instanceof TomlTable table)) {
            throw new JkBuildParseException(where + " " + key + " must be a table: " + example);
        }
        for (String name : table.keySet()) {
            Object value = table.get(List.of(name));
            if (!(value instanceof String)
                    && !(value instanceof Boolean)
                    && !(value instanceof Long)
                    && !(value instanceof Double)) {
                throw new JkBuildParseException(
                        where + " " + key + "." + name + " must be a string, number or boolean");
            }
            out.put(name, String.valueOf(value));
        }
        return out;
    }

    private static TomlArray array(TomlTable suite, String where, String key, String example) {
        if (!(suite.get(key) instanceof TomlArray values)) {
            throw new JkBuildParseException(where + " " + key + " must be an array: " + example);
        }
        return values;
    }

    /**
     * {@code values} as distinct JUnit tag names; a blank one, or one JUnit's tag syntax forbids
     * (whitespace, control characters, {@code , ( ) & | !}), is an error.
     */
    private static List<String> tagNames(String where, String key, TomlArray values) {
        List<String> tags = new ArrayList<>();
        for (int i = 0; i < values.size(); i++) {
            if (!(values.get(i) instanceof String str) || !isTagName(str.trim())) {
                throw new JkBuildParseException(
                        where + " " + key + " must be an array of JUnit tag names, e.g. [\"integration\"]");
            }
            if (!tags.contains(str.trim())) tags.add(str.trim());
        }
        return List.copyOf(tags);
    }

    private static boolean isTagName(String tag) {
        if (tag.isEmpty()) return false;
        for (int i = 0; i < tag.length(); i++) {
            char c = tag.charAt(i);
            if (Character.isWhitespace(c) || Character.isISOControl(c) || ",()&|!".indexOf(c) >= 0) return false;
        }
        return true;
    }

    /** {@code values} as trimmed, distinct class patterns; a blank one or one naming a method is an error. */
    private static List<String> classPatterns(String where, String key, TomlArray values) {
        List<String> patterns = new ArrayList<>();
        for (int i = 0; i < values.size(); i++) {
            if (!(values.get(i) instanceof String str) || str.isBlank() || str.contains("#")) {
                throw new JkBuildParseException(
                        where + " " + key + " must be an array of class patterns without methods, e.g. [\"*IT\"]");
            }
            if (!patterns.contains(str.trim())) patterns.add(str.trim());
        }
        return List.copyOf(patterns);
    }

    /** {@code [java.test] exclude-classes}, {@code include-classes}, {@code nested-classes} and {@code on-jar}: the declared test selection. */
    private static void readTestScan(TomlTable test, Settings s) {
        // [java.test] exclude-classes — class patterns no suite runs, in --class syntax.
        readStrings(
                test,
                "exclude-classes",
                "class patterns: exclude-classes = [\"*PerformanceTest\"]",
                s.testExcludeClasses);
        // [java.test] include-classes — class patterns the default suite's classes must match (Surefire's
        // <includes>, Gradle's test include); none: every class.
        readStrings(test, "include-classes", "class patterns: include-classes = [\"*Test\"]", s.testIncludeClasses);
        // [java.test] nested-classes — a nested class an engine reports as a class of its own runs.
        s.testNestedClasses = Boolean.TRUE.equals(optionalBool(test, "nested-classes", "[java.test].nested-classes"));
        // [java.test] on-jar — the tests read the module's jar in place of its classes tree.
        s.testOnJar = Boolean.TRUE.equals(optionalBool(test, "on-jar", "[java.test].on-jar"));
    }

    /**
     * {@code [java.test] jdk}: the Java line the tests run on, {@code jdk = 17} or {@code jdk = "17"} — a
     * soft request, the nearest installed JDK at or above it — or a requirement, {@code jdk = {
     * version = "17", required = true }} (that line exactly) or {@code jdk = { version = "17",
     * through = "21", required = true }} (any line from 17 to 21), held {@link TestJdkSpec#encoded()};
     * {@code ""} when unset.
     */
    private static String testJdk(TomlTable test) {
        if (!test.contains("jdk")) return "";
        String expected =
                "[java.test].jdk must be a Java line, jdk = 17 (the nearest installed JDK at or above it), or a"
                        + " requirement, jdk = { version = \"17\", through = \"21\", required = true }";
        Object raw = test.get("jdk");
        if (raw instanceof TomlTable t) {
            rejectUnknownKeys(t, Set.of("version", "through", "required"), "[java.test].jdk");
            int low = javaLine(t.get("version"), expected);
            boolean required = Boolean.TRUE.equals(optionalBool(t, "required", "[java.test].jdk.required"));
            int high = t.contains("through") ? javaLine(t.get("through"), expected) : low;
            if (t.contains("through") && !required) {
                throw new JkBuildParseException("[java.test].jdk.through bounds a requirement: add required = true");
            }
            if (high < low)
                throw new JkBuildParseException("[java.test].jdk.through " + high + " is below its version " + low);
            return (required ? TestJdkSpec.range(low, high) : TestJdkSpec.soft(low)).encoded();
        }
        return Integer.toString(javaLine(raw, expected));
    }

    private static int javaLine(@Nullable Object raw, String expected) {
        String text = raw instanceof Long n ? Long.toString(n) : raw instanceof String str ? str.strip() : null;
        if (text == null || !text.matches("[1-9][0-9]?") || Integer.parseInt(text) < JavaRelease.OLDEST) {
            throw new JkBuildParseException(expected);
        }
        return Integer.parseInt(text);
    }

    /** A non-blank string array at {@code [java.test] <key>}, appended to {@code out} without repeats. */
    private static void readStrings(TomlTable test, String key, String expected, List<String> out) {
        readStrings(test, "[java.test]", key, expected, out);
    }

    private static void readStrings(TomlTable table, String name, String key, String expected, List<String> out) {
        if (!table.contains(key)) return;
        if (!(table.get(key) instanceof TomlArray values)) {
            throw new JkBuildParseException(name + "." + key + " must be an array of " + expected);
        }
        for (int i = 0; i < values.size(); i++) {
            if (!(values.get(i) instanceof String str) || str.isBlank()) {
                throw new JkBuildParseException(name + "." + key + " must be an array of " + expected);
            }
            if (!out.contains(str.trim())) out.add(str.trim());
        }
    }

    /**
     * {@code [java.test] jvm-args} — flags for every forked test JVM, after jk's own tuning; {@code
     * [java.test] system-properties} — one {@code -Dkey=value} each, a number or boolean rendered as its
     * string. Both are run-tests inputs.
     */
    private static void readTestJvm(TomlTable test, Settings s) {
        if (test.contains("jvm-args") && !(test.get("jvm-args") instanceof TomlArray)) {
            throw new JkBuildParseException(
                    "[java.test].jvm-args must be an array of JVM flags: jvm-args = [\"-Xmx1g\"]");
        }
        TomlArray jvmArgs = test.getArray("jvm-args");
        if (jvmArgs != null) {
            for (int i = 0; i < jvmArgs.size(); i++) {
                Object val = jvmArgs.get(i);
                if (!(val instanceof String str) || str.isBlank()) {
                    throw new JkBuildParseException(
                            "[java.test].jvm-args must be an array of JVM flags: jvm-args = [\"-Xmx1g\"]");
                }
                s.testJvmArgs.add(str.trim());
            }
        }
        if (test.contains("system-properties")) {
            if (!(test.get("system-properties") instanceof TomlTable props)) {
                throw new JkBuildParseException("[java.test].system-properties must be a table of key = value:"
                        + " system-properties = { \"spring.profiles.active\" = \"test\" }");
            }
            for (String key : props.keySet()) {
                Object val = props.get(List.of(key));
                if (val == null || val instanceof TomlTable || val instanceof TomlArray) {
                    throw new JkBuildParseException(
                            "[java.test].system-properties." + key + " must be a string, number or boolean");
                }
                s.testSystemProperties.put(key, String.valueOf(val));
            }
        }
    }
}
