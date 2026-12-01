// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.engine.plugin.WorkerCommands;
import cc.jumpkick.engine.plugin.WorkerLeases;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.plugin.process.PluginMain;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.test.SandboxJvmFlags;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteHeapRun;
import cc.jumpkick.testrunner.TestRunner;
import cc.jumpkick.testrunner.boot.TestBoot;
import cc.jumpkick.util.KeychainSandbox;
import com.sun.management.OperatingSystemMXBean;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.Writer;
import java.lang.management.ManagementFactory;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentLinkedDeque;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import org.jspecify.annotations.Nullable;

/**
 * One test execution: jk's test runner ({@code plugins/test-runner}, entry {@link PluginMain})
 * in a JVM of its own on the module's test runtime classpath, its {@code ##JKT:} event lines
 * translated into the neutral test model and written to the action's results report, which the
 * host's test/collect hands to jkd (so a cache hit replays them).
 */
final class CaseRun {

    /** The runner's own protocol prefix, as its plugin manifest declares it. */
    private static final String PREFIX = new TestRunner().manifest().protocolPrefix();

    /**
     * The test action's input role of the packages only the test platform jk adds reaches
     * ({@code Resolutions.Resolved#testRunner}): loaded with jk's runner, below the tests' class path.
     */
    static final String RUNNER_CLASSPATH = "runner-classpath";

    /** jk's runner and the packages of {@link #RUNNER_CLASSPATH}, as the test JVM's runner loader reads them. */
    private final List<String> runnerPath = new ArrayList<>();

    /**
     * The {@code [type:value]} segments of a JUnit unique id, in order: what the pattern {@code
     * \\[([^:\\]]+):([^\\]]*)\\]} finds, read without a regex (two per case of a million-case suite,
     * on the thread that reads the test JVM's output: guava's pump spent a third of its time
     * matching it). Every other element is a type, the one after it its value.
     */
    static List<String> segments(String uniqueId) {
        List<String> out = new ArrayList<>(8);
        int n = uniqueId.length();
        int from = 0;
        while (from < n) {
            int open = uniqueId.indexOf('[', from);
            if (open < 0) break;
            int j = open + 1;
            while (j < n && uniqueId.charAt(j) != ':' && uniqueId.charAt(j) != ']') j++;
            if (j == open + 1 || j >= n || uniqueId.charAt(j) != ':') {
                from = open + 1;
                continue;
            }
            int close = uniqueId.indexOf(']', j + 1);
            if (close < 0) {
                from = open + 1;
                continue;
            }
            out.add(uniqueId.substring(open + 1, j));
            out.add(uniqueId.substring(j + 1, close));
            from = close + 1;
        }
        return out;
    }

    private final PackWorkerMain.Exec x;
    private final Rpc.Call call;
    private final Map<String, Object> spec;
    /** The cases reported, spooled beside the results ({@link CaseSpool}); opened by {@link #run}. */
    private @Nullable CaseSpool cases;
    /** What the test JVMs held together ({@link ChildPeak}); opened by {@link #run}. */
    private @Nullable ChildPeak childPeak;

    private final List<String> errors = new ArrayList<>();
    private final ArrayDeque<String> tail = new ArrayDeque<>();
    /** The open nodes a reported case sits directly under. */
    private final CaseParents parentsOfCases = new CaseParents();

    /**
     * The unique ids of the open nodes a reported case sits directly under, each removed as it
     * ends: a container ends after every node under it, so nothing asks about it as a parent
     * again, and the set holds the containers open now, not every parent of a million-case suite
     * (guava: the host's heap grew past the 0.9 GiB jkd leased it and the run started over).
     */
    static final class CaseParents {
        private final Set<String> open = ConcurrentHashMap.newKeySet();

        /** A case was reported under {@code parent}. */
        void caseUnder(String parent) {
            open.add(parent);
        }

        /**
         * Node {@code uid} of {@code type} ended ({@code kind} finished or skipped, its {@code
         * status}): whether it is only the container of the cases reported under it ({@link
         * #containerOfCases}); a container is forgotten as a parent.
         */
        boolean ended(String type, String kind, String status, String uid) {
            boolean ofCases = containerOfCases(type, kind, status, uid, open);
            if (!type.equals("TEST")) open.remove(uid);
            return ofCases;
        }

        int size() {
            return open.size();
        }
    }

    /** The wall of each top-level class this run finished, for the next plan's split. */
    private final Map<String, Long> classWalls = new ConcurrentHashMap<>();

    /** The top-level classes this run's test JVMs finished (their class container ended). */
    private final Set<String> finishedClasses = ConcurrentHashMap.newKeySet();

    CaseRun(PackWorkerMain.Exec x, Map<String, Object> spec, Rpc.Call call) {
        this.x = x;
        this.call = call;
        this.spec = spec;
    }

    PackWorkerMain.Outcome run() throws IOException, InterruptedException {
        Path results = x.output("test-results");
        Files.createDirectories(results);
        try (CaseSpool spool = new CaseSpool(results.resolveSibling("." + results.getFileName() + ".cases"));
                ChildPeak peak = new ChildPeak()) {
            cases = spool;
            childPeak = peak;
            try {
                return runSpooled(results);
            } finally {
                x.childPeak.set(peak.peakBytes());
            }
        } finally {
            cases = null;
            childPeak = null;
        }
    }

