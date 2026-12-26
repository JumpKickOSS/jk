// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.runtime.base;

import cc.jumpkick.engine.plugin.HeapScope;
import cc.jumpkick.engine.plugin.HostPressure;
import cc.jumpkick.engine.plugin.JobWorkers;
import cc.jumpkick.engine.plugin.JvmOptions;
import cc.jumpkick.engine.plugin.LearnedHeaps;
import cc.jumpkick.engine.plugin.LeaseResident;
import cc.jumpkick.engine.plugin.PluginProcess;
import cc.jumpkick.engine.plugin.WarmLinger;
import cc.jumpkick.engine.plugin.WorkerCommands;
import cc.jumpkick.host.CacheTree;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Classpaths;
import cc.jumpkick.host.HostTemp;
import cc.jumpkick.host.JkDirs;
import cc.jumpkick.host.Processes;
import cc.jumpkick.host.UserHome;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.jdk.JavaHomes;
import cc.jumpkick.jdk.JdkFingerprint;
import cc.jumpkick.test.SuiteEnvReads;
import java.io.BufferedReader;
import java.io.IOException;
import java.io.InputStreamReader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.BlockingQueue;
import java.util.concurrent.LinkedBlockingQueue;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.BooleanSupplier;
import java.util.function.Consumer;
import org.jspecify.annotations.Nullable;

/**
 * One child JVM that runs every {@code .kts} of a build, reusing compiled scripts across runs.
 *
 * <p>It replaces a fork of {@code kotlinc -script} per script. That fork paid ~2.2 s of JVM and
 * compiler startup plus a full recompile of the script every time, even when the script's bytes had
 * not changed — measured at 8.5 s for this repo's own 2,413-line gate, of which 5.1 s was startup
 * and compilation. Here the first run of a script compiles it and caches the jar under {@code
 * <store>/cache/kts/}; later runs, in this build or a later one, load the jar. A second script in an
 * already-running session costs milliseconds.
 *
 * <h2>Ownership</h2>
 *
 * The host belongs to the engine, not to the build that happened to start it. It is forked outside
 * the request's worker scope — a request's end kills the workers it registered, and a host that
 * outlives builds must not be one of them — and three owners end it: a reaper that shuts it down
 * once it has sat the {@link WarmLinger linger} without a script, the worker lease ledger when a waiting fork
 * needs the host's memory (after the script in flight), and the JVM shutdown hook that drains it
 * when the engine stops. Nothing else does, so a build finishing while another build's script is
 * running is not an event the host notices.
 *
 * <h2>Liveness</h2>
 *
 * The host's stdout is read on a thread of its own: the read blocks for as long as the host sits
 * between scripts, up to the idle timeout. The reaper has another.
 *
 * <p>No wait on the host is open-ended. A host that has not said {@code READY} within {@link
 * #START_TIMEOUT} is killed and the run fails naming the timeout; a request whose host exits fails
 * naming the script once the reader's EOF arrives, or after {@link #EXIT_GRACE} if a grandchild
 * holding the pipe keeps the EOF from coming. A script that is running is bounded by its build's
 * cancel, as a running script should be.
 *
 * <h2>What this trades away</h2>
 *
 * A forked-per-script host made each script its own process, so a script calling {@code System.exit}
 * or exhausting the heap took down only itself. Sharing one JVM means such a script takes the
 * session with it. The engine is still insulated — the session is a child process — and {@link
 * #run} detects the death, reports it against the script that caused it, and drops the session so
 * the next script starts a fresh one. What cannot be recovered is the run that died.
 *
 * <h2>Concurrency</h2>
 *
 * Requests are serialised on {@link #LOCK}. jk builds modules in parallel, so two modules' scripts
 * can arrive at once; they queue rather than run together. That is a deliberate simplification —
 * with per-script cost down from seconds to milliseconds, queueing costs far less than the
 * per-script JVM it replaces — and it is why the protocol needs no request ids.
 *
 * <h2>Cancellation</h2>
 *
 * A build cancelled while its script runs cancels the script: the request watches the build's
 * cancel probe while it waits for the reply and, once it flips, sends {@code CANCEL}. The host
 * interrupts the script and answers {@code CANCELLED} when it has stopped. A script that ignores
 * the interrupt would otherwise hold the lock for every later build, so a host that has not
 * answered within {@link #CANCEL_GRACE} is killed and the next script starts a fresh one. Either
 * way what the script started ends with it, and the run reports as {@link Cancelled}, not as a
 * script failure. A script that waits for its turn, or for the host to start, watches the same
 * probe.
 *
 * <p>A request thread interrupted while it waits — a job torn down, a watch that gave up on it —
 * sends the same {@code CANCEL} before the interrupt goes on, so the script it leaves is not still
 * running when the next request writes its {@code RUN}. The host keeps its side of that: a {@code
 * RUN} arriving while a script is in flight is answered {@code BUSY}, naming both scripts, rather
 * than dropped; a request refused that way kills the host, so the running script's reply cannot
 * land on a later request, and fails naming the script.
 */
