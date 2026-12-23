// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

/**
 * The heap a native-image builder gets: {@link #generous}, sized to what the host has free.
 */
public final class NativeHeap {

    /**
     * Share of the worker cap, and of the free memory, the generous heap is: what the GraalVM driver
     * itself asks for in a container.
     */
    static final double GENEROUS_SHARE = 0.85;

    /** The heap free memory never lowers a builder below, in MiB. */
    static final long FLOOR_MIB = 2_048;

    private NativeHeap() {}

    /**
     * The generous builder heap under {@code capacityBytes}, with the memory the host has free now
     * as {@link MemoryProbe#probe} reads it.
     */
    public static long generous(long capacityBytes) {
        return generous(capacityBytes, MemoryProbe.probe().availableBytes());
    }

    /**
     * The generous builder heap: {@link #GENEROUS_SHARE} of the worker cap under {@code
     * capacityBytes}, and no more than that share of {@code availableBytes}, what the host or the
     * container has free. The budget is the host's, but other engines in the same container (a
     * gate's nested engines, another session's engine with its own home) use it too without leasing
     * from this engine, and a builder sized past what is free is killed by the kernel. The free
     * memory never lowers the heap below {@value #FLOOR_MIB} MiB, under which a link fails anyway.
     */
    static long generous(long capacityBytes, long availableBytes) {
        long workerCap = WorkerRss.workerCapBytes(0, capacityBytes);
        long share = (long) ((workerCap > 0 ? workerCap : capacityBytes) * GENEROUS_SHARE);
        if (availableBytes > 0)
            share = Math.min(share, Math.max(FLOOR_MIB << 20, (long) (availableBytes * GENEROUS_SHARE)));
        return Math.max(WorkerLeases.MIN_XMX, share);
    }
}
