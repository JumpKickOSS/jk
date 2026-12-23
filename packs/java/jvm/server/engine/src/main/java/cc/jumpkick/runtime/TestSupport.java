// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.ClasspathResolver;
import cc.jumpkick.compile.CompileRequest;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.config.StampedMemo;
import cc.jumpkick.config.StampedMemo.FileStamp;
import cc.jumpkick.config.TestSelection;
import cc.jumpkick.config.UserConfigParseException;
import cc.jumpkick.engine.plugin.HeapNotes;
import cc.jumpkick.engine.plugin.PluginJar;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.host.ActionTree;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.Log;
import cc.jumpkick.layout.InputTrees;
import cc.jumpkick.layout.TestSuites;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.BuildBlock;
import cc.jumpkick.model.BuildIdentity;
import cc.jumpkick.model.DeclaredSuite;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.orchestrator.ClassTags;
import cc.jumpkick.orchestrator.FailureClip;
import cc.jumpkick.orchestrator.TestEventFields;
import cc.jumpkick.orchestrator.TestProgressListener;
import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import cc.jumpkick.run.SlowestTests;
import cc.jumpkick.run.TaskContext;
import cc.jumpkick.run.TaskNames;
import cc.jumpkick.run.TestClassResult;
import cc.jumpkick.run.TestFailureInfo;
import cc.jumpkick.run.TestSummary;
import cc.jumpkick.runtime.base.Perf;
import cc.jumpkick.runtime.base.TestFailureSource;
import cc.jumpkick.task.ActionCache;
import cc.jumpkick.task.ActionKey;
import cc.jumpkick.task.JavaCompile;
import cc.jumpkick.test.SuiteFilter;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.function.Function;
import java.util.function.Predicate;
import java.util.function.UnaryOperator;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;

/**
 * Test-step building blocks shared by the build plan and the {@code test} command. Coupled only
 * to {@link TaskContext} (the view-agnostic progress callback), so it lives in {@code :runtime}
 * and embedders can drive it without the CLI/TUI.
 */
public final class TestSupport {

    /**
     * Sources under {@code [java.test] extra-src}, by extension. These roots belong to the test tier but
     * to no suite: there is nothing in them to run, so they compile with whichever suites were
     * selected rather than being selectable themselves. A named file brings its directory's
     * {@code package-info.java} with it, so its package's annotations ({@code @NullMarked}) hold in
     * every suite. Sibling-consumed helpers use {@code [java.test] fixtures} instead.
     */
    static List<Path> testExtraSources(JkBuild project, Path moduleDir, String ext) throws IOException {
        List<String> roots = project.build().testExtraSrc();
        if (roots.isEmpty()) return List.of();
        Set<Path> out = new LinkedHashSet<>();
        for (String rel : roots) {
            Path root = moduleDir.resolve(rel).normalize();
            if (Files.isDirectory(root)) {
                out.addAll(TestSuites.collectExt(root, ext));
            } else if (rel.endsWith(ext) && Files.isRegularFile(root)) {
                // One file, not a root: its neighbours may not compile here (clients/cli takes two
                // files out of the IntelliJ plugin, whose others need the platform SDK).
                out.add(root);
                Path packageInfo = root.resolveSibling("package-info" + ext);
                if (Files.isRegularFile(packageInfo)) out.add(packageInfo);
            }
        }
        return List.copyOf(out);
    }

    private TestSupport() {}

    private static final Pattern TEST_ANNOTATION_REGEX =
            Pattern.compile("@(?:Test|ParameterizedTest|TestFactory|TestTemplate|RepeatedTest)\\b");

    /**
     * Best-effort count of JUnit test methods under {@code testSrcDir} — scans {@code .java}/{@code
     * .kt} sources for {@code @Test}-family annotations. Feeds the build's {@code estimatedTestCount}
     * (progress-bar weighting); a zero estimate falls back to a flat bar. Never throws.
     */
    public static int estimateTestCount(Path testSrcDir) {
        if (!Files.isDirectory(testSrcDir)) return 0;
        int count = 0;
        for (Path file : testSources(testSrcDir)) count += countTests(file);
        return count;
    }

    /**
     * The {@code @Test}-family annotations in one source; 0 when it cannot be read. Remembered by
     * the file's stat identity: the forecast walk, the tails, prepare, the run-tests predictor and
     * the effort weights each ask, for an estimate, and read every test source in full each time
     * otherwise.
     */
    /** The tags a test source declares, from its text; none when it cannot be read. */
    private static @Nullable ClassTags sourceTags(Path file) {
        try {
            return ClassTags.ofSource(Files.readString(file));
        } catch (IOException e) {
            return null;
        }
    }

    static int countTests(Path file) {
        return facts(file).tests();
    }

    /**
     * What one test source holds for an estimate: its {@code @Test}-family annotations, the
     * {@code @Tag}s on its class (written before its class declaration) and how many {@code @Tag}s of
     * each name its members carry.
     */
    record TestFacts(int tests, Set<String> classTags, Map<String, Integer> memberTags) {
        static final TestFacts NONE = new TestFacts(0, Set.of(), Map.of());

