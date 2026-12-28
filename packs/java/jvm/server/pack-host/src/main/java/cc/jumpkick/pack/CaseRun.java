// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.engine.plugin.WorkerCommands;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.JavaArgs;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.UserHome;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.plugin.protocol.JUnitUniqueIds;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.base.TestEnv;
import cc.jumpkick.test.SandboxJvmFlags;
import cc.jumpkick.test.SuiteEnvReads;
import cc.jumpkick.test.SuiteHeapRun;
import cc.jumpkick.testrunner.TestRunner;
import cc.jumpkick.testrunner.boot.TestBoot;
import cc.jumpkick.util.TestHomes;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.net.URISyntaxException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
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
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * One test execution: jk's test runner ({@link TestRunner}) in a JVM of its own on the module's
 * test runtime classpath, the events it writes to a file of their own ({@link ResultsTail})
 * translated into the neutral test model and written to the action's results report, which the
 * host's test/collect hands to jkd (so a cache hit replays them).
 */
final class CaseRun {

    /**
     * The test action's input role of the packages only the test platform jk adds reaches
     * ({@code Resolutions.Resolved#testRunner}): loaded with jk's runner, below the tests' class path.
     */
    static final String RUNNER_CLASSPATH = "runner-classpath";

    /** jk's runner and the packages of {@link #RUNNER_CLASSPATH}, as the test JVM's runner loader reads them. */
    private final List<String> runnerPath = new ArrayList<>();

    private final PackWorkerMain.Exec x;
    private final Rpc.Call call;
    private final Map<String, Object> spec;
    /** The cases reported, spooled beside the results ({@link CaseSpool}); opened by {@link #run}. */
    private @Nullable CaseSpool cases;
    /** Where a failed case stands in the sources; opened by {@link #run}. */
    private @Nullable TestSites sites;
    /** What the test JVMs held together ({@link ChildPeak}); opened by {@link #run}. */
    private @Nullable ChildPeak childPeak;

    private final List<String> errors = new ArrayList<>();
    /** What jk's test runner warned of. */
    private final RunnerWarnings warnings = new RunnerWarnings(this::diagnostic);
    /** Set once a test JVM's output was given up before its end ({@link OutputDrain}). */
    private volatile boolean cut;

    /** What the run was to run and has not. */
    private final Owed owed = new Owed();

    private final LastLines tail = new LastLines();
    /** The open nodes a reported case sits directly under. */
    private final CaseIds.Parents parentsOfCases = new CaseIds.Parents();
    /** The titles of the running containers a case is reported under. */
    private final CaseIds.Titles titles = new CaseIds.Titles();

    /** The wall of each top-level class this run finished, for the next plan's split. */
    private final Map<String, Long> classWalls = new ConcurrentHashMap<>();

    /** The top-level classes this run's test JVMs finished (their class container ended). */
    private final Set<String> finishedClasses = ConcurrentHashMap.newKeySet();

    /** The test JVMs' environment, once it is known. */
    private Map<String, String> childEnv = Map.of();

    CaseRun(PackWorkerMain.Exec x, Map<String, Object> spec, Rpc.Call call) {
        this.x = x;
        this.call = call;
        this.spec = spec;
    }

    /**
     * The tests, their sandbox prepared and held while they run ({@link TestEnv#launch}): a plan or
     * another suite's launch meanwhile takes nothing of it. A green run leaves none behind.
     */
    PackWorkerMain.Outcome run() throws IOException, InterruptedException {
        PackWorkerMain.Outcome o;
        try (TestHomes.Hold sandbox = TestEnv.launch(x.cwd(), J.map(spec, "env"))) {
            o = runHeld();
        }
        if (o.status().equals("succeeded")) TestHomes.discard(x.cwd());
        return o;
    }

