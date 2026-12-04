// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.TestSelection;
import cc.jumpkick.config.WorkspaceClasspath;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.TestJvm;
import cc.jumpkick.orchestrator.TestClassMatch;
import cc.jumpkick.runtime.CoverageTools;
import cc.jumpkick.runtime.PlannerTails;
import cc.jumpkick.runtime.TestStampInputs;
import cc.jumpkick.test.ForkSpec;
import cc.jumpkick.test.SuiteEnvReads;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import org.jspecify.annotations.Nullable;

/**
 * A member's test runs: one {@code java:test} action per launch of its tests under the request's
 * selection ({@link TestPick}), each reading the test classes, the main classes, the siblings' and
 * the packages' jars and the worker jars jk's launcher names, keyed on what the suite was found to
 * read and the environment jk fixes; then the coverage report when the request asks for one.
 */
final class CaseLaunches {

    private CaseLaunches() {}

    /** The member's test runs, added to {@code out}. */
    static void plan(MemberActions a, List<String> suiteRoots, boolean fixtures, List<Object> out) throws IOException {
        // The launches of the member's tests under the request's selection (TestPick): its default
        // suite alone when the request selects nothing; none when it has none of the suites asked
        // for, or its test sources declare no class the --class patterns name.
        Members.Member m = a.m;
        Planner.Picked picked = a.seams.picked();
        TestPick pick = picked.pick();
        List<TestPick.Launch> launches = pick.launches(m);
        if (pick.given) {
            TestSelection sel = pick.forMember(m);
            TestSelection.Resolved resolved = pick.suitesOf(m, sel);
            picked.missing.addAll(resolved.missing());
            picked.known.addAll(resolved.discovered());
            if (!resolved.suites().isEmpty()) picked.anySuite = true;
            List<String> roots = new ArrayList<>(List.of(a.l.testRoot()));
            roots.addAll(suiteRoots);
            if (!pick.mayMatch(m, sel, roots)) launches = List.of();
            else if (!sel.classes().isEmpty()) picked.matched = true;
        }
        if (launches.isEmpty()) return;
        List<Object> common = new ArrayList<>();
        common.add(J.obj("role", "test-classes", "action", a.compileTest, "output", "test-classes"));
        // [test] on-jar: the tests read the module's jar, as the build's own test classpath holds it
        // (Gradle's java-test-fixtures): what the jar leaves out ([jar] exclude) is not there.
        if (a.b.build().testScan().onJar() && a.want.jar())
            common.add(J.obj("role", "classpath", "action", a.prefix + "java:jar", "output", "jar"));
        else common.add(J.obj("role", "classpath", "action", a.classes, "output", "classes"));
        if (fixtures) common.add(J.obj("role", "classpath", "action", a.compileFixtures, "output", "classes"));
        // Tests with a module descriptor of their own run on the module path (CaseRun, TestModules),
        // where a sibling is the module its jar is: they read the siblings' jars. Other tests read
        // the classes trees, ready before a jar is written.
        boolean modular = TestModules.declared(m.dir().resolve(a.l.testRoot()));
        for (Planner.SiblingOutput s : a.withCompiledTests(
                a.seams.graph().siblings(m, WorkspaceClasspath.TEST_SCOPES, true, modular, a.seams.outputs()))) {
            common.add(J.obj("role", "classpath", "action", s.action(), "output", s.output()));
        }
        // What the project's tests see is its own test classpath; the launcher and engines jk adds,
        // and what only they bring, load beside jk's runner below it (CaseRun, TestBoot).
        // A jar the member's plugins provide that plugs into the JUnit Platform (IntelliJ's test
        // framework registers a launcher session listener) needs the launcher on its class path.
        List<Resolutions.Pkg> own = new ArrayList<>(a.r.testRuntime());
        boolean beside = PluginProvided.plugsIntoLauncher(a.provided.testRuntime());
        if (!beside) own.removeAll(a.r.testRunner());
        Planner.addPackages(common, own, "classpath");
        if (!beside) Planner.addPackages(common, a.r.testRunner(), CaseRun.RUNNER_CLASSPATH);
        // What the member's plugin steps hand every test JVM (Quarkus's serialized test model), and
        // the jars its plugins provide them (the IntelliJ distribution, PluginProvided).
        common.addAll(a.testJvmInputs);
        common.addAll(a.provided.testRuntime().inputs());
        Map<String, Object> workerJars = workerJars(a, common);
        List<String> testIds = new ArrayList<>();
        CoverageTools.@Nullable Jacoco jacoco = null;
        for (TestPick.Launch launch : launches) {
            Map<String, Object> action = testAction(a, launch, new ArrayList<>(common), workerJars);
            out.add(action);
            if (pick.coverage || pick.debug != null) {
                if (pick.coverage && jacoco == null) jacoco = Coverage.jacoco(a.seams.resolutions(), m);
                underAgents(action, m, pick, jacoco);
                testIds.add(J.str(action, "id"));
            }
        }
        if (pick.coverage && jacoco != null && !testIds.isEmpty()) {
            out.add(Coverage.reportAction(
                    m,
                    jacoco,
                    a.classes,
                    testIds,
                    PlannerTails.sourceJarRoots(a.b, m.dir(), m.simpleLayout()),
                    a.jdk.home(),
                    a.code));
        }
    }

