// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.test;

import cc.jumpkick.engine.plugin.HeapPlan;
import cc.jumpkick.engine.plugin.MemoryProbe;
import java.util.Collection;

/** How many test JVMs one module's suite splits over, from its classes' measured walls. */
public final class TestWorkers {

    private TestWorkers() {}

    /**
     * {@code clamp(ceil(Σ class wall / max class wall), 1, min(share, classes))}, then {@link
     * #clampByHeap}: more JVMs than that only wait for the slowest class. A suite with no walls gets
     * {@code min(2, share)}.
     *
     * @param classWalls most recent wall-ms of each class
     */
    public static int autoCount(int share, Collection<Long> classWalls) {
        return clampByHeap(uncapped(share, classWalls));
    }

    /** {@link #autoCount} before the heap clamp. */
    static int uncapped(int share, Collection<Long> classWalls) {
        int cap = Math.max(1, share);
        int classes = 0;
        long sum = 0;
        long max = 0;
        for (long wall : classWalls) {
            if (wall <= 0) continue;
            classes++;
            sum += wall;
            max = Math.max(max, wall);
        }
        if (classes == 0) return Math.min(2, cap);
        long ideal = (sum + max - 1) / max;
        return (int) Math.min(ideal, Math.min(cap, classes));
    }

    /** Shrink toward 1 when free RAM cannot fund parallel heaps ({@link HeapPlan#MIN_PARALLEL_HEAP}). */
    public static int clampByHeap(int workers) {
        int w = Math.max(1, workers);
        if (w == 1) return 1;
        try {
            long free = MemoryProbe.probe().availableBytes();
            return Math.max(1, HeapPlan.compute(free, w).parallelism());
        } catch (RuntimeException e) {
            return w;
        }
    }
}
