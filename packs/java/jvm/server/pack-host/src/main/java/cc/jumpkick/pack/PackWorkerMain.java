// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.cache.Cas;
import cc.jumpkick.cache.JkStores;
import cc.jumpkick.compile.AssemblyPackager;
import cc.jumpkick.compile.ClasspathProcessors;
import cc.jumpkick.compile.JarPackager;
import cc.jumpkick.compile.PackagedTree;
import cc.jumpkick.config.BuildEnv;
import cc.jumpkick.config.FormatStyles;
import cc.jumpkick.config.JkBuildParser;
import cc.jumpkick.config.SessionContext;
import cc.jumpkick.format.CodeFormatter;
import cc.jumpkick.host.ClassPathJar;
import cc.jumpkick.host.Hashing;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.KeyedLocks;
import cc.jumpkick.host.Log;
import cc.jumpkick.host.ManifestNames;
import cc.jumpkick.host.PathUtil;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.java.compiler.JavaCompileJob;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.layout.ResourceFilter;
import cc.jumpkick.lock.ManifestPaths;
import cc.jumpkick.model.JkBuild;
import cc.jumpkick.model.command.Exit;
import cc.jumpkick.plugin.ProtocolWriter;
import cc.jumpkick.repo.HttpTransport;
import cc.jumpkick.repo.RepoGroup;
import cc.jumpkick.run.JkThreads;
import cc.jumpkick.runtime.PackagedClasses;
import cc.jumpkick.runtime.RepoGroupBuilder;
import cc.jumpkick.runtime.base.FormatPlans;
import cc.jumpkick.task.ClasspathAbi;
import cc.jumpkick.task.ProducerAnalyses;
import cc.jumpkick.tool.ToolResolver;
import java.io.ByteArrayOutputStream;
import java.io.FileDescriptor;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.lang.management.ManagementFactory;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.BooleanSupplier;
import org.jspecify.annotations.Nullable;

/**
 * A worker of the Java pack (the worker contract, protocol/README.md in the jkd repository):
 * {@code javac} compiles in process with jk's compiler ({@link ZincJavaCompiler}) and packages jars
 * ({@link JarPackager}); {@code junit} runs a module's tests in a JVM of its own through jk's test
 * runner ({@link CaseRun}). stdout carries only protocol lines.
 */
public final class PackWorkerMain {

    static final String POOL_JAVAC = "javac";
    static final String POOL_JUNIT = "junit";

    private final Rpc rpc;
    private final String pool;
    private final AtomicInteger inflight = new AtomicInteger();

    /** Executions started: a release scheduled at a trim is off when another came since. */
    private final AtomicLong started = new AtomicLong();

    /**
     * How long a {@link Langs#POOL} worker stays idle after its trim before it drops its Scala
     * compilers: the Java-only jk compiled Scala in a worker that exited at the job's end (178 MiB
     * resident a minute after a build, against this worker's 300 MiB with scalac kept); a Scala edit
     * within this window keeps the warm compiler. Kotlin and Groovy compilers stay, as jk's warm
     * workers kept them (ten minutes).
     */
    static final long LANGS_RELEASE_AFTER_MS = 25_000;

    private long budgetBytes;

    /** Executions other than test runs in flight in this JVM, whichever pool sent them. */
    private static final AtomicInteger TOOLS_RUNNING = new AtomicInteger();

    /** Whether this JVM compiles (it serves the javac pool): jk-java, or the split's javac worker. */
    private static volatile boolean compilesHere;

    /** When {@link #settleBeforeTestJvms} last collected (nanos; 0 before the first). */
    private static final AtomicLong SETTLED = new AtomicLong();

    /** At most one settle per this long: a test verb starts many suites at once. */
    static final long SETTLE_EVERY_NANOS = 10_000_000_000L;

    /**
     * Before a test run forks its JVMs in a JVM that also compiles (jk-java): with no compile or
     * other tool run in flight, what worker/trim does (Zinc's stamps and producer analyses
     * dropped, a collection, the heap shrunk to its live part), so the test JVMs start beside the
     * compiler's live state rather than its garbage, as jk's engine trimmed its compiler before
     * the suites ran. jkd's idle trim cannot: the test run keeps the pool busy while it lasts.
     * Measured on jk's tree and commons-lang (e2e/BENCH.md, "The JVM tree").
     */
    static void settleBeforeTestJvms() {
        settle(true);
    }

    /**
     * Held while a settle checks that no compile or other tool run is in flight and collects, and
     * while such a run counts itself in ({@link #TOOLS_RUNNING}): a compile never starts between
     * the check and the collection, nor while the compiler's state is dropped.
     */
    private static final Object SETTLE = new Object();

    /** Whether a settle collected: nothing in flight forbade it, and none ran within {@link #SETTLE_EVERY_NANOS}. */
    static boolean settle(boolean dropCompilerState) {
        if (!compilesHere) return false;
        synchronized (SETTLE) {
            if (TOOLS_RUNNING.get() != 0) return false;
            // A plugin step's settle never lands in a test run: its JVMs are already started.
            if (!dropCompilerState && TESTS_RUNNING.get() != 0) return false;
            long now = Clock.SYSTEM.nanos();
            long last = SETTLED.get();
            if (last != 0 && now - last < SETTLE_EVERY_NANOS) return false;
            if (!SETTLED.compareAndSet(last, now)) return false;
            if (dropCompilerState) ZincJavaCompiler.trimResident();
            System.gc();
            return true;
        }
    }

    /** Executions in flight that only wait on processes they started: test runs and plugin steps. */
    private static final AtomicInteger FORKING = new AtomicInteger();

    /** Test runs in flight (also counted in {@link #FORKING}). */
    private static final AtomicInteger TESTS_RUNNING = new AtomicInteger();

    /**
     * {@link #settleBeforeTestJvms} for a plugin step's tool JVM (Checkstyle, SpotBugs, the Quarkus
     * augmentation), off the step's thread so the tool starts at once: the tool's peak is then
     * beside this JVM's live state, not the compile's garbage. Also when the last compile ends while
     * such steps already run (they started beside the jar step). The compiler's warm state stays:
     * a later member's compile in the same build reads it.
     */
    static void settleBeforeForks() {
        if (!compilesHere || TOOLS_RUNNING.get() != 0 || TESTS_RUNNING.get() != 0) return;
        JkThreads.platform().submit(() -> settle(false));
    }