    /**
     * The worker jars jk's launcher names to the suite (-Djk.<worker>.plugin.jar): a sibling's jar
     * as an input of {@code ins}, else (a worker no member builds) the jar jk's store holds, by
     * digest. Returns each worker's jar path for the spec ({@code ""} for one an input brings).
     */
    private static Map<String, Object> workerJars(MemberActions a, List<Object> ins) throws IOException {
        Map<String, Object> workerJars = new LinkedHashMap<>();
        if (!a.m.javaWorkspace()) return workerJars;
        for (Map.Entry<String, String> w :
                TestStampInputs.testStampWorkerJars(a.m.dir(), a.b).entrySet()) {
            Planner.SiblingOutput o = a.seams.outputs().get(SiblingGraph.norm(Path.of(w.getValue())));
            if (o != null) {
                ins.add(J.obj("role", "worker-jar", "name", w.getKey(), "action", o.action(), "output", o.output()));
                // and the POM beside it, which the suite's worker launch reads
                if (o.action().endsWith(":" + Planner.KIND_JAR) && o.output().equals("jar"))
                    ins.add(J.obj("role", "worker-pom", "name", w.getKey(), "action", o.action(), "output", "pom"));
                workerJars.put(w.getKey(), "");
            } else {
                a.seams
                        .picked()
                        .readFiles
                        .add(SiblingGraph.norm(Path.of(w.getValue())).toString());
            }
            if (o == null && Files.isRegularFile(Path.of(w.getValue()))) {
                ins.add(J.obj(
                        "role",
                        "worker-jar",
                        "name",
                        w.getKey(),
                        "digest",
                        "sha256:" + Hashing.sha256Hex(Path.of(w.getValue()))));
                workerJars.put(w.getKey(), w.getValue());
            }
        }
        return workerJars;
    }

    /** How one launch's test JVMs start: the fork, the JVM flags, the split, the environment jk fixes. */
    private record Jvms(
            ForkSpec fork,
            List<String> moduleJvm,
            List<String> jvmArgs,
            Path wallsFile,
            TestJvms.Plan plan,
            Map<String, Object> fixedEnv,
            SuiteEnvReads.Policy policy,
            int sources,
            String basis) {}

