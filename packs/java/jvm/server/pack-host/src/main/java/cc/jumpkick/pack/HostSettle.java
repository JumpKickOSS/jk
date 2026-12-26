// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.time.Clock;
import cc.jumpkick.java.compiler.ZincJavaCompiler;
import cc.jumpkick.run.JkThreads;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.concurrent.atomic.AtomicLong;
import java.util.function.BooleanSupplier;
import java.util.function.IntSupplier;

/**
 * The pack host's settle: a collection (and, before a test run, the compiler's resident state
 * dropped) with no compile or other tool run in flight, so the processes a test run or a plugin
 * step starts run beside this JVM's live state rather than a compile's garbage; and the counts of
 * the executions in flight ({@link PackWorkerMain}) it reads.
 */
final class HostSettle {

    private HostSettle() {}

    /** Executions other than test runs in flight in this JVM, whichever pool sent them. */
    private static final AtomicInteger TOOLS_RUNNING = new AtomicInteger();

    /** Whether this JVM compiles (it serves the javac pool): jk-java, or the split's javac worker. */
    static volatile boolean compilesHere;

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
     * Counts an execution of {@code op} in: it waits for a settle in progress ({@link #SETTLE}), so
     * no compile, tool run, test run or plugin step starts between a settle's check and its work.
     */
    static void begin(String op) {
        synchronized (SETTLE) {
            if (!forks(op)) {
                TOOLS_RUNNING.incrementAndGet();
            } else {
                FORKING.incrementAndGet();
                if ("test".equals(op)) TESTS_RUNNING.incrementAndGet();
            }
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

    /**
     * worker/trim: the compiler's resident state dropped when {@code idle} holds and no compile or
     * other tool run is in flight in this JVM (whichever pool sent it), under {@link #SETTLE} so
     * none starts while it is dropped; then a collection. The trim jkd sends when the run that used
     * the worker ended ({@code runEnded}) does neither while anything runs here: another job's
     * compile, tool run, test run or plugin step.
     */
    static void trim(boolean runEnded, BooleanSupplier idle) {
        if (runEnded) {
            ifNothingRuns(idle, () -> {
                ZincJavaCompiler.trimResident();
                System.gc();
            });
            return;
        }
        synchronized (SETTLE) {
            if (idle.getAsBoolean() && TOOLS_RUNNING.get() == 0) ZincJavaCompiler.trimResident();
        }
        System.gc();
    }

    /**
     * worker/trim when memory is wanted (jkd's ledger is short of the room this JVM holds, the
     * processes an execution here is about to start would pass the budget, or the machine is under
     * memory pressure): every idle processor loader closes, with its plugins' classes and compiled
     * code and what they keep of their last compile ({@link ZincJavaCompiler#releaseIdleProcessors}:
     * a loader a compile holds is not idle, so this is safe beside running compiles), what
     * {@link #trim} drops when {@code idle} holds and no compile or other tool runs, then a
     * collection, counted as the settle's so a test run starting now does not collect again. An
     * idle or run-ended trim keeps the loaders warm for the next edit; closing them costs it its
     * plugins' load and JIT again, a trade made only when memory is wanted. How many loaders
     * closed.
     */
    static int giveBack(BooleanSupplier idle) {
        int closed = ZincJavaCompiler.releaseIdleProcessors();
        synchronized (SETTLE) {
            if (compilesHere && idle.getAsBoolean() && TOOLS_RUNNING.get() == 0) ZincJavaCompiler.trimResident();
            System.gc();
            SETTLED.set(Clock.SYSTEM.nanos());
        }
        Log.info("pack-host: memory is wanted: closed " + closed + " idle annotation processor loaders");
        return closed;
    }

    /**
     * {@code work} under {@link #SETTLE} when {@code quiet} holds and nothing runs in this JVM (no
     * compile or other tool run, no test run, no plugin step): none starts while it runs. Whether
     * it ran.
     */
    static boolean ifNothingRuns(BooleanSupplier quiet, Runnable work) {
        synchronized (SETTLE) {
            if (TOOLS_RUNNING.get() != 0 || FORKING.get() != 0 || !quiet.getAsBoolean()) return false;
            work.run();
            return true;
        }
    }

    /**
     * What the settle (the idle compiler's, {@link CompilerSettle}) also gives back, each answering
     * how much it dropped: the state of the workspaces the host served least recently ({@link
     * Workspaces#evict}).
     */
    private static final List<IntSupplier> SETTLE_DROPS = new CopyOnWriteArrayList<>();

    /** Adds {@code drop} to what the settle gives back. */
    static void onSettle(IntSupplier drop) {
        SETTLE_DROPS.add(drop);
    }

    /** Runs what {@link #onSettle} added; how much they dropped. */
    static int settleDrops() {
        int n = 0;
        for (IntSupplier d : SETTLE_DROPS) n += d.getAsInt();
        return n;
    }

    /** Whether {@code op} only waits on the processes it starts (no compile, no work of its own in this heap). */
    static boolean forks(String op) {
        return "test".equals(op)
                || PluginFork.OP.equals(op)
                || KeyProbes.OP.equals(op)
                || PluginFork.OP_PACKAGE.equals(op);
    }
}
