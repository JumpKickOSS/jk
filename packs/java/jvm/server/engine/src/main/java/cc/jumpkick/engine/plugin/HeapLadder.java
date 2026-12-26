// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import java.util.List;
import java.util.Locale;
import org.jspecify.annotations.Nullable;

/**
 * The heaps a jk-planned worker is re-run at after it runs out of its own: each retry doubles the
 * last heap, kept under the ceiling its kind is given, for at most {@value #MAX_RETRIES} retries. The
 * ladder ends early when the ceiling lets the heap grow no further.
 */
public final class HeapLadder {

    /** Re-runs after heap exhaustion, beyond the first attempt. */
    public static final int MAX_RETRIES = 3;

    private static final long MIB = 1L << 20;
    private static final long GIB = 1L << 30;

    private HeapLadder() {}

    /**
     * Twice {@code heapBytes}, at most {@code ceilingBytes} in the whole MiB an {@code -Xmx} names. A
     * ceiling of {@code 0} or less is not known and clamps nothing.
     */
    private static long doubled(long heapBytes, long ceilingBytes) {
        long twice = Math.max(0, heapBytes) * 2L;
        if (ceilingBytes > 0) twice = Math.min(twice, ceilingBytes / MIB * MIB);
        return twice;
    }

    /**
     * The heap to try after every heap in {@code ranOut} (oldest first) ran out, or {@code null} when
     * the retries are spent or the ceiling gives no more than the last one.
     */
    public static @Nullable Long next(List<Long> ranOut, long ceilingBytes) {
        if (ranOut.isEmpty() || ranOut.size() > MAX_RETRIES) return null;
        long last = ranOut.getLast();
        if (last <= 0) return null;
        long bigger = doubled(last, ceilingBytes);
        return bigger > last ? bigger : null;
    }

    /**
     * {@code ran out of heap at 256 MiB, 512 MiB and 1.0 GiB}, naming the bound that ended the
     * ladder when one did before the retries were spent: {@code ceilingBytes}, a test JVM's quarter
     * of the host's RAM, else what the worker budget leases.
     */
    public static String ranOut(List<Long> ranOut, long ceilingBytes) {
        StringBuilder sb = new StringBuilder("ran out of heap at ");
        for (int i = 0; i < ranOut.size(); i++) {
            if (i > 0) sb.append(i == ranOut.size() - 1 ? " and " : ", ");
            sb.append(format(ranOut.get(i)));
        }
        if (ranOut.isEmpty() || ranOut.size() > MAX_RETRIES) return sb.toString();
        sb.append(ceilingBytes > 0 ? ", a quarter of this host's RAM" : ", the most the worker budget can lease");
        return sb.toString();
    }

    /** {@code 512 MiB} or {@code 1.5 GiB}. */
    public static String format(long bytes) {
        if (bytes >= GIB) {
            return String.format(Locale.ROOT, "%.1f GiB", bytes / (double) GIB);
        }
        return Math.max(0, bytes / MIB) + " MiB";
    }
}
