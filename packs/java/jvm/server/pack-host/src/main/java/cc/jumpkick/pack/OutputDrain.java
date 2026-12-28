// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.host.time.Clock;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.function.BooleanSupplier;

/**
 * The end of what a test JVM printed, waited for once the JVM has exited. A process a test started and
 * left behind can hold the pipe open for as long as it lives, so the wait is bounded; but what the
 * JVM wrote before it exited is still in the pipe, and a host starved of CPU may be long in
 * reading it. So the short bound counts only once the runner's return, its last event, was read;
 * without it the wait is {@link #UNRETURNED_MS}: the JVM died, and its last words say of what. Its
 * results are not on these streams ({@link ResultsTail}) and wait for none of this.
 */
final class OutputDrain {

    /** How long the output's end is waited for once the runner's return was read. */
    static final long RETURNED_MS = 5_000;

    /** How long it is waited for without it. */
    static final long UNRETURNED_MS = 60_000;

    /** Why a run whose output was given up is not cached. */
    static final String CUT = "a process a test left running held its output open, so the end of it was not read";

    private static final long LOOK_MS = 50;

    private OutputDrain() {}

    /** Whether {@code pump} read its stream to the end; it is given up when this says not. */
    static boolean toTheEnd(Future<?> pump, BooleanSupplier returned) throws InterruptedException {
        return toTheEnd(pump, returned, RETURNED_MS, UNRETURNED_MS);
    }

    static boolean toTheEnd(Future<?> pump, BooleanSupplier returned, long returnedMs, long unreturnedMs)
            throws InterruptedException {
        long start = Clock.SYSTEM.nanos();
        long readAt = 0; // when the return was first seen read, from start in milliseconds
        boolean read = false;
        while (true) {
            long now = (Clock.SYSTEM.nanos() - start) / 1_000_000;
            if (!read && returned.getAsBoolean()) {
                read = true;
                readAt = now;
            }
            long left = read ? readAt + returnedMs - now : unreturnedMs - now;
            try {
                pump.get(Math.clamp(left, 0, LOOK_MS), TimeUnit.MILLISECONDS);
                return true;
            } catch (ExecutionException e) {
                return false;
            } catch (TimeoutException e) {
                if (left > 0) continue;
                pump.cancel(true);
                return false;
            }
        }
    }
}