        /**
         * The tests a tag filter selects: none from a class carrying an excluded tag, every one from a
         * class carrying an included tag (or any class when nothing is included), else one per member
         * tagged with an included tag; less one per member tagged with an excluded tag. A source scan,
         * so an estimate: a tag on a composed annotation is not seen.
         */
        int selected(Collection<String> include, Collection<String> exclude) {
            if (tests == 0 || !Collections.disjoint(classTags, exclude)) return 0;
            int dropped = 0;
            for (String tag : exclude) dropped += memberTags.getOrDefault(tag, 0);
            if (include.isEmpty() || !Collections.disjoint(classTags, include)) return Math.max(0, tests - dropped);
            int picked = 0;
            for (String tag : include) picked += memberTags.getOrDefault(tag, 0);
            return Math.max(0, Math.min(tests, picked) - dropped);
        }
    }

    static TestFacts facts(Path file) {
        Path abs = file.toAbsolutePath().normalize();
        FileStamp stamp = FileStamp.of(abs);
        if (stamp == null) return TestFacts.NONE;
        return COUNTED.get(abs, stamp, () -> {
            try {
                return factsOf(Files.readString(abs));
            } catch (IOException e) {
                return TestFacts.NONE;
            }
        });
    }

    static TestFacts factsOf(String source) {
        int tests = (int) TEST_ANNOTATION_REGEX.matcher(source).results().count();
        if (tests == 0) return TestFacts.NONE;
        Matcher decl = CLASS_DECLARATION_REGEX.matcher(source);
        int classAt = decl.find() ? decl.start() : 0;
        Set<String> classTags = new TreeSet<>();
        Map<String, Integer> memberTags = new TreeMap<>();
        Matcher tag = TAG_REGEX.matcher(source);
        while (tag.find()) {
            if (tag.start() < classAt) classTags.add(tag.group(1));
            else memberTags.merge(tag.group(1), 1, Integer::sum);
        }
        return new TestFacts(tests, Set.copyOf(classTags), Map.copyOf(memberTags));
    }

    /** {@code @Tag("x")}, alone or inside {@code @Tags({...})}, in Java, Kotlin or Groovy. */
    private static final Pattern TAG_REGEX = Pattern.compile("@Tag\\(\\s*(?:value\\s*=\\s*)?\"([^\"]+)\"\\s*\\)");

    /** The first top-level type declaration: what comes before it annotates the class. */
    private static final Pattern CLASS_DECLARATION_REGEX = Pattern.compile(
            "(?m)^[ \\t]*(?:(?:public|protected|private|internal|abstract|final|sealed|open|data|static)\\s+)*(?:class|interface|object|record)\\s+\\w");

    /** Bounded: cleared once full, since an estimate's memo needs no eviction order. */
    private static final StampedMemo<Path, FileStamp, TestFacts> COUNTED = StampedMemo.bounded(100_000);

    /**
     * Count test methods across every discovered suite, not the default suite only. Dedupes when
     * java/kotlin roots share a directory (SIMPLE layout).
     */
    public static int estimateAllSuiteTestCount(Path moduleDir, boolean compact) {
        int total = 0;
        LinkedHashSet<Path> roots = new LinkedHashSet<>();
        for (String suite : TestSuites.discover(moduleDir, compact)) {
            roots.addAll(TestSuites.javaRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.kotlinRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.groovyRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.scalaRoots(moduleDir, compact, suite));
        }
        for (Path r : roots) total += estimateTestCount(r);
        return total;
    }

    /**
     * Count test methods for the suites a SELECTION will actually run, under its tags: sizing the
     * bar/ETA with every discovered suite makes a plain {@code jk test} under-fill and snap to 100
     * when an integration suite exists. A declared suite's tests count only when the selection runs
     * that suite, and a tagged class only when the selection's tags let it ({@link
     * TestFacts#selected}): an integration run counted every unit test in jk-core and priced its
     * empty suite at 50 s.
     */
    public static int estimateSelectedSuiteTestCount(Path moduleDir, boolean compact, TestSelection selection) {
        int total = 0;
        for (int n : estimateSelectedSuiteTests(moduleDir, compact, selection).values()) total += n;
        return total;
    }

    /**
     * {@link #estimateSelectedSuiteTestCount} by the class each source names: what a forecast prices
     * by the sources when a class has no record of what it ran.
     */
    public static Map<String, Integer> estimateSelectedSuiteTests(
            Path moduleDir, boolean compact, TestSelection selection) {
        Map<String, DeclaredSuite> declared = declaredSuites(moduleDir);
        List<String> discovered = TestSuites.available(moduleDir, compact, declared);
        var resolved = TestStampInputs.resolveSuites(selection, moduleDir, compact, declared);
        List<String> suites = resolved.ok() ? resolved.suites() : discovered;
        Map<String, Path> byClass = sourcesByClass(moduleDir, compact, suites, declared);
        // A suite that claims tags places a source by the tags its text declares.
        Predicate<String> runs = SuiteFilter.of(moduleDir, compact, suites, declared)
                .withTags(tagsOf(byClass))
                .acceptor();
        Map<String, Integer> out = new LinkedHashMap<>();
        for (Map.Entry<String, Path> source : byClass.entrySet()) {
            if (runs.test(source.getKey()))
                out.put(
                        source.getKey(),
                        facts(source.getValue()).selected(selection.includeTags(), selection.excludeTags()));
        }
        return out;
    }

