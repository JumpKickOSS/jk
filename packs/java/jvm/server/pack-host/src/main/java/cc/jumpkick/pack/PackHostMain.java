// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.config.EnvValues;
import cc.jumpkick.config.JavaTable;
import cc.jumpkick.config.RequestShell;
import cc.jumpkick.guard.rules.GuardsPresence;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.JavaArgs;
import cc.jumpkick.host.JdkCompilerAccess;
import cc.jumpkick.host.ProcessEnv;
import cc.jumpkick.jsonl.MiniJson;
import cc.jumpkick.model.command.Exit;
import java.io.FileDescriptor;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.CancellationException;
import org.jspecify.annotations.Nullable;

/**
 * The Java pack host: the pack contract (protocol/README.md in the jkd repository) on stdin and
 * stdout. stdout carries only protocol lines, so the JVM's own {@code System.out} is pointed at
 * stderr before anything can print.
 */
public final class PackHostMain {

    /**
     * The version the descriptor reports: the jk release this pack ships in (a release build refuses
     * a pack whose describe.json names another, internal/release/dist), and the key scheme's version.
     */
    static final String VERSION = "0.75.1";

    /** The pack and worker contract this host and its workers speak (protocol.ContractVersion in jkd). */
    static final String CONTRACT = "pack/4";

    /**
     * Java's rules for jkd's refactorings (descriptor graph.refactor): an identifier that is no
     * keyword or literal; a field brings its accessors (and a record component its accessor); a
     * top-level type names its file; main is called by name; the annotations that make nothing
     * reachable; a declaration's Javadoc and comment lines go with it.
     */
    static Map<String, Object> refactorRules() {
        return J.obj(
                "schemes", J.list("java"),
                "identifier", "[\\p{L}_$][\\p{L}\\p{N}_$]*",
                "reserved",
                        new ArrayList<Object>(List.of(
                                "abstract",
                                "assert",
                                "boolean",
                                "break",
                                "byte",
                                "case",
                                "catch",
                                "char",
                                "class",
                                "const",
                                "continue",
                                "default",
                                "do",
                                "double",
                                "else",
                                "enum",
                                "extends",
                                "final",
                                "finally",
                                "float",
                                "for",
                                "goto",
                                "if",
                                "implements",
                                "import",
                                "instanceof",
                                "int",
                                "interface",
                                "long",
                                "native",
                                "new",
                                "package",
                                "private",
                                "protected",
                                "public",
                                "return",
                                "short",
                                "static",
                                "strictfp",
                                "super",
                                "switch",
                                "synchronized",
                                "this",
                                "throw",
                                "throws",
                                "transient",
                                "try",
                                "void",
                                "volatile",
                                "while",
                                "true",
                                "false",
                                "null",
                                "_",
                                "yield")),
                "companions",
                        J.list(
                                J.obj("of", "field", "kind", "method", "name", "get{Name}"),
                                J.obj("of", "field", "kind", "method", "name", "is{Name}"),
                                J.obj("of", "field", "kind", "method", "name", "set{Name}"),
                                J.obj("of", "field", "kind", "method", "name", "{name}", "parentSubkind", "record"),
                                // A constructor's, a setter's or a builder's parameter (or a local)
                                // of the field's name whose value is assigned whole to it:
                                // this.owner = owner.
                                J.obj("of", "field", "kind", "parameter", "name", "{name}", "assigned", "\\s*=\\s*"),
                                J.obj("of", "field", "kind", "variable", "name", "{name}", "assigned", "\\s*=\\s*")),
                "fileNamedAfter", J.list("type"),
                "entry", J.list("main"),
                "inertAnnotations",
                        J.list(
                                "java.lang.Override",
                                "java.lang.Deprecated",
                                "java.lang.SuppressWarnings",
                                "java.lang.FunctionalInterface",
                                "java.lang.SafeVarargs",
                                "org.jspecify.annotations.Nullable",
                                "org.jspecify.annotations.NonNull",
                                "org.jspecify.annotations.NullMarked",
                                "org.jspecify.annotations.NullUnmarked"),
                "comments", J.list("/**", "/*", "*", "//"),
                // Every use of a Java declaration spells its name (a call, a reference, an override,
                // an import; a lambda implements an interface method without naming it, which a
                // rename leaves correct): a rename compiles only the members whose files spell the
                // old or the new name.
                "usesSpellName", true,
                // jkd changes a method's parameters (the signature refactoring): its syntactic tier
                // reads Java's parameter and argument lists, and the compile proves the change.
                "signatures", true,
                // How a move spells what it edits: qualified uses, imports, the static modifier.
                "moves",
                        J.obj(
                                "separator", ".",
                                "docSeparator", "#",
                                "static", "static",
                                "public", "public",
                                "import", "import {name};",
                                "staticImport", "import static {name};",
                                "package", "package ",
                                "implicit", J.list("java.lang")),
                // A rename of a type to a qualified name in another package moves it there, and a
                // file moved to another directory moves its types to that directory's package:
                // graph/extract answers the change (TypeMoves). A file's name is its public type's,
                // so the edits refuse a new name; package-info and module-info keep theirs. A file
                // moved to a dotted package name goes to that package's directory.
                "typeMoves", true,
                // A string of [java] that holds a type's qualified name is that type: a class a program
                // starts with, a processor of javac's arguments, a plugin's setting, an exclude of the jar.
                // Whether a class is where the program starts, a build says (MainClass).
                "manifest",
                        J.obj(
                                "tables", J.list("java", "profiles.*.java"),
                                "entry", J.list("java.application.main", "java.native.main", "java.image.main"),
                                "simple",
                                        J.list(
                                                "java.test.include-classes",
                                                "java.test.exclude-classes",
                                                "java.test.suites.*.classes",
                                                "java.test.suites.*.exclude-classes"),
                                "names",
                                        J.list(
                                                J.obj("namespace", ".", "nested", "$"),
                                                J.obj("namespace", ".", "nested", "."),
                                                J.obj("namespace", "/", "nested", "$")),
                                // Kotlin's class of a file's functions and properties (@file:JvmName names another).
                                "fileTypes", J.list(J.obj("suffix", ".kt", "name", "{Name}Kt"))),
                "fileMoves",
                        J.obj(
                                "edits",
                                true,
                                "namespace",
                                ".",
                                "names",
                                J.list(
                                        J.obj("pattern", "^package-info\\.java$", "what", "a package's documentation"),
                                        J.obj("pattern", "^module-info\\.java$", "what", "a module's declaration"))));
    }

