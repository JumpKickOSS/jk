// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import org.jspecify.annotations.Nullable;

/**
 * Whether a forked worker ran out of its own {@code -Xmx}.
 *
 * <p>A jk-planned batch JVM is started with {@code -XX:+ExitOnOutOfMemoryError}, which exits
 * {@value #EXIT_ON_OUT_OF_MEMORY}. A test JVM is not, since a test may provoke and catch the error;
 * one that escapes a test is that test's failure. A worker that keeps running after the error — a
 * test, a compiler that reports it — still names {@code Java heap space} or {@code GC overhead
 * limit exceeded} in its output.
 */
public final class WorkerFate {

    /** HotSpot's exit status for {@code -XX:+ExitOnOutOfMemoryError}. */
    public static final int EXIT_ON_OUT_OF_MEMORY = 3;

    private WorkerFate() {}

    /**
     * True when {@code text} names {@code Java heap space} or {@code GC overhead limit exceeded}.
     * Metaspace and direct-buffer failures are not this.
     */
    public static boolean mentionsHeap(@Nullable String text) {
        if (text == null || text.isEmpty()) return false;
        return text.contains("java.lang.OutOfMemoryError: Java heap space")
                || text.contains("GC overhead limit exceeded");
    }
}
