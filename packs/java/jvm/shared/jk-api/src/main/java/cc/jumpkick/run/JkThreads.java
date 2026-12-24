// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.run;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.ForkJoinPool;
import java.util.concurrent.ForkJoinWorkerThread;
import java.util.concurrent.ThreadFactory;
import java.util.concurrent.atomic.AtomicInteger;
import org.jspecify.annotations.Nullable;

/**
 * Shared lazy executors, {@link #cpu()} (bounded FJP, max(8, cores)) and {@link #platform()} (a
 * platform thread per task), and a pool of its own for a fan-out of a given width, {@link #atMost}.
 * Each is wrapped once in {@link ContextPropagatingExecutorService}.
 *
 * <p>No thread here, and none jk starts itself, is virtual. A virtual thread that loads or
 * initializes a class keeps its carrier while it waits for another thread to finish doing so. A
 * platform thread loading that class takes monitors every thread shares (the JDK registers each
 * opened jar and file channel in one list), and on JDK 25 waits for one without a timeout: when the
 * monitor is handed to a virtual thread that has no carrier left to run on, nothing in the process
 * moves again. Any code may be the first to need a class, so waiting is no safer than computing.
 *
 * <p>Planning, hashing, packaging, a module's build and anything else that computes runs on {@link
 * #cpu()}; what waits, on the network, a process or other tasks, on {@link #platform()}, or on
 * {@link #atMost} when its caller has no bound of its own on how many wait at once. A shutdown hook,
 * registered on first use, stops the shared pools; Ctrl-C {@code halt} kills them.
 */
public final class JkThreads {

    /**
     * Parallelism for the CPU pool: the machine's cores with a floor of 8. The floor keeps small
     * hosts responsive: CPU steps mostly wait on forked JVMs, and how many of those run is the
     * worker lease ledger, not this pool. Those waits are {@link #blockManaged} blocks, so a step
     * waiting on its fork lets the pool start a thread for the steps queued behind it.
     */
    public static final int CPU_THREADS = Math.max(Runtime.getRuntime().availableProcessors(), 8);

    /** The real pools; {@link #cpu}/{@link #platform} hold their context-propagating wrappers. */
    private static volatile @Nullable ExecutorService cpuReal;

    private static volatile @Nullable ExecutorService platformReal;
    private static volatile @Nullable ExecutorService platform;
    private static volatile @Nullable ExecutorService cpu;
    private static final Object LOCK = new Object();

    private JkThreads() {}

    /** Bounded CPU-bound pool. Threads are daemon, named {@code jk-cpu-N}. */
    public static ExecutorService cpu() {
        ExecutorService local = cpu;
        if (local != null) return local;
        synchronized (LOCK) {
            if (cpu == null) {
                cpuReal = newCpuPool();
                cpu = new ContextPropagatingExecutorService(cpuReal);
                registerShutdownHook();
            }
            return cpu;
        }
    }

    /**
     * True when every thread of {@link #cpu()} is busy, so a task submitted now queues until one
     * finishes or blocks in a way the pool compensates for. False before the pool exists.
     */
    public static boolean cpuSaturated() {
        return cpuReal instanceof ForkJoinPool pool && pool.getActiveThreadCount() >= pool.getParallelism();
    }

    /** A wait {@link #blockManaged} runs once. */
    @FunctionalInterface
    public interface Wait {
        void await() throws InterruptedException;
    }

    /**
     * Run {@code wait} once as a {@link ForkJoinPool#managedBlock}: a {@link #cpu()} thread that
     * waits so lets the pool start another for the tasks queued behind it, which a latch, a join, a
     * monitor wait or a pipe read does not. Off the pool it just runs {@code wait}.
     */
    public static void blockManaged(Wait wait) throws InterruptedException {
        ForkJoinPool.managedBlock(new ForkJoinPool.ManagedBlocker() {
            private boolean done;

            @Override
            public boolean block() throws InterruptedException {
                wait.await();
                done = true;
                return true;
            }

            @Override
            public boolean isReleasable() {
                return done;
            }
        });
    }

    /** {@code monitor.wait(millis)}, whose monitor the caller holds, as a {@link #blockManaged} block. */
    public static void waitManaged(Object monitor, long millis) throws InterruptedException {
        blockManaged(() -> monitor.wait(millis));
    }

    /**
     * A platform thread per task, daemon, named {@code jk-run-N}: for a body that waits for long
     * stretches — a request to a repository, a module's build waiting on its steps, a step waiting on
     * a tool. Unbounded, so a body may wait on another body here without starving it; the caller
     * bounds how many it submits, or takes {@link #atMost}.
     */
    public static ExecutorService platform() {
        ExecutorService local = platform;
        if (local != null) return local;
        synchronized (LOCK) {
            if (platform == null) {
                platformReal = Executors.newThreadPerTaskExecutor(
                        Thread.ofPlatform().daemon().name("jk-run-", 0).factory());
                platform = new ContextPropagatingExecutorService(platformReal);
                registerShutdownHook();
            }
            return platform;
        }
    }

    /**
     * A pool of its own for one fan-out: at most {@code threads} daemon platform threads, named {@code
     * jk-fan-N}, started as tasks arrive, the tasks past them queued without a thread each. The caller
     * shuts it down once it has submitted; what is queued still runs, and the threads end with it. A
     * task may not wait for one of the same pool that has not started, which may be queued behind it.
     */
    public static ExecutorService atMost(int threads) {
        ThreadFactory factory = Thread.ofPlatform().daemon().name("jk-fan-", 0).factory();
        return new ContextPropagatingExecutorService(Executors.newFixedThreadPool(threads, factory));
    }

    private static ExecutorService newCpuPool() {
        AtomicInteger counter = new AtomicInteger();
        ForkJoinPool.ForkJoinWorkerThreadFactory factory = pool -> {
            ForkJoinWorkerThread t = ForkJoinPool.defaultForkJoinWorkerThreadFactory.newThread(pool);
            t.setName("jk-cpu-" + counter.getAndIncrement());
            t.setDaemon(true);
            return t;
        };
        return new ForkJoinPool(CPU_THREADS, factory, null, /* asyncMode= */ false);
    }

    private static volatile boolean hookRegistered = false;

    private static void registerShutdownHook() {
        if (hookRegistered) return;
        hookRegistered = true;
        Runtime.getRuntime().addShutdownHook(new Thread(JkThreads::shutdown, "jk-threads-shutdown"));
    }

    private static void shutdown() {
        // Best-effort: the pools' daemon threads die with the JVM,
        // but politely shutting down lets in-flight tasks unblock first.
        ExecutorService localCpu = cpuReal;
        if (localCpu != null) localCpu.shutdown();
        ExecutorService localPlatform = platformReal;
        if (localPlatform != null) localPlatform.shutdown();
    }
}