    /**
     * The JDK level the host's and the workers' own JVMs need: the jar set is built for it. A member
     * at a lower level is compiled with {@code --release} by a worker on this level.
     */
    static final String RUNTIME_LEVEL = "25";

    private PackHostMain() {}

    /**
     * Speaks the pack contract on the channel jkd gave it ({@link ProtocolChannel}); with {@code --describe}, prints the pack/describe answer
     * and exits instead (the pack's build writes it beside pack.json as describe.json, which jkd
     * reads before any host runs).
     */
    public static void main(String[] args) throws IOException {
        Rpc.homeFromEnvironment();
        // The pack's own plugin folder, by real path, as it is now: what may run in this JVM.
        InHostPlugins.origin();
        if (args.length > 0 && "--describe".equals(args[0])) {
            PrintStream answer =
                    new PrintStream(new FileOutputStream(FileDescriptor.out), false, StandardCharsets.UTF_8);
            ProtocolChannel.printToLog();
            answer.println(MiniJson.write(PackHost.descriptor()));
            answer.flush();
            System.exit(Exit.SUCCESS);
        }
        Rpc rpc = ProtocolChannel.open();
        new PackHost(rpc).register();
        rpc.serve();
        System.exit(Exit.SUCCESS);
    }

    /**
     * The methods, and what the host keeps between them: per workspace (members read, resolutions,
     * the planner's caches), under the root each request names ({@link Workspaces}).
     */
    static final class PackHost {
        private final Rpc rpc;
        private final Workspaces workspaces = new Workspaces();
        private final Projects projects;

        PackHost(Rpc rpc) {
            this.rpc = rpc;
            // jk's plugin manifests, so their tables parse and validate as under jk (Plugins).
            Plugins.bundled();
            this.projects = new Projects(workspaces::through);
            // The settle drops the state of all but the most recently used workspaces, so a host
            // that served every workspace of a group root does not hold each one's for its life.
            HostSettle.onSettle(() -> workspaces.evict(Workspaces.keep(), Workspaces.DROP_IDLE_NANOS));
        }

        /**
         * The workspace's requests: {@code body} with its manifests read ({@link Manifests#reading}),
         * over the members the workspace has now ({@link Workspaces.Workspace#forgetAbsent}).
         */
        private <T> T reading(Map<String, Object> p, Workspaces.Body<T> body) throws Exception {
            return workspaces.with(p, w -> {
                w.forgetAbsent(p);
                return w.manifests.reading(() -> body.run(w));
            });
        }

        /**
         * {@code h} in the environment of whoever asked, bound as jk's request shell. This host was
         * started for the first terminal that asked, with little of its environment; each request is
         * answered as its own terminal names Gradle's user home, Maven's installation, a login or a
         * proxy.
         */
        private Rpc.Handler asked(Rpc.Handler h) {
            return (p, c) -> RequestShell.where(JkdFetch.askersEnv(rpc), () -> h.handle(p, c));
        }

