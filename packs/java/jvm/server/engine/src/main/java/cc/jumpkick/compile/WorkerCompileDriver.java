// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.compile;

import cc.jumpkick.engine.plugin.HeapFlags;
import cc.jumpkick.engine.plugin.HeapLadder;
import cc.jumpkick.engine.plugin.HeapNotes;
import cc.jumpkick.engine.plugin.HeapScope;
import cc.jumpkick.engine.plugin.JvmOptions;
import cc.jumpkick.engine.plugin.LearnedHeaps;
import cc.jumpkick.engine.plugin.PluginClient;
import cc.jumpkick.engine.plugin.PluginLoader;
import cc.jumpkick.engine.plugin.WarmWorkers;
import cc.jumpkick.engine.plugin.WorkerAotCache;
import cc.jumpkick.engine.plugin.WorkerEnv;
import cc.jumpkick.engine.plugin.WorkerFate;
import cc.jumpkick.engine.plugin.WorkerScope;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.JdkCompilerAccess;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jsonl.Jsonl;
import cc.jumpkick.plugin.protocol.PluginProtocol;
import java.io.IOException;
import java.io.UncheckedIOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.List;
import java.util.function.BooleanSupplier;
import java.util.function.Function;
import org.jspecify.annotations.Nullable;

/**
 * Drives a secondary-language compile on its worker plugin, which runs that language's compiler
 * in-process on jk's own runtime.
 *
 * <p>One run body for every language. A worker is launched as {@code <hostJavaHome>/bin/java -cp
 * <workerClasspath> cc.jumpkick.plugin.process.PluginMain --serve} and kept warm ({@link
 * WarmWorkers}), so the next compile on the same compiler, heap and flags skips the JVM start and
 * finds a JIT that has compiled before. Each run hands it a spec; it streams JSONL back on stdout
 * (each line carrying the plugin's protocol prefix) and we collect the diagnostics and the terminal
 * result. The plugin is jk's OWN process: it runs on jk's runtime, because plugins are built at
 * jk's language level and must not be hostage to the project's pinned JDK. The project's toolchain
 * is an INPUT, written into the spec.
 *
 * <p>Kotlin and Groovy are not the same compile and this does not pretend they are. The whole of
 * the difference is the one exhaustive {@code switch} in {@link #plan}: kotlinc gets the project
 * JDK as {@code -jdk-home}, groovyc does not, and groovyc reports located diagnostics where the
 * Kotlin Build Tools logger reports bare text. Each maps a startup cache its own trainer records. Adding a third JVM language
 * adds an arm there and a spec writer beside {@link KotlincSpec}/{@link GroovycSpec} — not a
 * fourth driver.
 */
public final class WorkerCompileDriver {

    /** Mirrors the {@code jk-kotlin-compiler} manifest prefix. */
    static final String KOTLIN_PREFIX = "##JKKC:";

    /** Mirrors the {@code jk-groovy-compiler} manifest prefix. */
    private static final String GROOVY_PREFIX = "##JKGC:";

    /** How much non-protocol worker chatter to keep for a worker that dies before speaking. */
    private static final int CHATTER_TAIL = 40;

    private WorkerCompileDriver() {}

    /** Compile Kotlin on {@code jk-kotlin-compiler} (the Kotlin Build Tools API). */
    public static CompileResult compile(KotlincRequest request, WorkerEnv env) {
        return compile(new Job.Kotlin(request, env));
    }

    /** Compile Groovy on {@code jk-groovy-compiler} (the Groovy compiler). */
    public static CompileResult compile(GroovycRequest request, WorkerEnv env) {
        return compile(new Job.Groovy(request, env));
    }

    /** One worker compile. Sealed so {@link #plan} is exhaustive and a new language cannot forget an arm. */
    sealed interface Job {

        /** The tool named in failure text ({@code kotlinc}, {@code groovyc}). */
        String tool();

        /** What the worker JVM starts with. */
        WorkerEnv env();

        record Kotlin(KotlincRequest request, WorkerEnv env) implements Job {
            @Override
            public String tool() {
                return "kotlinc";
            }
        }

        record Groovy(GroovycRequest request, WorkerEnv env) implements Job {
            @Override
            public String tool() {
                return "groovyc";
            }
        }
    }

