// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.lock.ToolEntry;
import cc.jumpkick.run.JkThreads;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import org.jspecify.annotations.Nullable;

/**
 * The compilers' closures of a resolve, started ahead of their members' turns. A Kotlin or Scala
 * compiler's version is known before its member's graph is solved (the lock's tool versions), so
 * one thread walks the members in order as the request starts and resolves each such closure
 * while the members' graphs are solved; the member's own pinning ({@link CompilerPins}) then takes
 * the answer. Each closure is resolved once, by whichever asks first, and the other waits for it:
 * the rows are what the member's own resolve gives, since it is the same call. Kotlin's compiler
 * is one jar of about 60 MB, which took the last 3–4 s of a cold resolve when it waited for its
 * member's turn.
 *
 * <p>One closure at a time on the walker: a closure the walker has not reached is resolved by its
 * member. Closing stops the walker (a bounded wait), so nothing outlives the request.
 */
final class CompilerWarm implements AutoCloseable {

    /** No walker: every closure is resolved by its member, as it asks. */
    static final CompilerWarm OFF = new CompilerWarm();

    /** How long {@link #close} gives the walker to stop. */
    static final long STOP_GRACE_MS = 5_000;

    /** One closure, as {@link CompilerPins} resolves it: null when it is not pinned. */
    @FunctionalInterface
    interface Closure {
        @Nullable
        List<ToolEntry> resolve() throws InterruptedException;
    }

    /** The walk over a request's members, given the warm to start closures on. */
    @FunctionalInterface
    interface Walk {
        void members(CompilerWarm warm) throws InterruptedException;
    }

    private final ConcurrentHashMap<String, CompletableFuture<Optional<List<ToolEntry>>>> closures =
            new ConcurrentHashMap<>();
    private final CountDownLatch stopped = new CountDownLatch(1);
    /** The walker's start, claimed by its body or by a close that reached it first. */
    private final AtomicBoolean claimed = new AtomicBoolean();

    private @Nullable Future<?> walker;

    private CompilerWarm() {}

    /** A warm whose walker, on a platform thread of its own, runs {@code walk}. */
    static CompilerWarm walking(Walk walk) {
        CompilerWarm warm = new CompilerWarm();
        warm.walker = JkThreads.platform().submit(() -> {
            if (!warm.claimed.compareAndSet(false, true)) return null;
            try {
                walk.members(warm);
            } catch (InterruptedException e) {
                // Stopped: the members resolve what is left themselves.
            } finally {
                warm.stopped.countDown();
            }
            return null;
        });
        return warm;
    }

    /**
     * Member {@code member}'s closure of {@code compiler}: the answer another asker already
     * started, waited for, else {@code resolve}'s, which a later asker then waits for.
     */
    @Nullable
    List<ToolEntry> closure(String member, CompilerPins.Compiler compiler, Closure resolve)
            throws InterruptedException {
        if (this == OFF) return resolve.resolve();
        String key = member + "\0" + compiler.root() + "\0" + compiler.withSpecs();
        CompletableFuture<Optional<List<ToolEntry>>> mine = new CompletableFuture<>();
        CompletableFuture<Optional<List<ToolEntry>>> theirs = closures.putIfAbsent(key, mine);
        if (theirs == null) {
            try {
                List<ToolEntry> rows = resolve.resolve();
                mine.complete(Optional.ofNullable(rows));
                return rows;
            } catch (InterruptedException | RuntimeException | Error e) {
                mine.completeExceptionally(e);
                throw e;
            }
        }
        try {
            return theirs.get().orElse(null);
        } catch (ExecutionException e) {
            // The walker was stopped while it resolved this one: the member resolves it itself.
            if (e.getCause() instanceof InterruptedException) return resolve.resolve();
            if (e.getCause() instanceof RuntimeException re) throw re;
            if (e.getCause() instanceof Error err) throw err;
            throw new IllegalStateException(e.getCause());
        }
    }

    /** Stop the walker, if it still walks, and give it a bounded while to stop. */
    @Override
    public void close() {
        Future<?> w = walker;
        if (w == null || w.isDone()) return;
        w.cancel(true);
        // Never started: nothing to wait for.
        if (claimed.compareAndSet(false, true)) return;
        boolean interrupted = Thread.interrupted();
        try {
            stopped.await(STOP_GRACE_MS, TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            interrupted = true;
        }
        if (interrupted) Thread.currentThread().interrupt();
    }
}
