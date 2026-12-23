// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.lock;

import cc.jumpkick.run.ContextPropagator;
import org.jspecify.annotations.Nullable;

/** The lock a run was handed: what the guard's rules read as the workspace's, on any of its threads. */
public final class HeldLock {

    private static final ScopedValue<Lockfile> HELD = ScopedValue.newInstance();

    static {
        ContextPropagator.carry(HELD);
    }

    private HeldLock() {}

    /** A body run with a lock held. */
    @FunctionalInterface
    public interface Body<T> {
        T run() throws Exception;
    }

    /** {@code body}'s result, {@link #get} answering {@code lock} within it. */
    public static <T> T holding(Lockfile lock, Body<T> body) throws Exception {
        return ScopedValue.where(HELD, lock).call(body::run);
    }

    /** The lock held, or null outside {@link #holding}. */
    public static @Nullable Lockfile get() {
        return ContextPropagator.get(HELD);
    }
}