        void register() {
            // The plugin trust list comes from jkd, checked there, never from the file (JkdTrust).
            JkdTrust.over(rpc);
            rpc.on("pack/describe", (p, c) -> describe(p));
            rpc.on(
                    "member/read",
                    (p, c) -> workspaces.with(p, w -> {
                        w.manifests.learn(p);
                        return w.manifests.reading(() -> w.members.read(p));
                    }));
            rpc.on(
                    "deps/resolve",
                    asked((p, c) -> reading(p, w -> {
                        Map<String, Object> r = w.resolutions.resolve(p, events(J.str(p, "token")));
                        // A member's resolve jkd's cancel interrupted is no error of that member's:
                        // the request ends as cancelled (Rpc.run).
                        if (c.cancelled) throw new CancellationException("cancelled");
                        return r;
                    })));
            // Planned in the job's environment (planEnv "*"), bound as jk's request shell: [test] env's
            // ${VAR} and the machine's names expand from the caller's, not this host's.
            rpc.on(
                    "plan/actions",
                    (p, c) -> reading(
                            p, w -> RequestShell.where(jobEnv(p), () -> w.planner.plan(p, events(J.str(p, "token"))))));
            rpc.onNotification("workspace/hold", p -> workspaces.hold(p, J.bool(p, "held")));
            rpc.on("test/collect", (p, c) -> collect(p));
            // The deps/* family: queries and edits through jk's own dependency code (Deps).
            rpc.on("deps/tree", asked((p, c) -> reading(p, w -> w.deps.tree(p))));
            rpc.on("deps/why", asked((p, c) -> reading(p, w -> w.deps.why(p))));
            rpc.on("deps/outdated", asked((p, c) -> reading(p, w -> w.deps.outdated(p))));
            rpc.on("deps/edit", asked((p, c) -> reading(p, w -> w.deps.edit(p))));
            rpc.on("toolchain/catalog", asked((p, c) -> JdkCatalogs.catalog(p)));
            // jkx and jk tool: a coordinate resolved with jk's ToolResolver to a program (Tools).
            rpc.on("tool/resolve", asked((p, c) -> Tools.resolve(p, toolsThrough)));
            // A login jkd's own store lacks, as jk resolves one (Resolutions.credsLookup).
            // Bound as jk's request shell, so JK_REPO_<ID>_* and its _HOST binding are the caller's.
            rpc.on(
                    "creds/lookup",
                    (p, c) -> reading(p, w -> RequestShell.where(jobEnv(p), () -> w.resolutions.credsLookup(p))));
            // The project/* family: templates, a new project or member, an import (Projects). What they
            // start themselves (Gradle, git) gets the asker's variables too, its proxies among them.
            rpc.on("project/templates", asked((p, c) -> Projects.plain(() -> projects.templates(p))));
            rpc.on("project/new", asked((p, c) -> Projects.plain(() -> projects.create(p))));
            rpc.on("project/lint", asked((p, c) -> Projects.plain(() -> projects.lint(p))));
            rpc.on("project/import", asked((p, c) -> Projects.plain(() -> projects.importBuild(p))));
            // One program, two roles (JK_PACK_JAVA_ONE_HOST=1): the host also serves the tools
            // pools, compiling and driving tests on its own threads (descriptor: servedBy host).
            if (oneHost()) PackWorkerMain.serveOn(rpc, PackWorkerMain.POOL_JAVAC, true);
            // An IDE's model of the members, from the resolution jkd laid down (IdeModels).
            rpc.on("ide/model", asked((p, c) -> reading(p, w -> w.ideModels.model(p))));
            // A type or file move's change: javac's reading of the workspace's sources (TypeMoves).
            // The exact facts themselves come with the compiles (GraphFacts).
            rpc.on("graph/extract", (p, c) -> TypeMoves.answer(p));
            rpc.on(
                    "project/export",
                    asked((p, c) ->
                            workspaces.with(p, w -> w.manifests.readingAsWorkspace(() -> w.exports.export(p)))));
            rpc.on("pack/shutdown", (p, c) -> {
                rpc.stopAfterReply();
                return new LinkedHashMap<String, Object>();
            });
        }

        /** pack/event under a request's token; a no-op when the request passed none. */
        Events events(String token) {
            if (token == null) return (type, fields) -> {};
            return (type, fields) -> {
                Map<String, Object> m = J.obj("token", token, "type", type);
                m.putAll(fields);
                rpc.notify("pack/event", m);
            };
        }

        /** How tool/resolve reaches a repository: through jkd once describe said it serves fetch/get. */
        JkdFetch.@Nullable Caller toolsThrough;

        Map<String, Object> describe(Map<String, Object> p) {
            // jkd fetches what a solve reads (fetch/get) when it says so: its logins, proxies and
            // offline setting apply, and no secret reaches this process.
            JkdFetch.Caller through = J.bool(p, "fetch") ? JkdFetch.over(rpc) : null;
            toolsThrough = through;
            JkdHttp.through(through);
            String cache = J.str(J.map(p, "cache"), "dir", "");
            workspaces.described(through, cache.isEmpty() ? null : Path.of(cache));
            // What a test JVM's first heap is shaped by: the budget jkd leases from.
            TestJvms.budget(J.num(p, "memoryBudgetBytes", 0));
            return descriptor();
        }