final class KtsSession {

    /** First {@code -Xmx} when this host has no learned peak yet. */
    static final long FIRST_HEAP_BYTES = 256L << 20;

    /** What the lease ledger and {@code jk engine status} call this host. */
    static final String LEASE_NAME = "build-script host";

    /** Learned-heap module name. The host is engine-wide, so the key is not a project module. */
    static final String HEAP_MODULE = "kts-host";

    /** How long a cancelled script may take to stop before its host is killed instead. */
    static final Duration CANCEL_GRACE = Duration.ofSeconds(2);

    private static volatile Duration cancelGrace = CANCEL_GRACE;

    /** Test seam: the grace a cancelled script's host has to answer; {@code null} restores {@link #CANCEL_GRACE}. */
    static void cancelGraceForTests(@Nullable Duration grace) {
        cancelGrace = grace == null ? CANCEL_GRACE : grace;
    }

    /** How long a starting host may take to say {@code READY} before it is killed instead. */
    static final Duration START_TIMEOUT = Duration.ofMinutes(2);

    /** How long a request waits for the reader's EOF once the host has exited under it. */
    static final Duration EXIT_GRACE = Duration.ofSeconds(5);

    /** How often a waiting request looks at its build's cancel probe. */
    private static final Duration CANCEL_POLL = Duration.ofMillis(50);

    /** Queued in place of a reply when the host's stdout ends. */
    private static final String EOF = "\u0000eof";

    /** Held by the script that runs, or by who ends the host. Fair: scripts run in the order they came. */
    private static final ReentrantLock LOCK = new ReentrantLock(true);

    /** The shared host; changed under {@link #LOCK} and read without it by {@link #shutdown} and the seams. */
    private static volatile @Nullable KtsSession current;

    private static boolean hookRegistered;
    private static final Clock CLOCK = Clock.SYSTEM;

    private final Process process;

    /** Where requests go. The host's stdin is closed, so a script that reads it reads end-of-input. */
    private final WorkerCommands toChild;

    /**
     * Replies, one line each, moved off the pipe by a reader thread so a request can wait for the
     * next one with a timeout and look at its cancel probe in between. {@link #EOF} marks the end.
     */
    private final BlockingQueue<String> replies = new LinkedBlockingQueue<>();

    /** The last lines the host said on stderr: a JVM that dies says why there. */
    private final ErrorTail errors;

    /** The environment the host was started with, less what changes between two terminals. */
    private final Map<String, String> env;

    /** The script the host runs, for what a waiting one says; null between two. */
    private volatile @Nullable Path running;

    /** When the last script finished, on the monotonic clock; the reaper measures idleness from it. */
    private long lastUsedNanos = CLOCK.nanos();

    /** The idle reaper, woken to leave when the session ends before its timeout. */
    private @Nullable Thread reaper;