    private static CompileResult compile(Job job) {
        try {
            Outcome first = run(job, null);
            if (first.result.success() || !first.planned) return first.pinnedOr(first.result);
            if (first.cause == WorkerFate.Cause.HEAP_EXHAUSTED) {
                HeapScope.Key key = HeapScope.get();
                Outcome last = first;
                List<Long> ranOut = new ArrayList<>();
                while (true) {
                    ranOut.add(last.xmx);
                    LearnedHeaps.engine().note(key, last.xmx);
                    Long bigger = HeapLadder.next(ranOut);
                    if (bigger == null) return last.exhausted(ranOut);
                    HeapNotes.note(HeapNotes.line(bigger, last.xmx, false));
                    last = run(job, bigger);
                    if (last.result.success() || last.cause != WorkerFate.Cause.HEAP_EXHAUSTED) {
                        LearnedHeaps.engine().good(key, bigger);
                        return last.result;
                    }
                }
            }
            if (first.cause == WorkerFate.Cause.KILLED_FOR_MEMORY) {
                HeapNotes.note(HeapNotes.line(first.xmx, first.xmx, true));
                return HeapScope.fullLease(() -> run(job, first.xmx)).result;
            }
            return first.result;
        } catch (IOException e) {
            throw new UncheckedIOException(e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new RuntimeException(job.tool() + " compile interrupted", e);
        }
    }

    /**
     * Everything the shared fork body needs, derived once per language by {@link #plan}: the
     * rendered spec, the joined worker classpath, the JVM flags in front of {@code -cp} and how to
     * read one {@code diagnostic} reply.
     */
    private record Fork(
            String prefix,
            Path spec,
            String classpath,
            List<String> jvmFlags,
            Function<String, CompileResult.Diagnostic> decode) {}

    private static Fork plan(Job job, Path hostJavaHome) throws IOException {
        return switch (job) {
            case Job.Kotlin(KotlincRequest request, WorkerEnv env) -> {
                String classpath = Classpaths.join(request.workerClasspath());
                // The Kotlin compiler IS this classpath, so a startup cache tames its multi-second
                // JIT warmup. Mapped when one exists for (host JDK, GC, classpath); else a background
                // trainer compiles a synthetic hello.kt so the NEXT Kotlin build maps it.
                yield new Fork(
                        KOTLIN_PREFIX,
                        KotlincSpec.write(request),
                        classpath,
                        WorkerAotCache.flags(
                                "kotlinc",
                                hostJavaHome,
                                classpath,
                                List.of(),
                                (aotOutput, scratch) -> KotlincSpec.trainerCommand(
                                        request, classpath, hostJavaHome, aotOutput, scratch)),
                        // The BTA logger surfaces text only — no file/line/col.
                        json -> WorkerDiagnostics.text(Jsonl.str(json, "sev"), Jsonl.str(json, "msg")));
            }
            case Job.Groovy(GroovycRequest request, WorkerEnv env) -> {
                String classpath = Classpaths.join(request.workerClasspath());
                yield new Fork(
                        GROOVY_PREFIX,
                        GroovycSpec.write(request),
                        classpath,
                        WorkerAotCache.flags(
                                "groovyc",
                                hostJavaHome,
                                classpath,
                                List.of(),
                                (aotOutput, scratch) -> GroovycSpec.trainerCommand(
                                        request, classpath, hostJavaHome, aotOutput, scratch)),
                        json -> WorkerDiagnostics.located(
                                Jsonl.str(json, "sev"),
                                Jsonl.str(json, "file"),
                                Jsonl.longValue(json, "line", 0),
                                Jsonl.longValue(json, "col", 0),
                                Jsonl.str(json, "msg"),
                                null));
            }
        };
    }

    /**
     * The served command line of a worker on {@code classpath}: the heap is {@code overrideXmx},
     * else the one learned for this thread's {@link HeapScope}, else the estimate. The compile and
     * the Kotlin classpath snapshot build it the same way, so they share a warm worker.
     */
    record Served(List<String> command, long xmx, boolean planned) {}

    static Served served(Path hostJavaHome, String classpath, List<String> flags, @Nullable Long overrideXmx) {
        List<String> jvmFlags = new ArrayList<>(flags);
        // Silence the JDK's native-access / Unsafe warnings the compiler triggers.
        jvmFlags.add("--enable-native-access=ALL-UNNAMED");
        jvmFlags.addAll(JdkCompilerAccess.LOCALE_FLAGS);
        // One worker argv assembly for the whole engine (PluginLoader.command); JvmOptions
        // re-heads it with the java binary plus this job's memory flags.
        List<String> assembled = PluginLoader.command(hostJavaHome, classpath, jvmFlags, List.of(PluginProtocol.SERVE));
        List<String> cmd = JvmOptions.javaCommand(hostJavaHome, 1, assembled.subList(1, assembled.size()));
        boolean planned = JvmOptions.autoHeapEnabled() && !JvmOptions.userPinnedHeap(cmd);
        HeapScope.Key key = HeapScope.get();
        long xmx = HeapFlags.parseXmx(cmd);
        if (planned && overrideXmx != null && overrideXmx > 0) {
            xmx = overrideXmx;
            cmd = HeapFlags.rewriteHeap(cmd, xmx);
            JvmOptions.notePlannedCommand(cmd);
        } else if (planned && key != null && xmx > 0) {
            long chosen = LearnedHeaps.engine().choose(key.project(), key.module(), key.kind(), key.jdk(), xmx);
            if (chosen > 0 && chosen != xmx) {
                xmx = chosen;
                cmd = HeapFlags.rewriteHeap(cmd, xmx);
                JvmOptions.notePlannedCommand(cmd);
            }
        }
        return new Served(cmd, xmx, planned);
    }

    /** Ends a run whose request was cancelled while it waited on the worker. */
    static BooleanSupplier cancelProbe() {
        WorkerScope scope = WorkerScope.current();
        return scope == null ? () -> false : scope::ended;
    }

    /**
     * One run on a warm worker. {@code overrideXmx} replaces the planned heap; {@code null} keeps
     * learned-or-estimate.
     */
    private static Outcome run(Job job, @Nullable Long overrideXmx) throws IOException, InterruptedException {
        Path hostJavaHome = JavaHomes.runningJavaHome();
        Fork fork = plan(job, hostJavaHome);
        try {
            Served served = served(hostJavaHome, fork.classpath(), fork.jvmFlags(), overrideXmx);
            List<CompileResult.Diagnostic> diagnostics = new ArrayList<>();
            @Nullable String[] status = {null};
            // The sources an incremental worker said it recompiled; null when it said nothing.
            List<List<Path>> compiled = new ArrayList<>(1);
            // Non-protocol lines (JDK/compiler chatter) are dropped on success, but a plugin
            // that DIES before speaking protocol (a broken classpath, a JVM crash) leaves its
            // whole story there — keep a bounded tail and surface it on failure, or the build
            // fails with an empty diagnostic and no way to see why.
            ArrayDeque<String> chatter = new ArrayDeque<>();
            WarmWorkers.Outcome ran = WarmWorkers.run(
                    new WarmWorkers.Launch(
                            job.tool(),
                            served.command(),
                            WorkerEnv.strict()
                                    .with(job.env().withJavaHome(hostJavaHome).compilerEnvironment()),
                            fork.prefix(),
                            HeapScope.get()),
                    fork.spec(),
                    new WarmWorkers.Listener() {
                        @Override
                        public void protocol(String json) {
                            String t = Jsonl.str(json, PluginClient.TYPE);
                            if (PluginProtocol.DIAGNOSTIC.equals(t))
                                diagnostics.add(fork.decode().apply(json));
                            else if (PluginProtocol.RESULT.equals(t)) status[0] = Jsonl.str(json, "status");
                            else if (PluginProtocol.COMPILED.equals(t)) {
                                if (compiled.isEmpty()) compiled.add(new ArrayList<>());
                                for (String f : Jsonl.strArray(json, "files"))
                                    compiled.getFirst().add(Path.of(f));
                            }
                        }

                        @Override
                        public void output(String line) {
                            if (chatter.size() >= CHATTER_TAIL) chatter.removeFirst();
                            chatter.addLast(line);
                        }
                    },
                    cancelProbe());
            int exit = ran.exit();
            boolean success = exit == 0 && "COMPILATION_SUCCESS".equals(status[0]);
            String output = String.join("\n", chatter);
            WorkerFate.Cause cause = success ? WorkerFate.Cause.OTHER : WorkerFate.classify(ran.pid(), exit, output);
            if (!success && diagnostics.isEmpty() && !chatter.isEmpty()) {
                String how = WorkerFate.phrase(cause, "exited " + exit + " without diagnostics");
                StringBuilder tail = new StringBuilder(job.tool() + " worker " + how + "; last output:");
                for (String line : chatter) tail.append('\n').append(line);
                diagnostics.add(
                        new CompileResult.Diagnostic(CompileResult.Severity.ERROR, null, 0, 0, tail.toString()));
            }
            return new Outcome(
                    new CompileResult(success, diagnostics, compiled.isEmpty() ? null : compiled.getFirst()),
                    cause,
                    served.xmx(),
                    served.planned(),
                    job.tool());
        } finally {
            Files.deleteIfExists(fork.spec());
        }
    }

    /** One fork's answer, plus what a heap retry needs from it. */
    private record Outcome(CompileResult result, WorkerFate.Cause cause, long xmx, boolean planned, String tool) {

        /** A pinned heap that ran out, named; otherwise {@code plain}. */
        CompileResult pinnedOr(CompileResult plain) {
            if (planned || cause != WorkerFate.Cause.HEAP_EXHAUSTED) return plain;
            String pin = JvmOptions.userPinLabel(List.of());
            String msg = tool + " ran out of the pinned heap " + pin + "; raise -Xmx in [java.jvm] args";
            return new CompileResult(
                    false, List.of(new CompileResult.Diagnostic(CompileResult.Severity.ERROR, null, 0, 0, msg)));
        }

        /** The last exhaustion, naming every heap in {@code ranOut}. */
        CompileResult exhausted(List<Long> ranOut) {
            String msg = WorkerHeap.exhausted(tool, ranOut, "").getMessage();
            if (msg == null) msg = tool + " ran out of heap";
            return new CompileResult(
                    false, List.of(new CompileResult.Diagnostic(CompileResult.Severity.ERROR, null, 0, 0, msg)));
        }
    }
}