    private static Jvms jvms(MemberActions a, TestPick.Launch launch, TestInputs.Plan reads) {
        JkBuild b = a.b;
        // How jk's launcher forks the launch (TestLaunch.forkSpec: -ea, the fast tier's walls, a
        // home per JVM for a suite that runs engines), and over how many JVMs.
        ForkSpec fork = launch.fork();
        List<String> jvmArgs = new ArrayList<>(fork.leading());
        // [test] jvm-args and system properties, the profile's jvm-args, the suite's own flags.
        List<String> moduleJvm = new ArrayList<>(testJvmArgs(b));
        // Tests written for a JDK that let them reflect into its packages, on one that does not.
        Path testHome = Path.of(a.testJdk.home());
        if (TestJdk.opensBase(TestJdk.testRelease(a.m), Planner.feature(testHome)))
            moduleJvm.addAll(0, TestJdk.baseOpens(testHome));
        if (a.profile != null) moduleJvm.addAll(a.profile.jvmArgs());
        moduleJvm.addAll(launch.settings().forkArgs());
        jvmArgs.addAll(moduleJvm);
        Path wallsFile = TestJvms.wallsFile(reads.readsFile());
        // The split the last run recorded (a count), not its walls: those move with every run.
        int split = TestJvms.readSplit(TestJvms.splitFile(reads.readsFile()));
        long firstHeap = TestJvms.firstHeap();
        // The suite's test sources: the cold split's count, and what a remembered heap grows with.
        int sources = testSources(a.m);
        TestJvms.Plan jvms = TestJvms.planSplit(
                jvmArgs,
                split,
                split == 0 ? sources : 0,
                Runtime.getRuntime().availableProcessors(),
                a.seams.testWidth(),
                firstHeap);
        // A plugin's test application held for the JVM's life (Quarkus's): one JVM, as Surefire's
        // one fork runs it, unless the member's own [test] classes-per-jvm says otherwise.
        if (a.oneTestJvm && b.build().testJvm().classesPerJvm() <= 0) jvms = TestJvms.one(jvmArgs, firstHeap);
        // [test] workers pins the suite's JVMs (1: one JVM, as Surefire's one fork, never split), and
        // how many of a suite run a fresh JVM per class run at once.
        Integer pinned = b.build().testWorkers();
        if (pinned != null && pinned > 0) jvms = TestJvms.pinned(pinned, jvmArgs, firstHeap);
        if (b.build().testJvm().classesPerJvm() > 0) {
            jvms = TestJvms.perClass(
                    jvms, jvmArgs, sources, Runtime.getRuntime().availableProcessors(), firstHeap);
        }
        Map<String, Object> fixedEnv = new LinkedHashMap<>(reads.fixedEnv());
        // A suite's env over the module's, the profile's over both (jk's TestLaunch and Profile).
        fixedEnv.putAll(launch.settings().env());
        if (a.profile != null) fixedEnv.putAll(a.profile.env());
        fork.env().forEach(fixedEnv::putIfAbsent);
        // What a heap remembered for the suite's JVMs holds under: their JDK's line and the flags and
        // JVM shape that change what a JVM holds; another basis starts on the first heap again.
        String basis = "jdk " + Planner.feature(testHome) + " jvm " + String.join(" ", jvmArgs) + " per-jvm "
                + b.build().testJvm().classesPerJvm();
        return new Jvms(
                fork, moduleJvm, jvmArgs, wallsFile, jvms, fixedEnv, SuiteEnvReads.Policy.of(b), sources, basis);
    }

    /** One launch's test action over {@code ins} (the inputs every launch shares, copied). */
    private static Map<String, Object> testAction(
            MemberActions a, TestPick.Launch launch, List<Object> ins, Map<String, Object> workerJars)
            throws IOException {
        Members.Member m = a.m;
        TestPick pick = a.seams.picked().pick();
        String testId = a.prefix + "java:test" + launch.suffix();
        String resultsDir = "test-results" + launch.suffix();
        // What the tests read besides their classes: the caller's variables by name (keyed by
        // jkd, value or unset), the files a run was found to read, the environment jk fixes. A
        // launch of a selection records its reads apart from the default suite's, as jk does.
        TestInputs.Plan reads = TestInputs.of(m, launch.recorded());
        reads.addReads(a.seams.picked().readFiles, a.seams.picked().readListings);
        for (String name : reads.callerNames()) ins.add(J.obj("role", "env", "env", name));
        Jvms jvms = jvms(a, launch, reads);
        return J.obj(
                "id",
                testId,
                "member",
                m.id(),
                "kind",
                Planner.KIND_TEST,
                "label",
                "test",
                "stage",
                "test",
                "inputs",
                ins,
                "outputs",
                J.list(
                        J.obj("name", Planner.LIVE_RESULTS, "path", resultsDir + ".live.jsonl", "kind", "file"),
                        J.obj("name", "test-results", "path", resultsDir, "kind", "dir")),
                // The JDK the tests run on, exactly: an update re-runs them.
                "toolchain",
                a.testJdk.toolchain(),
                "toolchainExact",
                true,
                "cacheable",
                reads.uncacheable() == null ? null : false,
                // Run slots per test JVM (TestJvms.SLOTS_PER_JVM), and the memory they may grow
                // to and are expected to hold: jkd admits the suite against the host's budget on
                // what they hold (it charges what is resident when that is more), under the
                // ceiling. Their memory grows with how many there are (cost.scale): jkd scales
                // the peak it remembers for them by it.
                "cost",
                J.obj(
                        "weight",
                        Weights.test(jvms.sources()),
                        "threads",
                        jvms.plan().slots(),
                        "childBytes",
                        jvms.plan().childBytes(),
                        "childReserveBytes",
                        jvms.plan().reserveBytes(),
                        "scale",
                        jvms.plan().jvms(),
                        // What one JVM needs of a heap the pack plans: jkd remembers it per JDK
                        // line and flags (childBasis), grows it with the suite's sources
                        // (childSize) and hands it back (TestHeaps). A suite's own -Xmx: neither.
                        "childSize",
                        jvms.plan().heapBytes() > 0 ? jvms.sources() : null,
                        "childBasis",
                        jvms.plan().heapBytes() > 0 ? jvms.basis() : null),
                // The test JVMs start with the job's environment (the caller's), as far as the
                // module's [env] policy lets them see it; what they read of it is keyed.
                "jobEnv",
                true,
                "key",
                reads.withReadable(testKey(a, launch, pick, reads, jvms)),
                "run",
                J.obj(
                        "worker",
                        J.obj(
                                "pool",
                                PackWorkerMain.POOL_JUNIT,
                                "spec",
                                testSpec(a, launch, pick, reads, jvms, workerJars))),
                // The live report first: on a cache hit its cases replay before the rest, as they ran.
                "reports",
                J.list(
                        J.obj("output", Planner.LIVE_RESULTS, "format", Planner.REPORT_FORMAT),
                        J.obj("output", "test-results", "format", Planner.REPORT_FORMAT)),
                "tests",
                J.obj("results", "native"));
    }

