// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.engine.plugin;

import static org.assertj.core.api.Assertions.assertThat;

import cc.jumpkick.config.Request;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;

class NativeHeapTest {

    private static final long GIB = 1L << 30;

    /**
     * The generous heap is a share of the worker cap, lowered to the same share of the memory free
     * now, so a builder in a container other engines also use is not sized past what is left. The
     * free memory never takes it under the learned floor, and an unread one leaves the cap alone.
     */
    @Test
    void the_generous_heap_fits_the_memory_free_now() {
        long budget = 12 * GIB;
        long capShare = (long) (WorkerRss.workerCapBytes(0, budget) * NativeHeap.GENEROUS_SHARE);

        assertThat(NativeHeap.generous(budget, 64 * GIB)).as("plenty free").isEqualTo(capShare);
        assertThat(NativeHeap.generous(budget, -1)).as("free memory unread").isEqualTo(capShare);
        assertThat(NativeHeap.generous(budget, 6 * GIB))
                .as("other engines hold half the container")
                .isEqualTo((long) (6 * GIB * NativeHeap.GENEROUS_SHARE))
                .isLessThan(capShare);
        assertThat(NativeHeap.generous(budget, GIB)).as("almost nothing free").isEqualTo(NativeHeap.FLOOR_MIB << 20);

        long small = 2 * GIB;
        assertThat(NativeHeap.generous(small, GIB))
                .as("a budget smaller than the floor keeps its own share")
                .isEqualTo((long) (WorkerRss.workerCapBytes(0, small) * NativeHeap.GENEROUS_SHARE));
    }

    /** native-image takes builder JVM flags with -J; the GC log the peak is read from is the builder's. */
    @Test
    void a_native_image_builders_gc_log_is_a_builder_flag() throws Exception {
        List<String> command = List.of("/opt/graal/bin/native-image", "-J-Xmx4096m", "-cp", "app.jar", "app.Main");
        HeapScope.Key key = new HeapScope.Key(Path.of("/ws/app"), "g:app", HeapScope.NATIVE_IMAGE, 25);
        WorkerGc.Watch watch = Request.detached()
                .with(JvmOptions.PLAN, new JvmOptions.PlannedHeap())
                .call(() -> {
                    JvmOptions.notePlannedHeap("-J-Xmx4096m");
                    return HeapScope.call(
                            key,
                            () -> WorkerGc.watch(
                                    command, JvmOptions.HeapChoice.inspect(command), LearnedHeaps.engine()));
                });
        try {
            assertThat(watch.command().get(1)).startsWith("-J" + WorkerGc.FLAG_PREFIX);
            assertThat(WorkerGc.logged(watch.command())).isTrue();
        } finally {
            watch.finish();
        }
    }
}