        /**
         * The most compiles one javac worker runs at once: more than any host has cores, so jkd's
         * own bound (its run slots, the pool's budget, the host's free memory) decides, and the
         * worker takes no more than a compile per core it sees. One JVM for every compile is the
         * point, as in jk's resident compiler: they share the JIT-compiled javac and Error Prone,
         * the file manager's jar indexes, {@code ct.sym} and the processor class loaders.
         */
        static final int JAVAC_SLOTS = 256;

        /** A javac worker's memory for its first compile: heap, metaspace, code cache. */
        static final long JAVAC_FIRST_BYTES = 1L << 30;

        /**
         * What each further compile at once adds to a javac worker's memory. Measured on jk's own
         * tree (about 6,000 sources, Error Prone and NullAway on 60 of 65 members): 24 compiles at
         * once held at most 640 MiB live and 2 GiB committed, about 2.7 GiB resident in all.
         */
        static final long JAVAC_SLOT_BYTES = 192L << 20;

        /** Where a worker keeps temporary files, and hands on to the JVMs it starts (HostTemp). */
        private static final String TMPDIR = "-Djava.io.tmpdir=${tmp}";

        /**
         * The javac worker's command line. Its heap is {@link #HEAP_PERCENT} of the memory jkd
         * gives it ({@code -XX:MaxRAM}), leaving the rest for metaspace, code cache and thread
         * stacks. G1 with a periodic collection and a low free ratio gives committed heap back
         * between builds, as jk's resident compiler does; an out-of-memory error ends the JVM
         * rather than leave its other compiles on a broken heap (jkd runs them again).
         */
        static List<Object> javacArgv() {
            List<Object> argv = new ArrayList<>(List.of(
                    "${toolchain}/bin/java",
                    TMPDIR,
                    // stdout is the protocol's: the JVM's own warnings go to stderr.
                    "-Xlog:disable",
                    "-Xlog:all=warning:stderr",
                    "-XX:MaxRAM=${memoryBytes}",
                    "-XX:MaxRAMPercentage=" + HEAP_PERCENT,
                    // javac attributes deeply nested expressions recursively; jk's resident
                    // compiler gives its compile threads the same stack.
                    "-Xss8m",
                    // It starts at 64 MiB, and a collection at rest may shrink it to 16: the heap
                    // live between builds is a few MiB to tens of MiB.
                    "-XX:InitialHeapSize=64m",
                    "-XX:MinHeapSize=16m",
                    "-XX:+UseG1GC",
                    // G1's own GCTimeRatio (12): 4 took the cold peak of jk's tree down by 450-490
                    // MiB but cost 0.5-1.7 s of cold wall and 3 % more CPU in more young
                    // collections, each stopping every compile (e2e/BENCH.md, "Branch hostmem").
                    // The concurrent mark stack starts at 4 MiB, not 32 (it grows when a marking
                    // overflows it): 28 MiB of every host's floor.
                    "-XX:MarkStackSize=512K",
                    // A soft reference lives a millisecond per free MiB of the heap's maximum since
                    // it was last read (the JVM's default: a second): with a heap of 3.8 GiB at
                    // most and 0.3 used, a soft reference read during a build outlived it by an
                    // hour. Error Prone's per-compile caches (VisitorState) hold a javac type of
                    // their compile softly, and through it that compile's whole context: after a
                    // cold build of jk's tree every compile's trees and symbols, 260 MB live
                    // through the collection that ended the build, until a later build replaced
                    // them.
                    "-XX:SoftRefLRUPolicyMSPerMB=1",
                    // Measured on jk's tree (docs/design/runtime-hosts.md 5.7): compact headers and
                    // 8 parallel / 2 concurrent GC threads take 13-15 % less CPU on a wide
                    // recompile at the same wall and peak than G1's defaults on 24 cores.
                    "-XX:+UseCompactObjectHeaders",
                    "-XX:ParallelGCThreads=8",
                    "-XX:ConcGCThreads=2",
                    // Four JIT compiler threads, as jk's engine ran (HotSpot starts 12 on 16 to 31
                    // cores, 4 on 8 to 12): on jk's tree on 24 cores the C1/C2 threads took 71 of a
                    // cold build's 150 CPU-s, not 115 of 199, at the same wall or better, and a warm
                    // ABI edit 9-14 CPU-s of JIT, not 21-31 (e2e/BENCH.md, "Branch jit-cpu").
                    "-XX:CICompilerCount=4",
                    "-XX:G1PeriodicGCInterval=30000",
                    "-XX:-G1PeriodicGCInvokesConcurrent",
                    "-XX:MinHeapFreeRatio=10",
                    "-XX:MaxHeapFreeRatio=30",
                    "-XX:MaxMetaspaceSize=1024m",
                    "-XX:TrimNativeHeapInterval=10000",
                    "-XX:+ExitOnOutOfMemoryError"));
            argv.addAll(JdkCompilerAccess.JVM_FLAGS);
            argv.addAll(JdkCompilerAccess.LOCALE_FLAGS);
            // An annotation processor's System.err: jkd reads it as UTF-8.
            argv.addAll(JavaArgs.UTF8_OUTPUT);
            // A diagnostic: JVM flags for profiling the compiler (JFR, GC logs), space-separated.
            String extra = ProcessEnv.get("JK_PACK_JAVAC_JVM_ARGS");
            if (extra != null && !extra.isBlank())
                argv.addAll(List.of(extra.trim().split("\\s+")));
            argv.addAll(List.of("-cp", "${pack}/lib/*", PackWorkerMain.class.getName(), PackWorkerMain.POOL_JAVAC));
            return argv;
        }