    /**
     * Counts an execution of {@code op} in: a compile or other tool run waits for a settle in
     * progress ({@link #SETTLE}), so none starts between its check and its collection.
     */
    static void begin(String op) {
        if (!forks(op)) {
            synchronized (SETTLE) {
                TOOLS_RUNNING.incrementAndGet();
            }
        } else {
            FORKING.incrementAndGet();
            if ("test".equals(op)) TESTS_RUNNING.incrementAndGet();
        }
    }

    /** Counts an execution of {@code op} out; the last tool run ending beside plugin steps settles for them. */
    static void end(String op) {
        if (forks(op)) {
            FORKING.decrementAndGet();
            if ("test".equals(op)) TESTS_RUNNING.decrementAndGet();
        } else if (TOOLS_RUNNING.decrementAndGet() == 0 && FORKING.get() > 0) {
            settleBeforeForks();
        }
    }

    /** Whether {@code op} only waits on the processes it starts (no compile, no work of its own in this heap). */
    static boolean forks(String op) {
        return "test".equals(op) || PluginFork.OP.equals(op) || PluginFork.OP_PACKAGE.equals(op);
    }

    /**
     * One execution at a time per action: its state directory, else its first output. A step jkd
     * cancelled runs on in this JVM until it finishes (a compile cannot be stopped alone), and the
     * next run of the same action waits for it rather than share its state and outputs.
     */
    private static final KeyedLocks<Path> ACTIONS = new KeyedLocks<>();

    private PackWorkerMain(Rpc rpc, String pool) {
        this.rpc = rpc;
        this.pool = pool;
    }

    public static void main(String[] args) throws IOException {
        Rpc.homeFromEnvironment();
        // The pack's own plugin folder, by real path, as it is now: what may run in this JVM.
        InHostPlugins.origin();
        // jkd's workspace is its jk.toml files: a pom.xml with none beside it is no module here.
        ManifestPaths.manifestsOnly();
        PrintStream protocolOut =
                new PrintStream(new FileOutputStream(FileDescriptor.out), false, StandardCharsets.UTF_8);
        PrintStream err = new PrintStream(new FileOutputStream(FileDescriptor.err), true, StandardCharsets.UTF_8);
        System.setOut(err);
        String pool = args.length > 0 ? args[0] : POOL_JAVAC;
        Rpc rpc = new Rpc(new FileInputStream(FileDescriptor.in), protocolOut, err);
        serveOn(rpc, pool, false);
        rpc.serve();
        protocolOut.flush();
        System.exit(Exit.SUCCESS);
    }

    /**
     * The worker methods of {@code pool} on {@code rpc}: a worker process's own connection, or
     * the pack host's when the host serves the pool itself ({@code inHost}: the descriptor's
     * {@code servedBy "host"}), where worker/shutdown leaves the host running.
     */
    static void serveOn(Rpc rpc, String pool, boolean inHost) {
        PackWorkerMain w = new PackWorkerMain(rpc, pool);
        if (POOL_JAVAC.equals(pool)) {
            GraphFacts.install();
            compilesHere = true;
        }
        rpc.on("worker/hello", (p, c) -> w.hello(p));
        rpc.on("worker/execute", (p, c) -> w.execute(p, c));
        rpc.on("worker/trim", (p, c) -> {
            // As jk's resident compiler trims: stamps and decoded producer analyses go, then a
            // collection, only with nothing in flight.
            synchronized (SETTLE) {
                if (w.inflight.get() == 0) ZincJavaCompiler.trimResident();
            }
            if (Langs.POOL.equals(pool)) w.releaseLater();
            System.gc();
            return w.report();
        });
        rpc.on("worker/shutdown", (p, c) -> {
            if (!inHost) rpc.stopAfterReply();
            return new LinkedHashMap<String, Object>();
        });
    }

    /** Drops the Scala compilers {@link #LANGS_RELEASE_AFTER_MS} from now, if nothing ran in between. */
    private void releaseLater() {
        long at = started.get();
        JkThreads.platform().submit(() -> {
            try {
                Thread.sleep(LANGS_RELEASE_AFTER_MS);
            } catch (InterruptedException e) {
                return;
            }
            if (inflight.get() != 0 || started.get() != at || !ZincJavaCompiler.releaseScala()) return;
            System.gc();
            Log.debug("pack-host: the idle langs worker released its Scala compilers");
            if (!LangCompilers.holdsCompilers() && inflight.get() == 0 && started.get() == at) {
                // Nothing warm is left (no Kotlin or Groovy compiler): jkd may end this JVM now.
                Map<String, Object> r = report();
                r.put("retire", true);
                rpc.notify("worker/report", r);
            }
        });
    }

    /** jkd's fetch/get on this connection, when worker/hello says jkd serves it, else null. */
    private volatile JkdFetch.@Nullable Caller jkd;

    private Map<String, Object> hello(Map<String, Object> p) {
        // What an execution reads from the network (a formatter's jars, the advisory database)
        // goes through jkd, under its logins, proxies and the job's offline setting.
        jkd = J.bool(p, "fetch") ? JkdFetch.over(rpc) : null;
        JkdHttp.through(jkd);
        budgetBytes = J.num(p, "memoryBudgetBytes", 0);
        if (budgetBytes <= 0) {
            String env = ProcessEnv.get("JK_MEMORY_BUDGET_BYTES");
            budgetBytes = env == null ? 0 : Long.parseLong(env.trim());
        }
        return J.obj(
                "pid",
                ProcessHandle.current().pid(),
                "runtime",
                "java-" + Runtime.version(),
                "concurrency",
                accepted(
                        pool,
                        (int) J.num(p, "concurrency", 1),
                        Runtime.getRuntime().availableProcessors()));
    }