    /**
     * The launches a run of {@code selection} may start, each with the classes it selects as their
     * sources' tags place them ({@link SuiteResources#launchClasses}): a forecast reads a class's
     * record only in a launch that would run that class.
     */
    static Map<String, Predicate<String>> launchClasses(
            Path moduleDir, boolean compact, TestSelection selection, Map<String, DeclaredSuite> declared) {
        var resolved = TestStampInputs.resolveSuites(selection, moduleDir, compact, declared);
        List<String> suites = resolved.ok() ? resolved.suites() : TestSuites.available(moduleDir, compact, declared);
        Map<String, Path> byClass = sourcesByClass(moduleDir, compact, suites, declared);
        return SuiteResources.launchClasses(moduleDir, compact, selection, declared, tagsOf(byClass));
    }

    /** Each test source of the suites {@code suites} compile into, by the class it names. */
    private static Map<String, Path> sourcesByClass(
            Path moduleDir, boolean compact, List<String> suites, Map<String, DeclaredSuite> declared) {
        LinkedHashSet<Path> roots = new LinkedHashSet<>();
        for (String suite : TestSuites.compiled(moduleDir, compact, suites, declared)) {
            roots.addAll(TestSuites.javaRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.kotlinRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.groovyRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.scalaRoots(moduleDir, compact, suite));
        }
        Map<String, Path> byClass = new LinkedHashMap<>();
        for (Path root : roots) {
            if (!Files.isDirectory(root)) continue;
            for (Path file : testSources(root)) {
                String rel = root.relativize(file).toString().replace('\\', '/');
                byClass.putIfAbsent(rel.substring(0, rel.lastIndexOf('.')).replace('/', '.'), file);
            }
        }
        return byClass;
    }

    /**
     * The tags the source of each class of {@code byClass} declares, each source read once; null for
     * a class it does not hold.
     */
    private static Function<String, @Nullable ClassTags> tagsOf(Map<String, Path> byClass) {
        Map<String, Optional<ClassTags>> read = new HashMap<>();
        return name -> read.computeIfAbsent(name, n -> {
                    Path file = byClass.get(n);
                    return Optional.ofNullable(file == null ? null : sourceTags(file));
                })
                .orElse(null);
    }

    /** The module's {@code [test.suites]} declared suites; none when its manifest does not parse. */
    private static Map<String, DeclaredSuite> declaredSuites(Path moduleDir) {
        try {
            return JkBuildParser.parse(ManifestPaths.manifestIn(moduleDir))
                    .build()
                    .runSuites();
        } catch (UserConfigParseException unparsed) {
            throw unparsed; // config.toml's own error, with its position — never this site's fallback
        } catch (IOException | RuntimeException e) {
            return Map.of();
        }
    }

    /**
     * Best-effort count of test <em>classes</em> (source files with ≥1 test annotation) under
     * discovered suites — hierarchical effort tier between method and step.
     */
    public static int estimateAllSuiteTestClassCount(Path moduleDir, boolean compact) {
        int total = 0;
        LinkedHashSet<Path> roots = new LinkedHashSet<>();
        for (String suite : TestSuites.discover(moduleDir, compact)) {
            roots.addAll(TestSuites.javaRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.kotlinRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.groovyRoots(moduleDir, compact, suite));
            roots.addAll(TestSuites.scalaRoots(moduleDir, compact, suite));
        }
        for (Path r : roots) total += estimateTestClassCount(r);
        return total;
    }

    /** Source files under {@code testSrcDir} that contain at least one JUnit test annotation. */
    public static int estimateTestClassCount(Path testSrcDir) {
        if (!Files.isDirectory(testSrcDir)) return 0;
        int count = 0;
        for (Path file : testSources(testSrcDir)) {
            if (countTests(file) > 0) count++;
        }
        return count;
    }

    private static List<Path> testSources(Path testSrcDir) {
        // One enumeration answers all four languages; a single pass cannot repeat a file.
        return InputTrees.of(testSrcDir).withExtensions(".java", ".kt", ".groovy", ".scala");
    }

    /** Collect all test sources for every discovered suite (deduped paths). */
    public static List<Path> collectAllSuiteTestSources(Path moduleDir, boolean compact) throws IOException {
        return collectSuiteTestSources(moduleDir, compact, TestSuites.discover(moduleDir, compact));
    }

    /**
     * The suites a SELECTION will actually run in {@code moduleDir} — the set compile-test's key is
     * derived from, via {@link TestSources#collect}.
     *
     * <p>{@link #collectAllSuiteTestSources} is the estimate-side answer, every suite on disk, which
     * is right for a count and wrong for a key: the build compiles the selection and nothing else,
     * and {@link TestSelection#DEFAULT} is the {@code test} suite alone. An unresolvable selection
     * falls back to every discovered suite, the same rule {@link #estimateSelectedSuiteTestCount}
     * uses.
     */
    public static List<String> selectedSuites(
            Path moduleDir, boolean compact, BuildBlock build, @Nullable TestSelection selection) {
        List<String> discovered = TestSuites.available(moduleDir, compact, build.runSuites());
        if (selection != null) {
            var resolved = TestStampInputs.resolveSuites(selection, moduleDir, compact, build.runSuites());
            if (resolved.ok()) return resolved.suites();
        }
        return discovered;
    }