        /** A Kotlin, Groovy or Scala compiler worker's memory: one compile, its compiler's classes and heap. */
        static final long LANGS_BYTES = 1536L << 20;

        /** What each compile past the first a langs worker runs at once adds to its memory: a compile's heap. */
        static final long LANGS_SLOT_BYTES = 512L << 20;

        /** The most a langs worker grows to however many compiles it runs at once (Gradle's Kotlin daemon's order). */
        static final long LANGS_MAX_BYTES = 3L << 30;

        /**
         * The Kotlin, Groovy and Scala compilers' worker ({@link Langs}): the javac worker's JVM and
         * flags, under another pool, one compile at a time.
         */
        static List<Object> langsArgv() {
            List<Object> argv = new ArrayList<>(javacArgv());
            argv.set(argv.size() - 1, Langs.POOL);
            String extra = ProcessEnv.get("JK_PACK_LANGS_JVM_ARGS");
            if (extra != null && !extra.isBlank()) {
                int cp = argv.indexOf("-cp");
                argv.addAll(cp, List.of(extra.trim().split("\\s+")));
            }
            return argv;
        }

        /**
         * glibc's malloc arenas a javac worker may use (elsewhere the variable means nothing).
         * With an arena per thread, 24 compile threads inflating jars kept a few hundred MiB of
         * freed native memory resident; the pack host, capped at two, went from about 430 MiB
         * resident to about 200 MiB.
         */
        static final int MALLOC_ARENAS = 4;

        /** The process the tools pools share when {@link #oneToolsProcess} is set. */
        static final String TOOLS_PROCESS = "tools";

        /**
         * {@code JK_PACK_JAVA_ONE_TOOLS=1}: the test pool shares the compiler's process (the runtime
         * hosts design's one tools host) instead of driving suites in a small JVM of its own; implied
         * by {@link #oneHost}.
         */
        static boolean oneToolsProcess() {
            return oneHost()
                    || EnvValues.parseBool(ProcessEnv.get("JK_PACK_JAVA_ONE_TOOLS"))
                            .orElse(false);
        }

        /**
         * The planner and the tools host are one process (the runtime hosts design's option B,
         * WorkerLaunch.servedBy "host"), as jk's engine planned, compiled and drove tests in one
         * JVM: the host serves the compiler and test pools itself, so its launch (pack.json) is the
         * compiler's ({@link #javacArgv}: G1, its memory). Measured against the split on jk's tree
         * and commons-lang (e2e/BENCH.md, "The JVM tree"): one JVM where there were three, lower at
         * every peak and at rest. {@code JK_PACK_JAVA_ONE_HOST=0} splits them again (a planner,
         * a javac worker and a junit driver), for measuring.
         */
        static boolean oneHost() {
            return EnvValues.parseBool(ProcessEnv.get("JK_PACK_JAVA_ONE_HOST")).orElse(true);
        }

        /**
         * How a worker JVM dies of memory, for jkd to run what it cut short again on a larger one:
         * HotSpot's ExitOnOutOfMemoryError exit (the compiler workers' flag), its words (HotSpot
         * prints {@code Terminating due to java.lang.OutOfMemoryError: <what>} on stdout), or a kill
         * (the kernel's or a cgroup's OOM killer). The limits a larger heap does not raise come first
         * ({@link #memoryLimits}); {@code argsVar} is the variable whose arguments a person adds to
         * the worker's launch, null for none.
         */
        static Map<String, Object> outOfMemory(@Nullable String argsVar) {
            return J.obj(
                    "exitCodes", J.list(3),
                    "signals", J.list("killed"),
                    "lines", J.list("java.lang.OutOfMemoryError"),
                    "limits", memoryLimits(argsVar));
        }