    /**
     * The repositories a tool is resolved from with no member in hand (jk's {@link
     * RepoGroupBuilder#buildDefault}: the user's over the public baseline), each remote one asked
     * through jkd when jkd serves fetch/get.
     */
    RepoGroup defaultRepositories() {
        Cas cas = JkStores.storeCas();
        JkdFetch.Caller through = jkd;
        if (through == null) return RepoGroupBuilder.buildDefault(cas);
        JkBuild none = JkBuildParser.parseLocal(
                "name = \"tools\"\nversion = \"0.0.0\"\n", JkDirs.tmp().resolve(ManifestNames.MANIFEST));
        return RepoGroupBuilder.buildWithoutCredentials(
                none,
                cas,
                BuildEnv.ambient(),
                (id, own) -> own instanceof HttpTransport
                        ? new JkdFetch(through, id, own, cas.root().resolve("metadata"))
                        : own);
    }

    /**
     * The executions this worker runs at once: what jkd offers, up to one per core this JVM sees
     * (javac and kotlinc run a compile on one thread; a suite's driver mostly waits on its test
     * JVMs, which jkd leases apart from the driver).
     */
    static int accepted(String pool, int offered, int cores) {
        // A Kotlin, Groovy or Scala compiler worker takes several compiles at once, as Gradle's
        // one Kotlin daemon does, where jk's warm workers forked a JVM per compile at once: a
        // compiler's classes and JIT are loaded once (oneAtATime keeps Groovy and Scala serial).
        return Math.max(1, Math.min(offered, cores));
    }

    private Map<String, Object> execute(Map<String, Object> p, Rpc.Call call) throws Exception {
        inflight.incrementAndGet();
        started.incrementAndGet();
        long start = Clock.SYSTEM.nanos();
        Exec x = new Exec(rpc, J.str(p, "exec", ""), p);
        x.cancel = () -> call.cancelled;
        Outcome o;
        try (KeyedLocks.Held held = ACTIONS.hold(x.key())) {
            Map<String, Object> spec = J.map(p, "spec");
            String op = J.str(spec, "op", "");
            // Only a test run stops when cancelled; every other op runs to its end, so a cancel
            // must not interrupt it (Rpc.Call.interruptible).
            call.interruptible = "test".equals(op);
            begin(op);
            try {
                o = run(op, x, spec, call);
            } finally {
                end(op);
            }
        } finally {
            inflight.decrementAndGet();
        }
        rpc.notify("worker/report", report());
        if (call.cancelled) o = new Outcome("cancelled", 130, List.of(), 0);
        return J.obj(
                "exec",
                x.exec,
                "status",
                o.status(),
                "exitCode",
                o.exitCode(),
                "durationMs",
                (Clock.SYSTEM.nanos() - start) / 1_000_000,
                "peakRssBytes",
                rss() > 0 ? rss() : null,
                "outputs",
                o.outputs(),
                "errors",
                o.errors() > 0 ? o.errors() : null,
                "uncacheable",
                o.uncacheable(),
                "reads",
                o.uncacheable() == null ? x.reads : null,
                "leftOut",
                x.leftOut.isEmpty() ? null : List.copyOf(x.leftOut),
                "childPeakBytes",
                x.childPeak.get() > 0 ? x.childPeak.get() : null,
                "childCeilingBytes",
                x.childCeiling.get() > 0 ? x.childCeiling.get() : null);
    }

    /**
     * The compiles of a {@link Langs#POOL} worker that run one at a time though it takes several at
     * once: Groovy's, and the joint Scala compile on Zinc's resident Scala compiler. Kotlin compiles
     * (each its own Build Tools session) and KSP rounds (a process each) run side by side, as on
     * Gradle's one Kotlin daemon.
     */
    private static final Object ONE_AT_A_TIME = new Object();

    private interface Op {
        Outcome run() throws Exception;
    }

    private static Outcome oneAtATime(Op op) throws Exception {
        synchronized (ONE_AT_A_TIME) {
            return op.run();
        }
    }

    /** One execution's op, run on this thread. */
    private Outcome run(String op, Exec x, Map<String, Object> spec, Rpc.Call call) throws Exception {
        return switch (op) {
            case "compile" -> Langs.POOL.equals(pool) ? oneAtATime(() -> compile(x, spec)) : compile(x, spec);
            case Langs.OP_KOTLINC -> LangCompile.compile(x, spec, true);
            case Langs.OP_GROOVYC -> oneAtATime(() -> LangCompile.compile(x, spec, false));
            case Langs.OP_KSP -> KspRound.run(x, spec);
            case "jar" -> jar(x, spec);
            case "assemble" -> assemble(x, spec);
            case "lib-dir" -> libDir(x, spec);
            case "test" -> new CaseRun(x, spec, call).run();
            case "format" -> format(x, spec);
            case PluginFork.OP -> PluginFork.step(x, spec);
            case PluginFork.OP_PACKAGE -> PluginFork.packageArtifact(x, spec);
            case SourceTemplates.OP -> SourceTemplates.run(x, spec);
            case BuildLogic.OP -> BuildLogic.run(x, spec);
            case AotCaches.OP -> AotCaches.run(x, spec);
            default -> {
                // The quality lanes: audit, deny, guard (Quality).
                if (QualityOps.OPS.contains(op)) yield QualityOps.run(x, op, spec);
                // The war and the OCI image (Bundles).
                if (BundleOps.OPS.contains(op)) yield BundleOps.run(x, op, spec);
                // What a member ships beside its jar, jk install and jk publish (Shipping).
                if (!ShipOps.OPS.contains(op)) throw new Rpc.Failure(Rpc.INVALID_PARAMS, pool + ": unknown op " + op);
                yield ShipOps.run(x, op, spec);
            }
        };
    }

    /**
     * What one execution ended with; {@code uncacheable} says why its result may not be stored
     * (it read what its key does not hold), null when it may.
     */
    record Outcome(
            String status,
            int exitCode,
            List<Object> outputs,
            int errors,
            @Nullable String uncacheable) {
        Outcome(String status, int exitCode, List<Object> outputs, int errors) {
            this(status, exitCode, outputs, errors, null);
        }
    }

    // ---- compile ---------------------------------------------------------------------------