    private static List<Path> collectSuiteTestSources(Path moduleDir, boolean compact, List<String> suites)
            throws IOException {
        // Fall back to the default suite's dirs even when empty of sources, so compile-test no-ops
        // cleanly rather than being forecast against nothing at all.
        List<String> eff = suites.isEmpty() ? List.of(TestSuites.DEFAULT) : suites;
        LinkedHashSet<Path> out = new LinkedHashSet<>();
        out.addAll(TestSuites.collectJavaSources(moduleDir, compact, eff));
        out.addAll(TestSuites.collectKotlinSources(moduleDir, compact, eff));
        out.addAll(TestSuites.collectGroovySources(moduleDir, compact, eff));
        out.addAll(TestSuites.collectScalaSources(moduleDir, compact, eff));
        return new ArrayList<>(out);
    }

    /**
     * Plain-text failure report for the CLI to paint. Layout (no ANSI — the client styles it):
     *
     * <pre>
     * Test Failure
     * module: group:artifact
     * 1 test failed
     *
     * FAILED SimpleClass.method
     *
     * [assertj description]
     * expected: "42"
     *  but was: "41"
     *
     * @@source path=… line=N start=S lang=java
     * @@src …
     * @@src-end
     * › AssertionFailedError thrown at line 23
     * </pre>
     *
     * <p>Simple class/method names only (no package FQCNs; params stay as simple type names). When {@code moduleDir}
     * is set, a 7-line source snippet is resolved from the stack. The leading {@code Test Failure}
     * title and trailing {@code Test Failure end} are sentinels the CLI rewrites into a red pill +
     * header / rail (the closer keeps a blank line inside the assertion body from ending the paint).
     */
    public static List<String> renderFailures(TestSummary result) {
        return renderFailures(result, null);
    }

    /** As {@link #renderFailures(TestSummary)} with module-dir source resolution. */
    public static List<String> renderFailures(TestSummary result, @Nullable Path moduleDir) {
        return renderFailures(result, moduleDir, null);
    }

    /** Share {@code cache} with {@link #bridgeListener} so each failure is resolved once. */
    public static List<String> renderFailures(
            TestSummary result, @Nullable Path moduleDir, TestFailureSource.@Nullable Cache cache) {
        List<String> out = new ArrayList<>();
        List<TestFailureInfo> failures = result.failures();
        if (failures.isEmpty()) return out;
        TestFailureSource.Cache effectiveCache = cache != null ? cache : new TestFailureSource.Cache();
        // No leading blank — the CLI leaves a single blank under the prompt / live region.
        out.add("Test Failure");
        // First non-blank module wins for the header (multi-module reports still list each FAILED).
        String module = failures.stream()
                .map(TestFailureInfo::module)
                .filter(m -> m != null && !m.isBlank())
                .findFirst()
                .orElse("");
        if (!module.isBlank()) out.add("module: " + module);
        out.add(failures.size() + " test" + (failures.size() == 1 ? "" : "s") + " failed");
        for (TestFailureInfo f : failures) {
            out.add("");
            out.add("FAILED " + shortTestLabel(f));
            Optional<TestFailureSource.Snippet> snippet = Optional.empty();
            if (moduleDir != null) {
                snippet = effectiveCache.resolve(moduleDir, f.className(), f.stack());
            }
            // Assertion body, then source snippet, then exception locus under the snippet.
            List<String> body = failureBodyLines(f);
            if (!body.isEmpty()) {
                out.add("");
                out.addAll(body);
            }
            if (snippet.isPresent()) {
                out.add("");
                out.addAll(TestFailureSource.encodeMarkers(snippet.get()));
                String ex = simpleTypeName(f.exceptionClass());
                if (ex.isEmpty()) ex = "Error";
                out.add("    " + ex + " thrown at line " + snippet.get().errorLine());
            } else if (!f.exceptionClass().isEmpty()) {
                out.add("");
                out.add("    " + simpleTypeName(f.exceptionClass()));
                List<String> frames = failureStackFrames(f);
                if (!frames.isEmpty()) {
                    out.add("");
                    out.addAll(frames);
                }
            } else {
                List<String> frames = failureStackFrames(f);
                if (!frames.isEmpty()) {
                    out.add("");
                    out.addAll(frames);
                }
            }
        }
        // Closer so the CLI does not treat a blank inside the assertion body as end-of-report.
        out.add("Test Failure end");
        return out;
    }