        /**
         * The JVM's memory limits apart from its heap, as {@code TestJvmEnd} reads them in a test
         * JVM: Metaspace (jkd raises the launch's own {@code -XX:MaxMetaspaceSize} once), the
         * compressed class space, direct buffers, native threads and the longest array. A JVM that
         * dies of one is not run again on a larger heap.
         */
        static List<Object> memoryLimits(@Nullable String argsVar) {
            String in = argsVar == null ? "" : " in " + argsVar;
            String oome = "java.lang.OutOfMemoryError: ";
            return J.list(
                    J.obj(
                            "name",
                            "Metaspace",
                            "lines",
                            J.list(oome + "Metaspace"),
                            "remedy",
                            "raise -XX:MaxMetaspaceSize" + in,
                            "arg",
                            "-XX:MaxMetaspaceSize="),
                    J.obj(
                            "name",
                            "compressed class space",
                            "lines",
                            J.list(oome + "Compressed class space"),
                            "remedy",
                            "raise -XX:CompressedClassSpaceSize" + in,
                            "arg",
                            "-XX:CompressedClassSpaceSize="),
                    J.obj(
                            "name",
                            "direct buffer memory",
                            "lines",
                            J.list("bytes of direct buffer memory", oome + "Direct buffer memory"),
                            "remedy",
                            "raise -XX:MaxDirectMemorySize" + in,
                            "arg",
                            "-XX:MaxDirectMemorySize="),
                    J.obj(
                            "name", "native threads",
                            "lines",
                                    J.list(
                                            oome + "unable to create native thread",
                                            "unable to create new native thread"),
                            "remedy", "the machine's or the account's thread limit"),
                    J.obj(
                            "name",
                            "room for one array larger than the JVM allows",
                            "lines",
                            J.list(
                                    oome + "Requested array size exceeds VM limit",
                                    oome + "Required array length",
                                    oome + "Required length exceeds")));
        }

        /** The share of a javac worker's memory its heap may grow to. */
        static final int HEAP_PERCENT = 70;

        /** The descriptor: the same answer for every caller, so it can be written to a file. */
        static Map<String, Object> descriptor() {
            List<Object> workers = workerPools(oneHost(), oneToolsProcess());
            return J.obj(
                    "contract",
                    CONTRACT,
                    "pack",
                    "java",
                    "version",
                    VERSION,
                    "depth",
                    "own",
                    "manifest",
                    J.obj("toolchain", JdkToolchain.KIND, "keys", new ArrayList<Object>(JavaTable.keys())),
                    "nativeFiles",
                    J.list(
                            J.obj("pattern", "pom.xml", "role", "import"),
                            J.obj("pattern", "build.gradle*", "role", "import"),
                            // A build root's settings file imports as its build script does (the
                            // Java-only jk's jk import took either): the same projects, from Gradle.
                            J.obj("pattern", "settings.gradle*", "role", "import"),
                            // The rule packs [guards] extends are pinned in the lock (GuardPins):
                            // the file is a lock input, so an edit to it relocks the pins.
                            J.obj("pattern", GuardsPresence.RULES_FILE, "role", "lock")),
                    "toolchains",
                    J.list(JdkToolchain.decl()),
                    "resolution",
                    "own",
                    // The job's whole environment reaches planning: a test JVM's [test] env
                    // expands from it, and the variables a suite reads are keyed on it.
                    "planEnv",
                    J.list("*"),
                    "stepKinds",
                    stepKinds(),
                    "workers",
                    workers,
                    // jkd plans renames from the compile's exact facts (report jk:graph) and these.
                    "graph",
                    graph(),
                    // jk javadoc is the client's docs verb.
                    "verbAliases",
                    J.list(J.obj("name", "javadoc", "verb", "docs")),
                    // jk mvn and jk gradle: Maven and Gradle, provisioned, run as the user wrote them;
                    // jk android: refused by this release with what to do (ToolPrograms).
                    "programs",
                    new ArrayList<Object>(ToolPrograms.described()),
                    "methods",
                    J.list(
                            "deps/resolve",
                            "deps/tree",
                            "deps/why",
                            "deps/outdated",
                            "deps/edit",
                            "test/collect",
                            "toolchain/catalog",
                            "tool/resolve",
                            "project/templates",
                            "project/new",
                            "project/lint",
                            "project/import",
                            "creds/lookup",
                            "ide/model",
                            "project/export",
                            "graph/extract",
                            "workspace/hold"));
        }