    private static Map<String, Object> testKey(
            MemberActions a, TestPick.Launch launch, TestPick pick, TestInputs.Plan reads, Jvms jvms) {
        return Planner.key(
                a.code,
                "excludeTags",
                String.join(",", Planner.defaultSuiteExcludes(a.b)),
                // A selection's runner arguments and suites; absent for the default suite,
                // whose key is what it was before selections were read.
                "selection",
                pick.given ? String.join(",", launch.suites()) + " " + String.join(" ", launch.runnerArgs()) : null,
                "jvm",
                MiniJson.write(new ArrayList<Object>(jvms.moduleJvm())),
                "jvmModules",
                JvmModules.token(a.b, a.m.dir()),
                "fork",
                jvms.fork().token(),
                // A JVM per N classes changes what a class shares with the others: its own key.
                "classesPerJvm",
                a.b.build().testJvm().classesPerJvm() > 0
                        ? Integer.toString(a.b.build().testJvm().classesPerJvm())
                        : null,
                // Off, a failed class that would pass apart fails the run: another result.
                "rerunApart",
                a.b.build().testJvm().rerunApart() ? null : "false",
                "envPolicy",
                policyToken(jvms.policy()),
                "env",
                TestInputs.envToken(jvms.fixedEnv()),
                "reads",
                reads.readsKey(),
                "network",
                Boolean.toString(reads.networkAllowed()),
                // The report's format: a result cached in another one replays nothing.
                "report",
                Planner.REPORT_FORMAT);
    }

    private static Map<String, Object> testSpec(
            MemberActions a,
            TestPick.Launch launch,
            TestPick pick,
            TestInputs.Plan reads,
            Jvms jvms,
            Map<String, Object> workerJars) {
        Members.Member m = a.m;
        SuiteEnvReads.Policy policy = jvms.policy();
        return J.obj(
                "op",
                "test",
                "runnerArgs",
                new ArrayList<Object>(launch.runnerArgs()),
                "failWhenEmpty",
                pick.given && TestClassMatch.namesClasses(pick.forMember(m))
                        ? TestPick.noMatch(pick.forMember(m).classes())
                        : null,
                "jvmArgs",
                new ArrayList<Object>(jvms.jvmArgs()),
                JvmModules.SPEC,
                JvmModules.spec(JvmModules.of(a.b, a.m.dir())),
                PluginProvided.SPEC,
                a.provided.testRuntime().spec(),
                "trailingJvmArgs",
                new ArrayList<Object>(jvms.fork().trailing()),
                "jvms",
                jvms.plan().jvms(),
                "classesPerJvm",
                a.b.build().testJvm().classesPerJvm() > 0
                        ? a.b.build().testJvm().classesPerJvm()
                        : null,
                // [test] idle-timeout: the silence after which a test JVM is taken for hung (TestWatch).
                "idleTimeoutMs",
                a.b.build().testIdleTimeoutMs() > 0 ? a.b.build().testIdleTimeoutMs() : null,
                "heapBytes",
                jvms.plan().heapBytes() > 0 ? jvms.plan().heapBytes() : null,
                "workerHomes",
                jvms.fork().workerHomes(),
                "wallsFile",
                jvms.wallsFile().toString(),
                // [test] rerun-apart = false: a split suite's failed classes are not run again apart.
                "rerunApart",
                a.b.build().testJvm().rerunApart() ? null : false,
                "envPolicy",
                J.obj(
                        "strict",
                        policy.strict(),
                        "scope",
                        new ArrayList<Object>(policy.scope()),
                        "declared",
                        new ArrayList<Object>(policy.declared())),
                "env",
                jvms.fixedEnv(),
                "callerEnv",
                new ArrayList<Object>(reads.callerNames()),
                "javaHome",
                a.testJdk.home(),
                "workspace",
                (m.javaRoot() == null ? m.dir() : m.javaRoot()).toString(),
                "reads",
                reads.readsToken(),
                "readsFile",
                reads.readsFile().toString(),
                "readsWorkspace",
                reads.readsWorkspace().toString(),
                "networkAllowed",
                reads.networkAllowed(),
                "workerJars",
                workerJars.isEmpty() ? null : workerJars);
    }

