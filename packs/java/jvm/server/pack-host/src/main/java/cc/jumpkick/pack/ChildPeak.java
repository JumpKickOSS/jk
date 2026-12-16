// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.pack;

import cc.jumpkick.engine.plugin.ProcessMemory;
import cc.jumpkick.run.JkThreads;
import java.util.List;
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
    private final AtomicLong heap = new AtomicLong();
    private volatile boolean closed;
    private final Future<?> reader;
    private final boolean descendants;

    ChildPeak() {
        this(false);
    }

    /**
     * {@code descendants}: each watched process's descendants are read too, as they appear (a
     * plugin's worker and the tool it forks, held together by one step).
     */
    ChildPeak(boolean descendants) {
        this.descendants = descendants;
        reader = JkThreads.platform().submit(this::loop);
    }

    /** What jkd leased the processes (its {@code childBytes}); 0 unknown. */
    private volatile long leased;

    /** Sets what jkd leased the processes: the ceiling the JVM tools they include are given. */
    void lease(long bytes) {
        leased = Math.max(0, bytes);
    }

    /** What jkd leased the processes; 0 unknown. */
    long leased() {
        return leased;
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

    /**
     * Process {@code pid} said it held {@code bytes} at most over its life (its own reading as it
     * ended, which the reads every {@link #EVERY_MS} can miss): counted beside the processes alive
     * with it.
     */
    synchronized void report(long pid, long bytes) {
        if (bytes <= 0) return;
        long own = peaks.merge(pid, bytes, Math::max);
        long sum = own;
        for (Map.Entry<Long, Long> e : peaks.entrySet()) {
            if (e.getKey() != pid && live.containsKey(e.getKey())) sum += e.getValue();
        }
        if (!live.containsKey(pid)) peaks.remove(pid);
        most.accumulateAndGet(sum, Math::max);
    }

    /**
     * A test JVM's own reading as it ended ({@code peak}: {@code bytes} resident, {@code heapBytes}
     * its heap at its fullest): the resident peak as {@link #report(long, long)}, the heap kept as
     * the most any of them held ({@link #heapBytes}).
     */
    void report(long pid, Map<String, Object> peak) {
        report(pid, J.num(peak, "bytes", 0));
        heap.accumulateAndGet(J.num(peak, "heapBytes", 0), Math::max);
    }

    /** The most one of the processes said its heap held at its fullest; 0 when none said. */
    long heapBytes() {
        return heap.get();
    }

    /**
     * Hand the execution's result what its test JVMs held ({@code childPeakBytes}) and what one of
     * them needs of a heap the pack planned at {@code planned} ({@code childDemandBytes}, {@link
     * TestHeaps#demand}; none for a suite's own heap), its ladder having ended at {@code climbedTo}.
     */
    void into(PackWorkerMain.Exec x, long planned, long climbedTo) {
        x.childPeak.set(peakBytes());
        x.childDemand.set(TestHeaps.demand(planned, heapBytes(), climbedTo));
    }

    private synchronized void sample() {
        if (descendants) {
            for (ProcessHandle h : List.copyOf(live.values())) {
                h.descendants().forEach(d -> live.putIfAbsent(d.pid(), d));
            }
        }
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