    /**
     * Compiles with jk's Zinc compiler. With a state directory (the action asks jkd for one) the
     * compile is incremental across runs: Zinc's analysis and its own copy of the classes live
     * there, and the declared classes output is a copy of that tree plus the resources. Without
     * one, a full compile in a scratch directory. Diagnostics go to the declared report (one JSON
     * object per line), which jkd collects after the run and again on a cache hit, so warnings
     * replay.
     */
    private Outcome compile(Exec x, Map<String, Object> spec) throws IOException {
        List<Path> sources = compileSources(x, spec);
        List<Path> classpath = new ArrayList<>(x.inputs("classpath"));
        classpath.addAll(PluginProvided.paths(spec));
        // A Kotlin or Groovy compile's classes ahead of this one (Langs): read, and laid into ours.
        List<Path> langClasses = x.inputs(Langs.ROLE_CLASSES);
        classpath.addAll(0, langClasses);
        Map<String, Object> scala = J.map(spec, "scala");
        if (!scala.isEmpty()) {
            for (String lib : J.strs(scala, "library"))
                if (!classpath.contains(Path.of(lib))) classpath.add(Path.of(lib));
        }
        List<String> args = J.strs(spec, "args");
        List<Path> processorPath = x.inputs("processorpath");
        if (processorPath.isEmpty() && J.bool(spec, "discoverProcessors")) {
            processorPath = ClasspathProcessors.discoveredPath(classpath);
        }
        if (processingOff(args)) processorPath = List.of();
        Path classes = x.output("classes", "test-classes");
        Path report = x.optionalOutput("diagnostics");
        int release = (int) J.num(spec, "release", Runtime.version().feature());
        Files.createDirectories(classes);
        List<String> diagLines = new ArrayList<>();
        Outcome failed = null;
        int errors = 0;
        if (!sources.isEmpty()) {
            Path state = x.stateDir();
            Path scratch = null;
            Path work;
            Path workdir;
            Path generated;
            if (state != null) {
                work = state.resolve(STATE_CLASSES);
                workdir = state.resolve(STATE_ZINC);
                generated = state.resolve("generated");
                Files.createDirectories(work);
            } else {
                scratch = classes.resolveSibling("." + classes.getFileName() + ".scratch");
                PathUtil.deleteRecursively(scratch);
                Files.createDirectories(scratch);
                work = classes;
                workdir = scratch.resolve("state");
                generated = scratch.resolve("generated");
            }
            boolean ok = false;
            GraphFacts.Session facts = GraphFacts.Session.open(x, work, state, state == null ? null : workdir);
            try {
                JavaCompileJob job = producerAnalyses(
                        x,
                        new JavaCompileJob(sources, classpath, work, workdir, generated, release, args, processorPath));
                ZincJavaCompiler.Result r = scala.isEmpty()
                        ? ZincJavaCompiler.compileResident(job)
                        : ZincJavaCompiler.compileResidentMixed(
                                job,
                                J.str(scala, "version", ""),
                                J.strs(scala, "closure").stream().map(Path::of).toList(),
                                Path.of(J.str(scala, "bridge", "")),
                                J.strs(scala, "library").isEmpty()
                                        ? null
                                        : Path.of(J.strs(scala, "library").getFirst()),
                                Path.of(J.str(scala, "compiler", "")));
                if (facts != null && r.success()) facts.passed(sources);
                for (ZincJavaCompiler.Diag d : r.diagnostics()) {
                    if ("ERROR".equals(d.kind())) errors++;
                    diagLines.add(MiniJson.write(diagnostic(d)));
                }
                int n = r.compiledSources().size();
                String how = state == null
                        ? "full, no state"
                        : n < sources.size()
                                ? "incremental"
                                : r.fullReason().isBlank() ? "full" : "full: " + r.fullReason();
                x.event(
                        "label",
                        J.obj(
                                "text",
                                "compiled " + n + " of " + sources.size() + (sources.size() == 1 ? " file" : " files")
                                        + " (" + how + ")"));
                if (!r.success()) {
                    failed = new Outcome("failed", 1, List.of(), Math.max(errors, 1));
                }
                ok = true;
            } finally {
                if (facts != null) facts.close();
                if (scratch != null) PathUtil.deleteRecursively(scratch);
                if (!ok && state != null) PathUtil.deleteRecursively(state); // unknown state: the next compile is full
            }
            if (failed == null && state != null) {
                PathUtil.deleteRecursively(classes);
                PathUtil.copyTree(work, classes);
            }
        }
        if (failed == null) failed = versions(x, spec, classes, classpath, args, processorPath, diagLines);
        if (report != null) {
            Files.createDirectories(report.getParent());
            Files.write(report, diagLines, StandardCharsets.UTF_8);
        }
        if (failed != null) return failed;
        layOutBeside(x, spec, classes, langClasses);
        String name = x.outputName("classes", "test-classes");
        return new Outcome("succeeded", 0, J.list(J.obj("name", name, "interfaceDigest", interfaceDigest(classes))), 0);
    }

    /**
     * {@code [multi-release]}: each entry of the spec into {@code META-INF/versions/<release>/}
     * of the classes ({@link Versions}), its diagnostics with the compile's; the failure, or null.
     */
    private @Nullable Outcome versions(
            Exec x,
            Map<String, Object> spec,
            Path classes,
            List<Path> classpath,
            List<String> args,
            List<Path> processorPath,
            List<String> diagLines)
            throws IOException {
        List<Map<String, Object>> versions = J.maps(spec, "versions");
        if (versions.isEmpty()) return null;
        Path scratch = classes.resolveSibling("." + classes.getFileName() + ".versions");
        PathUtil.deleteRecursively(scratch);
        try {
            Versions.Result v = Versions.compile(
                    versions,
                    n -> x.inputs(MemberActions.versionsRole(n)),
                    classes,
                    classpath,
                    args,
                    processorPath,
                    scratch,
                    x);
            int errors = 0;
            for (ZincJavaCompiler.Diag d : v.diagnostics()) {
                if ("ERROR".equals(d.kind())) errors++;
                diagLines.add(MiniJson.write(diagnostic(d)));
            }
            if (!v.ok()) return new Outcome("failed", 1, List.of(), Math.max(errors, 1));
            x.event("label", J.obj("text", "compiled " + v.compiled() + " versioned files"));
            return null;
        } finally {
            PathUtil.deleteRecursively(scratch);
        }
    }

