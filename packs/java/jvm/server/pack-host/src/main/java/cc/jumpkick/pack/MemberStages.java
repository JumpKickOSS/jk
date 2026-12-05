// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.run.JkThreads;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.Semaphore;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * The members' stages after their solves ({@link Resolutions.Staged}: their tools pinned, their
 * classpaths listed), each started as its member's graph is solved and run beside the next
 * members' solves, at most {@value #AT_ONCE} at a time; {@link #join} answers each in member order.
 * One member after another, every tool closure of a workspace (a Groovy compiler here, Kotlin's
 * there, a test engine) waited for the one before it, and the last members' tools were the
 * resolve's last seconds.
 *
 * <p>Closing cancels a stage still running and gives it {@link #CANCEL_GRACE_MS} to stop, so none
 * outlives the request that started it.
 */
final class MemberStages implements AutoCloseable {

    /**
     * Members' stages running at once: each holds its member's lock and fetches through the same
     * per-host limits as the solve beside it, so this bounds memory, not the network.
     */
    static final int AT_ONCE = 4;

    /** How long {@link #close} gives a cancelled stage to stop. */
    static final long CANCEL_GRACE_MS = 5_000;

    private final Semaphore running = new Semaphore(AT_ONCE);
    private final List<Started> started = new ArrayList<>();

    /** A stage submitted, and whether its body began (or a cancel took its place). */
    private record Started(Future<Resolutions.Resolved> future, AtomicBoolean claimed) {}

    /** Start {@code stage} once fewer than {@value #AT_ONCE} run; its answer is {@link #join}'s. */
    Future<Resolutions.Resolved> start(Resolutions.Staged stage) throws InterruptedException {
        running.acquire();
        AtomicBoolean claimed = new AtomicBoolean();
        Future<Resolutions.Resolved> future;
        try {
            // A platform thread: the stage solves tool closures (PubGrub) as well as waiting on them.
            future = JkThreads.platform().submit(() -> {
                if (!claimed.compareAndSet(false, true)) throw new InterruptedException("cancelled before it ran");
                try {
                    return stage.finish();
                } finally {
                    running.release();
                }
            });
        } catch (RuntimeException e) {
            running.release();
            throw e;
        }
        started.add(new Started(future, claimed));
        return future;
    }

    /**
     * What a stage threw, as the call on the resolving thread would have thrown it: the member's
     * error. An {@link Error} is thrown on.
     */
    static Exception failure(ExecutionException e) {
        Throwable cause = e.getCause();
        if (cause instanceof Exception ex) return ex;
        if (cause instanceof Error err) throw err;
        return e;
    }

    /** Cancel every stage still running and wait (a bounded while) for them to stop. */
    @Override
    public void close() {
        boolean any = false;
        for (Started s : started) {
            if (s.future().isDone()) continue;
            any = true;
            // A stage cancelled before it began never reaches its finally: give its permit back here.
            if (s.claimed().compareAndSet(false, true)) running.release();
            s.future().cancel(true);
        }
        if (!any) return;
        boolean interrupted = Thread.interrupted();
        try {
            if (running.tryAcquire(AT_ONCE, CANCEL_GRACE_MS, TimeUnit.MILLISECONDS)) running.release(AT_ONCE);
        } catch (InterruptedException e) {
            interrupted = true;
        }
        if (interrupted) Thread.currentThread().interrupt();
    }
}