        /**
         * The worker pools: the compiler, the other JVM languages', and the test driver, or (one
         * tools process) the test pool in the compiler's process, served by the host itself when
         * {@code oneHost}.
         */
        static List<Object> workerPools(boolean oneHost, boolean oneTools) {
            List<Object> workers = new ArrayList<>();
            // The compiler worker runs javac in process: javac plugins (Error Prone, NullAway)
            // reach into jdk.compiler's internals, so it starts with jk's own grant set, and in
            // English so a diagnostic replayed from the cache reads as the compile said it.
            workers.add(J.obj(
                    "pool",
                    PackWorkerMain.POOL_JAVAC,
                    "argv",
                    javacArgv(),
                    "env",
                    poolEnv(MALLOC_ARENAS),
                    "toolchain",
                    JdkToolchain.KIND,
                    "toolchainRequest",
                    RUNTIME_LEVEL,
                    "memory",
                    J.obj(
                            "defaultBytes",
                            JAVAC_FIRST_BYTES,
                            "minBytes",
                            512L << 20,
                            "perSlotBytes",
                            JAVAC_SLOT_BYTES,
                            "outOfMemory",
                            // Served by the host, the pool's JVM is the host's (pack.json's launch).
                            outOfMemory(oneHost ? "JK_PACK_HOST_JVM_ARGS" : "JK_PACK_JAVAC_JVM_ARGS")),
                    "concurrency",
                    JAVAC_SLOTS,
                    "reuse",
                    "warm",
                    "idleMs",
                    600_000));
            // The compilers of the JVM languages beside Java (Langs): one JVM that runs the Kotlin
            // compiles at once (a slot per core, each past the first adding a compile's heap),
            // started on a member's first Kotlin, Groovy or Scala compile.
            workers.add(J.obj(
                    "pool",
                    Langs.POOL,
                    "argv",
                    langsArgv(),
                    "env",
                    poolEnv(2),
                    "toolchain",
                    JdkToolchain.KIND,
                    "toolchainRequest",
                    RUNTIME_LEVEL,
                    "memory",
                    J.obj(
                            "defaultBytes",
                            LANGS_BYTES,
                            "minBytes",
                            768L << 20,
                            "perSlotBytes",
                            LANGS_SLOT_BYTES,
                            "maxBytes",
                            LANGS_MAX_BYTES,
                            "outOfMemory",
                            outOfMemory("JK_PACK_LANGS_JVM_ARGS")),
                    "concurrency",
                    JAVAC_SLOTS,
                    "reuse",
                    "warm",
                    "idleMs",
                    600_000));
            workers.add(onMemberJdk(workers.get(0), CompilePools.JAVAC_MEMBER, "JK_PACK_JAVAC_JVM_ARGS"));
            workers.add(onMemberJdk(workers.get(1), CompilePools.LANGS_MEMBER, "JK_PACK_LANGS_JVM_ARGS"));
            if (oneHost || oneTools) {
                // One tools process: the test pool names the compiler's process and launches it
                // alike, so jkd drives the suites on threads of the JVM that compiles them.
                Map<String, Object> javac = J.obj();
                javac.putAll(Rpc.asMap(workers.getFirst()));
                javac.put("process", TOOLS_PROCESS);
                if (oneHost) javac.put("servedBy", "host");
                workers.set(0, javac);
                Map<String, Object> tests = J.obj();
                tests.putAll(javac);
                tests.put("pool", PackWorkerMain.POOL_JUNIT);
                workers.add(tests);
            } else {
                workers.add(junitPool());
            }
            return workers;
        }

        /**
         * {@code worker}'s program as pool {@code pool}, launched on the JDK its action names instead
         * of the pack's own: what compiles a level newer than the pack's JDK ({@link CompilePools}).
         */
        private static Map<String, Object> onMemberJdk(Object worker, String pool, String argsVar) {
            Map<String, Object> own = J.obj();
            own.putAll(Rpc.asMap(worker));
            own.put("pool", pool);
            own.remove("toolchainRequest");
            Map<String, Object> memory = J.obj();
            memory.putAll(J.map(own, "memory"));
            memory.put("outOfMemory", outOfMemory(argsVar));
            own.put("memory", memory);
            return own;
        }

        /**
         * What a pool's JVM starts with. A JVM decodes the paths it is given in the locale's charset,
         * once, at its start: in a Latin-1 locale, or with none, a project below a directory with a
         * non-ASCII name could not be opened, so the pack's own JVMs always run in UTF-8. What a tool
         * or a test JVM is handed is the job's environment, not this one.
         */
        private static Map<String, Object> poolEnv(int arenas) {
            return J.obj("MALLOC_ARENA_MAX", String.valueOf(arenas), "LC_ALL", "C.UTF-8");
        }

        /** The test pool's driver JVM, apart from the compiler's. */
        private static Map<String, Object> junitPool() {
            return J.obj(
                    "pool",
                    PackWorkerMain.POOL_JUNIT,
                    "argv",
                    J.list(
                            "${toolchain}/bin/java",
                            TMPDIR,
                            "-Xlog:disable",
                            "-Xlog:all=warning:stderr",
                            // The heap follows the slots jkd offers (the suites driven at once).
                            "-XX:MaxRAM=${memoryBytes}",
                            "-XX:MaxRAMPercentage=" + TestJvms.WORKER_HEAP_PERCENT,
                            "-XX:+UseSerialGC",
                            "-XX:+UseCompactObjectHeaders",
                            "-XX:MinHeapFreeRatio=10",
                            "-XX:MaxHeapFreeRatio=30",
                            "-XX:TrimNativeHeapInterval=5000",
                            JavaArgs.UTF8_OUTPUT.get(0),
                            JavaArgs.UTF8_OUTPUT.get(1),
                            "-cp",
                            "${pack}/lib/*",
                            PackWorkerMain.class.getName(),
                            PackWorkerMain.POOL_JUNIT),
                    "env",
                    poolEnv(2),
                    "toolchain",
                    JdkToolchain.KIND,
                    "toolchainRequest",
                    RUNTIME_LEVEL,
                    "memory",
                    // The driver alone; a test action declares its test JVMs as the processes it
                    // starts (cost.childBytes), which jkd leases for that execution.
                    J.obj(
                            "defaultBytes", TestJvms.WORKER_BYTES,
                            "minBytes", TestJvms.WORKER_BYTES,
                            "perSlotBytes", TestJvms.WORKER_SLOT_BYTES,
                            "outOfMemory", outOfMemory(null)),
                    "concurrency",
                    JAVAC_SLOTS,
                    // Warm: one driver drives many suites at once, a thread each, and the next
                    // ones after them (it holds nothing of a suite past its execution); every
                    // suite's test JVMs are its own.
                    "reuse",
                    "warm",
                    "idleMs",
                    120_000);
        }

