// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.config.Request;
import cc.jumpkick.host.ChildEnv;
import cc.jumpkick.host.Log;
import cc.jumpkick.run.StepScope;
import java.io.IOException;
import java.io.InterruptedIOException;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Starts worker {@link Process}es (plugin, test and compiler JVMs) under the engine's memory leases
 * and containment.
 */
public final class JobWorkers {

    private JobWorkers() {}

    /**
     * Request id this thread's forks belong to, or {@code null} when no job scope is bound
     * (one-shot tests, probes, a synchronous read).
     */
    public static @Nullable Long currentRequestId() {
        Request r = Request.current();
        return r == null || r.id() == 0 ? null : r.id();
    }

    /**
     * {@link ProcessBuilder#start()} under a lease, then {@link WorkerContainment#contain}.
     */
    public static Process start(ProcessBuilder pb) throws IOException {
        return start(pb, WorkerLeases.engine());
    }

    /** As {@link #start(ProcessBuilder)}, taking the lease from {@code leases}. */
    public static Process start(ProcessBuilder pb, WorkerLeases.Ledger leases) throws IOException {
        return start(pb, leases, LearnedHeaps.engine());
    }

    /** As {@link #start(ProcessBuilder, WorkerLeases.Ledger)}, recording peaks on {@code heaps}. */
    public static Process start(ProcessBuilder pb, WorkerLeases.Ledger leases, LearnedHeaps heaps) throws IOException {
        return launch(pb, currentRequestId(), null, leases, JvmOptions.HeapChoice.inspect(pb.command()), heaps);
    }

    /**
     * As {@link #start}, its lease charged to no request: the AOT trainer outlives the request that
     * spawned it.
     */
    public static Process startDetached(ProcessBuilder pb) throws IOException {
        return launch(
                pb,
                null,
                null,
                WorkerLeases.engine(),
                JvmOptions.HeapChoice.inspect(pb.command()),
                LearnedHeaps.engine());
    }

    /**
     * As {@link #startDetached} for a helper that stays up between requests (the build-script
     * host). Its lease takes no CPU slot, and {@code resident} is asked to exit when the head of the
     * lease queue needs the memory.
     */
    public static Process startResident(ProcessBuilder pb, LeaseResident resident) throws IOException {
        return launch(
                pb,
                null,
                resident,
                WorkerLeases.engine(),
                JvmOptions.HeapChoice.inspect(pb.command()),
                LearnedHeaps.engine());
    }

    private static Process launch(
            ProcessBuilder pb,
            @Nullable Long request,
            @Nullable LeaseResident resident,
            WorkerLeases.Ledger leases,
            JvmOptions.HeapChoice choice,
            LearnedHeaps heaps)
            throws IOException {
        JvmOptions.HeapChoice priced = priced(choice, heaps);
        WorkerLeases.Grant grant;
        try {
            grant = resident != null
                    ? leases.acquireResident(pb.command(), priced, resident)
                    : leases.acquire(pb.command(), request, priced);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new InterruptedIOException("cancelled while waiting for memory");
        } catch (WorkerLeases.LeaseRefused e) {
            Log.warn("jk engine: " + e.getMessage());
            throw new IOException(e.getMessage(), e);
        }
        List<String> sized = launchCommand(pb.command(), grant);
        if (sized != pb.command() && grant.clamped()) {
            Log.info("jk engine: lowered -Xmx to " + WorkerLeases.format(grant.xmxBytes()) + " so the worker fits the "
                    + WorkerLeases.format(leases.capacityBytes()) + " budget");
        } else if (grant.userPinned() && grant.overBudget()) {
            String pin = choice.label().isEmpty() ? "heap" : choice.label();
            Log.info("jk engine: leaving pinned " + pin + " unchanged; leasing the whole "
                    + WorkerLeases.format(leases.capacityBytes()) + " budget");
        }
        WorkerGc.Watch gc = WorkerGc.watch(sized, choice, heaps);
        List<String> command = gc.command();
        if (command != pb.command()) pb.command(command);
        // Listed before it starts, so no startup-cache sweep sees the cache mapped and unlisted.
        grant.maps(StartupCaches.mapping(command));
        Process started;
        try {
            started = ChildEnv.start(pb);
        } catch (IOException | RuntimeException e) {
            grant.close();
            gc.finish();
            throw e;
        }
        ExecutionSpeed.child(started);
        // Released when the process is gone, including a crash or a kill. onExit runs if it has
        // already exited. The GC log is read after the process has flushed it, and a caller's wait
        // returns once this is done.
        Process process = new SettledProcess(started, started.onExit().whenComplete((code, error) -> {
            grant.close();
            gc.finish();
        }));
        String what = resident != null ? resident.name() : WorkerRss.describe(command);
        if (what.equals(WorkerRss.TEST_JVM)) TestJvmFlags.note(command);
        WorkerContainment.contain(process);
        grant.watch(process.pid(), what, StepScope.current());
        gc.observe(process);
        return process;
    }

    /**
     * {@code choice} priced at what the worker this thread forks is expected to hold ({@link
     * LearnedHeaps#price}); unchanged with no {@link HeapScope} key or inside {@link
     * HeapScope#fullLease}.
     */
    static JvmOptions.HeapChoice priced(JvmOptions.HeapChoice choice, @Nullable LearnedHeaps heaps) {
        HeapScope.Key key = HeapScope.get();
        if (key == null || heaps == null || HeapScope.fullLease()) return choice;
        return choice.priced(heaps.price(key));
    }

    /**
     * The command {@code launch} execs. A planned heap that does not fit is lowered, and a
     * native-image builder that names no heap is given the one it was leased; a user pin is
     * returned unchanged.
     */
    static List<String> launchCommand(List<String> command, WorkerLeases.Grant grant) {
        if (grant.userPinned() || !grant.jvm()) return command;
        boolean unsizedBuilder = HeapFlags.nativeImageCommand(command) && HeapFlags.parseXmx(command) <= 0;
        if (grant.clamped() || unsizedBuilder) return HeapFlags.rewriteHeap(command, grant.xmxBytes());
        return command;
    }
}