    /**
     * The compile's sources: the member's, what plugin steps generated ahead of it ({@link
     * Plugins}: every .java below each tree), and sources outside the member, keyed by the digest
     * inputs the plan gave them.
     */
    private static List<Path> compileSources(Exec x, Map<String, Object> spec) throws IOException {
        List<Path> sources = new ArrayList<>(x.inputs("source"));
        for (Path dir : x.inputs(Plugins.ROLE_GENERATED_SOURCES)) {
            if (!Files.isDirectory(dir)) continue;
            List<Path> generated = new ArrayList<>();
            PathUtil.forEachRegularFile(dir, (f, attrs) -> {
                if (f.toString().endsWith(".java")) generated.add(f);
            });
            generated.sort(null);
            sources.addAll(generated);
        }
        for (String outside : J.strs(spec, "extraSources")) sources.add(Path.of(outside));
        return sources;
    }

    /**
     * What joins the compiled classes after a successful compile: the Kotlin or Groovy sources'
     * graph facts, from the classes their compile wrote ({@link LangFacts}), those classes, the
     * resources, and what plugin steps generated as resources.
     */
    private void layOutBeside(Exec x, Map<String, Object> spec, Path classes, List<Path> langClasses)
            throws IOException {
        GraphFacts.Session.leaveOutput(x);
        Path graph = x.optionalOutput("graph");
        if (graph != null && !langClasses.isEmpty()) {
            List<Path> lookup = new ArrayList<>();
            lookup.add(classes);
            lookup.addAll(x.inputs("classpath"));
            LangFacts.append(graph, x.cwd(), x.inputs(LangFacts.ROLE_SOURCE), langClasses, lookup, libraries(x));
        }
        for (Path dir : langClasses) {
            if (Files.isDirectory(dir)) PathUtil.copyTree(dir, classes);
        }
        copyResources(x, spec, classes);
        copyClassResources(spec, classes);
        for (Path dir : x.inputs(Plugins.ROLE_GENERATED_RESOURCES)) {
            if (Files.isDirectory(dir)) PathUtil.copyTree(dir, classes);
        }
        copyFrontEnds(x, classes);
    }

    /**
     * A front end's static files (a node member's build output, {@link MemberActions#ROLE_ASSETS})
     * below the classes, under the input's name ({@code static/}), as jk's Node packaging put them
     * in the jar.
     */
    static void copyFrontEnds(Exec x, Path classes) throws IOException {
        for (Map<String, Object> in : J.maps(x.params, "inputs")) {
            if (!MemberActions.ROLE_ASSETS.equals(J.str(in, "role"))) continue;
            Path dir = Path.of(J.str(in, "path", ""));
            String under = J.str(in, "name", MemberActions.ASSETS_ROOT);
            if (Files.isDirectory(dir)) PathUtil.copyTree(dir, classes.resolve(under));
        }
    }

    /** The classpath entries that are packages jkd fetched (they come with a digest; a sibling's output does not). */
    static List<Path> libraries(Exec x) {
        List<Path> out = new ArrayList<>();
        for (Map<String, Object> in : J.maps(x.params, "inputs")) {
            if ("classpath".equals(J.str(in, "role")) && J.str(in, "digest") != null) {
                out.add(Path.of(J.str(in, "path", "")));
            }
        }
        return out;
    }

    /** Where a compile keeps Zinc's workdir in its state directory, and its classes. */
    static final String STATE_ZINC = "zinc";

    static final String STATE_CLASSES = "classes";

    /**
     * The job with its producers' Zinc analyses: each classpath entry the plan named with a
     * producer-state input ({@link Planner#classpath}) maps to the analysis that compile's state
     * holds, checked against the entry itself, which is a copy of the producer's state classes.
     * A producer with no state yet, or whose analysis does not describe the entry, costs only
     * precision: Zinc then treats the entry as a library.
     */
    static JavaCompileJob producerAnalyses(Exec x, JavaCompileJob job) {
        Map<String, Path> states = x.named(Planner.ROLE_PRODUCER_STATE);
        if (states.isEmpty()) return job;
        Map<Path, Path> analyses = new LinkedHashMap<>();
        Map<Path, Path> roots = new LinkedHashMap<>();
        for (Map.Entry<String, Path> e : x.named("classpath").entrySet()) {
            Path state = states.get(e.getKey());
            if (state == null) continue;
            Path analysis = state.resolve(STATE_ZINC).resolve(ProducerAnalyses.ANALYSIS_FILE);
            if (!Files.isRegularFile(analysis)) continue;
            analyses.put(e.getValue(), analysis);
            roots.put(e.getValue(), state.resolve(STATE_CLASSES));
        }
        return analyses.isEmpty() ? job : job.withProducerAnalyses(analyses, roots);
    }

    /**
     * Whether {@code args} turn annotation processing off ({@code -proc:none}, the last {@code -proc:}
     * flag winning, as javac reads them). Then no processor is loaded at all: javac would run none,
     * and loading one still instantiates it (commons-parent sets the flag so that a dependency's
     * processor never runs in the build).
     */
    static boolean processingOff(List<String> args) {
        boolean off = false;
        for (String a : args) {
            if (a.startsWith("-proc:")) off = a.equals("-proc:none");
        }
        return off;
    }

    /**
     * The service files that make a classes tree a compiler extension: an annotation processor, a
     * javac plugin, an Error Prone check. A compile that finds one on its classpath runs its code.
     */
    static final List<String> COMPILER_SERVICES = List.of(
            "META-INF/services/javax.annotation.processing.Processor",
            "META-INF/services/com.sun.source.util.Plugin",
            "META-INF/services/com.google.errorprone.bugpatterns.BugChecker");

    /**
     * What a compile that reads {@code classes} by interface depends on: the ABI of every class and
     * the {@code META-INF} resources by content (jk's {@code ClasspathAbi.tokenWithResources}: a
     * processor reads them, and a service file decides what is discovered), and, for a tree that
     * registers a compiler extension ({@link #COMPILER_SERVICES}), every file by content, since its
     * method bodies run inside the dependent's compile.
     */
    static String interfaceDigest(Path classes) throws IOException {
        StringBuilder sb = new StringBuilder(ClasspathAbi.tokenWithResources(classes));
        boolean extension = false;
        for (String service : COMPILER_SERVICES) extension |= Files.isRegularFile(classes.resolve(service));
        if (extension) {
            List<Path> files = new ArrayList<>();
            PathUtil.forEachRegularFile(classes, (f, a) -> files.add(f));
            files.sort(null);
            sb.append("\ncontent:");
            for (Path f : files) {
                sb.append('\n')
                        .append(classes.relativize(f).toString().replace('\\', '/'))
                        .append(' ')
                        .append(Hashing.sha256Hex(f));
            }
        }
        return "sha256:" + Hashing.sha256Hex(sb.toString());
    }