    /**
     * {@code SimpleClass.method()} / {@code SimpleClass.method(Path)} — no package FQCN; keep
     * parentheses, simple param type names, and a trailing invocation tag ({@code [#1]}). Falls
     * back to the failure's test name when class/method are unknown.
     */
    static String shortTestLabel(TestFailureInfo f) {
        String cls = simpleClassName(f.className());
        String method = f.method() == null ? "" : f.method().strip();
        // "Foo > bar()" / "Foo.bar()" → method part only
        int gt = method.lastIndexOf(" > ");
        if (gt >= 0) method = method.substring(gt + 3).strip();
        // Prefer simple param forms: (java.nio.file.Path) → (Path)
        method = simplifyMethodParams(method);
        // If method still looks like Class.method, split — but not Foo(Path) where '(' is params.
        int paren = method.indexOf('(');
        int dot = method.lastIndexOf('.');
        if (dot > 0 && (paren < 0 || dot < paren)) {
            String maybeCls = method.substring(0, dot);
            String maybeM = method.substring(dot + 1);
            if (cls.isEmpty()) cls = simpleClassName(maybeCls);
            method = maybeM;
        }
        method = simplifyMethodParams(method);
        // Bare name with no parens (rare) — add empty () for consistency with JUnit display.
        if (!method.isEmpty() && method.indexOf('(') < 0 && !method.equals("(test run)")) {
            method = method + "()";
        }
        if (cls.isEmpty() && method.isEmpty()) return "?";
        String label = cls.isEmpty() ? method : (method.isEmpty() ? cls : cls + "." + method);
        return TestFailureInfo.label("", label, f.worker());
    }

    /**
     * Keep {@code (…)} but strip package prefixes inside params: {@code (java.nio.file.Path)} →
     * {@code (Path)}; leave {@code ()} alone.
     */
    static String simplifyMethodParams(String method) {
        if (method == null || method.isEmpty()) return "";
        int open = method.indexOf('(');
        int close = method.lastIndexOf(')');
        if (open < 0 || close <= open) return method.strip();
        String name = method.substring(0, open).strip();
        String inside = method.substring(open + 1, close).strip();
        String suffix = method.substring(close + 1);
        if (inside.isEmpty()) return name + "()" + suffix;
        StringBuilder simplified = new StringBuilder();
        for (String part : inside.split(",")) {
            String p = part.strip();
            int d = p.lastIndexOf('.');
            if (d >= 0) p = p.substring(d + 1);
            if (!simplified.isEmpty()) simplified.append(", ");
            simplified.append(p);
        }
        return name + "(" + simplified + ")" + suffix;
    }

    /** {@code org.opentest4j.AssertionFailedError} → {@code AssertionFailedError}. */
    static String simpleTypeName(String fqcn) {
        if (fqcn == null || fqcn.isBlank()) return "";
        int d = fqcn.lastIndexOf('.');
        return d >= 0 ? fqcn.substring(d + 1) : fqcn;
    }

    /** Human-facing assertion / message lines (no stack frames, no exception FQCN prefix). */
    static List<String> failureBodyLines(TestFailureInfo f) {
        String msg = f.message() == null ? "" : f.message().strip();
        if (!msg.isEmpty()) {
            List<String> lines = new ArrayList<>();
            for (String line : msg.split("\n", -1)) {
                lines.add(line); // keep indent; CLI paints
            }
            // Drop a trailing blank.
            while (!lines.isEmpty() && lines.getLast().isBlank()) lines.removeLast();
            return lines;
        }
        // Fall back: stack's message section between "Exception: " and first "at ".
        String details = f.stack() == null ? "" : f.stack();
        if (details.isBlank()) return List.of();
        List<String> lines = new ArrayList<>();
        boolean started = false;
        for (String line : details.split("\n", -1)) {
            String t = line.stripLeading();
            if (t.startsWith("at ") || t.startsWith("...")) break;
            if (!started) {
                // Skip "fqcn: message" first line's FQCN; keep rest of message if any.
                String ex = f.exceptionClass();
                if (ex != null && !ex.isEmpty() && t.startsWith(ex)) {
                    int colon = t.indexOf(':');
                    if (colon >= 0 && colon + 1 < t.length()) {
                        String rest = t.substring(colon + 1).stripLeading();
                        if (!rest.isEmpty()) lines.add(rest);
                    }
                    started = true;
                    continue;
                }
                started = true;
            }
            lines.add(line);
        }
        while (!lines.isEmpty() && lines.getLast().isBlank()) lines.removeLast();
        return lines;
    }

    /** {@code at …} / {@code ... N more} lines from the stack, preserving original indent. */
    static List<String> failureStackFrames(TestFailureInfo f) {
        String details = f.stack() == null ? "" : f.stack();
        if (details.isBlank()) return List.of();
        List<String> frames = new ArrayList<>();
        for (String line : details.split("\n", -1)) {
            String t = line.stripLeading();
            if (t.startsWith("at ") || t.startsWith("...")) frames.add(line);
        }
        return frames;
    }

    /**
     * Adapt the JUnit runner's events onto a {@link TaskContext}.
     *
     * <p>The runTests step is built with its scope baked in from an upfront lexical scan, so the
     * plan's denominator is fixed before any step runs. We don't react to the runner's {@code
     * discovery_total} (that would reshape the bar after early steps moved). The numerator ticks
     * only for tests that were in the static plan ({@code wasStatic=true}); dynamic invocations run
     * and are counted in the pass/fail tally but never advance the bar — for parameterized-heavy
     * suites the bar saturates near 99% before execution ends and step-end auto-fill snaps it to
     * 100% on success.
     */
    public static TestProgressListener bridgeListener(TaskContext ctx, int workerCount, boolean verbose) {
        return bridgeListener(
                ctx,
                workerCount,
                verbose,
                "",
                null,
                null,
                SuiteFilter.NONE,
                TestTier.UNKNOWN,
                UnaryOperator.identity());
    }

