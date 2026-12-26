// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.guard.eval;

import cc.jumpkick.host.time.Clock;
import java.lang.management.ManagementFactory;
import java.lang.management.ThreadMXBean;
import java.util.function.LongSupplier;

/**
 * A view of a string that gives up once the thread reading it has used its budget: a catastrophically
 * backtracking regex is a {@code scanner-failed} for its rule, never a stalled engine. The budget is
 * the thread's processor time, since a busy host makes any scan take seconds by the clock; a regex
 * never waits, so one that runs away meets it. The clock, which costs less to read, is looked at
 * every 4,096 chars, and the thread's time only once the clock is past the budget. For the thread
 * that makes it.
 */
final class DeadlineCharSequence implements CharSequence {

    static final class Expired extends RuntimeException {
        Expired(long millis) {
            super("regex exceeded " + millis + " ms of processor time");
        }
    }

    private final CharSequence text;
    private final long budgetMillis;
    private final Clock clock;
    private final LongSupplier used;
    private final long startNanos;
    private final long startUsed;
    private int reads;

    DeadlineCharSequence(CharSequence text, long budgetMillis) {
        this(text, budgetMillis, Clock.SYSTEM, DeadlineCharSequence::threadNanos);
    }

    /** {@code used} is the reading thread's processor time in nanoseconds. */
    DeadlineCharSequence(CharSequence text, long budgetMillis, Clock clock, LongSupplier used) {
        this.text = text;
        this.budgetMillis = budgetMillis;
        this.clock = clock;
        this.used = used;
        this.startNanos = clock.nanos();
        this.startUsed = used.getAsLong();
    }

    private static final ThreadMXBean THREADS = ManagementFactory.getThreadMXBean();

    /** What this thread used of a processor; the clock where the JVM does not measure it. */
    private static long threadNanos() {
        boolean measured = THREADS.isCurrentThreadCpuTimeSupported() && THREADS.isThreadCpuTimeEnabled();
        return measured ? THREADS.getCurrentThreadCpuTime() : Clock.SYSTEM.nanos();
    }

    private boolean expired() {
        long budgetNanos = budgetMillis * 1_000_000L;
        return clock.nanos() - startNanos > budgetNanos && used.getAsLong() - startUsed > budgetNanos;
    }

    @Override
    public int length() {
        return text.length();
    }

    @Override
    public char charAt(int index) {
        if ((++reads & 4095) == 0 && expired()) throw new Expired(budgetMillis);
        return text.charAt(index);
    }

    @Override
    public CharSequence subSequence(int start, int end) {
        return text.subSequence(start, end);
    }

    @Override
    public String toString() {
        return text.toString();
    }
}