    private static Map<String, Object> diagnostic(ZincJavaCompiler.Diag d) {
        String sev =
                switch (d.kind()) {
                    case "ERROR" -> "error";
                    case "WARNING" -> "warning";
                    default -> "info";
                };
        Map<String, Object> loc = null;
        if (d.file() != null && !d.file().isBlank()) {
            loc = J.obj(
                    "file", d.file(),
                    "line", d.line() > 0 ? d.line() : null,
                    "col", d.line() > 0 && d.col() > 0 ? d.col() : null);
        }
        return J.obj(
                "severity",
                sev,
                "message",
                d.message().isBlank() ? d.key() : d.message(),
                "code",
                d.key().isBlank() ? null : d.key(),
                "location",
                loc);
    }

    /**
     * Resource inputs are copied below the classes by their path under the root they sit in (the
     * spec's {@code resourceRoots}, the longest that contains the file); a root in
     * {@code filteredRoots} is expanded with jk's {@link ResourceFilter} and the spec's values;
     * a {@code rootFiles} entry lands at the root of the classes.
     */
    static void copyResources(Exec x, Map<String, Object> spec, Path classes) throws IOException {
        List<String> roots = new ArrayList<>(J.strs(spec, "resourceRoots"));
        String legacy = J.str(spec, "resourceRoot");
        if (legacy != null && !roots.contains(legacy)) roots.add(legacy);
        List<String> filtered = J.strs(spec, "filteredRoots");
        List<String> rootFiles = J.strs(spec, "rootFiles");
        Map<String, String> values = new LinkedHashMap<>();
        J.map(spec, "filterValues").forEach((k, v) -> values.put(k, String.valueOf(v)));
        ResourceFilter filter = filtered.isEmpty() ? null : ResourceFilter.of(J.strs(spec, "filterDelimiters"));
        Path cwd = x.cwd().normalize();
        Set<Path> made = new HashSet<>();
        for (Path f : x.inputs("resource")) {
            Path file = f.normalize();
            Path rel = null;
            String from = null;
            for (String root : roots) {
                Path base = cwd.resolve(root).normalize();
                if (file.startsWith(base) && (from == null || root.length() > from.length())) {
                    rel = base.relativize(file);
                    from = root;
                }
            }
            if (rel == null) {
                String name = cwd.relativize(file).toString().replace('\\', '/');
                if (!rootFiles.contains(name)) continue;
                rel = Path.of(name);
            }
            Path to = classes.resolve(rel.toString());
            if (made.add(to.getParent())) Files.createDirectories(to.getParent());
            if (filter != null && from != null && filtered.contains(from)) {
                Set<String> unresolved = new TreeSet<>();
                Files.write(
                        to,
                        filter.filter(
                                String.valueOf(file.getFileName()), Files.readAllBytes(file), values, unresolved));
            } else {
                PathUtil.copyFile(file, to);
            }
        }
    }

    /**
     * {@code [resources] from-classes}: each compiled file the spec's {@code classResources} names
     * ({@code from}, below the classes) copied to its {@code to} beside it; one the compile did not
     * write fails the compile, naming it.
     */
    static void copyClassResources(Map<String, Object> spec, Path classes) throws IOException {
        for (Map<String, Object> c : J.maps(spec, "classResources")) {
            Path from = classes.resolve(J.str(c, "from", "")).normalize();
            Path to = classes.resolve(J.str(c, "to", "")).normalize();
            if (!from.startsWith(classes) || !to.startsWith(classes))
                throw new IOException("[resources] from-classes: " + J.str(c, "from", "") + " -> " + J.str(c, "to", "")
                        + " leaves the classes");
            if (!Files.isRegularFile(from)) {
                throw new IOException("[resources] from-classes: " + J.str(c, "from", "") + " was not compiled, so "
                        + J.str(c, "to", "") + " cannot be made from it");
            }
            Files.createDirectories(to.getParent());
            PathUtil.copyFile(from, to);
        }
    }

    // ---- jar -------------------------------------------------------------------------------

    private Outcome jar(Exec x, Map<String, Object> spec) throws IOException {
        List<Path> classes = x.inputs("classes");
        Path out = x.output("jar");
        Path in = classes.isEmpty()
                ? Files.createDirectories(out.resolveSibling("." + out.getFileName() + ".empty"))
                : classes.get(0);
        // The classes, with what jk lays over them (a worker's vendored siblings), merged as jk's
        // packaging merges them.
        PackagedTree tree = PackagedClasses.packagedClasses(in, x.inputs("contributes"));
        // [jar] exclude: entries the jar leaves out (the classes tree keeps them).
        List<String> exclude = J.strs(spec, "exclude");
        if (!exclude.isEmpty()) tree = tree.without(JarExcludes.matcher(exclude));
        JarPackager.JarRequest req = JarPackager.JarRequest.of(tree, out);
        String main = J.str(spec, "mainClass");
        if (main != null && !main.isBlank()) req = req.withMainClass(main);
        // [java.manifest]'s attributes; versioned classes (Versions): a JDK reads META-INF/versions/
        // only with Multi-Release.
        Map<String, String> attrs = new LinkedHashMap<>();
        J.map(spec, "attributes").forEach((k, v) -> attrs.put(k, String.valueOf(v)));
        if (Versions.multiRelease(in)) attrs.put(Versions.MULTI_RELEASE, "true");
        if (!attrs.isEmpty()) req = req.withAttributes(attrs);
        new JarPackager().packageJar(req);
        // jk's sidecar POM beside the jar (PackageSteps.writeSidecarPom), rendered by the planner.
        Path pom = x.optionalOutput("pom");
        String pomText = J.str(spec, "pom");
        if (pom != null && pomText != null) {
            Files.createDirectories(pom.getParent());
            Files.writeString(pom, pomText, StandardCharsets.UTF_8);
        }
        x.event("label", J.obj("text", "packaged " + out.getFileName()));
        return new Outcome("succeeded", 0, List.of(), 0);
    }