    /**
     * As {@link #bridgeListener(TaskContext, int, boolean)} with a module coord for labels / failure
     * diagnostics.
     */
    public static TestProgressListener bridgeListener(
            TaskContext ctx, int workerCount, boolean verbose, String moduleLabel) {
        return bridgeListener(ctx, workerCount, verbose, moduleLabel, TestTier.UNKNOWN);
    }

    /** As {@link #bridgeListener(TaskContext, int, boolean, String)} for a suite running as {@code tier}. */
    static TestProgressListener bridgeListener(
            TaskContext ctx, int workerCount, boolean verbose, String moduleLabel, TestTier tier) {
        return bridgeListener(
                ctx, workerCount, verbose, moduleLabel, null, null, SuiteFilter.NONE, tier, UnaryOperator.identity());
    }

    /**
     * Full bridge: module coord + project dir so source snippets attach to structured test-failure
     * diagnostics (web Activity / details.jsonl), a snippet cache shared with {@link
     * #renderFailures}, each failure tagged with the suite {@code suites} says its class runs in, and
     * each finished class tagged with {@code tier} and passed through {@code marked} before it is
     * sent. A test over the tier's budget is a warning.
     */
    static TestProgressListener bridgeListener(
            TaskContext ctx,
            int workerCount,
            boolean verbose,
            @Nullable String moduleLabel,
            @Nullable Path moduleDir,
            TestFailureSource.@Nullable Cache cache,
            SuiteFilter suites,
            TestTier tier,
            UnaryOperator<TestClassResult> marked) {
        String module = moduleLabel == null ? "" : moduleLabel.trim();
        Path dir = moduleDir;
        TestFailureSource.Cache snippets = cache != null ? cache : new TestFailureSource.Cache();
        return new TestProgressListener() {
            // The discovery fork and the execution fork both judge the same root, so a warning
            // about the root arrives once per fork; the run reports it once.
            private final Set<String> warned = ConcurrentHashMap.newKeySet();

            private final TestClassTally classes = new TestClassTally(module, tier.name());

            @Override
            public void onDiscoveryTotal(int classes, int tests) {
                if (tests > 0) {
                    ctx.label(progressLabel(module, "running " + tests + " tests", 0, 1));
                }
            }

            @Override
            public void onWorkers(int workers) {
                ctx.testWorkers(workers);
            }

            @Override
            public void onTestStarted(String id, String display, boolean isTest, int workerId) {
                // Label at start so long-running tests/classes show as "current work" in the TUI
                // tree (finish-only labels lag one event behind). Prefer Class > method when the
                // unique id carries a class segment and display is the bare method name.
                // Skip engine/suite roots (no [class:…] segment) so we don't flash "JUnit Jupiter".
                if (!isTest && TestEventFields.classFromUniqueId(id).isEmpty()) {
                    return;
                }
                // A class container's start, named as its finish will be (TestClassTally): the
                // live countdown holds its suite open for the class's recorded wall.
                if (!isTest && JUnitUniqueIds.methodOf(id).isEmpty()) {
                    String cls = JUnitUniqueIds.classOf(id);
                    if (!cls.isEmpty()) ctx.testClassStarted(cls);
                }
                String detail = liveTestDetail(id, display, isTest);
                if (!detail.isBlank()) {
                    ctx.label(progressLabel(module, detail, workerId, workerCount));
                }
            }

            @Override
            public void onTestFinished(
                    String id,
                    String display,
                    String status,
                    boolean isTest,
                    boolean wasStatic,
                    long durationMs,
                    int workerId) {
                if (!isTest) {
                    // Sent as the class completes, so a run stopped later still records it.
                    classes.containerFinished(id, status, durationMs)
                            .map(marked)
                            .ifPresent(ctx::testClass);
                    return;
                }
                classes.finished(id, status, durationMs);
                if (tier.overBudget(durationMs)) ctx.warn(BUDGET_CODE, overBudget(id, durationMs, tier.budgetMs()));
                if (wasStatic) ctx.progress(1);
                // Keep the label in sync on finish for fast suites (start+finish race); also
                // covers engines that omit start events for some nodes.
                ctx.label(progressLabel(module, liveTestDetail(id, display, true), workerId, workerCount));
            }

            @Override
            public void onTestSkipped(
                    String id, String display, String reason, boolean isTest, boolean wasStatic, int workerId) {
                if (!isTest) return;
                classes.skipped(id);
                if (wasStatic) ctx.progress(1);
            }

            @Override
            public void onFailure(
                    String id,
                    String label,
                    String exClass,
                    String message,
                    String stack,
                    String engine,
                    String className,
                    String method,
                    int workerId) {
                // Code "test-failure" (not "test") marks a per-test failure that is
                // already shown in full by the run-tests renderFailures block. The
                // diagnostic still flows to JSON consumers (details.jsonl / -O jsonl),
                // but human listeners suppress the text banner so the same failure isn't
                // printed twice. Test *infra* errors keep code "test" and still surface.
                String methodLabel = method != null && !method.isBlank() ? method : label;
                String file = "";
                int line = 0;
                int snippetStart = 0;
                List<String> snippetLines = List.of();
                if (dir != null) {
                    var snip = snippets.resolve(dir, className, stack);
                    if (snip.isPresent()) {
                        var s = snip.get();
                        file = s.relativePath();
                        line = s.errorLine();
                        snippetStart = s.startLine();
                        snippetLines = s.lines();
                    }
                }
                // The live event carries a tighter clip than the summary and the reports keep.
                String eventMessage = FailureClip.eventMessage(message == null ? "" : message);
                ctx.error(
                        "test-failure",
                        eventMessage,
                        new TestFailureInfo(
                                module == null ? "" : module,
                                engine == null ? "" : engine,
                                className == null ? "" : className,
                                methodLabel == null ? "" : methodLabel,
                                exClass == null ? "" : exClass,
                                eventMessage,
                                FailureClip.eventStack(stack == null ? "" : stack, className),
                                workerId,
                                file,
                                line,
                                snippetStart,
                                snippetLines,
                                className == null || className.isBlank() ? "" : suites.suiteOf(className)));
            }

            @Override
            public void onUserOutput(int workerId, String line) {
                ctx.forkOutput(line);
                // Muted by default; --verbose surfaces it. We hand the line to the
                // view via the step context — only:cli owns the actual streams.
                if (!verbose) return;
                String prefix = workerCount > 1 ? "[w" + workerId + "] " : "";
                if (!module.isEmpty()) prefix = "[" + module + "] " + prefix;
                ctx.output(prefix + line);
            }

            @Override
            public void onWarning(String code, String message) {
                String c = code == null || code.isBlank() ? "test" : code;
                if (warned.add(c + '\n' + message)) ctx.warn(c, message);
            }
        };
    }