    private KtsSession(Process process, WorkerCommands toChild, Map<String, String> env) {
        this.process = process;
        this.toChild = toChild;
        this.env = env;
        this.errors = new ErrorTail(process);
        Thread.ofPlatform().daemon().name("jk-kts-host-stderr").start(errors);
        BufferedReader fromChild =
                new BufferedReader(new InputStreamReader(process.getInputStream(), StandardCharsets.UTF_8));
        // The .kts host outlives any one build, so the reader must not carry a request's session.
        Thread.ofPlatform().daemon().name("jk-kts-host-reader").start(() -> {
            try {
                String line;
                while ((line = fromChild.readLine()) != null) replies.put(line);
            } catch (IOException | InterruptedException e) {
                // The pipe is gone or the engine is stopping; EOF below tells the waiter either way.
            } finally {
                replies.add(EOF);
            }
        });
    }

    /**
     * Evaluate one script. Returns its captured stdout/stderr on success; throws with that output
     * attached on failure, and {@link Cancelled} when {@code cancelled} flips while it runs or while
     * it waits for its turn.
     *
     * @param env the script's whole environment. The host is one process, so one started with
     *     another environment is replaced.
     * @param cancelled the owning build's cancel probe
     * @param waits told, once, which script this one waits for
     */
    static String run(
            Path script,
            Path projectDir,
            Path outDir,
            Map<String, String> env,
            BooleanSupplier cancelled,
            Consumer<String> waits)
            throws IOException, InterruptedException {
        takeTurn(script, cancelled, waits);
        try {
            Map<String, String> wanted = steady(env);
            KtsSession session = current;
            if (session != null && !(session.process.isAlive() && session.env.equals(wanted))) {
                if (session.process.isAlive()) session.exit();
                drop(session);
                session = null;
            }
            if (session == null) {
                session = start(script, env, wanted, cancelled);
                current = session;
            }
            return session.serve(script, projectDir, outDir, cancelled);
        } finally {
            LOCK.unlock();
        }
    }

    /** Take {@link #LOCK} for {@code script}; {@link Cancelled} when its build is, with nothing taken. */
    private static void takeTurn(Path script, BooleanSupplier cancelled, Consumer<String> waits)
            throws InterruptedException {
        if (cancelled.getAsBoolean()) throw new Cancelled(script);
        boolean said = false;
        while (!LOCK.tryLock(CANCEL_POLL.toMillis(), TimeUnit.MILLISECONDS)) {
            KtsSession busy = current;
            Path before = busy == null ? null : busy.running;
            if (cancelled.getAsBoolean()) throw new Cancelled(script);
            if (said || before == null) continue;
            said = true;
            waits.accept(script.getFileName() + " waits for " + before + ": one .kts script runs at a time");
        }
    }

    /**
     * {@code env} without the names that change between two terminals of one user, for which no host is
     * replaced ({@link SuiteEnvReads#volatileName}).
     */
    private static Map<String, String> steady(Map<String, String> env) {
        Map<String, String> out = new HashMap<>(env);
        out.keySet().removeIf(SuiteEnvReads::volatileName);
        return Map.copyOf(out);
    }

    /** One script on this host. Under {@link #LOCK}. */
    private String serve(Path script, Path projectDir, Path outDir, BooleanSupplier cancelled)
            throws IOException, InterruptedException {
        running = script;
        try {
            return request(script, projectDir, outDir, cancelled);
        } catch (SessionDied e) {
            // The child is gone — its stdout ended before the OS has necessarily reaped it, so
            // the liveness check below could still see it; the next script gets a new one
            // rather than inheriting a corpse.
            drop(this);
            String said = String.join("\n", e.tail(), errors.text()).strip();
            throw new IllegalStateException(
                    "[java.build] logic: the .kts host died running " + script.getFileName()
                            + "; System.exit or running out of memory in a script stops it"
                            + (said.isEmpty() ? "" : ":\n" + said),
                    e);
        } catch (Refused e) {
            // The host was running another script when this RUN reached it: the protocol is
            // out of step, and the running script's reply would land on a later request. The
            // host goes; the next script starts a fresh one.
            end();
            drop(this);
            throw new IllegalStateException(
                    "[java.build] logic: the .kts host refused " + script.getFileName() + ": " + e.getMessage()
                            + "; it was restarted",
                    e);
        } finally {
            // A host killed for ignoring a cancel — the probe's or an interrupt's — is dropped
            // whichever way the request left, so the next script does not inherit a corpse.
            running = null;
            if (!process.isAlive()) drop(this);
            lastUsedNanos = CLOCK.nanos();
        }
    }