    /** jk's fat jar ({@code AssemblyPackager}): the classes first, then every dependency jar in order. */
    private Outcome assemble(Exec x, Map<String, Object> spec) throws IOException {
        Path classes = x.inputs("classes").getFirst();
        Path out = x.output("jar");
        Map<String, String> attrs = new LinkedHashMap<>();
        J.map(spec, "attributes").forEach((k, v) -> attrs.put(k, String.valueOf(v)));
        Map<String, String> relocate = new LinkedHashMap<>();
        J.map(spec, "relocate").forEach((k, v) -> relocate.put(k, String.valueOf(v)));
        Map<String, byte[]> entries = new LinkedHashMap<>();
        J.map(spec, "entries")
                .forEach((k, v) -> entries.put(k, Base64.getDecoder().decode(String.valueOf(v))));
        String main = J.str(spec, "mainClass");
        Files.createDirectories(out.getParent());
        new AssemblyPackager()
                .packageAssembly(new AssemblyPackager.AssemblyRequest(
                        classes,
                        x.inputs("dependency"),
                        out,
                        main == null || main.isBlank() ? null : main,
                        attrs,
                        entries,
                        relocate,
                        0L));
        x.event("label", J.obj("text", "packaged " + out.getFileName()));
        return new Outcome("succeeded", 0, List.of(), 0);
    }

    /**
     * jk's lib-dir layout ({@code LibDirLayout}): every dependency jar copied into the directory under
     * the name it has (a package's {@code <artifact>-<version>[-<classifier>].jar}, a sibling's jar
     * name), and the runnable jar written from the thin jar with a {@code Class-Path} naming them.
     */
    private Outcome libDir(Exec x, Map<String, Object> spec) throws IOException {
        Path thin = x.inputs("jar").getFirst();
        Path app = x.output("jar");
        Path lib = x.output("lib");
        String dir = J.str(spec, "dir", "lib");
        Files.createDirectories(lib);
        List<String> names = new ArrayList<>();
        for (Path dep : x.inputs("dependency")) {
            String name = String.valueOf(dep.getFileName());
            if (names.contains(name)) continue;
            Files.copy(dep, lib.resolve(name), StandardCopyOption.REPLACE_EXISTING);
            names.add(name);
        }
        ClassPathJar.write(thin, app, ClassPathJar.under(dir, names), J.str(spec, "mainClass", ""));
        String unmet = JvmModules.layOut(x, spec, lib, names);
        if (unmet != null) {
            x.event("diagnostic", J.obj("diagnostic", J.obj("severity", "error", "message", unmet)));
            return new Outcome("failed", 1, List.of(), 1);
        }
        x.event("label", J.obj("text", "laid out " + app.getFileName() + " + " + dir + "/"));
        return new Outcome("succeeded", 0, List.of(), 0);
    }

    // ---- format ----------------------------------------------------------------------------

    /**
     * jk's {@code format} over a workspace, in this process: the sources jk's walk finds under the
     * root ({@code FormatSources}), the style's jars resolved as jk's engine resolves them, and
     * jk's formatter ({@link cc.jumpkick.format.CodeFormatter}) run on this JVM's threads instead
     * of a formatter JVM of its own. With {@code check}, nothing is written: a file that would
     * change is an error diagnostic. Its per-file stamps live in the jk cache, so an unchanged file
     * is not formatted again.
     */
    private Outcome format(Exec x, Map<String, Object> spec) throws Exception {
        Path root = Path.of(J.str(spec, "root", x.cwd().toString()));
        boolean check = J.bool(spec, "check");
        FormatStyles.Resolved styles = new FormatStyles.Resolved(
                J.str(spec, "javaStyle"),
                J.str(spec, "kotlinStyle"),
                J.bool(spec, "optimizeImports"),
                J.bool(spec, "importOrder"),
                J.bool(spec, "removeUnusedImports"));
        // Java, Kotlin (ktfmt), Groovy and Scala (scalafmt), as jk's format formats them.
        int files = FormatPlans.formattable(root);
        if (files == 0) {
            x.event("label", J.obj("text", "no sources to format"));
            return new Outcome("succeeded", 0, List.of(), 0);
        }
        Path state = x.stateDir();
        Path dir = state != null ? state : Files.createTempDirectory("jk-format");
        Path formatterJar = Path.of(CodeFormatter.class
                .getProtectionDomain()
                .getCodeSource()
                .getLocation()
                .toURI());
        var resolver = new ToolResolver(defaultRepositories());
        Path specFile;
        try {
            specFile = FormatPlans.formatSpec(
                    resolver, JkDirs.cache(), formatterJar, check, styles, root, dir.resolve("format.spec"));
        } catch (IOException e) {
            // The formatters' jars are resolved into the store on a first run; say so in words,
            // not as the repository's exception.
            boolean offline = SessionContext.current().config().offlineOr(false) || Resolutions.offlineByEnv();
            String why = e.getMessage() == null ? e.toString() : e.getMessage();
            x.event(
                    "diagnostic",
                    J.obj(
                            "diagnostic",
                            J.obj(
                                    "severity",
                                    "error",
                                    "code",
                                    "java:format-tools",
                                    "message",
                                    "the formatters' jars are not in the store"
                                            + (offline ? " and this run is offline" : " and could not be fetched")
                                            + " (" + why
                                            + "): jk format fetches google-java-format, palantir-java-format,"
                                            + " ktfmt or scalafmt once, as its sources need them; run it once with the"
                                            + " network")));
            return new Outcome("failed", 1, List.of(), 1);
        }
        ByteArrayOutputStream lines = new ByteArrayOutputStream();
        try (PrintStream ps = new PrintStream(lines, true, StandardCharsets.UTF_8)) {
            new CodeFormatter().run(List.of(specFile.toString()), new ProtocolWriter(ps, ""));
        }
        FormatEvents.Tally t = FormatEvents.read(lines.toString(StandardCharsets.UTF_8), check);
        for (Map<String, Object> d : t.diagnostics()) x.event("diagnostic", J.obj("diagnostic", d));
        int changed = t.changed();
        int errors = t.errors();
        x.event(
                "label",
                J.obj(
                        "text",
                        (check ? "checked " : "formatted ") + files + " files: "
                                + changed + (check ? " not formatted" : " changed") + ", " + t.clean() + " clean"
                                + (errors > (check ? changed : 0)
                                        ? ", " + (errors - (check ? changed : 0)) + " failed"
                                        : "")));
        return errors > 0 ? new Outcome("failed", 1, List.of(), errors) : new Outcome("succeeded", 0, List.of(), 0);
    }

