// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.WorkerLeases;
import java.util.function.Consumer;

/**
 * The heap a suite's test JVMs start on when the pack plans it (the suite sets no {@code -Xmx}),
 * learned as jk's engine learned it ({@code LearnedHeaps.size}): the most an earlier run's JVMs
 * held in their heap at its fullest, which jkd remembers per test action and runtime line and hands
 * back as {@code childDemandBytes}, times {@link #HEADROOM_PERCENT}, a whole multiple of {@link
 * TestJvms#HEAP_STEP}, at least {@link TestJvms#HEAP_FLOOR} and at most a quarter of the host's RAM.
 * With nothing remembered the first heap stands ({@link TestJvms#firstHeap()}). A JVM that runs out
 * of the learned heap climbs the ladder as before ({@code CaseRun.climb}), and what it is said to
 * need afterwards ({@link #demand}) puts the next run on the rung that sufficed.
 */
final class TestHeaps {

    /**
     * The heap over the fullest the suite's JVMs held, in percent: jk's engine's ({@code
     * LearnedHeaps.HEADROOM_PERCENT}). The fullest is read before collections, so it already holds
     * the young generation the collector used; on commons-collections the heaviest JVM held 822 MiB
     * at its fullest for 524 MiB live.
     */
    static final int HEADROOM_PERCENT = 130;

    private TestHeaps() {}

    /**
     * The heap {@code fullest} calls for (bytes the JVMs held at their fullest; 0 for none), under
     * {@code ceiling} (a quarter of RAM; 0 for no bound): 0 when nothing is remembered.
     */
    static long learned(long fullest, long ceiling) {
        if (fullest <= 0) return 0;
        long scaled = (fullest * HEADROOM_PERCENT + 99) / 100;
        long heap = (scaled + TestJvms.HEAP_STEP - 1) / TestJvms.HEAP_STEP * TestJvms.HEAP_STEP;
        heap = Math.max(TestJvms.HEAP_FLOOR, heap);
        return ceiling > 0 ? Math.min(heap, Math.max(TestJvms.HEAP_FLOOR, ceiling)) : heap;
    }

    /**
     * The heap the {@code jvms} of a suite planned at {@code planned} (0: the suite's own heap,
     * left alone) start on, 0 for the planned one: the larger of the learned heap ({@code demand},
     * jkd's {@code childDemandBytes}) and the rung an earlier climb past the first heap ended on
     * (jkd leased the {@code want} JVMs {@code granted}, more than the plan declared). {@code note}
     * hears what to say when the heap is not the planned one.
     */
    static long start(
            long planned, long demand, int want, int jvms, long granted, long ceiling, Consumer<String> note) {
        if (planned <= 0) return 0;
        long rung = granted > want * TestJvms.perJvm(planned) ? TestJvms.startHeap(planned, jvms, granted, ceiling) : 0;
        long learned = learned(demand, ceiling);
        long heap = Math.max(rung, learned);
        if (heap <= 0 || heap == planned) return 0;
        note.accept(
                rung >= learned
                        ? "the test JVMs start at " + WorkerLeases.format(heap)
                                + " of heap, where an earlier run's ran enough"
                        : "the test JVMs start at " + WorkerLeases.format(heap) + " of heap: "
                                + HEADROOM_PERCENT + " % of the " + WorkerLeases.format(demand)
                                + " an earlier run's held at most");
        return heap;
    }

    /**
     * What the suite's JVMs are said to need for the next run ({@code childDemandBytes}): the most
     * they held at their fullest ({@code fullest}), and after a climb that ended at {@code climbedTo}
     * at least what puts the next run there ({@code climbedTo} less the headroom), so it starts on
     * the rung that sufficed instead of running out again. 0 when the suite sets its own heap
     * ({@code planned} 0) or nothing was read.
     */
    static long demand(long planned, long fullest, long climbedTo) {
        if (planned <= 0) return 0;
        long floor = climbedTo > 0 ? climbedTo * 100 / HEADROOM_PERCENT : 0;
        return Math.max(Math.max(0, fullest), floor);
    }
}