    private PackWorkerMain.Outcome runHeld() throws IOException, InterruptedException {
        Path results = x.output("test-results");
        Files.createDirectories(results);
        try (CaseSpool spool = new CaseSpool(results.resolveSibling("." + results.getFileName() + ".cases"));
                ChildPeak peak = new ChildPeak()) {
            cases = spool;
            childPeak = peak;
            sites = TestSites.of(x, spec, results);
            Path live = x.optionalOutput(Planner.LIVE_RESULTS);
            if (live != null) spool.liveTo(live, RunnerArgs.leavable(J.strs(spec, "runnerArgs")));
            try {
                return runSpooled(results);
            } finally {
                peak.into(x, J.num(spec, "heapBytes", 0), climbedTo);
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
        cp.addAll(StepJvmArgs.classpath(x, spec));
        // The runner's jar is self-contained (it carries the plugin SDK and host classes it runs on);
        // it and the platform jars jk adds load below the tests' class path (TestBoot), which holds
        // what the build declared and the one boot class.
        runnerPath.add(codeSource(TestRunner.class));
        // Unless the tests plug into the launcher (a TestExecutionListener their resources
        // register): its loader must see the interfaces, so the launcher joins their class path.
        List<Path> platform = x.inputs(RUNNER_CLASSPATH);
        boolean plugged = !platform.isEmpty() && LauncherServices.registeredOn(cp);
        for (Path p : platform) (plugged ? cp : runnerPath).add(p.toString());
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
        TestReads reads = TestReads.start(
                scratch.resolve("reads"), Path.of(runner), testClasses.get(0), Planner.feature(javaHome));
        // The temp root is the sandbox's (outside the project) when jk's test environment names
        // one: a test may assume its @TempDir is not under the working directory.
        // Each run's own and empty: what an earlier run left in the sandbox's is no input of this
        // one's (a red run keeps its sandbox), as nothing keys it. jqwik's database of failed tries
        // stays in the sandbox's, across runs ({@link #jqwikRoot}).
        Object tmp = env.get("TMPDIR");
        Path tmpRoot;
        if (tmp == null) {
            tmpRoot = Files.createDirectories(scratch.resolve("tmp"));
            jqwikRoot = tmpRoot;
        } else {
            Path sandbox = Files.createDirectories(Path.of(String.valueOf(tmp)));
            jqwikRoot = sandbox;
            tmpRoot = Files.createTempDirectory(sandbox, "run-");
        }
        runTmp = tmpRoot;
        childEnv = childEnv(
                callerEnv(x.jobEnv(), policy(J.map(spec, "envPolicy"))),
                x.env(),
                J.strs(spec, "callerEnv"),
                env,
                javaHome);
        Path wallsFile = J.str(spec, "wallsFile") == null ? null : Path.of(J.str(spec, "wallsFile"));
        Map<String, Long> walls = wallsFile == null ? Map.of() : TestJvms.readWalls(wallsFile);
        // The runner's selection (jk's ForkSpec.runnerArgs: class filter, methods, tags, suites),
        // planned by the host.
        List<String> tags = J.strs(spec, "runnerArgs");
        int want = (int) Math.max(1, J.num(spec, "jvms", 1));
        x.event("label", J.obj("text", "testing " + scan.getFileName()));

        // The classes that passed under this action's key in an earlier, red run (jkd's ledger):
        // they need not run again, and jkd replays what they reported.
        List<String> settled = RunnerArgs.leavable(tags) ? J.strs(x.params, "settled") : List.of();
        HostSettle.settleBeforeTestJvms();
        // A JVM per classes-per-jvm classes runs the suite as a pull queue, however many at once.
        boolean pulled = want > 1 || classesPerJvm(spec) > 0;
        List<String> queue = null;
        if (pulled) {
            TestListing listing = list(cp, childEnv, tmpRoot, scratch, scan, javaHome, tags);
            if (listing.hung() != null || call.cancelled) {
                if (listing.hung() != null) {
                    diagnostic("error", "java:test-hung", listing.hung());
                    output(listing.threads());
                }
                PathUtil.deleteRecursively(scratch);
                write(results);
                return new PackWorkerMain.Outcome("failed", 1, List.of(), 0);
            }
            queue = listing.classes();
            owed.guessed(listing.guessed());
        }
        if (queue != null && !settled.isEmpty()) {
            List<String> kept = new ArrayList<>(queue);
            kept.removeAll(settled);
            for (String c : queue) if (settled.contains(c)) x.leftOut.add(c);
            queue = kept;
        } else if (!settled.isEmpty()) {
            tags = RunnerArgs.withoutClasses(tags, settled);
            warnings.left.recall(wallsFile);
            x.leftOut.addAll(settled);
        }
        if (queue != null && queue.isEmpty() && !x.leftOut.isEmpty()) {
            PathUtil.deleteRecursively(scratch);
            write(results);
            return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0);
        }
        int jvms = queue == null ? 1 : Math.min(want, queue.size());
        // A queue that left settled classes out is pulled even by one JVM: a one-shot JVM scans
        // the whole tree, and ran every class the queue had left out (commons-lang's second run
        // ran its 318 classes beside the 317 replayed, for one that had failed).
        split = queue != null && (jvms > 1 || classesPerJvm(spec) > 0 || !x.leftOut.isEmpty());
        // Fewer at once when jkd reserved their memory for fewer: the same queue, run narrower.
        jvms = TestJvms.leased(jvms, J.num(x.params, "scale", 0), note -> diagnostic("info", "java:test-jvms", note));
        long ranFrom = Clock.SYSTEM.nanos();
        startOnRememberedRung(want, jvms);
        List<String> sel = tags;
        SplitRerun.Runner again =
                (c, n, id) -> runSplit(c, n, id, cp, childEnv, tmpRoot, scratch, scan, javaHome, reads, sel);
        SplitRerun apart = new SplitRerun(
                spec,
                spool(),
                scan,
                s -> diagnostic("info", SplitRerun.CODE, s),
                s -> diagnostic("warning", SplitRerun.CODE, s),
                quiet);
        int exit;
        if (!split) {
            Launch jvm =
                    launch(javaHome, scratch, 0, cp, tmpRoot, reads.flags(), List.of("--scan-classpath=" + scan), tags);
            exit = runOne(jvm, childEnv, javaHome, null);
        } else {
            exit = apart.run(TestJvms.order(apart.split(queue), walls), jvms, again);
        }
        if (exit != 0 && J.num(spec, "heapBytes", 0) > 0) {
            exit = climb(exit, jvms, cp, childEnv, tmpRoot, scratch, scan, javaHome, reads, tags);
            // Where the ladder ended, for every JVM the suite plans: jkd leases that much to the
            // next run, which starts there (startOnRememberedRung), whether this climb asked jkd
            // for more or fit in what the suite already held.
            if (climbedTo > 0) x.childCeiling.set(want * TestJvms.perJvm(climbedTo));
        }
        if (split) exit = apart.rerun(exit, jvms, anyHung || unrun || lost || owed.any(), again);
        for (Map<String, Object> c : owed.cases()) spool().add(c);
        owed.emptyRun(warnings::event);
        long ranMs = (Clock.SYSTEM.nanos() - ranFrom) / 1_000_000;
        warnings.left.remember(wallsFile);
        if (wallsFile != null && !classWalls.isEmpty()) rememberWalls(wallsFile, walls, queue, jvms, ranMs);
        String uncacheable = settleReads(reads, cp, javaHome, results, scratch, env.keySet());
        PathUtil.deleteRecursively(scratch);
        if (!tmpRoot.startsWith(scratch)) PathUtil.deleteRecursively(tmpRoot);
        write(results);
        long failed = spool().failed();
        // A selection that names its classes and ran no test is a typo or a filter that dropped
        // them, never a green run (jk's TestClassMatch).
        String noMatch = J.str(spec, "failWhenEmpty");
        if (noMatch != null && spool().isEmpty() && exit == 0 && x.leftOut.isEmpty()) {
            diagnostic("error", "no-tests-matched", noMatch);
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 0);
        }
        if (exit == 0 && spool().isEmpty() && x.leftOut.isEmpty() && warnings.refusal()) {
            return new PackWorkerMain.Outcome("failed", 1, List.of(), 0);
        }
        if (exit == 0 && failed == 0) return new PackWorkerMain.Outcome("succeeded", 0, List.of(), 0, uncacheable);
        if (early != null) diagnostic("error", "java:test-exit", early);
        if (failed == 0) {
            String why = errors.isEmpty() ? "the test JVM exited " + exit + tail.said() : errors.get(0);
            x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", why)));
        } else if (unrun) {
            synchronized (errors) {
                errors.stream()
                        .filter(e -> e.contains(NEVER_RUN))
                        .forEach(e -> diagnostic("error", "java:test-unrun", e));
            }
        }
        return new PackWorkerMain.Outcome("failed", exit == 0 ? 1 : exit, List.of(), (int) Math.max(failed, 1));
    }