    /**
     * A test action under jk test -T or -U ({@link Coverage}): the agents in its spec and its key,
     * and it runs rather than replays, as under jk's engine; a debugged one is a single JVM.
     */
    @SuppressWarnings("unchecked")
    private static void underAgents(
            Object action, Members.Member m, TestPick pick, CoverageTools.@Nullable Jacoco jacoco) {
        Map<String, Object> a = (Map<String, Object>) action;
        Map<String, Object> spec = J.map(J.map(J.map(a, "run"), "worker"), "spec");
        if (pick.coverage && jacoco != null) spec.put("coverage", Coverage.testSpec(m, jacoco));
        if (pick.debug != null) {
            spec.put("debug", pick.debug);
            spec.put("jvms", 1);
        }
        a.put("cacheable", false);
        List<Object> material = (List<Object>) J.map(a, "key").get("material");
        material.add(J.obj(
                "name",
                "agents",
                "value",
                (pick.coverage && jacoco != null ? "jacoco " + jacoco.version() : "")
                        + (pick.debug != null ? " debug " + pick.debug : "")));
    }

    /** A module's {@code [env]} policy for its test JVMs as key material. */
    static String policyToken(SuiteEnvReads.Policy p) {
        return (p.strict() ? "strict" : "open") + " scope=" + String.join(",", p.scope()) + " declared="
                + String.join(",", new TreeSet<>(p.declared()));
    }

    /**
     * {@code [test] locale} and {@code timezone} as {@code -Duser.*} flags (en-US and UTC unless the
     * module says otherwise, none under {@code inherit}), then {@code [test] jvm-args}, then {@code
     * [test] system-properties} as {@code -D} flags: jk's {@link TestJvm#flags}, so a suite walks the
     * same default locale and zone on every host, as under jk's engine.
     */
    static List<String> testJvmArgs(JkBuild b) {
        return new ArrayList<>(b.build().testJvm().flags());
    }

    /** The suffixes of the test sources {@link #testSources} counts: Java's, as the cold split always has. */
    private static final List<String> TEST_SOURCES = List.of(".java");

    /**
     * The Java test source files of {@code m}: under each language's test root and each {@code
     * [test] extra-src} entry, a directory counted once. What a suite that recorded no split is
     * split by ({@link TestJvms#COLD_CLASSES_PER_JVM}): guava-tests' 600 test classes are all in its
     * extra-src {@code test}, and a count of {@code src/test/java} alone ran them in one JVM.
     */
    static int testSources(Members.Member m) {
        Set<Path> roots = new LinkedHashSet<>();
        for (String r : Langs.roots(m, true)) roots.add(m.dir().resolve(r).normalize());
        for (String r : m.build().build().testExtraSrc())
            roots.add(m.dir().resolve(r).normalize());
        int n = 0;
        for (Path root : roots) {
            for (String suffix : TEST_SOURCES) n += countFiles(root, ".", suffix);
        }
        return n;
    }

    /** The files under {@code dir/rel} ending in {@code suffix}; 0 when there is no such directory. */
    static int countFiles(Path dir, String rel, String suffix) {
        int[] n = {0};
        try {
            Path root = dir.resolve(rel);
            if (!Files.isDirectory(root)) return 0;
            PathUtil.forEachRegularFile(root, (f, x) -> {
                if (f.toString().endsWith(suffix)) n[0]++;
            });
        } catch (IOException e) {
            return n[0];
        }
        return n[0];
    }
}