    private PackWorkerMain.Outcome runSpooled(Path results) throws IOException, InterruptedException {
        List<Path> testClasses = x.inputs("test-classes");
        if (testClasses.isEmpty()) {
            write(results);
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
        }
        Path scratch = results.resolveSibling("." + results.getFileName() + ".scratch");
        PathUtil.deleteRecursively(scratch);
        Files.createDirectories(scratch.resolve("tmp"));
        // The runner scans the compile's tree for test classes and loads them through the
        // classpath, where they are seen at a target/test-classes path.
        Path scan = testClasses.get(0);
        Set<String> cp = new LinkedHashSet<>();
        cp.add(TestClassesPath.seen(scan, scratch, x).toString());
        for (Path p : x.inputs("classpath")) cp.add(p.toString());
        // The runner's jar is self-contained (it carries the plugin SDK and host classes it runs on);
        // it and the platform jars jk adds load below the tests' class path (TestBoot), which holds
        // what the build declared and the one boot class.
        runnerPath.add(codeSource(TestRunner.class));
        for (Path p : x.inputs(RUNNER_CLASSPATH)) runnerPath.add(p.toString());
        Map<String, Object> env = J.map(spec, "env");
        String javaHomeSpec = J.str(spec, "javaHome");
        Path javaHome = javaHomeSpec == null || javaHomeSpec.isBlank()
                ? Path.of(System.getProperty("java.home"))
                : Path.of(javaHomeSpec);
        // A multi-release classes tree's versioned classes ahead of it, as this JDK reads the jar.
        List<String> ordered = Versions.classpath(new ArrayList<>(cp), Planner.feature(javaHome));
        cp.clear();
        cp.addAll(ordered);
        cp.add(TestBootFiles.write(scratch.resolve("boot")).toString());
        // What the suite reads, recorded as jk's engine records it: files through JFR, the
        // caller's variables through the environment probe; every JVM of the run records there.
        String runner = codeSource(TestRunner.class);
        TestReads reads = TestReads.start(scratch.resolve("reads"), Path.of(runner), testClasses.get(0));
        // The temp root is the sandbox's (outside the project) when jk's test environment names
        // one: a test may assume its @TempDir is not under the working directory.
        Object tmp = env.get("TMPDIR");
        Path tmpRoot = tmp == null ? scratch.resolve("tmp") : Path.of(String.valueOf(tmp));
        Files.createDirectories(tmpRoot);
        Map<String, String> childEnv = childEnv(
                callerEnv(x.jobEnv(), policy(J.map(spec, "envPolicy"))),
                x.env(),
                J.strs(spec, "callerEnv"),
                env,
                javaHome);
        Path wallsFile = J.str(spec, "wallsFile") == null ? null : Path.of(J.str(spec, "wallsFile"));
        Map<String, Long> walls = wallsFile == null ? Map.of() : TestJvms.readWalls(wallsFile);
        // The runner's selection (jk's ForkSpec.runnerArgs: class filter, methods, tags, suites),
        // planned by the host; a spec from before it carried them names the excluded tags alone.
        List<String> tags = spec.containsKey("runnerArgs") ? J.strs(spec, "runnerArgs") : RunnerArgs.excludeTags(spec);
        int want = (int) Math.max(1, J.num(spec, "jvms", 1));
        x.event("label", J.obj("text", "testing " + scan.getFileName()));

        // The classes that passed under this action's key in an earlier, red run (jkd's ledger):
        // they need not run again, and jkd replays what they reported (jk's TestClassLedger).
        List<String> settled = RunnerArgs.leavable(tags) ? J.strs(x.params, "settled") : List.of();
        PackWorkerMain.settleBeforeTestJvms();
        // A JVM per classes-per-jvm classes runs the suite as a pull queue, however many at once.
        boolean pulled = want > 1 || classesPerJvm(spec) > 0;
        List<String> queue = pulled ? discover(cp, childEnv, tmpRoot, scratch, scan, javaHome, tags) : null;
        if (queue != null && !settled.isEmpty()) {
            List<String> kept = new ArrayList<>(queue);
            kept.removeAll(settled);
            for (String c : queue) if (settled.contains(c)) x.leftOut.add(c);
            queue = kept;
        } else if (!settled.isEmpty()) {
            tags = RunnerArgs.withoutClasses(tags, settled);
            x.leftOut.addAll(settled);
        }
        if (queue != null && queue.isEmpty() && !x.leftOut.isEmpty()) {
            PathUtil.deleteRecursively(scratch);
            write(results);
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
        }
        int jvms = queue == null ? 1 : Math.min(want, queue.size());
        split = queue != null && (jvms > 1 || classesPerJvm(spec) > 0);
        // Fewer at once when jkd reserved their memory for fewer: the same queue, run narrower.
        jvms = TestJvms.leased(jvms, J.num(x.params, "scale", 0), note -> diagnostic("info", "java:test-jvms", note));
        long ranFrom = Clock.SYSTEM.nanos();
        startOnRememberedRung(want, jvms);
        int exit;
        if (!split) {
            Path argfile = argfile(scratch, 0, cp, tmpRoot, reads.flags(), List.of("--scan-classpath=" + scan), tags);
            exit = runOne(argfile, childEnv, javaHome, null);
        } else {
            exit = runSplit(
                    TestJvms.order(queue, walls), jvms, cp, childEnv, tmpRoot, scratch, scan, javaHome, reads, tags);
        }
        if (exit != 0 && J.num(spec, "heapBytes", 0) > 0) {
            exit = climb(exit, jvms, cp, childEnv, tmpRoot, scratch, scan, javaHome, reads, tags);
            // Where the ladder ended, for every JVM the suite plans: jkd leases that much to the
            // next run, which starts there (startOnRememberedRung), whether this climb asked jkd
            // for more or fit in what the suite already held.
            if (climbedTo > 0) x.childCeiling.set(want * TestJvms.perJvm(climbedTo));
        }
        long ranMs = (Clock.SYSTEM.nanos() - ranFrom) / 1_000_000;
        if (wallsFile != null && !classWalls.isEmpty()) rememberWalls(wallsFile, walls, queue, jvms, ranMs);
        String uncacheable = settleReads(reads, cp, javaHome, results, env.keySet());
        PathUtil.deleteRecursively(scratch);
        write(results);
        long failed = spool().failed();
        // A selection that names its classes and ran no test is a typo or a filter that dropped
        // them, never a green run (jk's TestClassMatch).
        String noMatch = J.str(spec, "failWhenEmpty");
        if (noMatch != null && spool().isEmpty() && exit == 0 && x.leftOut.isEmpty()) {
            diagnostic("error", "no-tests-matched", noMatch);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 0);
        }
        if (exit == 0 && failed == 0) return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0, uncacheable);
        if (failed == 0) {
            String why;
            synchronized (tail) {
                why = errors.isEmpty() ? "the test JVM exited " + exit + lastLines() : errors.get(0);
            }
            x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", why)));
        }
        return new PackWorkerMain.Outcome("failed", exit == 0 ? 1 : exit, List.of(), (int) Math.max(failed, 1));
    }

    /**
     * The walls this run measured over the ones it was planned with, for the next plan's split of
     * the classes over JVMs (and the split itself beside the reads file, {@link
     * TestJvms#splitAfter} this run's {@code ran} JVMs and {@code ranMs}); classes no longer queued
     * are forgotten. Unwritten, the next plan splits as this one did.
     */
    private void rememberWalls(
            Path wallsFile, Map<String, Long> walls, @Nullable List<String> queue, int ran, long ranMs) {
        Map<String, Long> next = new LinkedHashMap<>(walls);
        next.putAll(classWalls);
        if (queue != null) next.keySet().retainAll(new HashSet<>(queue));
        try {
            TestJvms.writeWalls(wallsFile, next);
            String readsFile = J.str(spec, "readsFile");
            if (readsFile != null && !readsFile.isBlank()) {
                TestJvms.writeSplit(
                        TestJvms.splitFile(Path.of(readsFile)),
                        TestJvms.splitAfter(next, Runtime.getRuntime().availableProcessors(), ran, ranMs));
            }
        } catch (IOException unwritten) {
            // the next plan splits as this one did
        }
    }

    /**
     * What the suite read, settled against what its key already holds (the classpath, the JDK,
     * this member's outputs): why its result may not be cached, said as a note, or null.
     */
    private @Nullable String settleReads(
            TestReads reads, Set<String> cp, Path javaHome, Path results, Set<String> envNames) throws IOException {
        List<Path> keyed = new ArrayList<>();
        for (String entry : cp) keyed.add(Path.of(entry));
        for (String entry : runnerPath) keyed.add(Path.of(entry));
        keyed.add(javaHome);
        keyed.add(results.getParent()); // this member's outputs, and the run's scratch among them
        String uncacheable = reads.settle(
                x.cwd(),
                Path.of(J.str(spec, "workspace", x.cwd().toString())),
                Path.of(J.str(spec, "readsFile", "")),
                Path.of(J.str(spec, "readsWorkspace", x.cwd().toString())),
                keyed,
                envNames,
                J.str(spec, "reads", ""),
                J.bool(spec, "networkAllowed"));
        if (uncacheable != null) {
            diagnostic("info", "java:test-not-cached", "test results not cached: " + uncacheable);
        }
        return uncacheable;
    }

    /**
     * The argfile of test JVM {@code worker} (0 for a suite in one JVM): heap, temp root, jk's
     * launcher's sandbox flags, the recording's flags, the worker jars, the suite's JVM arguments
     * and jk's trailing ones, the classpath, the runner and its arguments.
     */
    private Path argfile(
            Path scratch,
            int worker,
            Set<String> cp,
            Path tmpDir,
            List<String> readFlags,
            List<String> runnerArgs,
            List<String> tags)
            throws IOException {
        Path argfile = scratch.resolve(worker == 0 ? "java.args" : "java-" + worker + ".args");
        Map<String, Object> env = J.map(spec, "env");
        try (Writer w = Files.newBufferedWriter(argfile, StandardCharsets.UTF_8)) {
            long heap = heapOverride > 0 ? heapOverride : J.num(spec, "heapBytes", 0);
            // A heap the pack planned starts small and grows to its -Xmx as the suite needs, as
            // jk's engine starts a test JVM: the ceiling costs nothing resident until it is used.
            if (heap > 0) {
                for (String flag : TestJvms.heapFlags(heap)) w.write(flag + "\n");
                for (String flag : TestJvms.footprintFlags(J.strs(spec, "jvmArgs"))) w.write(flag + "\n");
            }
            // A heap the pack planned (not the suite's own) climbs when a JVM runs out of it: the
            // JVM marks its own exhaustion (HotSpot's OnOutOfMemoryError, never a test's own
            // OutOfMemoryError), in a directory per test JVM.
            if (heap > 0 && worker >= 0) {
                Path marks = Files.createDirectories(marks(scratch, worker));
                String flag = SuiteHeapRun.onOutOfMemory(marks, Os.isWindows());
                if (flag != null) w.write(quote(flag) + "\n");
            }
            w.write(quote("-Djava.io.tmpdir=" + tmpDir) + "\n");
            w.write(quote("-Djqwik.database=" + tmpDir.resolve(".jqwik-database")) + "\n");
            // What jk's launcher gives a sandboxed suite (JUnitLauncher): native access, JUnit's
            // extension autodetection, the short @TempDir factory where the suite has it, the
            // shared test caches and the host's store.
            Map<String, String> extras = new LinkedHashMap<>();
            env.forEach((k, v) -> extras.put(k, String.valueOf(v)));
            extras.put("TMPDIR", tmpDir.toString());
            List<Path> cpPaths = new ArrayList<>();
            for (String e : cp) cpPaths.add(Path.of(e));
            for (String e : runnerPath) cpPaths.add(Path.of(e));
            for (String flag : SandboxJvmFlags.forClasspath(extras, cpPaths)) {
                w.write(quote(flag) + "\n");
            }
            w.write(quote("-Duser.dir=" + x.cwd().normalize()) + "\n");
            for (String flag : readFlags) w.write(quote(flag) + "\n");
            // The worker jars jk's launcher names (-Djk.<worker>.plugin.jar): a sibling's built
            // jar (an input of that name), else the path the plan found.
            Map<String, Path> named = x.named("worker-jar");
            for (Map.Entry<String, Object> wj : J.map(spec, "workerJars").entrySet()) {
                Path jar = named.get(wj.getKey());
                if (jar == null && wj.getValue() instanceof String p && !p.isEmpty()) jar = Path.of(p);
                if (jar != null) w.write(quote("-D" + wj.getKey() + "=" + jar) + "\n");
            }
            for (String a : StepJvmArgs.after(J.strs(spec, "jvmArgs"), x)) w.write(quote(a) + "\n");
            // jk test -T and -U (Coverage): jk's JaCoCo agent, and the debugger's JDWP agent, on
            // every JVM that runs tests, never the discovery one, as jk's launcher has them.
            if (worker >= 0) for (String a : Coverage.jvmFlags(spec)) w.write(quote(a) + "\n");
            List<String> trailing = J.strs(spec, "trailingJvmArgs");
            if (trailing.isEmpty()) trailing = List.of("-Djk.plugin.class=" + TestRunner.class.getName());
            for (String a : trailing) w.write(quote(a) + "\n");
            w.write(quote("-D" + TestBoot.PATH + "=" + String.join(Classpaths.SEPARATOR, runnerPath)) + "\n");
            w.write(quote("-D" + TestBoot.MAIN + "=" + PluginMain.class.getName()) + "\n");
            for (String a : TestModules.launchArgs(new ArrayList<>(cp))) w.write(quote(a) + "\n");
            w.write(TestBoot.class.getName() + "\n");
            for (String a : runnerArgs) w.write(quote(a) + "\n");
            for (String a : tags) w.write(quote(a) + "\n");
        }
        return argfile;
    }

    /**
     * The suite's top-level test classes, as jk's launcher lists them before it splits a suite
     * (one {@code --list-only} JVM, no recording); null when the listing failed, and the suite runs
     * in one JVM.
     */
    private @Nullable List<String> discover(
            Set<String> cp,
            Map<String, String> env,
            Path tmpRoot,
            Path scratch,
            Path scan,
            Path javaHome,
            List<String> tags)
            throws IOException, InterruptedException {
        Path argfile =
                argfile(scratch, -1, cp, tmpRoot, List.of(), List.of("--list-only", "--scan-classpath=" + scan), tags);
        List<String> classes = new ArrayList<>();
        ProcessBuilder pb = new ProcessBuilder(JdkFingerprint.java(javaHome).toString(), "@" + argfile)
                .directory(x.cwd().toFile());
        ChildEnv.replace(pb, env);
        Process proc = ChildEnv.start(pb);
        watch(proc);
        proc.getOutputStream().close();
        Future<?> errPump = JkThreads.platform().submit(() -> drain(proc.getErrorStream()));
        try (BufferedReader r =
                new BufferedReader(new InputStreamReader(proc.getInputStream(), StandardCharsets.UTF_8))) {
            String line;
            while ((line = r.readLine()) != null) {
                if (!line.startsWith(PREFIX)) continue;
                try {
                    Map<String, Object> e = Rpc.asMap(MiniJson.parse(line.substring(PREFIX.length())));
                    if ("discovered".equals(J.str(e, "event", ""))) {
                        String c = J.str(e, "class");
                        if (c != null && !c.isBlank()) classes.add(c);
                    } else if ("peak".equals(J.str(e, "event", ""))) {
                        reportPeak(proc.pid(), J.num(e, "bytes", 0));
                    }
                } catch (RuntimeException skip) {
                    // not an event
                }
            }
        }
        int exit = waitFor(List.of(proc));
        await(errPump);
        return exit == 0 ? classes : null;
    }

    /** One test JVM from {@code argfile}, its output translated; its exit status. */
    private int runOne(Path argfile, Map<String, String> env, Path javaHome, @Nullable Pull pull)
            throws IOException, InterruptedException {
        ProcessBuilder pb = new ProcessBuilder(JdkFingerprint.java(javaHome).toString(), "@" + argfile)
                .directory(x.cwd().toFile());
        ChildEnv.replace(pb, env);
        if (pull != null) pull.commands.attach(pb);
        TestWatch watch = new TestWatch(TestWatch.budgetMs(J.num(spec, "idleTimeoutMs", 0), pull != null));
        if (pull != null) pull.watch = watch;
        Process proc = ChildEnv.start(pb);
        watch(proc);
        // The test JVM's stdin is at end-of-input, as under jk's launcher: a test, or a program it
        // hands its stdin to (a REPL, a prompt), ends instead of waiting for input.
        proc.getOutputStream().close();
        // Pipe readers on platform threads: a virtual thread blocked in a pipe read pins its carrier.
        long pid = proc.pid();
        Future<?> errPump =
                JkThreads.platform().submit(() -> pump(proc.getErrorStream(), "stderr", false, null, watch, pid));
        Future<?> outPump =
                JkThreads.platform().submit(() -> pump(proc.getInputStream(), "stdout", true, pull, watch, pid));
        int exit = waitFor(proc, watch, javaHome, pull);
        await(outPump);
        await(errPump);
        if (pull != null) pull.commands.close();
        return exit;
    }

    /** Test JVM {@code pid}'s own reading of the most it held, as it ended. */
    private void reportPeak(long pid, long bytes) {
        ChildPeak peak = childPeak;
        if (peak != null) peak.report(pid, bytes);
    }

    private void watch(Process proc) {
        ChildPeak peak = childPeak;
        if (peak != null) peak.watch(proc);
    }

    /** A diagnostic on the step: {@code severity}, {@code code} and {@code message}. */
    private void diagnostic(String severity, String code, String message) {
        x.event("diagnostic", J.obj("diagnostic", J.obj("severity", severity, "code", code, "message", message)));
    }

    /**
     * When jkd leased more for the {@code want} test JVMs than the plan declared, an earlier run
     * climbed the heap ladder and jkd remembered where it ended: the {@code jvms} this run starts
     * begin on that rung.
     */
    private void startOnRememberedRung(int want, int jvms) {
        long planned = J.num(spec, "heapBytes", 0);
        long granted = J.num(x.params, "childBytes", 0);
        if (planned <= 0 || granted <= want * TestJvms.perJvm(planned)) return;
        heapOverride = TestJvms.startHeap(planned, jvms, granted, ramCeiling());
        if (heapOverride > 0)
            diagnostic(
                    "info",
                    "java:test-heap",
                    "the test JVMs start at " + WorkerLeases.format(heapOverride)
                            + " of heap, where an earlier run's ran enough");
    }

    /** The suite runs as a pull queue ({@link #runSplit}) however few JVMs at once, else {@link #runOne}. */
    private boolean split;

    /** The heap a re-run uses instead of the planned one; 0 for the planned heap. */
    private long heapOverride;

    /** The heap the ladder last ran the suite's JVMs at; 0 when it did not climb. */
    private long climbedTo;

    /** The classes a split run's JVMs held when they ran out of heap. */
    private final Set<String> ranOutClasses = new LinkedHashSet<>();

    /**
     * A test JVM was taken for hung ({@link #hung}): its kill is no heap exhaustion, and a hang the
     * suite ran into stays its verdict, so the whole suite is not climbed again.
     */
    private volatile boolean anyHung;

    /** Where test JVM {@code worker} (0 for a suite in one JVM) marks its heap exhaustion. */
    private static Path marks(Path scratch, int worker) {
        return scratch.resolve("oom").resolve(Integer.toString(worker));
    }

    /**
     * The heap ladder ({@link HeapLadder}, as jk's engine climbs a suite): while a test JVM ran out
     * of the heap the pack planned, what ran out runs again in one JVM on twice the heap, at most
     * {@link HeapLadder#MAX_RETRIES} times and never past a quarter of this host's RAM; its first
     * cases are replaced by the new run's. jkd leases what the larger JVM needs beyond what the
     * suite already holds ({@code worker/lease}), or refuses, and the ladder ends there. Returns
     * the run's exit status.
     */
    private int climb(
            int exit,
            int jvms,
            Set<String> cp,
            Map<String, String> env,
            Path tmpRoot,
            Path scratch,
            Path scan,
            Path javaHome,
            TestReads reads,
            List<String> tags)
            throws IOException, InterruptedException {
        long start = heapOverride > 0 ? heapOverride : J.num(spec, "heapBytes", 0);
        long held = jvms * TestJvms.perJvm(start);
        long ceiling = ramCeiling();
        List<Long> ranOut = new ArrayList<>(List.of(start));
        while (true) {
            List<String> again;
            Set<String> kept = Set.of();
            if (!split) {
                if (anyHung || !SuiteHeapRun.ranOut(marks(scratch, 0))) return exit;
                again = List.of();
                kept = finishedClean(tags);
            } else {
                synchronized (ranOutClasses) {
                    again = new ArrayList<>(ranOutClasses);
                    ranOutClasses.clear();
                }
                if (again.isEmpty()) return exit;
            }
            String who = split
                    ? "the test JVM running " + String.join(", ", again)
                    : kept.isEmpty()
                            ? "the test JVM"
                            : "the test JVM (" + kept.size() + " classes it finished green are kept)";
            Long next = HeapLadder.next(ranOut, 0, ceiling);
            if (next == null) {
                diagnostic(
                        "error",
                        "java:test-heap",
                        who + " " + HeapLadder.ranOut(ranOut, 0, ceiling) + "; raise -Xmx in [java.test] jvm-args");
                return exit;
            }
            long more = TestJvms.perJvm(next) - held;
            if (more > 0) {
                String why = who + " ran out of " + WorkerLeases.format(ranOut.getLast()) + " of heap, to run again at "
                        + WorkerLeases.format(next);
                Map<String, Object> r;
                try {
                    r = x.rpc.call("worker/lease", J.obj("exec", x.exec, "bytes", more, "why", why));
                } catch (RuntimeException unanswered) {
                    r = J.obj("granted", false, "refused", String.valueOf(unanswered.getMessage()));
                }
                if (!J.bool(r, "granted")) {
                    diagnostic(
                            "error",
                            "java:test-heap",
                            who + " " + HeapLadder.ranOut(ranOut, 0, 0) + "; jkd leased no more ("
                                    + J.str(r, "refused", "refused") + "); raise -Xmx in [java.test] jvm-args");
                    return exit;
                }
                held += more;
            }
            diagnostic(
                    "info",
                    "java:test-heap",
                    who + " ran out of heap at " + WorkerLeases.format(ranOut.getLast()) + "; running it again at "
                            + WorkerLeases.format(next));
            heapOverride = next;
            climbedTo = next;
            if (!split && kept.isEmpty()) spool().clear();
            else if (!split) spool().dropClassesExcept(kept);
            else spool().dropClasses(new HashSet<>(again));
            synchronized (errors) {
                errors.clear();
            }
            SuiteHeapRun.forget(marks(scratch, 0));
            if (!split) {
                // Only what the JVM that ran out did not finish green runs again.
                List<String> rest = kept.isEmpty() ? tags : RunnerArgs.withoutClasses(tags, new ArrayList<>(kept));
                Path argfile =
                        argfile(scratch, 0, cp, tmpRoot, reads.flags(), List.of("--scan-classpath=" + scan), rest);
                exit = runOne(argfile, env, javaHome, null);
            } else {
                SuiteHeapRun.forget(marks(scratch, 1));
                exit = runSplit(again, 1, cp, env, tmpRoot, scratch, scan, javaHome, reads, tags);
            }
            if (exit == 0) return 0;
            ranOut.add(next);
        }
    }

    /**
     * The classes a suite in one JVM finished with no failed case, which a run on more heap need
     * not repeat: jk's engine re-ran only what ran out (its RetryLoop), never a class that passed.
     * None when the selection names methods (the class filter cannot leave classes out of it).
     */
    private Set<String> finishedClean(List<String> tags) {
        if (!RunnerArgs.leavable(tags)) return Set.of();
        Set<String> kept = new LinkedHashSet<>(finishedClasses);
        kept.removeAll(spool().failedClasses());
        return kept;
    }

    /** A quarter of this host's RAM: the most heap a test JVM climbs to (jk's test ceiling). */
    private static long ramCeiling() {
        if (ManagementFactory.getOperatingSystemMXBean() instanceof OperatingSystemMXBean os) {
            return os.getTotalMemorySize() / 4;
        }
        return 0;
    }

    /**
     * A suite split over {@code jvms} JVMs, as jk's launcher splits one ({@code PullWorkerPool}):
     * each pulls the next class from {@code classes} when it is ready ({@code TestRunner --pull}),
     * with a temp root of its own (and a jk home of its own when the suite runs engines:
     * {@code TestWorkerEnv.forWorker}). A JVM that ends holding a class fails that class.
     */
    private int runSplit(
            List<String> classes,
            int jvms,
            Set<String> cp,
            Map<String, String> env,
            Path tmpRoot,
            Path scratch,
            Path scan,
            Path javaHome,
            TestReads reads,
            List<String> tags)
            throws IOException, InterruptedException {
        ConcurrentLinkedDeque<String> queue = new ConcurrentLinkedDeque<>(classes);
        boolean ownHome = J.bool(spec, "workerHomes");
        int perJvm = classesPerJvm(spec);
        List<Future<Integer>> runs = new ArrayList<>();
        for (int i = 1; i <= jvms; i++) {
            int id = i;
            Path tmpDir = Files.createDirectories(tmpRoot.resolve("w" + i));
            Path argfile = argfile(
                    scratch,
                    i,
                    cp,
                    tmpDir,
                    reads.flags(),
                    List.of("--pull", "--worker=" + i, "--scan-classpath=" + scan),
                    tags);
            Map<String, String> workerEnv = workerEnv(env, i, tmpDir, ownHome);
            runs.add(JkThreads.platform().submit(() -> {
                // A JVM per perJvm classes ([test] classes-per-jvm): this slot starts a fresh one
                // while classes are left, whatever the last one's end; else one JVM drains the queue.
                int slotExit = 0;
                do {
                    Pull pull = new Pull(id, queue, WorkerCommands.open(), perJvm);
                    int e;
                    try {
                        e = runOne(argfile, workerEnv, javaHome, pull);
                    } catch (IOException ex) {
                        e = -1;
                        synchronized (errors) {
                            errors.add("test JVM " + id + ": " + ex);
                        }
                    }
                    int settled = settleJvm(pull, e, scratch);
                    if (slotExit == 0) slotExit = settled;
                    if (perJvm > 0) SuiteHeapRun.forget(marks(scratch, id));
                } while (perJvm > 0 && !queue.isEmpty() && !call.cancelled);
                return slotExit;
            }));
        }
        int exit = 0;
        for (int i = 0; i < runs.size(); i++) {
            int e;
            try {
                e = runs.get(i).get();
            } catch (ExecutionException ex) {
                e = -1;
                synchronized (errors) {
                    errors.add("test JVM " + (i + 1) + ": " + ex.getCause());
                }
            }
            if (exit == 0) exit = e;
        }
        if (!queue.isEmpty()) {
            synchronized (errors) {
                errors.add(queue.size() + " test classes were never run: every test JVM ended first");
            }
            if (exit == 0) exit = 1;
        }
        return exit;
    }

    /** {@code [test] classes-per-jvm} as the plan gave it: 0 for no limit. */
    static int classesPerJvm(Map<String, Object> spec) {
        return (int) Math.max(0, J.num(spec, "classesPerJvm", 0));
    }

    /**
     * What one pull JVM's end says, the JVM having exited {@code e}: a JVM that ended holding a
     * class, or before it was told DONE, fails that class (and the run); one that ran out of the
     * planned heap, and was not taken for hung, hands its class to the ladder. The exit status it
     * adds to the run's, 0 if none.
     */
    private int settleJvm(Pull p, int e, Path scratch) {
        String held = p.held;
        TestWatch w = p.watch;
        boolean hung = w != null && w.hung;
        if (e != 0 && !hung && held != null && !held.isEmpty() && SuiteHeapRun.ranOut(marks(scratch, p.id))) {
            synchronized (ranOutClasses) {
                ranOutClasses.add(held);
            }
        }
        if (p.done && e == 0) return 0;
        if (held != null && !held.isEmpty() && !hung) {
            spool().add(J.obj(
                    "test",
                    J.obj("container", new ArrayList<Object>(List.of(held))),
                    "outcome",
                    "failed",
                    "message",
                    "the test JVM running " + held + " exited " + e + " before it finished"));
        }
        return e == 0 ? 1 : e;
    }

    /** One pull JVM's side of the queue: the class it holds, and whether it was told DONE. */
    private static final class Pull {
        final int id;
        final ConcurrentLinkedDeque<String> queue;
        final WorkerCommands commands;
        /** The classes this JVM runs before it is told DONE; 0 for no limit. */
        final int budget;

        private int served;
        volatile @Nullable String held;
        volatile boolean done;
        /** The JVM's hang watch, once it started. */
        volatile @Nullable TestWatch watch;

        Pull(int id, ConcurrentLinkedDeque<String> queue, WorkerCommands commands, int budget) {
            this.id = id;
            this.queue = queue;
            this.commands = commands;
            this.budget = budget;
        }

        /** {@code ready}: the next class, or DONE once the queue is empty or this JVM ran its budget. */
        void ready() {
            String next = budget > 0 && served >= budget ? null : queue.pollFirst();
            if (next != null) served++;
            held = next == null ? "" : next;
            if (next != null) {
                commands.send("RUN " + next);
            } else {
                done = true;
                commands.send("DONE");
                commands.closeInput();
            }
        }
    }

    /**
     * Wait for test JVM {@code proc}, killing it and its children when the execution is cancelled
     * or {@code watch} takes it for hung ({@link #hung}).
     */
    private int waitFor(Process proc, TestWatch watch, Path javaHome, @Nullable Pull pull) throws InterruptedException {
        try {
            while (!proc.waitFor(200, TimeUnit.MILLISECONDS)) {
                if (call.cancelled) kill(proc);
                else if (watch.overdue()) hung(proc, watch, javaHome, pull);
            }
            return proc.exitValue();
        } catch (InterruptedException e) {
            kill(proc);
            throw e;
        }
    }

    private static void kill(Process proc) {
        proc.descendants().forEach(ProcessHandle::destroyForcibly);
        proc.destroyForcibly();
    }

    /**
     * A test JVM that printed nothing for its window: each test it was running (else the class it
     * held, else the suite) failed with the window and the stack its thread stood at, the whole
     * thread dump in the step's output, and the JVM killed. The run fails; it never waits on.
     */
    private void hung(Process proc, TestWatch watch, Path javaHome, @Nullable Pull pull) {
        watch.hung = true;
        anyHung = true;
        String dump = TestWatch.threadDump(javaHome, proc.pid());
        kill(proc);
        TestWatch.Report r = watch.report(dump, pull == null ? null : pull.held, CaseRun::testId);
        r.cases().forEach(spool()::add);
        String message = "test JVM " + proc.pid() + " running " + String.join(", ", r.named()) + " " + r.why();
        synchronized (errors) {
            errors.add(message);
        }
        diagnostic("error", "java:test-hung", message);
        String[] lines = dump.split("\\R");
        for (int i = 0; i < Math.min(lines.length, TestWatch.DUMP_LINES); i++) {
            x.event("output", J.obj("stream", "stderr", "line", lines[i]));
        }
    }

    /** Wait for {@code procs}, killing them and their children when the execution is cancelled. */
    private int waitFor(List<Process> procs) throws InterruptedException {
        int exit = 0;
        for (Process proc : procs) {
            try {
                while (!proc.waitFor(200, TimeUnit.MILLISECONDS)) {
                    if (call.cancelled) {
                        proc.descendants().forEach(ProcessHandle::destroyForcibly);
                        proc.destroyForcibly();
                    }
                }
                if (exit == 0) exit = proc.exitValue();
            } catch (InterruptedException e) {
                proc.descendants().forEach(ProcessHandle::destroyForcibly);
                proc.destroyForcibly();
                throw e;
            }
        }
        return exit;
    }

    private static void drain(InputStream in) {
        try (in) {
            in.transferTo(OutputStream.nullOutputStream());
        } catch (IOException e) {
            // the process ended
        }
    }

    /**
     * Test JVM {@code worker}'s environment in a split suite, as jk's launcher gives each pooled JVM
     * ({@code TestWorkerEnv.forWorker}): its own temp root; a state directory of its own under the
     * run's; with {@code ownHome} a jk home of its own under the run's, the git configuration and
     * keychain that live in it re-rooted there. The store, cache, JDKs and Maven repository stay shared.
     */
    static Map<String, String> workerEnv(Map<String, String> base, int worker, Path tmp, boolean ownHome) {
        Map<String, String> out = new LinkedHashMap<>(base);
        out.put("TMPDIR", tmp.toString());
        out.put("TMP", tmp.toString());
        out.put("TEMP", tmp.toString());
        String state = base.get("JK_STATE_DIR");
        if (state != null)
            out.put("JK_STATE_DIR", Path.of(state).resolve("w" + worker).toString());
        String home = base.get("JK_HOME");
        if (ownHome && home != null) {
            Path runHome = Path.of(home);
            Path workerHome = runHome.resolve("w" + worker);
            out.put("JK_HOME", workerHome.toString());
            for (String name : List.of("GIT_CONFIG_GLOBAL", KeychainSandbox.ENV)) {
                String value = base.get(name);
                if (value == null) continue;
                Path path = Path.of(value);
                if (path.startsWith(runHome))
                    out.put(name, workerHome.resolve(runHome.relativize(path)).toString());
            }
        }
        return out;
    }

    /** A module's {@code [env]} policy for its test JVMs, as the plan spells it. */
    static SuiteEnvReads.Policy policy(Map<String, Object> p) {
        if (p.isEmpty()) return SuiteEnvReads.Policy.NONE;
        return new SuiteEnvReads.Policy(J.bool(p, "strict"), J.strs(p, "scope"), new TreeSet<>(J.strs(p, "declared")));
    }

    /**
     * What a test JVM may take of the caller's environment ({@code job}, the job's as jkd hands it,
     * else this worker's own when the job carried none), under the module's {@code [env]} policy as
     * jk's launcher applies it ({@code SuiteEnvDelivery.unprobedEnvironment}): a strict module's
     * JVMs get jk's allow-list and the declared names alone; a scope keeps of the rest only the
     * names it matches. The variables a JVM reads its options from ({@link TestInputs#JVM_OPTIONS})
     * pass whatever the policy, keyed: the JVM reads them before anything can see it read them.
     */
    static Map<String, String> callerEnv(@Nullable Map<String, String> job, SuiteEnvReads.Policy policy) {
        Map<String, String> all = job == null ? ProcessEnv.all() : job;
        Map<String, String> out = new LinkedHashMap<>();
        all.forEach((name, value) -> {
            boolean keep = TestInputs.JVM_OPTIONS.contains(name)
                    || (policy.strict() ? policy.held(name) : policy.visible(name) || policy.held(name));
            if (keep) out.put(name, value);
        });
        return out;
    }

    /**
     * The test JVM's environment: the caller's (what jkd hands this worker), each variable the
     * action keys on as jkd gave its value, or taken out when the caller has none, then what jk
     * fixes for every test JVM ({@code fixed}), and the JDK it runs on as {@code JAVA_HOME}. jk's own
     * withheld names (the cache seed, its credentials) never pass from the caller.
     */
    static Map<String, String> childEnv(
            Map<String, String> base,
            Map<String, String> keyed,
            List<String> keyedNames,
            Map<String, Object> fixed,
            Path javaHome) {
        Map<String, String> out = new LinkedHashMap<>(base);
        out.keySet().removeIf(BuildEnv::withheld);
        for (String name : keyedNames) {
            String v = keyed.get(name);
            if (v != null) out.put(name, v);
            else out.remove(name);
        }
        fixed.forEach((k, v) -> out.put(k, String.valueOf(v)));
        out.put("JAVA_HOME", javaHome.toString());
        return out;
    }

    private String lastLines() {
        return tail.isEmpty() ? "" : ": " + String.join(" | ", tail);
    }

    private void pump(
            InputStream in, String stream, boolean protocol, @Nullable Pull pull, @Nullable TestWatch watch, long pid) {
        try (BufferedReader r = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            String line;
            while ((line = r.readLine()) != null) {
                if (watch != null) watch.line();
                if (protocol && line.startsWith(PREFIX)) {
                    event(line.substring(PREFIX.length()), pull, watch, pid);
                } else {
                    synchronized (tail) {
                        tail.addLast(line);
                        if (tail.size() > 8) tail.removeFirst();
                    }
                    x.event("output", J.obj("stream", stream, "line", line));
                }
            }
        } catch (IOException e) {
            // the process ended
        }
    }

    private void event(String json, @Nullable Pull pull, @Nullable TestWatch watch, long pid) {
        Map<String, Object> e;
        try {
            e = Rpc.asMap(MiniJson.parse(json));
        } catch (RuntimeException ex) {
            return;
        }
        String kind = J.str(e, "event", "");
        if (kind.equals("peak")) {
            reportPeak(pid, J.num(e, "bytes", 0));
            return;
        }
        String type = J.str(e, "type", "");
        if (kind.equals("ready")) {
            if (pull != null) pull.ready();
            return;
        }
        if (watch != null) {
            if (kind.equals("started") && type.contains("TEST"))
                watch.started(J.str(e, "uniqueId", ""), J.str(e, "display"));
            else if (kind.equals("finished") || kind.equals("skipped")) watch.ended(J.str(e, "uniqueId", ""));
        }
        if (kind.equals("finished") && !type.contains("TEST"))
            recordWall(J.str(e, "uniqueId", ""), J.num(e, "duration_ms", 0));
        if (kind.equals("warning")) {
            synchronized (errors) {
                errors.add(J.str(e, "message", "test runner warning"));
            }
            return;
        }
        if (!kind.equals("finished") && !kind.equals("skipped")) return;
        String status = J.str(e, "status", "");
        String uid = J.str(e, "uniqueId", "");
        boolean test = type.contains("TEST");
        // A node that is a test and a container (a Spock data-driven feature) whose children were
        // reported is their container, as jk's ResultAggregator counted it: not a case beside its
        // iterations (spock-example: 45 cases against Gradle's 40, its 5 data-driven features).
        if (parentsOfCases.ended(type, kind, status, uid)) return;
        if (!test && !(kind.equals("finished") && !status.equals("SUCCESSFUL"))) return;
        Map<String, Object> id = testId(uid, J.str(e, "display"));
        if (id == null) return;
        int child = uid.lastIndexOf("/[");
        if (test && child > 0) parentsOfCases.caseUnder(uid.substring(0, child));
        String outcome = kind.equals("skipped")
                ? "skipped"
                : switch (status) {
                    case "SUCCESSFUL" -> "passed";
                    // An assumption that did not hold: jk counts the test skipped, with its reason.
                    // The neutral "aborted" is a run that broke, which this is not.
                    case "ABORTED" -> "skipped";
                    default -> "failed";
                };
        Map<String, Object> thrown = J.map(e, "throwable");
        String message = kind.equals("skipped") ? J.str(e, "reason") : J.str(thrown, "message");
        long ms = J.num(e, "duration_ms", 0);
        Map<String, Object> c = J.obj(
                "test",
                id,
                "outcome",
                outcome,
                "durationMs",
                ms > 0 ? ms : null,
                "message",
                message == null || message.isBlank() ? null : message,
                "exception",
                J.str(thrown, "class"),
                "stack",
                J.str(thrown, "stack"));
        spool().add(c);
    }

    /**
     * Whether a finished node that is a test and a container ({@code CONTAINER_AND_TEST}) is only
     * the container of the cases reported under it ({@code parents}): passed, with children.
     */
    static boolean containerOfCases(String type, String kind, String status, String uid, Set<String> parents) {
        return type.contains("TEST")
                && !type.equals("TEST")
                && kind.equals("finished")
                && status.equals("SUCCESSFUL")
                && parents.contains(uid);
    }

    private CaseSpool spool() {
        CaseSpool s = cases;
        if (s == null) throw new IllegalStateException("no test run is open");
        return s;
    }

    /** A top-level class container's wall ({@code [engine:…]/[class:C]}), kept for the split. */
    private void recordWall(String uniqueId, long ms) {
        List<String> segs = new ArrayList<>();
        List<String> found = segments(uniqueId);
        for (int i = 0; i < found.size(); i += 2) {
            if (!found.get(i).equals("engine")) segs.add(found.get(i) + ":" + found.get(i + 1));
        }
        if (segs.size() == 1 && segs.get(0).startsWith("class:") && ms >= 0) {
            String c = segs.get(0).substring("class:".length());
            classWalls.put(c, ms);
            finishedClasses.add(c);
        }
    }

    /**
     * A JUnit unique id as a neutral test id: every class and nested-class segment (and any other
     * parent, such as a test template) is the container path, the leaf is the case; an engine
     * segment is dropped. A leaf with a display name (an invocation) is named by it. A lone class
     * segment is a container with no case.
     */
    static @Nullable Map<String, Object> testId(String uniqueId, @Nullable String display) {
        List<String> values = new ArrayList<>();
        List<String> found = segments(uniqueId);
        for (int i = 0; i < found.size(); i += 2) {
            if (found.get(i).equals("engine")) continue;
            values.add(found.get(i + 1));
        }
        if (values.isEmpty()) return null;
        String leaf = values.remove(values.size() - 1);
        if (display != null && !display.isBlank()) leaf = display;
        if (values.isEmpty()) {
            // A class (or other container) that failed on its own: the neutral id names the
            // container and no case.
            return J.obj("container", new ArrayList<Object>(List.of(leaf)));
        }
        return J.obj("container", new ArrayList<Object>(values), "case", leaf);
    }

    /** The cases, and a container for every parent path with its counts, as JSON lines. */
    private void write(Path results) throws IOException {
        spool().writeTo(results.resolve(CaseReport.FILE));
    }

    private static String codeSource(Class<?> c) {
        try {
            return Path.of(c.getProtectionDomain().getCodeSource().getLocation().toURI())
                    .toString();
        } catch (URISyntaxException | NullPointerException e) {
            throw new IllegalStateException("cannot locate the jar of " + c.getName(), e);
        }
    }

    /** An argfile token: quoted, with backslashes and quotes escaped. */
    private static String quote(String s) {
        return "\"" + s.replace("\\", "\\\\").replace("\"", "\\\"") + "\"";
    }

    private static void await(Future<?> pump) throws InterruptedException {
        try {
            pump.get(5, TimeUnit.SECONDS);
        } catch (ExecutionException | TimeoutException e) {
            pump.cancel(true);
        }
    }
}