    /** Kill the host with everything its scripts started, and wait until the OS says it is gone. */
    private void end() throws InterruptedException {
        Processes.killTree(process);
        process.waitFor(5, TimeUnit.SECONDS);
    }

    /** Forget {@code session} as the shared host, let its reaper go and close its channel. Under {@link #LOCK}. */
    private static void drop(KtsSession session) {
        if (current == session) current = null;
        session.dismissReaper();
        session.toChild.close();
    }

    /**
     * Shut the session down, if one is running: the engine-stop drain, and the test seam. A script
     * still running after {@link #CANCEL_GRACE} is killed with its host: a stopping engine waits for
     * none.
     */
    static void shutdown() {
        boolean turn = false;
        try {
            turn = LOCK.tryLock(CANCEL_GRACE.toMillis(), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        KtsSession s = current;
        if (!turn) {
            if (s != null) Processes.killTree(s.process);
            return;
        }
        try {
            current = null;
            if (s != null) s.exit();
        } finally {
            LOCK.unlock();
        }
    }

    /** Test seam: whether a host is running. */
    static boolean hostAlive() {
        return hostPid() >= 0;
    }

    /** Test seam: the running host's pid, or -1; two runs served by one host see one pid. */
    static long hostPid() {
        KtsSession s = current;
        return s != null && s.process.isAlive() ? s.process.pid() : -1;
    }

    /** Ask the child to exit and wait briefly; a child that does not go is killed and waited for. */
    private void exit() {
        dismissReaper();
        try {
            toChild.send("EXIT");
            if (!process.waitFor(5, TimeUnit.SECONDS)) end();
        } catch (RuntimeException | InterruptedException e) {
            Processes.killTree(process);
            if (e instanceof InterruptedException) Thread.currentThread().interrupt();
        } finally {
            toChild.close();
        }
    }

    private String request(Path script, Path projectDir, Path outDir, BooleanSupplier cancelled)
            throws IOException, InterruptedException, SessionDied, Refused {
        toChild.send("RUN\t" + script + "\t" + projectDir + "\t" + outDir);
        String reply = awaitReply(script, cancelled);
        if (EOF.equals(reply)) throw new SessionDied(drain());
        if (reply.startsWith("BUSY "))
            throw new Refused(decode(reply.substring(5)).strip());
        if (reply.startsWith("OK ")) return decode(reply.substring(3));
        if (reply.startsWith("FAIL ")) {
            // Verbatim compiler/runtime output — its first line is the script's own file:line.
            // The one jk-authored prefix is registerScripts', which names the file once.
            throw new IllegalStateException(decode(reply.substring(5)).strip());
        }
        throw new SessionDied("unrecognised reply from the .kts host: " + reply);
    }

    /**
     * The next reply, watching the build's cancel probe and the host's life while it waits. An
     * interrupt while waiting cancels the script in the host first: a request that left with its
     * script running would have the next request's {@code RUN} answered by this script's reply.
     */
    private String awaitReply(Path script, BooleanSupplier cancelled) throws InterruptedException, SessionDied {
        String reply;
        try {
            while ((reply = replies.poll(CANCEL_POLL.toMillis(), TimeUnit.MILLISECONDS)) == null) {
                if (cancelled.getAsBoolean()) {
                    cancelInFlight();
                    throw new Cancelled(script);
                }
                if (!process.isAlive()) {
                    // The reader's EOF follows the exit at once, unless a grandchild the script
                    // started still holds the pipe's write end; either way the request ends here.
                    reply = replies.poll(EXIT_GRACE.toMillis(), TimeUnit.MILLISECONDS);
                    if (reply == null) {
                        int exit = process.exitValue();
                        throw new SessionDied("exited " + exit + " without replying");
                    }
                    break;
                }
            }
        } catch (InterruptedException e) {
            // The thrown interrupt cleared the flag, so the cancel exchange below can wait; the
            // interrupt is put back once the host is free again, or killed.
            cancelInFlight();
            Thread.currentThread().interrupt();
            throw e;
        }
        return reply;
    }

    /**
     * Ask the host to stop the script in flight and wait for its answer. Any reply within the grace
     * means the host is free again — the script stopped, or finished just as the cancel arrived.
     * No reply means the script ignores the interrupt; the host is killed so the next build does
     * not wait on it.
     */
    private void cancelInFlight() throws InterruptedException {
        try {
            toChild.send("CANCEL");
        } catch (RuntimeException e) {
            end();
            return;
        }
        String reply = replies.poll(cancelGrace.toMillis(), TimeUnit.MILLISECONDS);
        if (reply == null || EOF.equals(reply)) {
            // Waited for, so the caller's liveness check sees the kill and drops the session.
            end();
            return;
        }
        // The script stopped; a program it started did not hear the interrupt.
        process.descendants().forEach(ProcessHandle::destroyForcibly);
    }

    /** Whatever the child managed to say before dying — usually the JVM's own error. */
    private String drain() {
        StringBuilder sb = new StringBuilder();
        String l;
        while ((l = replies.poll()) != null) {
            if (EOF.equals(l)) break;
            sb.append(l).append('\n');
        }
        return sb.toString().strip();
    }

    private static String decode(String base64) {
        return new String(Base64.getDecoder().decode(base64.strip()), StandardCharsets.UTF_8);
    }

    /**
     * The host process, ready to start: the provisioned Kotlin, the compiled host jar, and the
     * compiled-script cache beside {@code env} in its environment. Its stdout carries the protocol and its
     * stderr is a pipe of its own ({@link ErrorTail}): a JVM warning merged into stdout would be
     * read as a reply.
     */
    static ProcessBuilder hostProcess(Map<String, String> env) throws IOException, InterruptedException {
        Path kotlinHome = CompileToolchain.resolveKotlinHome(JkDirs.cache(), null, msg -> {
            // Silent: engine labels surface the task, not toolchain chatter.
        });
        String kotlinVersion = kotlinHome.getFileName().toString();
        Path hostJar = KtsHostJar.ensure(kotlinHome, kotlinVersion);

        List<Path> cp = new ArrayList<>();
        cp.add(hostJar);
        cp.addAll(KtsHostJar.kotlinClasspath(kotlinHome));

        List<String> cmd = new ArrayList<>();
        cmd.add(JdkFingerprint.java(JavaHomes.runningJavaHome()).toString());
        cmd.add(HostTemp.jvmFlag());
        cmd.addAll(UserHome.flags(env));
        cmd.add("-cp");
        cmd.add(Classpaths.join(cp));
        cmd.add("cc.jumpkick.kts.JkKtsHostKt");
        cmd = withPlannedHeap(cmd, plannedHeapFlag(LearnedHeaps.engine(), heapKey()));

        ProcessBuilder pb = ChildEnv.replace(new ProcessBuilder(cmd), env);
        JavaHomes.underJdk(pb, JavaHomes.runningJavaHome());
        Path cacheDir = compiledScriptCache();
        Files.createDirectories(cacheDir);
        ChildEnv.put(pb, "JK_KTS_CACHE", cacheDir.toString());
        return pb;
    }

    /**
     * {@code -Xmx} for {@code key}: the learned peak when one is stored, otherwise {@link
     * #FIRST_HEAP_BYTES}.
     */
    static String plannedHeapFlag(LearnedHeaps heaps, HeapScope.Key key) {
        long bytes = heaps.choose(key.project(), key.module(), key.kind(), key.jdk(), FIRST_HEAP_BYTES);
        long mib = Math.max(1, bytes / (1024L * 1024L));
        return "-Xmx" + mib + "m";
    }

    /** Insert a jk-planned heap and {@code ExitOnOutOfMemoryError} after the java binary. */
    static List<String> withPlannedHeap(List<String> command, String flag) {
        JvmOptions.notePlannedHeap(flag);
        List<String> out = new ArrayList<>(command.size() + 2);
        out.add(command.get(0));
        out.add(flag);
        out.add("-XX:+ExitOnOutOfMemoryError");
        if (command.size() > 1) out.addAll(command.subList(1, command.size()));
        return out;
    }

    /** The key the host's GC log is filed under. The project is the state dir, stable per machine. */
    static HeapScope.Key heapKey() {
        return new HeapScope.Key(
                JkDirs.state(),
                HEAP_MODULE,
                HeapScope.KTS_HOST,
                Runtime.version().feature());
    }

    private static KtsSession start(
            Path script, Map<String, String> env, Map<String, String> steady, BooleanSupplier cancelled)
            throws IOException, InterruptedException {
        // Not registered for request cancel: this host outlives the build that started it and is
        // reused by later builds. The idle reaper and the shutdown hook own it. It is still contained.
        // The scope is what files the host's peak when it exits, so the next start is learned.
        return HeapScope.fork(heapKey(), () -> startBound(script, env, steady, cancelled));
    }

    private static KtsSession startBound(
            Path script, Map<String, String> env, Map<String, String> steady, BooleanSupplier cancelled)
            throws IOException, InterruptedException {
        AtomicReference<@Nullable KtsSession> started = new AtomicReference<>();
        WorkerCommands commands = WorkerCommands.open();
        ProcessBuilder pb = hostProcess(env);
        commands.attach(pb);
        Process p;
        try {
            p = JobWorkers.startResident(pb, new LeaseResident(LEASE_NAME, () -> yieldLease(started)));
        } catch (IOException | RuntimeException e) {
            commands.close();
            throw e;
        }
        PluginProcess.closeStdin(p);
        try {
            registerShutdownHook();
            HostPressure.register(LEASE_NAME, KtsSession::shedIdle);
            KtsSession session = new KtsSession(p, commands, steady);
            started.set(session);
            String ready = session.awaitReady(script, cancelled);
            // The host connects before it says READY, so the connection is already waiting.
            if (!"READY".equals(ready) || !commands.connect(START_TIMEOUT)) {
                String said = ready == null
                        ? " within " + START_TIMEOUT.toSeconds() + " s"
                        : EOF.equals(ready) || "READY".equals(ready) ? "" : " (said: " + ready + ")";
                String errors = session.errors.text();
                throw new IllegalStateException("[java.build] logic: the .kts host did not start" + said
                        + (errors.isEmpty() ? "" : ":\n" + errors));
            }
            // Idle reaper of the shared .kts host; reads no session.
            session.reaper =
                    Thread.ofPlatform().daemon().name("jk-kts-host-reaper").start(() -> reap(session));
            return session;
        } catch (Throwable t) {
            Processes.killTree(p);
            commands.close();
            throw t;
        }
    }

    /** The starting host's first line, null after {@link #START_TIMEOUT}; {@link Cancelled} with the build. */
    private @Nullable String awaitReady(Path script, BooleanSupplier cancelled) throws InterruptedException {
        long deadline = CLOCK.nanos() + START_TIMEOUT.toNanos();
        while (true) {
            String line = replies.poll(CANCEL_POLL.toMillis(), TimeUnit.MILLISECONDS);
            if (line != null || CLOCK.nanos() - deadline >= 0) return line;
            if (cancelled.getAsBoolean()) throw new Cancelled(script);
        }
    }

    /**
     * Shut {@code session} down once it has been idle for the timeout. Sleeps until the earliest
     * moment that could be true and re-checks: a script that ran in between moves the deadline.
     * Taking {@link #LOCK} means a script in flight is waited for, never cut off. A session ended
     * by someone else — the shutdown hook, a dead host — interrupts the sleep so the thread leaves
     * with the host rather than at the timeout.
     */
    private static void reap(KtsSession session) {
        while (true) {
            long wait;
            long idleTimeoutNanos = TimeUnit.MILLISECONDS.toNanos(WarmLinger.millis());
            LOCK.lock();
            try {
                if (current != session) return; // replaced or shut down by someone else
                if (!session.process.isAlive()) {
                    current = null;
                    return;
                }
                long idle = CLOCK.nanos() - session.lastUsedNanos;
                if (idle >= idleTimeoutNanos) {
                    current = null;
                    session.exit();
                    return;
                }
                wait = idleTimeoutNanos - idle;
            } finally {
                LOCK.unlock();
            }
            try {
                Thread.sleep(Duration.ofNanos(wait));
            } catch (InterruptedException e) {
                return;
            }
        }
    }

    /**
     * The host is short of memory: end the host when it has been idle at least {@code minIdle}. One
     * with a script in flight is not idle, and is not waited for.
     */
    static int shedIdle(Duration minIdle) {
        if (!LOCK.tryLock()) return 0;
        try {
            KtsSession session = current;
            if (session == null || CLOCK.nanos() - session.lastUsedNanos < minIdle.toNanos()) return 0;
            current = null;
            session.exit();
            return 1;
        } finally {
            LOCK.unlock();
        }
    }

    /**
     * The lease ledger needs this host's memory for a waiting fork. Taking {@link #LOCK} lets a
     * script in flight finish first; the next script starts a fresh host.
     */
    private static void yieldLease(AtomicReference<@Nullable KtsSession> started) {
        LOCK.lock();
        try {
            KtsSession session = started.get();
            if (session == null || current != session) return;
            current = null;
            session.exit();
        } finally {
            LOCK.unlock();
        }
    }

    /** Wake the reaper to find the session ended; it leaves instead of sleeping out the timeout. */
    private void dismissReaper() {
        Thread t = reaper;
        if (t != null && t != Thread.currentThread()) t.interrupt();
    }

    /**
     * The child outlives any single script, so nothing else would reap it if the engine exits
     * before the idle timeout — a stopped engine would leave a JVM holding the compiler open.
     */
    private static void registerShutdownHook() {
        if (hookRegistered) return;
        hookRegistered = true;
        // Shutdown hook; reads no session.
        Runtime.getRuntime().addShutdownHook(new Thread(KtsSession::shutdown, "jk-kts-host-shutdown"));
    }

    /**
     * Where compiled scripts live. Under the cache tier, not the store: a compiled script is
     * derived from a source file that is still on disk, so losing it costs one recompile.
     */
    static Path compiledScriptCache() {
        return CacheTree.KTS.under(JkDirs.cache());
    }

    /**
     * The script was cancelled with the build that ran it. Carries the jk prefix so the build-logic
     * step reports it as it is, not as a script failure.
     */
    static final class Cancelled extends RuntimeException {
        Cancelled(Path script) {
            super("[java.build] logic: " + script.getFileName() + " cancelled with its build");
        }
    }

    /** The host answered {@code BUSY}: another script was in flight when the request reached it. */
    private static final class Refused extends Exception {
        Refused(String detail) {
            super(detail);
        }
    }

    /** The child exited rather than replying. Carries whatever it said on the way out. */
    private static final class SessionDied extends Exception {
        private final String tail;

        SessionDied(String tail) {
            super(tail);
            this.tail = tail == null ? "" : tail;
        }

        String tail() {
            return tail;
        }
    }
}
