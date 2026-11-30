// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.ProcessMemory;
import cc.jumpkick.run.JkThreads;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.Future;
import java.util.concurrent.atomic.AtomicLong;

/**
 * The most the processes one execution starts (its test JVMs) held together, for the execution's
 * {@code childPeakBytes}: what jkd reserves for them next time. Every {@link #EVERY_MS} it reads
 * each live process's peak resident set ({@link ProcessMemory}: VmHWM on Linux, the peak working
 * set on Windows, the lifetime footprint on macOS) and keeps the largest sum over the processes
 * alive at once. 0 when the OS says nothing.
 */
final class ChildPeak implements AutoCloseable {

    /** How often the live processes are read. */
    static final long EVERY_MS = 200;

    private final Map<Long, ProcessHandle> live = new ConcurrentHashMap<>();
    private final Map<Long, Long> peaks = new ConcurrentHashMap<>();
    private final AtomicLong most = new AtomicLong();
    private volatile boolean closed;
    private final Future<?> reader;

    ChildPeak() {
        reader = JkThreads.platform().submit(this::loop);
    }

    /** Reads {@code p} from now on. */
    void watch(Process p) {
        live.put(p.pid(), p.toHandle());
        sample();
    }

    /** The largest sum read; reads once more first. */
    long peakBytes() {
        sample();
        return most.get();
    }

    private void loop() {
        while (!closed) {
            sample();
            try {
                Thread.sleep(EVERY_MS);
            } catch (InterruptedException stop) {
                return;
            }
        }
    }

    private synchronized void sample() {
        long sum = 0;
        for (Map.Entry<Long, ProcessHandle> e : live.entrySet()) {
            long pid = e.getKey();
            if (!e.getValue().isAlive()) {
                live.remove(pid);
                peaks.remove(pid);
                continue;
            }
            ProcessMemory.Usage u = ProcessMemory.of(pid);
            long b = Math.max(u.peakBytes(), u.residentBytes());
            if (b > 0) peaks.merge(pid, b, Math::max);
            sum += peaks.getOrDefault(pid, 0L);
        }
        most.accumulateAndGet(sum, Math::max);
    }

    @Override
    public void close() {
        closed = true;
        reader.cancel(true);
    }
}
