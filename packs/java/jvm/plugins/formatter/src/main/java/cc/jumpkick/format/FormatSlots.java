// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.format;

import java.util.concurrent.Semaphore;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * How many files the runs of this JVM format at once, all of them together.
 *
 * <p>Each run sizes its own pool to the machine ({@link CodeFormatter#concurrency}), and a guard of
 * a workspace formats every changed member side by side in one JVM: forty members were three hundred
 * threads on twenty processors, and a file that takes 100&nbsp;ms alone ran past its {@link
 * FormatWatchdog} limit waiting for its turn. A file takes a slot before its window opens, so what it
 * waits is not counted against it.
 */
final class FormatSlots {

    /** One slot per processor. */
    static final FormatSlots SHARED =
            new FormatSlots(Math.max(1, Runtime.getRuntime().availableProcessors()));

    private final Semaphore free;

    FormatSlots(int slots) {
        this.free = new Semaphore(slots, true);
    }

    /** Waits for a slot. */
    Slot take() throws InterruptedException {
        free.acquire();
        return new Slot();
    }

    /** A slot held; {@link #free} gives it back once, whoever calls it first. */
    final class Slot {

        private final AtomicBoolean held = new AtomicBoolean(true);

        /**
         * Gives the slot back: the thread that is done with its file, or the watchdog for a file it
         * gave up on, whose thread may never return.
         */
        void free() {
            if (held.compareAndSet(true, false)) free.release();
        }
    }
}
