// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import cc.jumpkick.host.Log;
import cc.jumpkick.host.Os;
import cc.jumpkick.host.ProcessEnv;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;

/**
 * What forked workers may use of the host's memory ({@link #budgetBytes}), and on Linux a raised
 * {@code oom_score_adj} for each ({@link #contain}).
 *
 * <p>{@code oom_score_adj} of {@value #OOM_SCORE_ADJ} is added to the kernel's badness, so a worker
 * is preferred over any other process that is not using about 80% of RAM more than the worker. This
 * process's own score is never written.
 */
public final class WorkerContainment {

    /**
     * Written to a worker's {@code /proc/pid/oom_score_adj}. High enough that a jk worker is the
     * OOM victim before the session or the engine; short of 1000, which would ignore how much
     * memory the worker actually holds.
     */
    public static final int OOM_SCORE_ADJ = 800;

    /** Test and ops override for {@link #budgetBytes()}, in whole mebibytes, read from this process. */
    public static final String BUDGET_ENV = "JK_WORKER_BUDGET_MB";

    private static final long GIB = 1024L * 1024L * 1024L;

    private WorkerContainment() {}

    /**
     * Bytes forked workers may use: {@link #BUDGET_ENV} when it is a positive number, otherwise
     * {@link #budget} of the host. A host smaller than the reserve still yields a positive budget so
     * one worker can be clamped down to it.
     */
    public static long budgetBytes() {
        long fromEnv = envBudgetBytes();
        if (fromEnv > 0) return fromEnv;
        long total = MemoryProbe.current().totalBytes();
        long budget = budget(total);
        return budget > 0 ? budget : Math.max(32L << 20, total);
    }

    /**
     * {@code memTotalBytes} less a reserve of the larger of 2 GiB and 10%; {@code -1} when it does
     * not cover the reserve.
     */
    static long budget(long memTotalBytes) {
        long max = memTotalBytes - Math.max(2 * GIB, memTotalBytes / 10);
        return max > 0 ? max : -1L;
    }

    /** {@link #BUDGET_ENV} in bytes, or {@code -1} when unset or not a positive integer. */
    static long envBudgetBytes() {
        String raw = ProcessEnv.get(BUDGET_ENV);
        if (raw == null || raw.isBlank()) return -1L;
        try {
            long mb = Long.parseLong(raw.trim());
            return mb > 0 ? mb * (1024L * 1024L) : -1L;
        } catch (NumberFormatException e) {
            return -1L;
        }
    }

    /** Raise {@code process}'s oom score on Linux. A failure is a debug line. */
    static void contain(Process process) {
        if (!Os.isLinux()) return;
        long pid = process.pid();
        Path file = Path.of("/proc", Long.toString(pid), "oom_score_adj");
        try {
            if (Integer.parseInt(Files.readString(file).trim()) >= OOM_SCORE_ADJ) return;
            try (OutputStream out = Files.newOutputStream(file, StandardOpenOption.WRITE)) {
                out.write((OOM_SCORE_ADJ + "\n").getBytes(StandardCharsets.UTF_8));
            }
        } catch (IOException | RuntimeException e) {
            Log.debug("oom_score_adj " + pid + ": " + e.getMessage());
        }
    }
}