        /** The kinds of step the pack's actions carry, with the label and stage jkd shows them under. */
        private static List<Object> stepKinds() {
            return J.list(
                    J.obj("kind", Plugins.KIND_STEP, "label", "plugin step", "stage", "generate"),
                    J.obj("kind", KeyProbes.KIND, "label", "key probe", "stage", "generate"),
                    J.obj("kind", SourceTemplates.KIND, "label", "source templates", "stage", "generate"),
                    J.obj("kind", BuildLogic.KIND, "label", "build logic", "stage", "generate"),
                    // A member's main compiles may run while the resolve runs (Planner.early), for
                    // the verbs that plan them.
                    J.obj(
                            "kind",
                            Planner.KIND_COMPILE,
                            "label",
                            "compile",
                            "stage",
                            "compile",
                            "early",
                            true,
                            "verbs",
                            Planner.COMPILE_VERBS),
                    J.obj("kind", Planner.KIND_TEST, "label", "test", "stage", "test"),
                    J.obj("kind", Planner.KIND_JAR, "label", "jar", "stage", "package"),
                    J.obj("kind", Planner.KIND_FORMAT, "label", "format", "stage", "check"),
                    J.obj("kind", Shipping.KIND_PACKAGE, "label", "package", "stage", "package"),
                    J.obj("kind", Shipping.KIND_INSTALL, "label", "install", "stage", "publish"),
                    J.obj("kind", Shipping.KIND_PUBLISH, "label", "publish", "stage", "publish"),
                    J.obj("kind", Quality.KIND_AUDIT, "label", "audit", "stage", "check"),
                    J.obj("kind", Quality.KIND_DENY, "label", "deny", "stage", "check"),
                    J.obj("kind", Quality.KIND_GUARD, "label", "guards", "stage", "check"),
                    J.obj("kind", Coverage.KIND, "label", "coverage", "stage", "test"));
        }

        /**
         * What jkd's graph reads of the pack: jkd plans renames from the compile's exact facts
         * (report jk:graph) and these. The Kotlin, Scala and Groovy sources the pack compiles have no syntactic tier:
         * jkd counts each as unread in answers about Java symbols, which they can use,
         * unless the member's javac compile reported exact facts for its current
         * content (Kotlin and Groovy: LangFacts, from their classes). Scala never has.
         */
        private static Map<String, Object> graph() {
            return J.obj(
                    "languages",
                    J.list("java"),
                    "refactor",
                    refactorRules(),
                    "unextracted",
                    J.obj(
                            "suffixes",
                            new ArrayList<Object>(Langs.UNEXTRACTED),
                            "schemes",
                            J.list("java"),
                            "roots",
                            new ArrayList<Object>(Langs.UNEXTRACTED_ROOTS)));
        }

        /**
         * test/collect: a compile's diagnostics report. The test results are in the neutral report
         * format, which jkd reads itself ({@link CaseReport}).
         */
        Map<String, Object> collect(Map<String, Object> p) throws IOException {
            List<Object> diags = new ArrayList<>();
            if (!Planner.DIAGNOSTICS_FORMAT.equals(J.str(p, "format"))) return J.obj("diagnostics", diags);
            for (String report : J.strs(p, "reports")) {
                Path file = Path.of(report);
                if (!Files.isRegularFile(file)) continue;
                for (String line : Files.readAllLines(file, StandardCharsets.UTF_8)) {
                    if (!line.isBlank()) diags.add(MiniJson.parse(line));
                }
            }
            return J.obj("diagnostics", diags);
        }
    }

    /** Notifications of one request. */
    interface Events {
        void emit(String type, Map<String, Object> fields);
    }

    /**
     * The job's environment a plan request carries ({@code env}), or null when it carries none. On
     * Windows, whose shells call PATH Path, a name is found under any spelling.
     */
    static @Nullable Map<String, String> jobEnv(Map<String, Object> p) {
        Map<String, Object> env = J.map(p, "env");
        if (env.isEmpty()) return null;
        Map<String, String> out = ChildEnv.map();
        env.forEach((k, v) -> out.put(k, String.valueOf(v)));
        return out;
    }
}