    /** The warning code of a fast-tier test over {@code [test] fast-method-budget}. */
    static final String BUDGET_CODE = "test-budget";

    /** The budget warning: which test, its wall, and the budget it went over. */
    static String overBudget(String uniqueId, long millis, long budgetMs) {
        String method = SlowestTests.methodName(JUnitUniqueIds.methodOf(uniqueId));
        String test = TestEventFields.classFromUniqueId(uniqueId) + (method.isEmpty() ? "" : "#" + method);
        return test + " took " + SlowestTests.duration(millis) + ", over the fast-tier budget of "
                + SlowestTests.duration(budgetMs) + " ([test] fast-method-budget)";
    }

    /**
     * Progress / failure label: optional module and worker id. Rendered by
     * {@link TestFailureInfo#label} — the one owner of the {@code " :: "} separator — with the
     * worker suffix suppressed for a serial run, where {@code [w1]} would say nothing.
     */
    static String progressLabel(String module, String display, int workerId, int workerCount) {
        return TestFailureInfo.label(module, display, workerCount > 1 ? workerId : 0);
    }

    /**
     * Human detail for the live TUI / progress labels: simple class name, or Java-style {@code
     * Class.method(ParamType)} when both are known. Container starts (class-level) use the class
     * alone so the tree rotates through classes under a long Test phase. Never uses the JUnit {@code
     * " > "} display separator — the CLI paints this with Java syntax highlighting.
     */
    static String liveTestDetail(String uniqueId, String display, boolean isTest) {
        String cls = TestEventFields.classFromUniqueId(uniqueId);
        String simple = simpleClassName(cls);
        String d = normalizeTestDisplay(display);
        // Display never shows package FQCNs in param lists (wire may still carry them).
        d = simplifyMethodParams(d);
        if (!isTest) {
            // Class/container: prefer FQCN simple name; fall back to JUnit display name.
            if (!simple.isEmpty()) return simple;
            return simpleClassName(d.isEmpty() ? "" : d);
        }
        if (simple.isEmpty()) return d;
        if (d.isEmpty() || d.equals(simple)) return simple;
        // Already "FooTest.bar" / "FooTest.bar(Path)" (params already simplified).
        if (d.startsWith(simple + ".") || d.startsWith(simple + "(")) return d;
        // Method-only display ("bar" / "bar(Path)" / FQCN params) → Class.method(...).
        return simple + "." + d;
    }

    /**
     * Normalize a JUnit display name into a Java-ish member form: strips surrounding whitespace and
     * rewrites the common {@code "Class > method"} separator to a dot.
     */
    static String normalizeTestDisplay(String display) {
        if (display == null) return "";
        String d = display.trim();
        // JUnit Platform often uses "FooTest > bar" as a composite display.
        int sep = d.indexOf(" > ");
        if (sep > 0) {
            d = d.substring(0, sep).trim() + "." + d.substring(sep + 3).trim();
        }
        return d;
    }

    static String simpleClassName(String fqcn) {
        if (fqcn == null || fqcn.isBlank()) return "";
        int dot = fqcn.lastIndexOf('.');
        return dot < 0 ? fqcn.trim() : fqcn.substring(dot + 1).trim();
    }