    // ---- reports ---------------------------------------------------------------------------

    private Map<String, Object> report() {
        Runtime rt = Runtime.getRuntime();
        return J.obj(
                "rssBytes", Math.max(rss(), rt.totalMemory()),
                "heapUsedBytes", rt.totalMemory() - rt.freeMemory(),
                "heapCommittedBytes", rt.totalMemory(),
                "heapLimitBytes", rt.maxMemory(),
                "inflight", inflight.get());
    }

    /** Resident set size from /proc where there is one; 0 elsewhere. */
    static long rss() {
        try {
            for (String line : Files.readAllLines(Path.of("/proc/self/status"))) {
                if (line.startsWith("VmRSS:")) {
                    String kb = line.substring(6).trim().split("\\s+")[0];
                    return Long.parseLong(kb) * 1024;
                }
            }
        } catch (IOException | RuntimeException e) {
            // not Linux
        }
        return ManagementFactory.getMemoryMXBean().getHeapMemoryUsage().getCommitted();
    }

    /** One worker/execute: its materialised inputs and outputs, and its events. */
    static final class Exec {
        final Rpc rpc;
        final String exec;
        final Map<String, Object> params;
        /** The test containers the execution left out of those jkd said were settled (params.settled). */
        final List<String> leftOut = new CopyOnWriteArrayList<>();
        /** What the execution read beyond its key, for jkd to key its result over; null for none. */
        volatile @Nullable Map<String, Object> reads;
        /** What the processes the execution started held together at most; 0 unmeasured. */
        final AtomicLong childPeak = new AtomicLong();
        /**
         * What the processes the execution started needed leased, when its own heap ladder ended
         * past what jkd leased them: where jkd starts the next run's; 0 when no more.
         */
        final AtomicLong childCeiling = new AtomicLong();
        /** Whether jkd cancelled the execution ({@code $/cancel}); never, outside a worker call. */
        volatile BooleanSupplier cancel = () -> false;

        Exec(Rpc rpc, String exec, Map<String, Object> params) {
            this.rpc = rpc;
            this.exec = exec;
            this.params = params;
        }

        /** Whether jkd cancelled the execution: the processes it forked should stop. */
        boolean cancelled() {
            return cancel.getAsBoolean();
        }

        /** What identifies the action on disk: its state directory, else its first output's path. */
        Path key() {
            Path state = stateDir();
            if (state != null) return state.toAbsolutePath().normalize();
            for (Map<String, Object> o : J.maps(params, "outputs")) {
                String path = J.str(o, "path");
                if (path != null && !path.isBlank())
                    return Path.of(path).toAbsolutePath().normalize();
            }
            return Path.of(exec);
        }

        Path cwd() {
            return Path.of(J.str(params, "cwd", ".")).toAbsolutePath();
        }

        /** The caller's values of the variables the action keys on (an unset one is not here). */
        Map<String, String> env() {
            Map<String, String> out = new LinkedHashMap<>();
            J.map(params, "env").forEach((k, v) -> {
                if (v != null) out.put(k, String.valueOf(v));
            });
            return out;
        }

        /**
         * The job's environment (the caller's) for an action that asked for it ({@code jobEnv}):
         * null when jkd sent none (a job with no client environment, or an action that did not ask).
         */
        @Nullable
        Map<String, String> jobEnv() {
            Object raw = params.get("jobEnv");
            if (!(raw instanceof Map<?, ?>)) return null;
            Map<String, String> out = new LinkedHashMap<>();
            J.map(params, "jobEnv").forEach((k, v) -> {
                if (v != null) out.put(k, String.valueOf(v));
            });
            return out;
        }

        /** The inputs with this role by name (each input's first path). */
        Map<String, Path> named(String role) {
            Map<String, Path> out = new LinkedHashMap<>();
            for (Map<String, Object> in : J.maps(params, "inputs")) {
                String name = J.str(in, "name");
                if (role.equals(J.str(in, "role")) && name != null)
                    out.putIfAbsent(name, Path.of(J.str(in, "path", "")));
            }
            return out;
        }

        /** The paths of the inputs with this role, in the order jkd sent them. */
        List<Path> inputs(String role) {
            List<Path> out = new ArrayList<>();
            for (Map<String, Object> in : J.maps(params, "inputs")) {
                if (role.equals(J.str(in, "role"))) out.add(Path.of(J.str(in, "path", "")));
            }
            return out;
        }

        /** The persistent directory jkd keeps for this action, when it asked for one. */
        @Nullable
        Path stateDir() {
            String d = J.str(params, "stateDir");
            return d == null || d.isBlank() ? null : Path.of(d);
        }

        /** The path of a declared output, or null when the action declares none of that name. */
        @Nullable
        Path optionalOutput(String name) {
            for (Map<String, Object> o : J.maps(params, "outputs")) {
                if (name.equals(J.str(o, "name"))) return Path.of(J.str(o, "path", ""));
            }
            return null;
        }

        /** The path of the first declared output among these names. */
        Path output(String... names) {
            return Path.of(J.str(outputDecl(names), "path", ""));
        }

        String outputName(String... names) {
            return J.str(outputDecl(names), "name", names[0]);
        }

        private Map<String, Object> outputDecl(String... names) {
            for (String n : names) {
                for (Map<String, Object> o : J.maps(params, "outputs")) {
                    if (n.equals(J.str(o, "name"))) return o;
                }
            }
            throw new Rpc.Failure(Rpc.INVALID_PARAMS, "no output named " + String.join(" or ", names));
        }

        void event(String type, Map<String, Object> fields) {
            Map<String, Object> m = J.obj("exec", exec, "type", type);
            m.putAll(fields);
            rpc.notify("worker/event", m);
        }
    }
}
