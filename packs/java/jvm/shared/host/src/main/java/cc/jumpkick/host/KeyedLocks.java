// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.host;

import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.concurrent.locks.ReentrantLock;
import java.util.function.BooleanSupplier;
import org.jspecify.annotations.Nullable;

/**
 * One reentrant lock per key, kept only while someone holds or waits for it: the entry is created
 * by the first taker and removed when the last one lets go. A {@code computeIfAbsent(key, new
 * Object())} map does the same job and keeps one entry for every key the process ever locked, which
 * in a resident engine is every path it has served for days.
 *
 * <pre>{@code
 * try (KeyedLocks.Held held = LOCKS.hold(root)) {
 *     ...
 * }
 * }</pre>
 *
 * @param <K> the lock key, compared by {@link Object#equals}
 */
public final class KeyedLocks<K> {

    /** A lock and how many threads hold or wait for it; guarded by the map's per-key compute. */
    private static final class Entry {
        final ReentrantLock lock = new ReentrantLock();
        int users;
    }

    private final ConcurrentHashMap<K, Entry> entries = new ConcurrentHashMap<>();

    /** A held key; the first close releases the lock, and a second close does nothing. */
    public interface Held extends AutoCloseable {
        @Override
        void close();
    }

    /** Take {@code key}'s lock, waiting as long as it takes. */
    public Held hold(K key) {
        Entry e = join(key);
        e.lock.lock();
        return held(key, e);
    }

    /** As {@link #hold}, giving up the wait when the thread is interrupted. */
    public Held holdInterruptibly(K key) throws InterruptedException {
        Entry e = join(key);
        try {
            e.lock.lockInterruptibly();
        } catch (InterruptedException interrupted) {
            leave(key);
            throw interrupted;
        }
        return held(key, e);
    }

    /** How often {@link #holdUnless} asks whether to give up. */
    private static final long GIVE_UP_POLL_MILLIS = 50;

    /** As {@link #hold}, null when {@code giveUp} says so before the lock is free: a cancelled wait. */
    public @Nullable Held holdUnless(K key, BooleanSupplier giveUp) throws InterruptedException {
        Entry e = join(key);
        boolean locked = false;
        try {
            while (!(locked = e.lock.tryLock(GIVE_UP_POLL_MILLIS, TimeUnit.MILLISECONDS))) {
                if (giveUp.getAsBoolean()) return null;
            }
            return held(key, e);
        } finally {
            if (!locked) leave(key);
        }
    }

    /** Whether this thread holds {@code key}'s lock: a reentrant caller already inside it. */
    public boolean heldByCurrentThread(K key) {
        Entry e = entries.get(key);
        return e != null && e.lock.isHeldByCurrentThread();
    }

    /** How many keys are held or waited for right now. */
    public int size() {
        return entries.size();
    }

    private Entry join(K key) {
        return entries.compute(key, (k, e) -> {
            Entry out = e == null ? new Entry() : e;
            out.users++;
            return out;
        });
    }

    /**
     * A second release would unlock a hold this thread took again, or count a user out twice and
     * drop the entry while another thread still waits on its lock.
     */
    private Held held(K key, Entry e) {
        AtomicBoolean open = new AtomicBoolean(true);
        return () -> {
            if (!open.compareAndSet(true, false)) return;
            e.lock.unlock();
            leave(key);
        };
    }

    private void leave(K key) {
        entries.computeIfPresent(key, (k, e) -> --e.users == 0 ? null : e);
    }
}