    /**
     * The walls this run measured over the ones it was planned with, for the next plan's split of
     * the classes over JVMs (and the split itself beside the reads file, {@link
     * TestJvms#splitAfter} this run's {@code ran} JVMs and {@code ranMs}); classes no longer queued
     * are forgotten, but not those the run left out as settled. A run that left classes out ran a
     * part of the suite, so it says nothing of how the whole one splits: the split stays (a red
     * run's one failing class in one JVM had set commons-lang's next full run to one JVM, 167 s
     * where its split took 82). Unwritten, the next plan splits as this one did.
     */
    private void rememberWalls(
            Path wallsFile, Map<String, Long> walls, @Nullable List<String> queue, int ran, long ranMs) {
        Map<String, Long> next = new LinkedHashMap<>(walls);
        next.putAll(classWalls);
        if (queue != null) {
            Set<String> known = new HashSet<>(queue);
            known.addAll(x.leftOut);
            next.keySet().retainAll(known);
        }
        try {
            TestJvms.writeWalls(wallsFile, next);
            String readsFile = J.str(spec, "readsFile");
            if (readsFile != null && !readsFile.isBlank() && x.leftOut.isEmpty()) {
                TestJvms.recordSplit(
                        TestJvms.splitFile(Path.of(readsFile)),
                        TestJvms.splitAfter(next, Runtime.getRuntime().availableProcessors(), ran, ranMs, spec),
                        (int) Math.max(1, J.num(spec, "jvms", 1)));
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
            TestReads reads, Set<String> cp, Path javaHome, Path results, Path scratch, Set<String> envNames)
            throws IOException {
        List<Path> keyed = new ArrayList<>();
        for (String entry : cp) keyed.add(Path.of(entry));
        for (String entry : runnerPath) keyed.add(Path.of(entry));
        keyed.add(javaHome);
        // The run's own results and scratch; the rest of the member's build output is read as
        // any file is: what an earlier run or another step left there keys the suite.
        keyed.add(results);
        keyed.add(scratch);
        String uncacheable = reads.settle(
                x.cwd(),
                Path.of(J.str(spec, "workspace", x.cwd().toString())),
                Path.of(J.str(spec, "readsFile", "")),
                Path.of(J.str(spec, "readsWorkspace", x.cwd().toString())),
                results.getParent(),
                keyed,
                envNames,
                spec,
                x);
        if (cut) uncacheable = uncacheable == null ? OutputDrain.CUT : uncacheable + "; " + OutputDrain.CUT;
        if (uncacheable != null) {
            diagnostic("info", "java:test-not-cached", "test results not cached: " + uncacheable);
        }
        return uncacheable;
    }

    /**
     * How test JVM {@code worker} starts (0 for a suite in one JVM), its arguments in a file:
     * heap, temp root, jk's launcher's sandbox flags, the environment's home, the recording's flags, the worker jars, the
     * suite's JVM arguments and jk's trailing ones, the classpath, the runner and its arguments.
     */
    private Launch launch(
            Path javaHome,
            Path scratch,
            int worker,
            Set<String> cp,
            Path tmpDir,
            List<String> readFlags,
            List<String> runnerArgs,
            List<String> tags)
            throws IOException {
        // Named before the flags and paths under it, any of which java would garble.
        String unreadable = JavaArgs.unreadable(x.cwd().toString());
        if (unreadable != null) throw new IOException(unreadable);
        Path argfile = scratch.resolve(worker == 0 ? "java.args" : "java-" + worker + ".args");
        Map<String, Object> env = J.map(spec, "env");
        List<String> args = new ArrayList<>();
        long heap = heapOverride > 0 ? heapOverride : J.num(spec, "heapBytes", 0);
        // A heap the pack planned starts small and grows to its -Xmx as the suite needs, as
        // jk's engine starts a test JVM: the ceiling costs nothing resident until it is used.
        if (heap > 0) {
            args.addAll(TestJvms.heapFlags(heap));
            args.addAll(TestJvms.footprintFlags(J.strs(spec, "jvmArgs")));
        }
        // A heap the pack planned (not the suite's own) climbs when a JVM runs out of it: the
        // JVM marks its own exhaustion (HotSpot's OnOutOfMemoryError, never a test's own
        // OutOfMemoryError), in a directory per test JVM.
        if (heap > 0 && worker >= 0) {
            Path marks = Files.createDirectories(marks(scratch, worker));
            String flag = SuiteHeapRun.onOutOfMemory(marks, Os.isWindows());
            if (flag != null) args.add(flag);
        }
        args.add("-Djava.io.tmpdir=" + tmpDir);
        args.add("-Djqwik.database=" + jqwikDatabase(tmpDir));
        // What jk's launcher gives a sandboxed suite: native access, JUnit's
        // extension autodetection, the short @TempDir factory where the suite has it, the
        // shared test caches and the host's store.
        Map<String, String> extras = new LinkedHashMap<>();
        env.forEach((k, v) -> extras.put(k, String.valueOf(v)));
        extras.put("TMPDIR", tmpDir.toString());
        List<Path> cpPaths = new ArrayList<>();
        for (String e : cp) cpPaths.add(Path.of(e));
        for (String e : runnerPath) cpPaths.add(Path.of(e));
        for (String flag : SandboxJvmFlags.forClasspath(extras, cpPaths)) {
            args.add(flag);
        }
        args.add("-Duser.dir=" + x.cwd().normalize());
        args.addAll(UserHome.flags(childEnv));
        args.addAll(readFlags);
        args.addAll(StepJvmArgs.after(spec, x, cp, tmpDir));
        // jk test -T and -U (Coverage): jk's JaCoCo agent, and the debugger's JDWP agent, on
        // every JVM that runs tests, never the discovery one, as jk's launcher has them.
        if (worker >= 0) args.addAll(Coverage.jvmFlags(spec));
        args.addAll(J.strs(spec, "trailingJvmArgs"));
        args.add("-D" + TestBoot.PATH + "=" + String.join(Classpaths.SEPARATOR, runnerPath));
        args.add("-D" + TestBoot.MAIN + "=" + TestRunner.class.getName());
        args.addAll(TestModules.launchArgs(new ArrayList<>(cp)));
        args.add(TestBoot.class.getName());
        args.addAll(runnerArgs);
        args.addAll(tags);
        String java = JdkFingerprint.java(javaHome).toString();
        List<String> command = new ArrayList<>(List.of(java));
        command.addAll(JavaArgs.write(argfile, java, args));
        return new Launch(command, argfile.resolveSibling(argfile.getFileName() + ".results"));
    }

    /**
     * The suite's top-level test classes; none listed when the JVM failed, or ended before the
     * runner returned (a class's initializer that exits), and the suite runs in one JVM.
     */
    private TestListing list(
            Set<String> cp,
            Map<String, String> env,
            Path tmpRoot,
            Path scratch,
            Path scan,
            Path javaHome,
            List<String> tags)
            throws IOException, InterruptedException {
        Launch jvm = launch(
                javaHome,
                scratch,
                -1,
                cp,
                tmpRoot,
                List.of(),
                List.of("--list-only", "--scan-classpath=" + scan),
                tags);
        ProcessBuilder pb = new ProcessBuilder(jvm.command()).directory(x.cwd().toFile());
        ChildEnv.replace(pb, env);
        TestWatch watch = new TestWatch(TestWatch.listingMs(J.num(spec, "idleTimeoutMs", 0)), bootMs);
        return TestListing.of(pb, jvm.results(), watch, javaHome, () -> call.cancelled, this::watch, (pid, e) -> {
            if (!warnings.took(e)) reportPeak(pid, e);
        });
    }

    /** How long a test JVM has to start its first test; a test's own is short. */
    long bootMs = TestWatch.BOOT_MS;

    /** A test JVM's command, and the file it writes its results to ({@link ResultsTail}). */
    private record Launch(List<String> command, Path results) {}

    /** One test JVM, its output translated; its exit status. */
    private int runOne(Launch jvm, Map<String, String> env, Path javaHome, @Nullable Pull pull)
            throws IOException, InterruptedException {
        ProcessBuilder pb = new ProcessBuilder(jvm.command()).directory(x.cwd().toFile());
        ChildEnv.replace(pb, env);
        if (pull != null) pull.commands.attach(pb);
        TestWatch watch = new TestWatch(TestWatch.budgetMs(J.num(spec, "idleTimeoutMs", 0), pull != null), bootMs);
        if (pull != null) pull.watch = watch;
        TestJvmEnd end = pull != null ? pull.end : (oneShot = new TestJvmEnd());
        TestJvmGate.started(this);
        try (ResultsTail results = new ResultsTail(jvm.results())) {
            results.attach(pb);
            Process proc = ChildEnv.start(pb);
            watch(proc);
            // The test JVM's stdin is at end-of-input, as under jk's launcher: a test, or a program it
            // hands its stdin to (a REPL, a prompt), ends instead of waiting for input.
            proc.getOutputStream().close();
            long pid = proc.pid();
            results.start(e -> event(e, pull, watch, pid));
            // Its next class is asked for among its results: read them at once.
            if (pull != null) pull.commands.listen(ready -> results.look());
            Future<?> errPump = JkThreads.platform().submit(() -> pump(proc.getErrorStream(), "stderr", watch, end));
            Future<?> outPump = JkThreads.platform().submit(() -> pump(proc.getInputStream(), "stdout", watch, end));
            int exit = watch.await(proc, javaHome, () -> call.cancelled);
            results.end();
            BooleanSupplier last = () -> watch.hasReturned() || watch.acted() != TestWatch.Acted.NONE || call.cancelled;
            boolean whole = OutputDrain.toTheEnd(outPump, last);
            // Nothing more is waited for on stderr than its tail.
            if (!(OutputDrain.toTheEnd(errPump, () -> true) && whole)) cut = true;
            if (pull != null) pull.commands.close();
            return settleResults(pid, watch, results, settleWatch(pid, watch, pull, end, exit));
        } finally {
            TestJvmGate.ended(this);
        }
    }

    /**
     * The status of a test JVM that counts {@code exit}, its results read to the end: 1 for one that
     * passed though they do not add up ({@link TestWatch#lost}): a run with a lost result is red.
     */
    private int settleResults(long pid, TestWatch watch, ResultsTail results, int exit) {
        if (!watch.hasReturned() || call.cancelled) return exit;
        TestWatch.Report r = watch.lost(results.missing(watch.returnedEvents()), this::titledId);
        if (r == null) return exit;
        lost = true;
        r.cases().forEach(spool()::add);
        diagnostic(
                "error",
                "java:test-results-lost",
                "test JVM " + pid + " running " + String.join(", ", r.named()) + " " + r.why());
        return exit == 0 ? 1 : exit;
    }

    /** Test JVM {@code pid}'s own reading of the most it held, as it ended (its {@code peak} event). */
    private void reportPeak(long pid, Map<String, Object> e) {
        ChildPeak peak = childPeak;
        if (peak != null) peak.report(pid, e);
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
     * The heap the {@code jvms} this run starts begin on, of a plan of {@code want}: the learned one
     * (jkd's {@code childDemandBytes}) or the rung an earlier climb ended on ({@link TestHeaps#start}).
     */
    private void startOnRememberedRung(int want, int jvms) {
        heapOverride = TestHeaps.start(
                J.num(spec, "heapBytes", 0),
                J.num(x.params, "childDemandBytes", 0),
                want,
                jvms,
                J.num(x.params, "childBytes", 0),
                TestJvms.ramBytes() / 4,
                note -> diagnostic("info", "java:test-heap", note));
    }

    /** The suite runs as a pull queue ({@link #runSplit}) however few JVMs at once, else {@link #runOne}. */
    private boolean split;

    /** This run's temp root ({@code java.io.tmpdir}), and the sandbox's that holds it, set as the run starts. */
    private @Nullable Path runTmp;

    private @Nullable Path jqwikRoot;

    /**
     * Where a test JVM with the temp root {@code tmpDir} keeps jqwik's database of failed tries:
     * at the same place under the sandbox's temp root as under the run's, so it outlives the run.
     */
    private Path jqwikDatabase(Path tmpDir) {
        Path run = runTmp;
        Path root = jqwikRoot;
        if (run == null || root == null || !tmpDir.startsWith(run)) return tmpDir.resolve(".jqwik-database");
        return root.resolve(run.relativize(tmpDir).toString()).resolve(".jqwik-database");
    }

    /** A split run left classes it never ran (every JVM ended first): no rerun answers that. */
    private volatile boolean unrun;

    /** A test JVM's results did not add up ({@link #settleResults}): no rerun answers that either. */
    private volatile boolean lost;

    /** What a suite's one JVM that ended before its runner returned is said to have done; else null. */
    private volatile @Nullable String early;

    /** While set, the test JVMs' output is dropped: a rerun apart's ({@link SplitRerun}). */
    private final AtomicBoolean quiet = new AtomicBoolean();

    /** The heap a re-run uses instead of the planned one; 0 for the planned heap. */
    private long heapOverride;

    /** The heap the ladder last ran the suite's JVMs at; 0 when it did not climb. */
    private long climbedTo;

    /** How the last test JVM of a suite in one JVM ended, as far as memory goes. */
    private volatile TestJvmEnd oneShot = new TestJvmEnd();

    /** A JVM the ladder climbs for left no heap mark: its own words said it ran out of heap. */
    private final AtomicBoolean unmarked = new AtomicBoolean();

    /** Where a test JVM that ran out of something a larger heap does not cure is said to have. */
    private final Consumer<String> memoryError = m -> diagnostic("error", "java:test-memory", m);

    /** The classes a split run's JVMs held when they ran out of heap. */
    private final Set<String> ranOutClasses = new LinkedHashSet<>();

    /** The JVMs of a split run that ran out of heap holding no class; with {@link #ranOutClasses}. */
    private final Set<String> ranOutIdle = new LinkedHashSet<>();

    /** The classes a split run never handed out as its JVMs ran out of heap; with {@link #ranOutClasses}. */
    private final Set<String> notGiven = new LinkedHashSet<>();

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
        long held = Math.max(jvms * TestJvms.perJvm(start), J.num(x.params, "childBytes", 0));
        long ceiling = TestJvms.ramBytes() / 4;
        List<Long> ranOut = new ArrayList<>(List.of(start));
        while (true) {
            List<String> again;
            int waiting = 0;
            String who;
            Set<String> kept = Set.of();
            if (!split) {
                if (anyHung
                        || !oneShot.heap("the test JVM", SuiteHeapRun.ranOut(marks(scratch, 0)), unmarked, memoryError))
                    return exit;
                again = List.of();
                kept = finishedClean(tags);
                who = kept.isEmpty()
                        ? "the test JVM"
                        : "the test JVM (" + kept.size() + " classes it finished green are kept)";
            } else {
                synchronized (ranOutClasses) {
                    who = ranOutClasses.isEmpty()
                            ? "a test JVM holding no class"
                            : "the test JVM running " + String.join(", ", ranOutClasses);
                    again = new ArrayList<>(ranOutClasses);
                    waiting = notGiven.size();
                    if (waiting > 0) who += " (" + waiting + " classes were not handed out yet)";
                    again.addAll(notGiven);
                    ranOutClasses.clear();
                    notGiven.clear();
                }
                if (again.isEmpty()) return exit;
            }
            Long next = HeapLadder.next(ranOut, ceiling);
            if (next == null) {
                diagnostic(
                        "error",
                        "java:test-heap",
                        who + " " + HeapLadder.ranOut(ranOut, ceiling) + "; raise -Xmx in [java.test] jvm-args");
                if (waiting > 0) neverRun(waiting);
                return exit;
            }
            long more = TestJvms.perJvm(next) - held;
            if (more > 0) {
                String why = who + " ran out of " + HeapLadder.format(ranOut.getLast()) + " of heap, to run again at "
                        + HeapLadder.format(next);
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
                            who + " " + HeapLadder.ranOut(ranOut, 0) + "; jkd leased no more ("
                                    + J.str(r, "refused", "refused") + "); raise -Xmx in [java.test] jvm-args");
                    if (waiting > 0) neverRun(waiting);
                    return exit;
                }
                held += more;
            }
            diagnostic(
                    "info",
                    "java:test-heap",
                    who + " ran out of heap at " + HeapLadder.format(ranOut.getLast()) + "; running it again at "
                            + HeapLadder.format(next)
                            + (unmarked.getAndSet(false) ? " (it left no heap mark: read from its last words)" : ""));
            heapOverride = next;
            climbedTo = next;
            owed.again(split ? new HashSet<>(again) : null);
            if (!split && kept.isEmpty()) spool().clear();
            else if (!split) spool().dropClassesExcept(kept);
            else spool().dropClasses(new HashSet<>(again));
            synchronized (errors) {
                errors.clear();
            }
            early = null;
            SuiteHeapRun.forget(marks(scratch, 0));
            if (!split) {
                // Only what the JVM that ran out did not finish green runs again.
                List<String> rest = kept.isEmpty() ? tags : RunnerArgs.withoutClasses(tags, new ArrayList<>(kept));
                Launch jvm = launch(
                        javaHome, scratch, 0, cp, tmpRoot, reads.flags(), List.of("--scan-classpath=" + scan), rest);
                exit = runOne(jvm, env, javaHome, null);
            } else {
                SuiteHeapRun.forget(marks(scratch, 1));
                exit = runSplit(again, 1, 1, cp, env, tmpRoot, scratch, scan, javaHome, reads, tags);
            }
            if (exit == 0) return 0;
            ranOut.add(next);
        }
    }

    /**
     * The classes a suite in one JVM finished with no failed case, which a run on more heap need
     * not repeat: jk's engine re-ran only what ran out, never a class that passed.
     * None when the selection names methods (the class filter cannot leave classes out of it).
     */
    private Set<String> finishedClean(List<String> tags) {
        if (!RunnerArgs.leavable(tags)) return Set.of();
        Set<String> kept = new LinkedHashSet<>(finishedClasses);
        kept.removeAll(spool().failedClasses());
        return kept;
    }

    /**
     * A suite split over {@code jvms} JVMs, as jk's launcher splits one: each pulls the next class
     * from {@code classes} when it is ready ({@code TestRunner --pull}), with a temp root of its own
     * (and a jk home of its own when the suite runs engines). A JVM that ends holding a class fails
     * that class. The JVMs are workers {@code first} on: a group run beside another takes ids of its
     * own.
     */
    private int runSplit(
            List<String> classes,
            int jvms,
            int first,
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
        Set<Integer> joined = ConcurrentHashMap.newKeySet();
        int perJvm = classesPerJvm(spec);
        List<Future<Integer>> runs = new ArrayList<>();
        for (int i = first; i < first + jvms; i++) {
            int id = i;
            Path tmpDir = Files.createDirectories(tmpRoot.resolve("w" + i));
            Launch jvm = launch(
                    javaHome,
                    scratch,
                    i,
                    cp,
                    tmpDir,
                    reads.flags(),
                    List.of("--pull", "--worker=" + i, "--scan-classpath=" + scan),
                    tags);
            Map<String, String> workerEnv = TestJvms.workerEnv(env, i, tmpDir);
            runs.add(JkThreads.platform().submit(() -> {
                // Past the first, while another suite of this host runs a test JVM, this one waits.
                if (id > first && TestJvmGate.awaitAlone(this, () -> queue.isEmpty() || call.cancelled)) joined.add(id);
                if (queue.isEmpty()) return 0;
                // A JVM per perJvm classes ([java.test] classes-per-jvm): this slot starts a fresh one
                // while classes are left, whatever the last one's end; else one JVM drains the queue.
                int slotExit = 0;
                Pull pull;
                do {
                    pull = new Pull(id, queue, WorkerCommands.open(), perJvm);
                    int e;
                    try {
                        e = runOne(jvm, workerEnv, javaHome, pull);
                    } catch (IOException ex) {
                        e = -1;
                        synchronized (errors) {
                            errors.add("test JVM " + id + ": " + ex);
                        }
                    }
                    int settled = settleJvm(pull, e, scratch);
                    if (slotExit == 0) slotExit = settled;
                    if (perJvm > 0) SuiteHeapRun.forget(marks(scratch, id));
                    // One that ended before it asked for a class would end so again, for ever.
                } while (perJvm > 0 && pull.served() > 0 && !queue.isEmpty() && !call.cancelled);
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
                    errors.add("test JVM " + (first + i) + ": " + ex.getCause());
                }
            }
            if (exit == 0) exit = e;
        }
        if (!joined.isEmpty())
            diagnostic(
                    "info",
                    "java:test-jvms",
                    joined.size() + " of its " + jvms
                            + " test JVMs started once the other test suites' JVMs had ended");
        settleIdle(queue, heapPlanned());
        if (!queue.isEmpty() && exit == 0) exit = 1;
        return exit;
    }

    /** Whether the pack planned the JVMs' heap: only then does the ladder raise it ({@link #climb}). */
    private boolean heapPlanned() {
        return J.num(spec, "heapBytes", 0) > 0;
    }

    /**
     * A split run's end for what no JVM held: the classes {@code left}, which it never handed out,
     * climb with the JVM that ran out of heap, or were never run; a JVM that ran out of heap
     * holding none, with nothing left to run, is said to have.
     */
    private void settleIdle(Collection<String> left, boolean climbs) {
        List<String> idle;
        boolean heap;
        synchronized (ranOutClasses) {
            idle = List.copyOf(ranOutIdle);
            ranOutIdle.clear();
            heap = !idle.isEmpty() || !ranOutClasses.isEmpty();
            if (heap && climbs) notGiven.addAll(left);
        }
        for (String who : climbs && !left.isEmpty() ? List.<String>of() : idle) {
            diagnostic(
                    "error",
                    "java:test-heap",
                    who
                            + " ran out of heap, with no class of its own to run again; raise -Xmx in [java.test]"
                            + " jvm-args");
        }
        if (!left.isEmpty() && !(heap && climbs)) neverRun(left.size());
    }

    private static final String NEVER_RUN = " never run: every test JVM ended first";

    /** {@code n} classes no JVM ran: said, and no rerun of the failing ones answers it. */
    private void neverRun(int n) {
        unrun = true;
        String said = tail.said();
        synchronized (errors) {
            errors.add(n + (n == 1 ? " test class was" : " test classes were") + NEVER_RUN + said);
        }
    }

    /** {@code [java.test] classes-per-jvm} as the plan gave it: 0 for no limit. */
    static int classesPerJvm(Map<String, Object> spec) {
        return (int) Math.max(0, J.num(spec, "classesPerJvm", 0));
    }

    /**
     * What one pull JVM's end says, the JVM having exited {@code e}: a JVM that ended holding a
     * class, or before it was told DONE, fails that class (and the run); one that ran out of the
     * planned heap, and was not taken for hung, hands its class to the ladder, and one that held
     * none is named ({@link #settleIdle}). The exit status it adds to the run's, 0 if none.
     */
    private int settleJvm(Pull p, int e, Path scratch) {
        String held = p.held;
        TestWatch w = p.watch;
        boolean hung = w != null && w.hung;
        boolean holding = held != null && !held.isEmpty();
        String who = holding
                ? "the test JVM running " + held
                : "test JVM " + p.id + (p.done ? ", its classes run," : ", before it was given a class,");
        if (e != 0 && !hung && p.end.heap(who, SuiteHeapRun.ranOut(marks(scratch, p.id)), unmarked, memoryError)) {
            synchronized (ranOutClasses) {
                (holding ? ranOutClasses : ranOutIdle).add(holding ? held : who);
            }
        }
        if (p.done && e == 0) return 0;
        if (holding && !hung) {
            spool().add(J.obj(
                    "test",
                    J.obj("container", new ArrayList<Object>(List.of(held))),
                    "outcome",
                    "failed",
                    "message",
                    "the test JVM running " + held + " exited " + e + " before it finished"
                            + (w == null ? "" : w.within()) + p.end.cause()));
        }
        return e == 0 ? 1 : e;
    }

    /**
     * What the watch did to test JVM {@code pid}, its output read to the end, said; the JVM's exit
     * status as the run counts it ({@code exit} as it exited). A JVM whose runner returned, ended
     * because it did not exit (or killed as its last result was still on its way), counts the
     * status its runner returned: its results stand, and a passed run stays green, with a warning
     * that it was ended. One that was cut before its runner returned is reported hung ({@link
     * #hung}). A suite's one JVM that exited by itself before its runner returned ran a part of
     * it and fails the run ({@link TestWatch#exitedEarly}), whatever its status; one that reported
     * nothing says why itself. A pull JVM's class is failed by {@link #settleJvm}.
     */
    private int settleWatch(long pid, TestWatch watch, @Nullable Pull pull, TestJvmEnd end, int exit) {
        TestWatch.Acted acted = watch.acted();
        if (acted == TestWatch.Acted.NONE) {
            if (pull != null || call.cancelled || watch.hasReturned()) return exit;
            if (exit != 0 && watch.running().isEmpty() && spool().isEmpty()) return exit;
            TestWatch.Report r = watch.exitedEarly(exit, end.words(exit), this::titledId);
            r.cases().forEach(spool()::add);
            early = "test JVM " + pid + " " + r.why();
            return exit == 0 ? 1 : exit;
        }
        String dump = watch.dump == null ? "" : watch.dump;
        if (!watch.hasReturned()) {
            hung(pid, watch, dump, pull);
            return exit;
        }
        // A cut whose runner's return was read only after it: the JVM sat silent for the window.
        String how = "did not exit within "
                + TestWatch.words(acted == TestWatch.Acted.ENDED ? watch.exitMs : watch.budgetMs)
                + " of its last result";
        String said = watch.anyFailed()
                ? "test JVM " + pid + " reported its results and was ended because it " + how
                : "the tests passed; test JVM " + pid + " was ended because it " + how;
        diagnostic("warning", "java:test-exit", said + " (a shutdown hook or a thread it waits on held it)");
        output(dump);
        return watch.returnedExit();
    }

    /**
     * A test JVM that printed nothing for its window and was killed: each test it was running (else
     * the class it held, else the suite) failed with the window and the stack its thread stood at
     * ({@code dump}), the whole thread dump in the step's output. The run fails; it never waits on.
     */
    private void hung(long pid, TestWatch watch, String dump, @Nullable Pull pull) {
        watch.hung = true;
        anyHung = true;
        TestWatch.Report r = watch.report(
                dump, pull == null ? null : pull.held, (pull == null ? oneShot : pull.end).before(), this::titledId);
        r.cases().forEach(spool()::add);
        String message = "test JVM " + pid + " running " + String.join(", ", r.named()) + " " + r.why();
        synchronized (errors) {
            errors.add(message);
        }
        diagnostic("error", "java:test-hung", message);
        output(dump);
    }

    /** A thread dump into the step's output, at most {@link TestWatch#DUMP_LINES} lines of it. */
    private void output(String dump) {
        if (dump.isEmpty()) return;
        String[] lines = dump.split("\\R");
        for (int i = 0; i < Math.min(lines.length, TestWatch.DUMP_LINES); i++) {
            x.event("output", J.obj("stream", "stderr", "line", lines[i]));
        }
    }

    /** A module's {@code [env]} policy for its test JVMs, as the plan spells it. */
    static SuiteEnvReads.Policy policy(Map<String, Object> p) {
        if (p.isEmpty()) return SuiteEnvReads.Policy.NONE;
        return new SuiteEnvReads.Policy(J.bool(p, "strict"), J.strs(p, "scope"), new TreeSet<>(J.strs(p, "declared")));
    }

    /**
     * What a test JVM may take of the caller's environment ({@code job}, the job's as jkd hands it,
     * else this worker's own when the job carried none), under the module's {@code [env]} policy as
     * jk's launcher applies it: a strict module's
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
     * withheld names (the cache seed, its credentials) never pass from the caller unless the module
     * lists one: such a name is in {@code keyedNames} or {@code fixed}, and {@link
     * ChildEnv#FORWARDED} names it to every {@link ChildEnv#withhold}.
     */
    static Map<String, String> childEnv(
            Map<String, String> base,
            Map<String, String> keyed,
            List<String> keyedNames,
            Map<String, Object> fixed,
            Path javaHome) {
        Map<String, String> out = new LinkedHashMap<>(base);
        out.keySet().removeIf(name -> BuildEnv.withheld(name) || ChildEnv.FORWARDED.equalsIgnoreCase(name));
        for (String name : keyedNames) {
            String v = keyed.get(name);
            if (v != null) out.put(name, v);
            else out.remove(name);
        }
        fixed.forEach((k, v) -> out.put(k, String.valueOf(v)));
        out.put("JAVA_HOME", javaHome.toString());
        Set<String> asked = new HashSet<>(keyedNames);
        asked.addAll(fixed.keySet());
        String forwarded = ChildEnv.forwardedValue(asked);
        if (forwarded != null) out.put(ChildEnv.FORWARDED, forwarded);
        return out;
    }

    private void pump(InputStream in, String stream, TestWatch watch, TestJvmEnd end) {
        try (BufferedReader r = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8))) {
            String line;
            while ((line = r.readLine()) != null) {
                if (!JvmLogLine.is(line)) watch.line();
                end.line(line);
                tail.add(line);
                if (!quiet.get()) x.event("output", J.obj("stream", stream, "line", line));
            }
        } catch (IOException e) {
            // the process ended
        }
    }

