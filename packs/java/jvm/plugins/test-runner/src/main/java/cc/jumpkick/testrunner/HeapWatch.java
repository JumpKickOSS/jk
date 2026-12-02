// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.testrunner;

import com.sun.management.GarbageCollectionNotificationInfo;
import java.lang.management.GarbageCollectorMXBean;
import java.lang.management.ManagementFactory;
import java.lang.management.MemoryPoolMXBean;
import java.lang.management.MemoryType;
import java.lang.management.MemoryUsage;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;
import java.util.concurrent.atomic.AtomicLong;
import javax.management.NotificationEmitter;
import javax.management.NotificationListener;
import javax.management.openmbean.CompositeData;

/**
 * What this test JVM's heap held at its fullest: the most the heap pools held when a collection
 * started ({@link #fullest}), the most a collection left in them ({@link #live}: an upper bound on
 * what the tests kept reachable) and the most the collector had committed ({@link #committed}),
 * read from the collector's own notifications, with what the heap holds when it is asked counted
 * too (a short life may end before any collection). The pack sizes the next run's heap from the
 * fullest, as jk's engine read it from the collector's log: a ceiling above everything the heap
 * ever held cannot run the same work out of memory.
 */
final class HeapWatch {

    private static final AtomicLong FULLEST = new AtomicLong();
    private static final AtomicLong LIVE = new AtomicLong();
    private static final AtomicLong COMMITTED = new AtomicLong();
    private static volatile boolean started;

    private HeapWatch() {}

    /** Start listening to the collectors; idempotent, and silent where the JVM offers no notifications. */
    static synchronized void start() {
        if (started) return;
        started = true;
        try {
            Set<String> heap = new HashSet<>();
            for (MemoryPoolMXBean p : ManagementFactory.getMemoryPoolMXBeans()) {
                if (p.getType() == MemoryType.HEAP) heap.add(p.getName());
            }
            NotificationListener listener = (n, handback) -> {
                if (!GarbageCollectionNotificationInfo.GARBAGE_COLLECTION_NOTIFICATION.equals(n.getType())) return;
                if (!(n.getUserData() instanceof CompositeData cd)) return;
                var info = GarbageCollectionNotificationInfo.from(cd).getGcInfo();
                record(heap, info.getMemoryUsageBeforeGc(), info.getMemoryUsageAfterGc());
            };
            for (GarbageCollectorMXBean gc : ManagementFactory.getGarbageCollectorMXBeans()) {
                if (gc instanceof NotificationEmitter e) e.addNotificationListener(listener, null, null);
            }
        } catch (RuntimeException | LinkageError unavailable) {
            // no management notifications on this JVM: only the reading at the end counts
        }
    }

    /** One collection: what the heap pools held before it and after it. */
    static void record(Set<String> heapPools, Map<String, MemoryUsage> before, Map<String, MemoryUsage> after) {
        long used = 0;
        long committed = 0;
        for (Map.Entry<String, MemoryUsage> e : before.entrySet()) {
            if (!heapPools.contains(e.getKey())) continue;
            used += e.getValue().getUsed();
            committed += e.getValue().getCommitted();
        }
        long left = 0;
        for (Map.Entry<String, MemoryUsage> e : after.entrySet()) {
            if (heapPools.contains(e.getKey())) left += e.getValue().getUsed();
        }
        FULLEST.accumulateAndGet(used, Math::max);
        COMMITTED.accumulateAndGet(committed, Math::max);
        LIVE.accumulateAndGet(left, Math::max);
    }

    /** The most the heap held when a collection started, or now if that is more; bytes. */
    static long fullest() {
        now();
        return FULLEST.get();
    }

    /** The most a collection left in the heap; bytes (0 before the first collection). */
    static long live() {
        return LIVE.get();
    }

    /** The most the collector committed, or now if that is more; bytes. */
    static long committed() {
        now();
        return COMMITTED.get();
    }

    private static void now() {
        try {
            MemoryUsage h = ManagementFactory.getMemoryMXBean().getHeapMemoryUsage();
            FULLEST.accumulateAndGet(h.getUsed(), Math::max);
            COMMITTED.accumulateAndGet(h.getCommitted(), Math::max);
        } catch (RuntimeException | LinkageError unavailable) {
            // nothing more to read
        }
    }

    /** Forget every reading: a test seam. */
    static void reset() {
        FULLEST.set(0);
        LIVE.set(0);
        COMMITTED.set(0);
    }
}