    /**
     * Compile test sources with action-cache lookup. Mirrors the compile-main step: same task ID /
     * classpath / output-dir shape, and the same {@code processorPath} + Zinc worker, so annotation
     * processors (Lombok, Immutables, …) run over test sources too. The request is {@link
     * PlannerCompile#testCompileRequest}'s, the same body the forecast keys from.
     */
    static Compiled compileWithCache(
            TaskContext ctx,
            StepWarnings warnings,
            String taskId,
            PlannerCompile.TestCompile compile,
            Path generatedSourceDir,
            Cas cas,
            Path cacheRoot,
            WorkerEnv env)
            throws IOException {
        List<Path> sources = compile.sources();
        Path outputDir = compile.outputDir();
        if (sources.isEmpty()) {
            Files.createDirectories(outputDir);
            return Compiled.NOTHING;
        }

        // Project-qualify so the `tasks/<taskId>` pointer is unique per module
        // (display labels keep the plain base name).
        String cacheTaskId = ActionKey.qualifiedTaskId(taskId, outputDir);
        CompileRequest request = PlannerCompile.testCompileRequest(compile);
        // Action payloads live in the cache CAS; callers may pass the artifact CAS for classpath.
        ActionCache actionCache = new ActionCache(JkStores.cacheCas(cacheRoot), CacheTree.ACTIONS.under(cacheRoot));
        boolean useCache = !SessionContext.current().config().rebuildOr(false);
        Path actions = CacheTree.ACTIONS.under(cacheRoot);
        Path stateDir = ActionKey.stateDir(ActionTree.INCREMENTAL_JAVA.under(actions), taskId, outputDir);
        // Read once: every classpath entry is fingerprinted, and the reweigh and the compile key on the same lines.
        List<String> classpathTokens = ActionKey.javacClasspathTokens(request);

        // Reweight the bar slice from the real request: a CAS hit is a cheap
        // restore (3), else a full compile. Same key JavaCompile uses.
        if (useCache) {
            try {
                boolean restores = actionCache
                        .lookup(JavaCompile.key(cacheTaskId, request, BuildIdentity.cacheKeyVersion(), classpathTokens))
                        .isPresent();
                ctx.reweight(restores ? EffortWeights.RESTORE : EffortWeights.compileWeight(sources.size()));
            } catch (Exception e) {
                /* keep the up-front estimate */
                Log.debug("compileWithCache: keep the up-front estimate", e);
            }
        }
        if (Perf.enabled() && TaskNames.COMPILE_TEST.equals(taskId)) {
            Perf.note(
                    "live-compile-test " + outputDir,
                    "key",
                    JavaCompile.key(cacheTaskId, request, BuildIdentity.cacheKeyVersion(), classpathTokens),
                    "cp",
                    request.classpath().size(),
                    "src",
                    sources.size(),
                    "pp",
                    compile.processorPath().size(),
                    "release",
                    compile.release(),
                    "javaHome",
                    compile.javaHome(),
                    "out",
                    outputDir,
                    "X",
                    classpathTokens);
        }
        ctx.label(taskId + ": " + sources.size() + " sources");
        Path gen = generatedSourceDir != null
                ? generatedSourceDir
                : CacheTree.GENERATED.under(cacheRoot).resolve(cacheTaskId);
        Files.createDirectories(gen);
        Path workerJar = PluginJar.JAVA_COMPILER.locate(cas);
        JavaCompile.Result r;
        try {
            r = JavaCompile.run(
                    cacheTaskId,
                    PlannerCompile.compileLabel(ctx, taskId),
                    request,
                    BuildIdentity.cacheKeyVersion(),
                    useCache,
                    true,
                    actionCache.cas(),
                    actionCache,
                    stateDir,
                    workerJar,
                    gen,
                    env,
                    classpathTokens);
        } finally {
            HeapNotes.flush(ctx);
        }
        ctx.waited(Duration.ofMillis(r.waitMillis()));
        PlannerCompile.warnMovedSources(ctx, r.movedSources());
        // Surface javac diagnostics by severity — errors fail, warnings (e.g.
        // deprecation/unchecked) are shown but don't. Mirrors the main-compile
        // step so test sources report warnings the same way.
        boolean errored = JavacDiagnostics.report(
                ctx, request.classpath(), ClasspathResolver.COMPILE_TEST, r.diagnostics(), r.replayed());
        if (!r.success()) {
            // A failure must never be silent: if the compiler produced no ERROR
            // diagnostic (crash, swallowed output), say so explicitly.
            if (!errored) {
                ctx.error("javac", "test compile failed without compiler diagnostics (outcome: " + r.outcome() + ")");
            }
            return Compiled.FAILED;
        }
        warnings.add(JavacDiagnostics.TOOL, r.warnings());
        if (r.cacheHit()) {
            ctx.label(taskId + ": cache hit " + r.actionKey().substring(0, 8));
            return new Compiled(true, true, r.actionKey());
        }
        ctx.label(taskId + ": compiled " + sources.size() + " sources"
                + (r.missReason().isEmpty() ? "" : " · " + r.missReason()));
        return new Compiled(true, false, r.actionKey());
    }

    /**
     * How a test compile ended. The step reports itself a cache hit only when every compiler it ran
     * restored.
     *
     * @param ok false when the compile failed
     * @param restored the compile restored its record or had nothing to compile
     * @param actionKey the compile's action key, a run-tests stamp input; {@code null} when it failed
     *     or had nothing to compile
     */
    public record Compiled(
            boolean ok, boolean restored, @Nullable String actionKey) {

        static final Compiled FAILED = new Compiled(false, false, null);

        /** Nothing to compile. */
        static final Compiled NOTHING = new Compiled(true, true, null);
    }
}