    /** One event of test JVM {@code pid}'s results. */
    private void event(Map<String, Object> e, @Nullable Pull pull, TestWatch watch, long pid) {
        watch.line();
        String kind = J.str(e, "event", "");
        if (kind.equals("peak")) {
            reportPeak(pid, e);
            return;
        }
        String type = J.str(e, "type", "");
        if (kind.equals("ready")) {
            if (pull != null) pull.ready();
            return;
        }
        if (kind.equals("returned")) {
            watch.returned((int) J.num(e, "exit", 0), J.num(e, "events", 0));
            return;
        }
        if (kind.equals("started")) titles.started(J.str(e, "uniqueId", ""), J.str(e, "display"));
        if (kind.equals("started") && type.contains("TEST"))
            watch.started(J.str(e, "uniqueId", ""), J.str(e, "display"));
        else if (kind.equals("started")) watch.opened(J.str(e, "uniqueId", ""), J.str(e, "display"));
        else if (kind.equals("finished") || kind.equals("skipped"))
            watch.ended(J.str(e, "uniqueId", ""), J.str(e, "status", "").equals("SUCCESSFUL"));
        if (kind.equals("finished") && !type.contains("TEST"))
            recordWall(J.str(e, "uniqueId", ""), J.num(e, "duration_ms", 0));
        if (warnings.took(e) || owed.took(e, pull == null ? null : pull.held)) return;
        if (!kind.equals("finished") && !kind.equals("skipped")) return;
        String status = J.str(e, "status", "");
        String uid = J.str(e, "uniqueId", "");
        boolean test = type.contains("TEST");
        titles.ended(uid);
        // A node that is a test and a container (a Spock data-driven feature) whose children were
        // reported is their container, as jk counts it: not a case beside its
        // iterations (spock-example: 45 cases against Gradle's 40, its 5 data-driven features).
        if (parentsOfCases.ended(type, kind, status, uid)) return;
        if (!test && !(kind.equals("finished") && !status.equals("SUCCESSFUL"))) return;
        // A class that ended before its first test, each of them reported skipped: no case beside them.
        if (!test && J.num(e, "tests_skipped", 0) > 0) return;
        Map<String, Object> id = titledId(uid, J.str(e, "display"));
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
        if (outcome.equals("failed")) watch.failed();
        Map<String, Object> thrown = J.map(e, "throwable");
        String message = kind.equals("skipped") ? J.str(e, "reason") : J.str(thrown, "message");
        long ms = J.num(e, "duration_ms", 0);
        String stack = J.str(thrown, "stack");
        TestSites at = sites;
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
                "location",
                outcome.equals("failed") && at != null ? at.locate((List<?>) id.get("container"), stack) : null,
                "stack",
                stack,
                "selector",
                outcome.equals("failed") ? CaseIds.selector(uid, J.str(e, "selects")) : null);
        spool().add(c);
    }

    private CaseSpool spool() {
        CaseSpool s = cases;
        if (s == null) throw new IllegalStateException("no test run is open");
        return s;
    }

    /** A top-level class container's wall ({@code [engine:…]/[class:C]}), kept for the split. */
    private void recordWall(String uniqueId, long ms) {
        List<String> segs = new ArrayList<>();
        List<String> found = CaseIds.segments(uniqueId);
        for (int i = 0; i < found.size(); i += 2) {
            if (!found.get(i).equals("engine")) segs.add(found.get(i) + ":" + found.get(i + 1));
        }
        // Vintage names a top-level class [runner:C].
        if (segs.size() == 1 && (segs.get(0).startsWith("class:") || segs.get(0).startsWith("runner:")) && ms >= 0) {
            String c = segs.get(0).substring(segs.get(0).indexOf(':') + 1);
            classWalls.put(c, ms);
            finishedClasses.add(c);
            spool().published(c);
        }
    }

    /** {@link #testId} with the titles of the containers running above it ({@link CaseIds.Titles}). */
    private @Nullable Map<String, Object> titledId(String uniqueId, @Nullable String display) {
        return testId(titles.titled(uniqueId), display);
    }

    /**
     * A JUnit unique id as a neutral test id: every class and nested-class segment (and any other
     * parent, such as a test template) is the container path, the leaf is the case; an engine
     * segment is dropped. A leaf with a display name (an invocation) is named by it. A lone class
     * segment is a container with no case.
     */
    static @Nullable Map<String, Object> testId(String uniqueId, @Nullable String display) {
        List<String> values = new ArrayList<>();
        List<String> found = CaseIds.segments(uniqueId);
        for (int i = 0; i < found.size(); i += 2) {
            if (found.get(i).equals("engine")) continue;
            // JUnit 4 names a parameter set "[p]", which the id holds escaped.
            values.add(JUnitUniqueIds.percentDecode(found.get(i + 1)));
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

    /** The cases, a container for every parent path with its counts, and the runner's warnings, as JSON lines. */
    private void write(Path results) throws IOException {
        spool().writeTo(results.resolve(CaseReport.FILE), warnings.reported());
        warnings.left.writeTo(results.resolve(CaseReport.FILE));
    }

    static String codeSource(Class<?> c) {
        try {
            return Path.of(c.getProtectionDomain().getCodeSource().getLocation().toURI())
                    .toString();
        } catch (URISyntaxException | NullPointerException e) {
            throw new IllegalStateException("cannot locate the jar of " + c.getName(), e);
        }
    }
}
