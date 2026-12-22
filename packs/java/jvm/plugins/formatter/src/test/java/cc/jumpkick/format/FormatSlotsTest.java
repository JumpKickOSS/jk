// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import static org.assertj.core.api.Assertions.assertThat;

import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.Callable;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

class FormatSlotsTest {

    /** However many threads the runs have between them, no more files are under way than there are slots. */
    @Test
    void no_more_files_run_than_there_are_slots() throws Exception {
        FormatSlots slots = new FormatSlots(3);
        AtomicInteger running = new AtomicInteger();
        AtomicInteger most = new AtomicInteger();
        ExecutorService pool = Executors.newFixedThreadPool(24);
        try {
            Callable<Void> file = () -> {
                FormatSlots.Slot slot = slots.take();
                try {
                    most.accumulateAndGet(running.incrementAndGet(), Math::max);
                    Thread.sleep(2);
                    running.decrementAndGet();
                } finally {
                    slot.free();
                }
                return null;
            };
            List<Future<Void>> all = new ArrayList<>();
            for (int i = 0; i < 100; i++) all.add(pool.submit(file));
            for (Future<Void> f : all) f.get();
        } finally {
            pool.shutdownNow();
        }
        assertThat(most.get()).isBetween(1, 3);
    }

    /** The watchdog frees an abandoned file's slot; its thread coming back late frees nothing twice. */
    @Test
    void a_slot_is_given_back_once() throws Exception {
        FormatSlots slots = new FormatSlots(1);
        FormatSlots.Slot abandoned = slots.take();
        abandoned.free();
        FormatSlots.Slot next = slots.take();
        abandoned.free();

        ExecutorService pool = Executors.newSingleThreadExecutor();
        try {
            Future<FormatSlots.Slot> waiting = pool.submit(slots::take);
            Thread.sleep(50);
            assertThat(waiting.isDone()).as("the one slot is still held").isFalse();
            next.free();
            waiting.get().free();
        } finally {
            pool.shutdownNow();
        }
    }
}
